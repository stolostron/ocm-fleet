import { execFileSync, spawn, spawnSync } from "node:child_process";
import {
  chmodSync,
  cpSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  statSync,
  writeFileSync,
} from "node:fs";
import http from "node:http";
import https from "node:https";
import { createConnection } from "node:net";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { parseEnv } from "node:util";

import { DEV_PROJECTS } from "./dev-projects.mjs";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const routesDir = resolve(root, ".nx/dev-routes");
const pkiDir = resolve(root, ".nx/dev-pki");
const registryFile = resolve(root, ".nx/dev/plugin-registry.json");
const webDir = resolve(root, "web");
const webRegistryFile = resolve(webDir, "plugin-registry.json");
const webAssetsImageId = resolve(root, ".nx", "dev-web-assets-image-id");
const bakedRegistryFile = resolve(
  root,
  ".nx",
  "dev-baked-plugin-registry.json",
);
const placeholderRegistry = '{"assetsHost":"/app","plugins":{}}';
const pkiFiles = ["server.crt", "server.key", "ca.crt"];
const origin = "https://ocm-fleet.localhost:8085";
const { host: originHost, hostname: originHostname } = new URL(origin);
const upstream = "https://127.0.0.1:8444";
const containerService = "ocm-fleet";
const devTimeoutMs = 180_000;
const aioStartTimeoutMs = 180_000;
const registryTimeoutMs = 60_000;

// Nested Nx commands must not take control of the terminal owned by Nx.
const nestedNxEnv = {
  ...process.env,
  NX_NATIVE_COMMAND_RUNNER: "false",
  NX_TUI: "false",
};

const projects = DEV_PROJECTS;

const exitCodes = {
  badArgs: 2,
  noUpstream: 3,
  devTimeout: 4,
  registryTimeout: 5,
};

const children = new Map();
let runRoutesDir;
let shuttingDown = false;

function badArgs(message) {
  console.error(`dev-edge: ${message}`);
  console.error(
    `Valid projects: ${Object.keys(projects).join(", ")} (default: all)`,
  );
  console.error(
    "Flags: --projects <list>, --edge-only, --refresh-pki, --no-edge-build, --dry-run",
  );
  process.exit(exitCodes.badArgs);
}

function parseArgs(argv) {
  const options = {
    projects: [],
    edgeOnly: false,
    refreshPki: false,
    buildEdge: true,
    dryRun: false,
  };
  for (let index = 0; index < argv.length; index++) {
    const arg = argv[index];
    if (arg === "--projects" || arg.startsWith("--projects=")) {
      const value =
        arg === "--projects" ? argv[++index] : arg.slice("--projects=".length);
      if (!value) badArgs("--projects requires a comma-separated list");
      options.projects.push(
        ...value
          .split(",")
          .map((name) => name.trim())
          .filter(Boolean),
      );
    } else if (arg === "--edge-only") {
      options.edgeOnly = true;
    } else if (arg === "--refresh-pki") {
      options.refreshPki = true;
    } else if (arg === "--no-edge-build") {
      options.buildEdge = false;
    } else if (arg === "--dry-run") {
      options.dryRun = true;
    } else {
      badArgs(`unknown argument ${arg}`);
    }
  }
  if (options.projects.length === 0) options.projects = Object.keys(projects);
  options.projects = [...new Set(options.projects)];
  for (const name of options.projects) {
    if (!projects[name]) badArgs(`unknown project ${name}`);
  }
  return options;
}

const sleep = (ms) =>
  new Promise((resolvePromise) => setTimeout(resolvePromise, ms));

function probeHttp(port) {
  return new Promise((resolvePromise) => {
    const request = http.get(
      { host: "127.0.0.1", port, path: "/", timeout: 2_000 },
      (response) => {
        response.resume();
        resolvePromise(true);
      },
    );
    request.on("error", () => resolvePromise(false));
    request.on("timeout", () => {
      request.destroy();
      resolvePromise(false);
    });
  });
}

async function waitForPort(name, port) {
  const startedAt = Date.now();
  let attempts = 0;
  while (Date.now() - startedAt < devTimeoutMs) {
    if (shuttingDown) return;
    attempts++;
    if (await probeHttp(port)) {
      console.log(`  ${name} is serving on 127.0.0.1:${port}`);
      return;
    }
    const elapsed = Math.round((Date.now() - startedAt) / 1000);
    console.log(
      `  waiting for ${name} on 127.0.0.1:${port} (${elapsed}s, attempt ${attempts})...`,
    );
    await sleep(2_000);
  }
  shutdown(
    exitCodes.devTimeout,
    `Timed out waiting for ${name} on 127.0.0.1:${port} after ${devTimeoutMs / 1000}s.\n` +
      "A cold Rspack compile builds the whole package; later starts reuse the Rspack cache.\n" +
      "Check the dev server output above for compile errors or a port conflict.",
  );
}

function portIsListening(port) {
  return new Promise((resolvePromise) => {
    const socket = createConnection({ host: "127.0.0.1", port });
    socket.once("connect", () => {
      socket.destroy();
      resolvePromise(true);
    });
    socket.once("error", () => resolvePromise(false));
    socket.setTimeout(2_000, () => {
      socket.destroy();
      resolvePromise(false);
    });
  });
}

function probeAio(ca) {
  return new Promise((resolvePromise) => {
    const request = https.get(
      {
        host: "127.0.0.1",
        port: 8444,
        path: "/readyz",
        headers: { Host: originHost },
        servername: originHostname,
        ca,
        timeout: 3_000,
      },
      (response) => {
        response.resume();
        resolvePromise(response.statusCode ?? null);
      },
    );
    request.on("error", () => resolvePromise(null));
    request.on("timeout", () => {
      request.destroy();
      resolvePromise(null);
    });
  });
}

function composeImage() {
  const defaultImage = "quay.io/stolostron/ocm-fleet:latest";
  const envPath = resolve(root, ".env");
  const env = existsSync(envPath)
    ? parseEnv(readFileSync(envPath, "utf8"))
    : {};
  return (process.env.OCM_FLEET_IMAGE ?? env.OCM_FLEET_IMAGE) || defaultImage;
}

function runningAioImage() {
  const container = composeContainerName();
  if (!container) return null;
  try {
    const image = execFileSync(
      "podman",
      ["inspect", "-f", "{{.Image}}", container],
      { encoding: "utf8" },
    ).trim();
    return image || null;
  } catch {
    return null;
  }
}

/**
 * Populates web/ with the console and plugin assets baked into the AIO
 * image, so container-served routes behave exactly like a normal AIO while
 * the edge redirects selected package prefixes to the dev servers. The
 * registry is published separately, in place, for the running container.
 * Runs after the stack is up and prefers the image the running container
 * was created from: with BUILD=true or DEV=true the compose target rebuilds
 * the image, and extracting the configured tag first would seed web/ with
 * the previous image's assets. Falls back to the configured image when no
 * container is running (e.g. an offline --edge-only run).
 */
function ensureBakedAssets() {
  const image = runningAioImage() ?? composeImage();
  if (spawnSync("podman", ["image", "exists", image]).status !== 0) {
    execFileSync("podman", ["pull", image], { stdio: "inherit" });
  }
  const imageId = execFileSync(
    "podman",
    ["image", "inspect", "-f", "{{.Id}}", image],
    {
      encoding: "utf8",
    },
  ).trim();
  if (
    existsSync(webAssetsImageId) &&
    readFileSync(webAssetsImageId, "utf8").trim() === imageId &&
    existsSync(join(webDir, "index.html")) &&
    existsSync(bakedRegistryFile)
  ) {
    return;
  }

  console.log(`Extracting baked UI assets from ${image} into ${webDir}`);
  const staging = mkdtempSync(join(tmpdir(), "dev-edge-assets-"));
  let cid;
  try {
    cid = execFileSync("podman", ["create", image], { encoding: "utf8" })
      .trim()
      .split("\n")
      .pop();
    execFileSync("podman", ["cp", `${cid}:/srv/web/.`, staging], {
      stdio: "inherit",
    });
    const bakedRegistry = readFileSync(
      join(staging, "plugin-registry.json"),
      "utf8",
    );
    syncWebAssets(staging, webDir);
    mkdirSync(resolve(root, ".nx"), { recursive: true });
    writeFileSync(bakedRegistryFile, bakedRegistry);
    writeFileSync(webAssetsImageId, `${imageId}\n`);
  } finally {
    if (cid) {
      try {
        execFileSync("podman", ["rm", "-f", cid], { stdio: "ignore" });
      } catch {
        // The temporary container is best-effort cleanup.
      }
    }
    rmSync(staging, { recursive: true, force: true });
  }
}

function syncWebAssets(source, destination) {
  mkdirSync(destination, { recursive: true });
  // Prefer rsync; fall back to a plain copy pass when it is unavailable.
  const hasRsync =
    spawnSync("rsync", ["--version"], { stdio: "ignore" }).status === 0;
  if (hasRsync) {
    execFileSync(
      "rsync",
      [
        "--archive",
        // The staging directory is private (0700); the AIO process needs
        // to traverse the existing bind mount as a different user.
        "--no-perms",
        "--exclude",
        "plugin-registry.json",
        `${source}/`,
        `${destination}/`,
      ],
      { stdio: "inherit" },
    );
    return;
  }
  for (const entry of readdirSync(source, { withFileTypes: true })) {
    if (entry.name === "plugin-registry.json") continue;
    cpSync(join(source, entry.name), join(destination, entry.name), {
      recursive: true,
      force: true,
    });
  }
}

function prepareWebDir() {
  mkdirSync(webDir, { recursive: true });
  // The container's AIO proxy reads the bind mount as an unprivileged user.
  // Runs that extracted assets before --no-perms may have left the mount
  // with the private staging mode (0700); keep the public traversal bits
  // without touching the owner bits or the directory inode.
  const mode = statSync(webDir).mode & 0o777;
  if ((mode & 0o055) !== 0o055) chmodSync(webDir, mode | 0o055);
  if (!existsSync(webRegistryFile)) {
    writeFileSync(webRegistryFile, placeholderRegistry, { flag: "wx" });
  }
}

function publishWebRegistry() {
  mkdirSync(webDir, { recursive: true });
  writeFileSync(webRegistryFile, readFileSync(registryFile, "utf8"));
}

/**
 * Edge-only runs never generate a dev registry and extraction skips the
 * bundled plugin-registry.json, so a fresh checkout would otherwise serve
 * the empty placeholder from /api/ui/config. Seed the container registry
 * from the cached baked registry once the assets are in place. A registry
 * published by an earlier run is left untouched and in place: the bind
 * mount follows the file by inode, and edge-only sessions reuse it.
 */
function seedBakedRegistry() {
  if (!existsSync(bakedRegistryFile)) return;
  const existing = existsSync(webRegistryFile)
    ? readFileSync(webRegistryFile, "utf8")
    : null;
  if (existing !== null && existing !== placeholderRegistry) return;
  writeFileSync(webRegistryFile, readFileSync(bakedRegistryFile, "utf8"));
  console.log(`Seeded ${webRegistryFile} from the baked image registry`);
}

async function ensureAio(edgeOnly) {
  if (await portIsListening(8085)) {
    shutdown(
      exitCodes.noUpstream,
      "Port 8085 is already in use. Stop the previous dev edge or, if a normal AIO stack owns the port, run `npx nx run deploy:podman:down` and retry.",
    );
    return false;
  }

  if (await portIsListening(8444)) {
    const container = composeContainerName();
    const mounts = container
      ? JSON.parse(
          execFileSync(
            "podman",
            ["inspect", "--format", "{{json .Mounts}}", container],
            {
              encoding: "utf8",
            },
          ),
        )
      : [];
    if (
      !mounts.some(
        (mount) => mount.Destination === "/srv/web" && mount.Source === webDir,
      )
    ) {
      shutdown(
        exitCodes.noUpstream,
        `The listener on port 8444 is not an AIO stack mounted to ${webDir}. Stop it and retry from this checkout.`,
      );
      return false;
    }
  } else {
    console.log(
      "AIO stack not running — starting it (prebuilt image, host port 8444)...",
    );
    try {
      execFileSync("npx", ["nx", "run", "deploy:podman:up"], {
        cwd: root,
        stdio: "inherit",
        env: {
          ...nestedNxEnv,
          OCM_RM_SERVER_HTTP_PORT: "8444",
          LOCAL_WEB: "true",
        },
      });
    } catch {
      if (edgeOnly) {
        console.warn("\nWarning: failed to start the AIO stack.\n");
        return false;
      }
      shutdown(
        exitCodes.noUpstream,
        "Failed to start the AIO stack.\nInspect logs with: npx nx run deploy:podman:logs",
      );
      return false;
    }
  }

  const startedAt = Date.now();
  let attempts = 0;
  let ca;
  while (Date.now() - startedAt < aioStartTimeoutMs) {
    if (shuttingDown) return false;
    attempts++;
    // Read the running container's CA before the first HTTPS request.
    ca ??= readAioCA();
    if (ca && (await probeAio(ca)) === 200) {
      console.log("  AIO stack is ready on 127.0.0.1:8444");
      return true;
    }
    const elapsed = Math.round((Date.now() - startedAt) / 1000);
    console.log(
      `  waiting for the AIO stack on 127.0.0.1:8444 (${elapsed}s, attempt ${attempts})...`,
    );
    await sleep(2_000);
  }
  const timeoutMessage =
    `Timed out waiting for the AIO stack at https://127.0.0.1:8444/readyz after ${aioStartTimeoutMs / 1000}s.\n` +
    "Inspect startup logs with: npx nx run deploy:podman:logs";
  if (edgeOnly) {
    console.warn(`\nWarning: ${timeoutMessage}\n`);
    return false;
  }
  shutdown(exitCodes.noUpstream, timeoutMessage);
  return false;
}

function edgeProject() {
  return JSON.parse(
    readFileSync(resolve(root, "deploy/aio/project.json"), "utf8"),
  );
}

function findEdgeBinary() {
  const project = edgeProject();
  const outputs = project.targets?.["build:dev-edge"]?.outputs ?? [];
  const candidates = outputs.map((output) =>
    output
      .replace("{workspaceRoot}", root)
      .replace("{projectRoot}", resolve(root, project.root ?? "deploy/aio")),
  );
  const includeRelative = candidates.map((candidate) =>
    candidate.startsWith("/") ? candidate : resolve(root, candidate),
  );
  includeRelative.push(
    resolve(root, "bin/dev-edge"),
    resolve(root, "deploy/aio/dev-edge"),
  );
  return includeRelative.find((candidate) => existsSync(candidate)) ?? null;
}

function buildEdge() {
  const target = `${edgeProject().name}:build:dev-edge`;
  console.log(`Building dev-edge (${target})...`);
  try {
    execFileSync("npx", ["nx", "run", target], {
      cwd: root,
      stdio: "inherit",
      env: nestedNxEnv,
    });
  } catch {
    shutdown(1, `Failed to build dev-edge (${target}).`);
    return null;
  }
  const binary = findEdgeBinary();
  if (!binary) {
    shutdown(
      1,
      `Built ${target} but could not find the dev-edge binary. Checked target outputs and bin/dev-edge.`,
    );
  }
  return binary;
}

function composeContainerName() {
  let compose;
  try {
    compose = readFileSync(resolve(root, "deploy/podman/compose.yaml"), "utf8");
  } catch {
    compose = "";
  }
  const fixed = compose.match(/^\s*container_name:\s*(\S+)\s*$/m);
  if (fixed) return fixed[1];
  try {
    const names = execFileSync(
      "podman",
      ["ps", "--filter", `name=${containerService}`, "--format", "{{.Names}}"],
      { encoding: "utf8" },
    )
      .split("\n")
      .map((name) => name.trim())
      .filter(Boolean);
    return names[0] ?? null;
  } catch {
    return null;
  }
}

function readAioCA() {
  const container = composeContainerName();
  if (!container) return null;
  const result = spawnSync(
    "podman",
    ["exec", container, "cat", "/data/sandbox/pki/ca.crt"],
    { timeout: 3_000 },
  );
  return result.status === 0 && result.stdout.length ? result.stdout : null;
}

function ensurePki(refresh, failureCode = 1) {
  const missing = pkiFiles.filter((file) => !existsSync(resolve(pkiDir, file)));
  if (!refresh && missing.length === 0) {
    console.log(`Reusing cached TLS material from ${pkiDir}`);
    return true;
  }
  const container = composeContainerName();
  if (!container) {
    shutdown(
      failureCode,
      "Could not find the running AIO container to copy sandbox TLS material from.\n" +
        "Start the Podman stack first (see deploy/podman/README.md).",
    );
    return false;
  }
  mkdirSync(pkiDir, { recursive: true });
  console.log(`Copying sandbox TLS material from ${container} to ${pkiDir}`);
  try {
    for (const file of pkiFiles) {
      execFileSync(
        "podman",
        ["cp", `${container}:/data/sandbox/pki/${file}`, resolve(pkiDir, file)],
        { stdio: "inherit" },
      );
    }
  } catch {
    shutdown(
      failureCode,
      `Failed to copy TLS material from ${container}:/data/sandbox/pki/. Is the stack running?`,
    );
    return false;
  }
  return true;
}

function killTree(child, signal = "SIGTERM") {
  if (child.exitCode !== null || child.signalCode !== null) return;
  if (child.pid) {
    try {
      process.kill(-child.pid, signal);
      return;
    } catch {
      // Fall through to killing the direct child when there is no process group.
    }
  }
  try {
    child.kill(signal);
  } catch {
    // Already gone.
  }
}

function shutdown(code, message) {
  if (shuttingDown) return;
  shuttingDown = true;
  if (message) console.error(`\n${message}`);
  if (code === 0) console.log("\nStopping dev servers and edge...");
  for (const child of children.values()) child.kill("SIGTERM");
  setTimeout(() => {
    for (const child of children.values()) killTree(child, "SIGKILL");
    if (runRoutesDir) rmSync(runRoutesDir, { recursive: true, force: true });
    process.exit(code);
  }, 1_500);
}

function startChild(name, command, args, cwd) {
  const child = spawn(command, args, {
    cwd,
    stdio: ["ignore", "inherit", "inherit"],
    detached: true,
    env: { ...process.env, FLEET_DEV_ROUTES_DIR: runRoutesDir },
  });
  children.set(name, child);
  child.on("error", (error) => {
    shutdown(1, `Failed to start ${name}: ${error.message}`);
  });
  child.on("exit", (code, signal) => {
    if (shuttingDown) return;
    shutdown(
      1,
      `${name} exited (${signal ? `signal ${signal}` : `code ${code}`}) — shutting down the rest.`,
    );
  });
  return child;
}

function startDevServer(name) {
  console.log(`Starting ${name}:dev...`);
  // Use the same launcher as the standalone Nx target without nesting a terminal runner.
  return startChild(
    `${name}:dev`,
    process.execPath,
    ["tools/dev-target.mjs", name],
    root,
  );
}

async function generateDevRegistry(pluginProjects) {
  const args = [
    "tools/generate-plugin-registry.mjs",
    "--dev",
    "--out",
    registryFile,
    "--baked",
    bakedRegistryFile,
  ];
  if (pluginProjects.includes("plugins")) {
    args.push("--core", "http://127.0.0.1:9301");
  }
  if (pluginProjects.includes("@ocm-fleet/kind-plugin")) {
    args.push("--kind", "http://127.0.0.1:9302");
  }
  if (pluginProjects.includes("@ocm-fleet/ocm-plugin")) {
    args.push("--ocm", "http://127.0.0.1:9303");
  }
  const startedAt = Date.now();
  const deadline = startedAt + registryTimeoutMs;
  let attempt = 0;
  let lastError = "";
  let remaining = deadline - Date.now();
  while (!shuttingDown && remaining > 0) {
    attempt++;
    const result = spawnSync(process.execPath, args, {
      cwd: root,
      encoding: "utf8",
      timeout: Math.min(remaining, 15_000),
    });
    if (result.status === 0) {
      console.log(`Dev plugin registry written to ${registryFile}`);
      return true;
    }
    lastError = (
      result.stderr ||
      result.stdout ||
      result.error?.message ||
      ""
    ).trim();
    const elapsed = Math.round((Date.now() - startedAt) / 1000);
    console.log(
      `  registry not ready yet (${elapsed}s, attempt ${attempt}); retrying...`,
    );
    await sleep(Math.min(3_000, Math.max(0, deadline - Date.now())));
    remaining = deadline - Date.now();
  }
  shutdown(
    exitCodes.registryTimeout,
    `Timed out generating the dev plugin registry after ${registryTimeoutMs / 1000}s.\n` +
      (lastError ? `${lastError}\n` : "") +
      "The generator fetches manifests from the running plugin dev servers; check their output above.",
  );
  return false;
}

function printPlan(options) {
  console.log("dev-edge plan (dry run)");
  console.log(`  origin:   ${origin}`);
  console.log(`  upstream: ${upstream}`);
  console.log(
    `  routes:   ${options.edgeOnly ? routesDir : `${routesDir}-<run>`}`,
  );
  console.log(`  pki:      ${pkiDir}`);
  console.log(`  edge:     ${edgeProject().name}:build:dev-edge`);
  console.log(`  edge-only: ${options.edgeOnly}`);
  console.log("  projects:");
  for (const name of options.projects) {
    const project = projects[name];
    for (const prefix of project.prefixes) {
      console.log(
        `    ${prefix.padEnd(28)} 127.0.0.1:${project.port} (${project.claimLabel(prefix)}.json)`,
      );
    }
  }
  if (!options.edgeOnly) {
    console.log(`  registry: ${registryFile}`);
  }
  console.log(`  container registry: ${webRegistryFile} (LOCAL_WEB bind)`);
  console.log("No processes started.");
}

async function main() {
  const options = parseArgs(process.argv.slice(2));
  if (!options.edgeOnly && !options.projects.includes("web")) {
    options.projects.unshift("web");
    console.log("Including web: the dev shell hosts React and shared modules.");
  }
  const pluginProjects = options.projects.filter(
    (name) => projects[name].plugin,
  );

  if (options.dryRun) {
    printPlan(options);
    return;
  }

  let edgeBinary = findEdgeBinary();
  if (options.buildEdge) {
    edgeBinary = buildEdge();
  } else if (!edgeBinary) {
    shutdown(
      1,
      "dev-edge binary not found; drop --no-edge-build or run deploy-aio:build:dev-edge.",
    );
  }
  if (!edgeBinary) return;

  // The container serves the console from web/ for every package the edge
  // does not redirect to a dev server; the registry is published in place.
  // Prepare the mount directory before the stack starts so the bind lands
  // on a host-owned directory, then extract the assets from the image the
  // running container actually uses and seed the registry for the runs
  // that never generate one.
  prepareWebDir();
  const aioReady = await ensureAio(options.edgeOnly);
  if (!aioReady) {
    if (shuttingDown) return;
    console.warn(
      "\nWarning: AIO upstream remains unreachable; continuing with cached TLS material.\n" +
        "API, identity, and fallback asset requests will fail until the stack is up.\n",
    );
  }

  ensureBakedAssets();
  seedBakedRegistry();

  if (!ensurePki(options.refreshPki, aioReady ? 1 : exitCodes.noUpstream))
    return;

  if (!options.edgeOnly) {
    for (const name of options.projects) {
      if (await portIsListening(projects[name].port)) {
        shutdown(
          1,
          `Port ${projects[name].port} is already in use. Stop the previous ${name}:dev server and retry.`,
        );
        return;
      }
    }
    if (shuttingDown) return;
    mkdirSync(dirname(routesDir), { recursive: true });
    runRoutesDir = mkdtempSync(`${routesDir}-`);
    for (const name of pluginProjects) startDevServer(name);
    for (const name of pluginProjects) {
      await waitForPort(name, projects[name].port);
      if (shuttingDown) return;
    }

    if (!(await generateDevRegistry(pluginProjects))) return;
    publishWebRegistry();

    startDevServer("web");
    await waitForPort("web", projects.web.port);
    if (shuttingDown) return;
  } else {
    mkdirSync(routesDir, { recursive: true });
  }

  const edgeArgs = [
    "-listen=127.0.0.1:8085",
    `-origin=${origin}`,
    `-cert=${resolve(pkiDir, "server.crt")}`,
    `-key=${resolve(pkiDir, "server.key")}`,
    `-upstream=${upstream}`,
    `-upstream-ca=${resolve(pkiDir, "ca.crt")}`,
    `-upstream-server-name=${originHostname}`,
    `-routes=${runRoutesDir ?? routesDir}`,
  ];
  console.log("Starting dev-edge...");
  startChild("dev-edge", edgeBinary, edgeArgs, root);

  console.log(`
READY
  ${origin}

  prefix                       port
${options.projects
  .flatMap((name) =>
    projects[name].prefixes.map(
      (prefix) => `  ${prefix.padEnd(28)} ${projects[name].port}`,
    ),
  )
  .join("\n")}
  unmatched paths              AIO ${upstream}

  Accept the sandbox certificate warning once for ${origin}.
  Press Ctrl+C to stop the dev servers and the edge.
`);
  if (options.edgeOnly) {
    console.log(
      `Edge-only mode: routes appear as dev targets claim them.\n` +
        `Run e.g. "npx nx run plugins:dev" in another terminal; claims live in ${routesDir}.\n`,
    );
  }
}

for (const signal of ["SIGINT", "SIGTERM"]) {
  process.on(signal, () => shutdown(0));
}

try {
  await main();
} catch (error) {
  shutdown(1, error.message);
}
