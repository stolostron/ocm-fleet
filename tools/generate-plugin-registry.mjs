import { readdirSync, readFileSync, writeFileSync, mkdirSync } from "fs";
import { delimiter, resolve, dirname, relative, sep } from "path";
import { fileURLToPath } from "url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");

// Bundle builds merge plugin dists from extension repositories through
// OCM_FLEET_EXTRA_PLUGIN_DISTS (path-separated). Missing directories are
// skipped, so a stock build never depends on them.
const extraPluginDistDirs = (process.env.OCM_FLEET_EXTRA_PLUGIN_DISTS || "")
  .split(delimiter)
  .map((entry) => entry.trim())
  .filter(Boolean)
  .map((entry) => resolve(root, entry));

const distDirs = [
  resolve(root, "extensions/core/client/dist"),
  resolve(root, "extensions/kind/client/dist"),
  ...extraPluginDistDirs,
];

const APP_BASENAME = "/app";

/**
 * Removes baked entries owned by packages running on a selected dev server,
 * before the live manifests are merged. Left alone, a baked entry for a
 * plugin the checkout no longer emits would advertise assets the edge
 * routes to a dev server that never serves them. Baked entries of
 * unselected packages are preserved.
 */
function cullBakedEntries(registry, projects) {
  const prefixes = projects.flatMap((project) => project.prefixes);
  for (const [pluginName, entry] of Object.entries(registry.plugins ?? {})) {
    if (
      prefixes.includes(`/app/plugins/${entry.key}/`) ||
      (typeof entry.manifestPath === "string" &&
        prefixes.some((prefix) => entry.manifestPath.startsWith(prefix)))
    ) {
      delete registry.plugins[pluginName];
    }
  }
}

function prefixPluginManifest(manifest) {
  const out = { ...manifest };
  const base = out.baseURL;
  if (!base || base === "/" || base === "auto") {
    out.baseURL = APP_BASENAME + "/";
  } else if (
    typeof base === "string" &&
    base.startsWith("/") &&
    base !== APP_BASENAME &&
    !base.startsWith(APP_BASENAME + "/")
  ) {
    out.baseURL = APP_BASENAME + base;
  }
  if (Array.isArray(out.loadScripts)) {
    out.loadScripts = out.loadScripts.map((s) => {
      if (
        typeof s === "string" &&
        s.startsWith("/") &&
        s !== APP_BASENAME &&
        !s.startsWith(APP_BASENAME + "/")
      ) {
        return APP_BASENAME + s;
      }
      return s;
    });
  }
  return out;
}

function findManifests(dir, base) {
  const results = [];
  let entries;
  try {
    entries = readdirSync(dir, { withFileTypes: true });
  } catch {
    return results;
  }
  for (const entry of entries) {
    const full = resolve(dir, entry.name);
    if (entry.isDirectory()) {
      results.push(...findManifests(full, base));
    } else if (entry.name.endsWith("-manifest.json")) {
      results.push({ path: full, rel: relative(base, full) });
    }
  }
  return results;
}

/**
 * Derives a registry entry from an emitted plugin manifest. FleetPlugin stamps
 * `key` and `label` into every manifest it builds; one without them is stale
 * or foreign and is skipped with a warning so the registry only reflects
 * current builds.
 */
function registryEntry(manifest, manifestPath) {
  const name =
    manifest && typeof manifest.name === "string" ? manifest.name : undefined;
  const usable =
    name &&
    typeof manifest.key === "string" &&
    manifest.key !== "" &&
    typeof manifest.label === "string" &&
    manifest.label !== "" &&
    Array.isArray(manifest.loadScripts) &&
    manifest.loadScripts.length > 0;
  if (!usable) {
    console.warn(
      `[generate-plugin-registry] Skipping manifest without usable registry metadata (name/key/label/loadScripts): ${manifestPath}`,
    );
    return undefined;
  }
  return {
    name,
    key: manifest.key,
    label: manifest.label,
    manifestPath,
    pluginManifest: prefixPluginManifest(manifest),
  };
}

function runProduction() {
  const outputDir = process.argv[2] ? resolve(process.argv[2]) : distDirs[0];

  const registry = { assetsHost: "/app", plugins: {} };
  const manifests = distDirs.flatMap((dir) => findManifests(dir, dir));
  if (manifests.length === 0) {
    throw new Error(`No plugin manifests found under ${distDirs.join(", ")}`);
  }

  for (const { path: filePath, rel } of manifests) {
    let manifest;
    try {
      manifest = JSON.parse(readFileSync(filePath, "utf-8"));
    } catch (err) {
      throw new Error(`Invalid manifest JSON at ${filePath}: ${err.message}`);
    }

    const entry = registryEntry(
      manifest,
      APP_BASENAME + "/" + rel.split(sep).join("/"),
    );
    if (entry) {
      registry.plugins[entry.name] = entry;
    }
  }
  if (Object.keys(registry.plugins).length === 0) {
    throw new Error(
      "No usable plugin manifests (missing key/label/loadScripts) — rebuild the plugins",
    );
  }

  const registryPath = resolve(outputDir, "plugin-registry.json");
  writeFileSync(registryPath, JSON.stringify(registry, null, 2));
  console.log(
    `Plugin registry written (${Object.keys(registry.plugins).length} plugins) → ${registryPath}`,
  );
}

const flagValue = (args, name) => {
  const index = args.indexOf(name);
  return index !== -1 ? args[index + 1] : undefined;
};

const MANIFEST_HREF_RE = /href="([^"]*-plugin-manifest\.json)"/g;

/**
 * Lists the plugin manifests a running dev server actually serves, from its
 * assets report. This is the dev-mode harvest: whatever the builds advertise
 * is what the registry gets — no hand-maintained plugin list.
 */
async function fetchManifestHrefs(serverBase) {
  const response = await fetch(`${serverBase}/rspack-dev-server`, {
    signal: AbortSignal.timeout(10_000),
  });
  if (!response.ok) {
    throw new Error(`HTTP ${response.status} ${response.statusText}`);
  }
  const html = await response.text();
  const hrefs = [...html.matchAll(MANIFEST_HREF_RE)].map((match) => match[1]);
  if (hrefs.length === 0) {
    throw new Error("served assets include no plugin manifests");
  }
  return hrefs;
}

/**
 * Dev mode derives the registry from the running rspack dev servers: each
 * server's assets report lists the emitted plugin manifests, and each
 * manifest carries its own registry identity (name/key/label stamped by
 * FleetPlugin).
 */
async function runDev(args) {
  // The production image builds the packaged registry without dev tooling.
  const { DEV_PROJECTS } = await import("./dev-projects.mjs");
  const serverProjects = {
    "--core": DEV_PROJECTS.plugins,
    "--kind": DEV_PROJECTS["@ocm-fleet/kind-plugin"],
  };
  const flags = Object.keys(serverProjects).filter(
    (flag) => flagValue(args, flag) !== undefined,
  );
  const servers = flags.map((flag) => flagValue(args, flag));
  const selectedProjects = flags.map((flag) => serverProjects[flag]);
  const outPath = flagValue(args, "--out");
  const bakedRegistry = flagValue(args, "--baked");

  if (!outPath) {
    throw new Error(
      "--dev requires --out <absolute path to plugin-registry.json>",
    );
  }
  if (servers.length === 0 && !bakedRegistry) {
    throw new Error(
      "--dev requires at least one of --core, --kind, or --baked <plugin-registry.json>",
    );
  }

  const registry = bakedRegistry
    ? JSON.parse(readFileSync(bakedRegistry, "utf8"))
    : { assetsHost: "/app", plugins: {} };
  cullBakedEntries(registry, selectedProjects);
  const failures = [];

  const manifestsByServer = await Promise.all(
    servers.map(async (base) => {
      try {
        return { base, hrefs: await fetchManifestHrefs(base) };
      } catch (err) {
        failures.push(`${base}: ${err.message}`);
        return null;
      }
    }),
  );

  await Promise.all(
    manifestsByServer.filter(Boolean).map(async ({ base, hrefs }) => {
      for (const href of hrefs) {
        const manifestUrl = base + href;
        try {
          const response = await fetch(manifestUrl, {
            signal: AbortSignal.timeout(10_000),
          });
          if (!response.ok) {
            throw new Error(`HTTP ${response.status} ${response.statusText}`);
          }
          const manifest = await response.json();
          const entry = registryEntry(manifest, href);
          if (entry) {
            registry.plugins[entry.name] = entry;
          }
        } catch (err) {
          failures.push(`${manifestUrl}: ${err.message}`);
        }
      }
    }),
  );

  if (failures.length > 0) {
    throw new Error(
      `Dev plugin registry generation failed:\n  ${failures.join("\n  ")}`,
    );
  }
  if (Object.keys(registry.plugins).length === 0) {
    throw new Error("Dev plugin registry would contain no plugins");
  }

  mkdirSync(dirname(outPath), { recursive: true });
  writeFileSync(outPath, JSON.stringify(registry, null, 2));
  console.log(
    `Dev plugin registry written (${Object.keys(registry.plugins).length} plugins) → ${outPath}`,
  );
}

const args = process.argv.slice(2);
if (args.includes("--dev")) {
  runDev(args).catch((err) => {
    console.error(err.message);
    process.exit(1);
  });
} else {
  runProduction();
}
