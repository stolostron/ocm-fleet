# TypeScript Fleetctl CLI

TypeScript `fleetctl` CLI for OCM Fleet. The local setup examples below use
the [Podman AIO stack](../../deploy/podman/README.md).

## Prerequisites

- Node.js and workspace dependencies installed

Install dependencies from repository root:

```bash
npm install
```

### Podman

- Podman with Docker Compose provider
- Kind network available for the AIO stack

## Start AIO

### Podman

To run the Podman AIO stack, use its Nx deployment targets:

```bash
cp .env.template .env
npx nx run deploy:podman:dev
```

For built-in Dex, leave `OIDC_ISSUER_URL` unset in `.env`. If it is set, AIO runs Dex-off and `/idp` is unavailable. To reset a local stack that was previously started in Dex-off mode:

```bash
# Remove OIDC_ISSUER_URL from .env first.
npx nx run deploy:podman:clean
npx nx run deploy:podman:dev
```

Check runtime status:

```bash
npx nx run deploy:podman:status
```

Expected endpoints:

- UI/API: `https://ocm-fleet.localhost:8085`
- gRPC: `127.0.0.1:50051`
- Dex: `https://ocm-fleet.localhost:8085/idp`

Demo credentials:

- Operator: `ops@ocm-fleet.local` / `ocm-fleet-ops`
- Developer: `dev@ocm-fleet.local` / `ocm-fleet-dev`

## Prepare CLI

Run following commands from repository root, `ocm-fleet/`.

Build executable and update top-level `bin/fleetctl` symlink:

```bash
npx nx run fleetctl
```

Equivalent package target:

```bash
npx nx run cli:build
```

For current shell, add top-level `bin` to `PATH`:

```bash
export PATH="$(pwd)/bin:$PATH"
fleetctl --help
```

`package.json#bin` points directly to `bin/fleetctl`; no Node prefix or wrapper is required.

For a persistent npm-style global link instead:

```bash
npm link --workspace=@ocm-fleet/cli
fleetctl --help
```

To test installation flow closer to published npm usage:

```bash
npm pack --workspace=@ocm-fleet/cli --pack-destination /tmp
npm install --global /tmp/ocm-fleet-cli-0.0.0.tgz
fleetctl --help
```

Before publishing for real, remove package `private` flag and use release versioning. Local tarball install works while package remains private.

## Recover AIO CA

### Podman

`deploy:podman:dev` normally copies sandbox CA to `deploy/podman/.certs/ca.crt`. If that file is missing, copy it manually. Direct Compose commands need `PODMAN_SOCKET` set because Compose interpolates it before executing `cp`:

```bash
mkdir -p deploy/podman/.certs
PODMAN_SOCKET="${PODMAN_SOCKET:-/var/run/docker.sock}" \
  podman compose \
  -f deploy/podman/compose.yaml \
  --env-file .env \
  cp ocm-fleet-server:/data/sandbox/pki/ca.crt \
  deploy/podman/.certs/ca.crt
```

Verify discovery before configuring CLI:

```bash
curl --cacert deploy/podman/.certs/ca.crt \
  https://ocm-fleet.localhost:8085/idp/.well-known/openid-configuration
```

`502` from `/idp` means AIO is Dex-off or Dex is not ready. Check `npx nx run deploy:podman:logs` and verify `OIDC_ISSUER_URL` is unset for built-in Dex.

## Configure And Login

TS CLI writes Go-compatible files:

- `$FLEETCTL_CONFIG_DIR/auth.json`
- `$FLEETCTL_CONFIG_DIR/credentials.json`

### Podman

To connect to the Podman AIO stack, use a separate config directory while validating TS CLI:

```bash
export FLEETCTL_CONFIG_DIR=/tmp/ocm-fleet-ts

fleetctl auth setup \
  --issuer-url https://ocm-fleet.localhost:8085/idp \
  --client-id fleetctl \
  --key-enrollment-client-id resource-manager-signing \
  --oidc-ca-file deploy/podman/.certs/ca.crt \
  --scopes 'openid,profile,email,audience:server:client_id:resource-manager'

fleetctl auth login
```

The login flow opens a browser and starts a loopback callback listener. Use the demo operator credentials above.

## Run Live Commands

CLI defaults (the server URL matches the Podman AIO stack):

- Server: `https://ocm-fleet.localhost:8085`
- Config directory: `FLEETCTL_CONFIG_DIR`, or `~/.config/ocm-fleet`

Set `FLEETCTL_SERVER` only when targeting another runtime. Set `FLEETCTL_CONFIG_DIR` when isolating credentials. Both command flags are optional and override these defaults.

Explicit `--server` and `--config-dir` values override environment defaults. Output defaults to human-readable components; use `--output json` or `--output yaml` for machine-readable responses.

### Podman

```bash
export FLEETCTL_SERVER=https://ocm-fleet.localhost:8085

fleetctl deployment list
fleetctl resource query
```

With `FLEETCTL_SERVER` and `FLEETCTL_CONFIG_DIR` exported, flags are optional:

```bash
fleetctl deployment list
fleetctl resource query
```

`deployment create --manifest-file` takes a JSON manifest or a YAML file. Every document of a YAML file becomes one manifest of the deployment.

`deployment list` follows all pages and shows delivery progress. Targets needing attention appear below the list with their failed attempt count and reason. When a table would not fit the terminal, the CLI stacks its fields so you can still read the deployment and target names.

Read the operation as well as the state: a successful removal also reports `delivered`. Selector placement follows changing labels, so a cluster can lose a workload without a deployment edit. A `partial` Kubernetes removal names objects left in place, including pre-existing, shared or replaced objects. Review those names before manual cleanup. See [Kubernetes removal](../../docs/design/addons/kubernetes-inventory-and-delivery.md#removal).

### OCM hubs

`fleetctl hub` works with the Open Cluster Management hubs that OCM Fleet reads. OCM Fleet writes nothing to a hub: the hub's administrator applies what these commands print.

```bash
# The read-only account for OCM Fleet.
fleetctl hub access-manifest | kubectl apply -f -

# Connect the hub: its address, its CA certificate, and a token of that account.
fleetctl hub connect --id hub1 --name "Team A" \
  --api-server https://hub1.example.com:6443 --ca-file hub1-ca.crt \
  --token "$(kubectl -n ocm-fleet-hub-connection create token ocm-fleet-hub-reader)"

fleetctl hub list

# The add-on that enrolls clusters of the hub.
fleetctl hub enrollment-addon --id hub1 | kubectl apply -f -

fleetctl hub disconnect --id hub1
```

`hub enrollment-addon` prints an add-on for the clusters the administrator enables it for. `--rollout every-cluster` makes it follow a Placement of every cluster of the hub, and `--placement NAMESPACE/NAME` a Placement that already exists. `--grant-platform-delivery` lets the stored credential of an enrolled cluster deliver deployments that are not signed. The manifest carries an enrollment secret and is printed once.

### Timing and debug output

Measure total process time from CLI startup through command/render completion. Debug output goes to stderr so command stdout remains script-safe:

```bash
DEBUG=true fleetctl deployment list \
  --server "$FLEETCTL_SERVER" \
  --config-dir "$FLEETCTL_CONFIG_DIR"

fleetctl --debug deployment list \
  --server "$FLEETCTL_SERVER" \
  --config-dir "$FLEETCTL_CONFIG_DIR"
```

## Tests

Run package checks through Nx:

```bash
npx nx run cli:build
npx nx run cli:test
npx nx run cli:lint
```

Build and test also run `cli:typecheck`, including compile-time tests for
runner/presenter compatibility. The test target builds the executable before
running subprocess tests against a local HTTP server, with no external services.

CLI product E2E harness runs TypeScript `fleetctl` by default and uses same AIO login/browser/scenario flow:

```bash
npx nx test:e2e e2e-cli -- --grep "login"
npx nx test:e2e e2e-cli
```

E2E requires Podman keyring quotas and a clean AIO sandbox.

### Node federation plugin acceptance

Run the localhost-only production CLI plugin acceptance harness without AIO,
Podman, Kind, or a production plugin registry:

```bash
npx nx run e2e-cli:test:plugin
```

The target builds the production `fleetctl` executable and a Node remote using
`@ocm-fleet/node-plugin`, then serves the SDK manifest and remote assets over
HTTP on an ephemeral `127.0.0.1` port. It executes the built CLI through its
production `plugin run` command. `FLEETCTL_PLUGIN_BASE_URL` selects the asset
directory; the CLI resolves `<plugin-name>-manifest.json` there. No production
registry endpoint or automatic discovery is configured.
Remote command code executes inside `fleetctl` with its process permissions;
configure only a trusted plugin asset source.

The CLI keeps direct build-time dependencies on `@module-federation/enhanced`
and `@module-federation/node`: `src/plugins/runtime.ts` imports Enhanced's
`init` and the Node runtime plugin directly. `@scalprum/node-loader` supplies
the injected manifest/remote loader but does not expose those APIs, so these
are not redundant transitive dependencies.

```bash
FLEETCTL_PLUGIN_BASE_URL=https://plugins.example.invalid/fleetctl/ \
  fleetctl plugin run sample-plugin --module command
```

The remote exposes a default Ink command component. `--module` selects another
exposed module (default `command`), and `--retry` retries one failed module load
in the same CLI process. The harness covers manifest validation through Scalprum
`getModule`, `baseURL: "auto"` resolution, Enhanced remote
registration/initialization, exposed-module loading, live Ink state rendering,
missing entry and readiness failures, retry after readiness eviction, and
null/undefined command exports.

## Current Migration Surface

Implemented command handlers cover auth setup/login/logout/inspect/enroll, deployment CRUD/resume/signing, resource CRUD/query, reflection-backed resource types/schema discovery, OCM hub access-manifest/connect/list/enrollment-addon/disconnect, and explicit Node federation plugin execution (`plugin run`).

## Cleanup

### Podman

Stop the Podman AIO stack while preserving local data:

```bash
npx nx run deploy:podman:down
```

Remove the Podman stack's containers, volumes, and generated sandbox certificates:

```bash
npx nx run deploy:podman:clean
```

`deploy:podman:clean` is destructive for local AIO data. Use it when switching between Dex-on and Dex-off modes or when persisted auth configuration is stale.

### CLI

Remove TS CLI credentials and generated executable:

```bash
fleetctl auth logout
rm -rf "$FLEETCTL_CONFIG_DIR"
rm -rf client/cli/bin
```

If `FLEETCTL_CONFIG_DIR` is unset, remove the default `~/.config/ocm-fleet` only when no other OCM Fleet CLI setup uses it. Do not print or commit `credentials.json`.

Remove global npm link, if created:

```bash
npm unlink --global @ocm-fleet/cli
```

Remove current-shell PATH override by opening a new shell or exporting the previous `PATH` value.
