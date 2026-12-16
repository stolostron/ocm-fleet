/**
 * Local dev topology: which workspace projects run a Rspack dev server, on
 * which port, and which URL prefixes the dev edge redirects to it. Shared
 * by the dev orchestrator (tools/dev-edge.mjs) and the per-project dev
 * target wrapper (tools/dev-target.mjs) so claims and edge routing cannot
 * drift apart.
 *
 * Each project claims exactly the prefixes it serves. Packages claiming
 * plugin paths enumerate every plugin key, so requests for plugins the
 * package does not serve fall through to the AIO container's baked assets
 * instead of being swallowed by a short shared prefix.
 */
const CORE_PLUGIN_KEYS = [
  "overview",
  "management",
  "core",
  "routing",
  "setup",
  "configuration",
  "virtualization",
  "addon-demo",
  "settings",
];

export const DEV_PROJECTS = {
  web: {
    directory: "client/web",
    port: 9300,
    prefixes: ["/app/"],
    claimLabel: () => "web",
    plugin: false,
    registry: true,
  },
  plugins: {
    directory: "extensions/core/client",
    port: 9301,
    prefixes: [
      ...CORE_PLUGIN_KEYS.map((key) => `/app/plugins/${key}/`),
      "/app/plugins/__hmr/",
    ],
    claimLabel: (prefix) => `core-${prefix.split("/")[3]}`,
    plugin: true,
  },
  "@ocm-fleet/kind-plugin": {
    directory: "extensions/kind/client",
    port: 9302,
    prefixes: ["/app/plugins/kind/"],
    claimLabel: () => "kind-plugin",
    plugin: true,
  },
  "@ocm-fleet/ocm-plugin": {
    directory: "extensions/ocm/client",
    port: 9303,
    prefixes: ["/app/plugins/ocm/"],
    claimLabel: () => "ocm-plugin",
    plugin: true,
  },
};
