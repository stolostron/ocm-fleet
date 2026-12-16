# Local UI Development

Local UI development keeps one browser origin while serving selected UI packages from host Rspack dev servers. The packaged all-in-one (AIO) container continues to provide the API and identity provider.

## How it fits together

```text
browser
  └── https://ocm-fleet.localhost:8085      TLS, HTTP/2, sandbox certificate
        └── dev-edge (host process)
              ├── /app/                      shell dev server        127.0.0.1:9300
              ├── /app/plugins/              core plugins dev server 127.0.0.1:9301
              ├── /app/plugins/kind/         kind plugin dev server  127.0.0.1:9302
              ├── /app/plugins/ocm/          OCM plugin dev server   127.0.0.1:9303
              └── everything else            AIO container           127.0.0.1:8444
```

`dev-edge` mirrors the TLS edge inside the AIO container. It serves the public origin over HTTP/2, proxies websocket upgrades for HMR, and selects an upstream by longest matching route prefix. Requests fall back to the AIO container for unmatched prefixes and for claims whose dev server fails a health check; a healthy dev server's response — including a 404 under its claimed prefix — is returned as-is.

Dev targets publish their routes by writing claim files. Regular runs use a private `.nx/dev-routes-*` directory; standalone targets and `--edge-only` share `.nx/dev-routes/`:

```json
{ "prefix": "/app/plugins/overview/", "upstream": "http://127.0.0.1:9301" }
```

The edge watches that directory, so starting a dev target against a running edge registers the route without restarting the edge. Packages claim every plugin key they serve, so other plugins' paths keep reaching the container's baked assets.

## Prerequisites

- Install workspace dependencies with `npm ci` and have the Go toolchain from `deploy/aio/go.mod` available.
- Podman configured as described in [deploy/podman/README.md](../../deploy/podman/README.md), including `.env` and the `kind` network. The orchestrator starts the stack itself.
- Browser access to `https://ocm-fleet.localhost:8085`; accept the sandbox certificate warning once.

## Quick start

```bash
npx nx run ocm-fleet:dev
```

This is the only command needed. When the AIO stack is not reachable on `127.0.0.1:8444`, the orchestrator runs `npx nx run deploy:podman:up` with the prebuilt image and waits for it to become ready.

The container is republished on host port `8444` because the dev edge owns the public origin port `8085`. The dev flow also bind-mounts repo-root `web/` as the container WebDir, but the container's internal port and all resource manager, Dex, and OIDC configuration stay untouched. If the stack is already running in normal mode on `8085`, the orchestrator stops with instructions rather than touching running containers.

Open https://ocm-fleet.localhost:8085 and accept the certificate warning. `--projects` is passed through Nx directly; the `--` separator is not required.

The default selection is all four projects. `ocm-fleet:dev` builds the Go edge when needed, ensures the AIO stack is running on `8444`, copies the sandbox TLS material, starts the selected dev servers, generates the dev plugin registry, writes route claims, and finally starts the edge. `Ctrl+C` stops the edge and all dev servers it started.

Sandbox TLS material (`server.crt`, `server.key`, `ca.crt`) is copied from the running container's `/data/sandbox/pki/` into `.nx/dev-pki/` and reused on later runs. Pass `--refresh-pki` after replacing the container or when the certificate no longer matches.

## Routing

| Request prefix                       | Served by                         | Project                  |
| ------------------------------------ | --------------------------------- | ------------------------ |
| `/app/plugins/<selected core key>/`  | Rspack dev server on port `9301`  | `plugins`                |
| `/app/plugins/kind/` (when selected) | Rspack dev server on port `9302`  | `@ocm-fleet/kind-plugin` |
| `/app/plugins/ocm/` (when selected)  | Rspack dev server on port `9303`  | `@ocm-fleet/ocm-plugin`  |
| `/app/`                              | Rspack dev server on port `9300`  | `web`                    |
| everything else                      | AIO container at `127.0.0.1:8444` | `deploy-aio`             |

Longest prefix wins. Unselected plugin assets stay on the AIO container, as do `/idp`, `/api`, `/v1alpha`, and other API or identity paths.

The shell dev server also reads the dev plugin registry written to `.nx/dev/plugin-registry.json`.

## Console assets and the container WebDir

The dev stack runs with `LOCAL_WEB=true`, which bind-mounts repo-root `web/` over the container's `/srv/web` WebDir. On first run (or when the AIO image changes) the orchestrator extracts the console and plugin assets baked into the AIO image into `web/`, so the container serves an identical copy of the packaged console for everything the edge does not redirect. The generated registry — dev manifests for selected packages, baked manifests for the rest — is then published into `web/plugin-registry.json` in place: the resource manager reads it per request, so `/api/ui/config` and plugin navigation track the selection without restarting the container.

Running `ocm-fleet:web:merge` replaces the extracted assets with a local build. The next dev run restores the assets baked into the running AIO image. If the stack is already running, refreshed assets can take one container restart to appear (bind-mount caching of replaced files); the registry itself is updated in place.

## Selecting packages

`--projects` accepts a comma-separated subset of `web`, `plugins`, `@ocm-fleet/kind-plugin`, and `@ocm-fleet/ocm-plugin`. Regular dev runs always include `web`, which hosts React and its shared singletons. Unselected plugins are served from the baked AIO assets.

- `--projects plugins` starts the shell and core plugin dev servers. Kind and OCM run from AIO.
- Selecting `web` alone develops the shell while every plugin runs as packaged.
- The dev registry lists selected packages from their dev servers and the remaining plugins from the baked assets, so navigation is always complete.

`--edge-only` starts only the edge and the PKI handling. Start dev targets in other terminals and the edge picks up their route claims:

```bash
npx nx run ocm-fleet:dev --edge-only
npx nx run plugins:dev
```

Edge-only mode reuses the existing plugin registry or seeds it from AIO on a fresh checkout. Standalone targets publish routes without regenerating the registry.

Each per-project `dev` target writes its claims on startup and removes them on exit. It builds `@ocm-fleet/common` first only when its dist output is missing — rebuilding unconditionally would churn that output under the file watchers of already-running sibling dev servers and invalidate their compilations. The root dev flow always builds common before starting any dev server; when editing `sdk/common` sources, restart the root dev flow (or run `npx nx run common:build`). The AIO stack is still started automatically when needed; if it remains unreachable after that attempt, edge-only mode warns and continues only when cached TLS material exists, because the edge cannot serve TLS without it.

`--no-edge-build` skips the Nx build and expects an existing edge binary.

## HMR

Each selected package runs its own Rspack dev server. HMR websocket connections use HTTP/1.1.

Dev servers send `Cache-Control: no-store`, including for the shell HTML and JavaScript. Dev filenames stay stable for HMR; packaged shell entry scripts and lazy JavaScript chunks use content hashes.

Shell and plugin component edits can Fast Refresh in the same React tree. The shell's dev entry records the React DOM renderer so plugin refresh runtimes loaded later can find it. State preservation depends on the edited component's Fast Refresh boundary.

Cold starts compile the full package and can take a while; the orchestrator waits up to 180 seconds per dev server and reports progress. Later starts reuse the Rspack cache.

## Troubleshooting

| Symptom                                    | Cause and action                                                                                                                 |
| ------------------------------------------ | -------------------------------------------------------------------------------------------------------------------------------- |
| `Port 8085 is already in use`              | Stop the previous edge or run `npx nx run deploy:podman:down` if a normal AIO stack owns the port. Retry to start AIO on `8444`. |
| `Timed out waiting for the AIO stack`      | Inspect `npx nx run deploy:podman:logs`; the first boot pulls the image and initializes PKI and Dex.                             |
| `EADDRINUSE` for `8085`, `8444`, or `93xx` | Stop the previous edge or dev server. `dev-edge` does not select alternate ports.                                                |
| Certificate error after restarting the AIO | Delete `.nx/dev-pki/` or run with `--refresh-pki`; the sandbox certificate changed.                                              |
| Registry generation keeps retrying         | Plugin dev servers are started but not serving manifests yet. The orchestrator retries for 60 seconds; inspect their output.     |
| Routes point at a dead dev server          | Claims are health-gated; the edge falls back to the AIO container. Remove stale files in `.nx/dev-routes/` if needed.            |
| Dev server startup times out               | Inspect the dev server output for compile errors. Cold starts are slow; increase machine resources if needed.                    |

`node tools/dev-edge.mjs` uses distinct exit codes: `2` for bad arguments, `3` when the AIO stack cannot be started or reached, `4` for a dev server startup timeout, and `5` for a registry timeout. Nx reports any failed task as exit code `1`; run the script directly when the exact code matters.

## Limitations

- The edge routes only to local processes. Pointing it at a remote deployment's origin is not implemented.
- Route claims are health-gated, not durable configuration; there is no authentication or authorization boundary between dev servers and the edge. Run this only on a development host.
- Package selection is per Nx project, not per plugin. The core dev server serves every core plugin as one bundle.
