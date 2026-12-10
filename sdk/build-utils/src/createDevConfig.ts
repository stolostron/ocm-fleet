import type {
  Configuration,
  DevServerMiddleware,
  DevServerMiddlewareHandler,
  DevServerMiddlewareObject,
  RspackPluginInstance,
  RuleSetRule,
} from "@rspack/core";
import { ReactRefreshRspackPlugin } from "@rspack/plugin-react-refresh";
import fs from "fs";

/** Dev servers bind the loopback interface; browsers reach them through the dev edge. */
const BIND_HOST = "127.0.0.1";

/** Hostnames the dev servers accept. `ocm-fleet.localhost` is the dev edge origin; the rest cover direct access. */
const ALLOWED_HOSTS = ["ocm-fleet.localhost", "localhost", "127.0.0.1"];

const DEV_MIDDLEWARE_NAME = "@rspack/dev-middleware";

/** Options for {@link createDevConfig}. */
export interface DevConfigOptions {
  /**
   * Public path prefix the dev edge routes to this dev server, with a leading
   * and trailing slash — e.g. `"/app/"` for the shell, `"/app/plugins/"` for
   * the core plugin package.
   */
  publicPath: string;
  /**
   * WebSocket path for the HMR server. Unique per dev server and living
   * under `publicPath` so the path-preserving dev edge can route it —
   * e.g. `"/app/__hmr"`, `"/app/plugins/__hmr"`.
   */
  wsPath: string;
  /** Port to listen on when `FLEET_DEV_PORT` is unset. */
  defaultPort: number;
  /**
   * Serve the plugin registry generated at `FLEET_DEV_REGISTRY_FILE` under
   * `${publicPath}plugin-registry.json`. Read per request so a running
   * registry generator's output is picked up without a dev server restart.
   * Shell only.
   */
  serveRegistry?: boolean;
  /**
   * Rewrite in-app navigation requests to the dev index page under
   * `publicPath` so deep routes resolve against the SPA router. Shell only.
   */
  spaFallback?: boolean;
}

/** Pieces produced by {@link createDevConfig}; merge them into an rspack configuration. */
export interface DevConfig {
  /** `devServer` options to attach. Multi-compiler arrays attach them to the first config only. */
  devServer: NonNullable<Configuration["devServer"]>;
  /** Per-bundle React Fast Refresh plugin(s) to append. */
  plugins: RspackPluginInstance[];
  /** Source-map preset suited to iterative rebuilds. */
  devtool: NonNullable<Configuration["devtool"]>;
  /**
   * Css and scss rules using `style-loader` — the injected styles participate
   * in HMR, while CssExtractRspackPlugin output does not. Replace extraction
   * rules with these in dev builds.
   */
  cssRules: RuleSetRule[];
  /**
   * Disables dev lazy compilation. The rspack CLI enables it by default for
   * web targets, but its `/_rspack/lazy/trigger` endpoint lives outside every
   * package's publicPath and is unreachable through the path-preserving dev
   * edge; the dev plugin registry also harvests full module output.
   */
  lazyCompilation: false;
}

const ensureTrailingSlash = (value: string): string =>
  value.endsWith("/") ? value : `${value}/`;

const readPort = (defaultPort: number): number => {
  const raw = process.env.FLEET_DEV_PORT;
  if (raw === undefined || raw === "") {
    return defaultPort;
  }
  const port = Number(raw);
  if (!Number.isInteger(port) || port <= 0 || port > 65535) {
    throw new Error(`Invalid FLEET_DEV_PORT value: ${raw}`);
  }
  return port;
};

const insertBeforeDevMiddleware = (
  middlewares: DevServerMiddleware[],
  entry: DevServerMiddleware,
): DevServerMiddleware[] => {
  const index = middlewares.findIndex(
    (middleware): middleware is DevServerMiddlewareObject =>
      typeof middleware === "object" &&
      middleware !== null &&
      middleware.name === DEV_MIDDLEWARE_NAME,
  );
  if (index === -1) {
    return [...middlewares, entry];
  }
  return [...middlewares.slice(0, index), entry, ...middlewares.slice(index)];
};

const createRegistryMiddleware = (
  registryUrl: string,
): DevServerMiddlewareObject => {
  const registryFile = process.env.FLEET_DEV_REGISTRY_FILE;
  if (!registryFile) {
    throw new Error(
      "FLEET_DEV=1 dev mode with serveRegistry requires FLEET_DEV_REGISTRY_FILE set to the generated plugin-registry.json",
    );
  }
  return {
    name: "fleet-dev-plugin-registry",
    middleware: (async (req, res, next) => {
      const pathname = (req.url ?? "").split("?")[0];
      if (pathname !== registryUrl) {
        next();
        return;
      }
      try {
        const data = await fs.promises.readFile(registryFile, "utf-8");
        res.setHeader("Content-Type", "application/json");
        res.setHeader("Cache-Control", "no-store");
        res.end(data);
      } catch (err) {
        res.statusCode = 503;
        res.end(
          `plugin-registry.json unavailable: ${err instanceof Error ? err.message : String(err)}`,
        );
      }
    }) satisfies DevServerMiddlewareHandler,
  };
};

/**
 * Shared dev-mode configuration for the rspack dev servers behind the Go dev
 * edge (`https://ocm-fleet.localhost:8085`). The edge forwards paths
 * unmodified, so the dev server accepts the public paths directly.
 *
 * Returned `devServer.client.webSocketURL` makes the browser connect the HMR
 * socket to the page's own host, so `wss` traffic flows through the edge
 * rather than to the private bound port.
 *
 * Options are read from the environment:
 * - `FLEET_DEV_PORT` overrides `defaultPort`.
 * - `FLEET_DEV_REGISTRY_FILE` (required with `serveRegistry`) is the registry
 *   file generated by `tools/generate-plugin-registry.mjs --dev`.
 */
export function createDevConfig(opts: DevConfigOptions): DevConfig {
  const publicPath = ensureTrailingSlash(opts.publicPath);
  if (!opts.wsPath.startsWith(publicPath)) {
    throw new Error(
      `wsPath ${opts.wsPath} must live under publicPath ${publicPath}`,
    );
  }

  const devServer: NonNullable<Configuration["devServer"]> = {
    host: BIND_HOST,
    port: readPort(opts.defaultPort),
    allowedHosts: ALLOWED_HOSTS,
    headers: { "Cache-Control": "no-store" },
    static: false,
    webSocketServer: { type: "ws", options: { path: opts.wsPath } },
    client: {
      webSocketURL: {
        hostname: "0.0.0.0",
        port: 0,
        pathname: opts.wsPath,
      },
    },
    ...(opts.spaFallback
      ? { historyApiFallback: { index: `${publicPath}index.html` } }
      : {}),
    ...(opts.serveRegistry
      ? {
          setupMiddlewares: (
            middlewares: DevServerMiddleware[],
          ): DevServerMiddleware[] =>
            insertBeforeDevMiddleware(
              middlewares,
              createRegistryMiddleware(`${publicPath}plugin-registry.json`),
            ),
        }
      : {}),
  };

  return {
    devServer,
    plugins: [new ReactRefreshRspackPlugin()],
    devtool: "eval-cheap-module-source-map",
    lazyCompilation: false,
    cssRules: [
      { test: /\.css$/, use: ["style-loader", "css-loader"] },
      {
        test: /\.s[ac]ss$/,
        use: ["style-loader", "css-loader", "sass-loader"],
      },
    ],
  };
}
