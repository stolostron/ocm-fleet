import {
  cpSync,
  rmSync,
  mkdirSync,
  readdirSync,
  existsSync,
  readFileSync,
  writeFileSync,
} from "fs";
import { delimiter, resolve, dirname } from "path";
import { fileURLToPath } from "url";
import { execFileSync } from "child_process";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const webDir = resolve(root, "web");

// Bundle builds merge plugin dists from extension repositories through
// OCM_FLEET_EXTRA_PLUGIN_DISTS (path-separated). Missing directories are
// skipped, so a stock build never depends on them.
function extraPluginDistDirs() {
  const raw = process.env.OCM_FLEET_EXTRA_PLUGIN_DISTS || "";
  return raw
    .split(delimiter)
    .map((entry) => entry.trim())
    .filter(Boolean)
    .map((entry) => resolve(root, entry));
}

const pluginDistDirs = [
  resolve(root, "extensions/core/client/dist"),
  resolve(root, "extensions/kind/client/dist"),
  ...extraPluginDistDirs(),
];
const guiDist = resolve(root, "client/web/dist");
const incremental = process.argv.includes("--incremental");
const lockDir = resolve(root, ".nx/merge-web.lock");
const webAssetsImageId = resolve(root, ".nx/dev-web-assets-image-id");

function acquireLock() {
  mkdirSync(resolve(root, ".nx"), { recursive: true });
  if (existsSync(lockDir)) {
    try {
      const pid = Number(readFileSync(resolve(lockDir, "pid"), "utf8"));
      process.kill(pid, 0);
      console.log("Another web merge is running; skipping this merge.");
      process.exit(0);
    } catch {
      rmSync(lockDir, { recursive: true, force: true });
    }
  }
  mkdirSync(lockDir);
  writeFileSync(resolve(lockDir, "pid"), String(process.pid));
  const release = () => rmSync(lockDir, { recursive: true, force: true });
  process.on("exit", release);
  process.on("SIGINT", () => {
    release();
    process.exit(130);
  });
}

acquireLock();

// Never clear the live output while shell build is incomplete.
if (!existsSync(resolve(guiDist, "shell"))) {
  throw new Error(
    `GUI shell is missing at ${resolve(guiDist, "shell")}; keeping existing web/ assets`,
  );
}

// web/ stops being the baked AIO copy once this merge overwrites it with
// local build output. Drop the dev-edge asset cache marker before any
// write — full or incremental — so the next dev run re-extracts the baked
// assets instead of publishing a registry that references files this
// merge replaced.
rmSync(webAssetsImageId, { force: true });

mkdirSync(webDir, { recursive: true });
if (!incremental) {
  // Clear contents without removing the directory itself.
  // Removing the dir breaks Podman virtiofs bind mounts (stale inode).
  for (const entry of readdirSync(webDir)) {
    rmSync(resolve(webDir, entry), { recursive: true, force: true });
  }
}

let hasAnyManifests = false;
for (const dist of pluginDistDirs) {
  if (!existsSync(dist)) continue;
  const hasManifests = readdirSync(dist, { recursive: true }).some((p) =>
    String(p).endsWith("-manifest.json"),
  );
  if (hasManifests) {
    cpSync(dist, webDir, { recursive: true, force: true });
    hasAnyManifests = true;
  }
}

if (hasAnyManifests) {
  // Generate registry into web/ directly (not dist/) to avoid re-triggering the watcher
  execFileSync(
    "node",
    [resolve(root, "tools/generate-plugin-registry.mjs"), webDir],
    {
      cwd: root,
      stdio: "inherit",
    },
  );
}

// Copy GUI shell last so index.html is always present
if (existsSync(guiDist)) {
  cpSync(guiDist, webDir, { recursive: true, force: true });
}

console.log("Merged GUI + plugin assets into web/");
