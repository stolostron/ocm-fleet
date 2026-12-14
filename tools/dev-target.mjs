import { execFileSync, spawn } from "node:child_process";
import {
  closeSync,
  existsSync,
  mkdirSync,
  openSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";

import { DEV_PROJECTS } from "./dev-projects.mjs";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
// The root dev orchestrator points every dev target at a per-run routes
// directory through FLEET_DEV_ROUTES_DIR; standalone targets claim in the
// fixed shared directory the dev edge watches in --edge-only mode.
const routesDir = process.env.FLEET_DEV_ROUTES_DIR
  ? resolve(root, process.env.FLEET_DEV_ROUTES_DIR)
  : resolve(root, ".nx/dev-routes");
const registryFile = resolve(root, ".nx/dev/plugin-registry.json");
const commonDistMarker = resolve(root, "sdk/common/dist/common-modules.json");

const projects = DEV_PROJECTS;

const name = process.argv[2];
const project = projects[name];
if (!project) {
  console.error(`Unknown dev project: ${name ?? "(none)"}`);
  console.error(`Valid projects: ${Object.keys(projects).join(", ")}`);
  process.exit(2);
}

// Standalone runs need @ocm-fleet/common built. The root dev flow builds it
// once before any dev server starts; rebuilding here would churn the dist
// directory under the file watchers of already-running sibling dev servers
// and invalidate their module snapshots mid-compile.
if (!existsSync(commonDistMarker)) {
  console.log("Building @ocm-fleet/common (dist missing)...");
  execFileSync("npx", ["nx", "run", "common:build"], {
    cwd: root,
    stdio: "inherit",
    env: {
      ...process.env,
      NX_NATIVE_COMMAND_RUNNER: "false",
      NX_TUI: "false",
    },
  });
}

const claims = project.prefixes.map((prefix) => {
  const file = resolve(routesDir, `${project.claimLabel(prefix)}.json`);
  return { prefix, file, upstream: `http://127.0.0.1:${project.port}` };
});

// Claim files are created exclusively, so an overlapping run can neither
// overwrite nor take over another run's registration; cleanup removes only
// the files this invocation acquired.
const acquiredClaims = [];

function removeClaims() {
  for (const claim of acquiredClaims) {
    try {
      rmSync(claim.file, { force: true });
    } catch {
      // The claim is already gone; ownership cleanup stays best effort.
    }
  }
}

// Installed before acquisition so a partially claimed set is rolled back
// when a claim file already exists and the run aborts. This hook is the
// single cleanup pass for the process: every failure path ends in
// process.exit, and a second, explicit pass could delete a claim file a
// new invocation acquired in between.
process.on("exit", removeClaims);

mkdirSync(routesDir, { recursive: true });
for (const claim of claims) {
  const content =
    JSON.stringify(
      { prefix: claim.prefix, upstream: claim.upstream },
      null,
      2,
    ) + "\n";
  try {
    // Ownership begins at file creation: the claim is recorded before its
    // body is written so a failed write still rolls the empty or partial
    // file back through the exit hook instead of blocking the next run.
    const fd = openSync(claim.file, "wx");
    acquiredClaims.push(claim);
    try {
      writeFileSync(fd, content);
    } finally {
      closeSync(fd);
    }
  } catch (error) {
    if (error?.code === "EEXIST") {
      console.error(`Claim file already exists: ${claim.file}`);
      console.error(
        `Another dev server for ${claim.prefix} is likely running. Stop it first, or remove the file if the claim is stale.`,
      );
      process.exit(3);
    }
    throw error;
  }
  console.log(`Claimed ${claim.prefix} -> ${claim.upstream} (${claim.file})`);
}

const child = spawn(resolve(root, "node_modules/.bin/rspack"), ["serve"], {
  cwd: resolve(root, project.directory),
  stdio: "inherit",
  env: {
    ...process.env,
    NODE_ENV: "development",
    FLEET_DEV: "1",
    FLEET_DEV_PORT: String(project.port),
    ...(project.registry ? { FLEET_DEV_REGISTRY_FILE: registryFile } : {}),
  },
});

let stopping = false;
for (const signal of ["SIGINT", "SIGTERM"]) {
  process.on(signal, () => {
    if (stopping) return;
    stopping = true;
    child.kill(signal);
  });
}

child.on("error", (error) => {
  console.error(`Failed to start rspack dev server: ${error.message}`);
  process.exit(1);
});

child.on("exit", (code, signal) => {
  process.exit(signal ? 0 : (code ?? 0));
});
