# OCM Fleet

OCM Fleet is an experimental variant of Open Cluster Management (OCM). The OCM Fleet architecture is a resource manager architecture, built around a dedicated resource manager server. The project includes the server, console, `fleetctl` CLI, fleetlet, and addon/extension interfaces. Addons participate in platform deployments through API, UI, orchestration, and delivery capabilities. Kubernetes is the primary built-in target; addon interfaces support additional target types. Standalone proofs of concept explore individual parts of the design.

The resource manager server owns domain APIs and persistence directly in SQLite or PostgreSQL, providing the foundation for consolidated management and inventory. Native multitenancy and role-based access control are architectural goals. This differs from OCM's Kubernetes API-based management plane; standalone operation itself is already supported by OCM. This experiment is preparation for OCM upstream discussions, without a claim of formal acceptance or complete component compatibility.

See the [architecture](docs/design/architecture.md), [architecture glossary](docs/design/glossary.md), and [contributor acknowledgment](docs/contributors.md).

## Start here

### Podman

One way to try OCM Fleet is the all-in-one image (API, UI, and peer
Dex in one container). Needs **podman**. Sandbox only — not a production
deployment.

Open https://ocm-fleet.localhost:8085 (redirects to `/app`) and accept
the browser certificate warning (unknown sandbox CA — Advanced/Proceed or
Accept Risk). Publish ports on `127.0.0.1` only.

Demo users (login is the email): `ops@ocm-fleet.local` / `ocm-fleet-ops` and
`dev@ocm-fleet.local` / `ocm-fleet-dev`.

#### Bare run (peer Dex)

No OIDC flags. Packaging starts Dex and fills AuthMethod/UI defaults.

```bash
podman run \
  -p 127.0.0.1:8085:8085 \
  -p 127.0.0.1:50051:50051 \
  quay.io/stolostron/ocm-fleet:latest
```

#### With kind

Privileged + host engine socket (local/dev only). Create the network once:
`podman network create kind`. The `ocm-fleet` network alias is required.
Linux rootless: `systemctl --user enable --now podman.socket` and
`export PODMAN_SOCKET=$XDG_RUNTIME_DIR/podman/podman.sock` (not
`/var/run/docker.sock`).

```bash
podman run \
  --privileged \
  -p 127.0.0.1:8085:8085 \
  -p 127.0.0.1:50051:50051 \
  -v /tmp:/tmp \
  -v ${PODMAN_SOCKET:-/var/run/docker.sock}:/var/run/docker.sock \
  --network kind:alias=ocm-fleet \
  quay.io/stolostron/ocm-fleet:latest
```

Build the image from this repo with `npx nx run image:aio`. Env defaults, Dex-off,
fleetctl, and packaging internals:
[deploy/aio/README.md](deploy/aio/README.md).

Use fresh data volumes and client state for this prototype, then set up
authentication and re-enroll signing keys using the [CLI guide](client/cli/README.md)
or console. Remove any previous development clusters and volumes explicitly.

### Existing Kubernetes clusters and OCM hubs

You can enroll an existing Kubernetes cluster without a hub. Connecting an
Open Cluster Management hub lets Fleet observe its clusters read-only; it
does not enroll them. An administrator chooses which clusters to enroll.
Fleet currently reaches their Kubernetes APIs directly for delivery and
inventory. See the [two-hub demo](poc/shim/README.md), the
[walkthrough](deploy/aio/existing-clusters-walkthrough.md) and the
[API guide](docs/existing-clusters-api.md).

### What changes for existing Fleet targets

These behaviors apply even with the OCM addon disabled:

- [Placement](docs/design/architecture/orchestration.md#target-fleet-changes)
  follows changes in the target fleet. A label change can start delivery or
  removal without an edit to the deployment.
- [Delivery status and recovery](docs/design/architecture/target_delivery_contract.md#delivery-lifecycle-state-mapping)
  distinguish apply from removal and expose failed attempts and reasons.
  Both SQLite and PostgreSQL migrate delivery records and add a completion
  outbox. PostgreSQL also indexes deployment names in cursor order. Back up
  any database you intend to keep before upgrading.
- [Kubernetes cleanup](docs/design/addons/kubernetes-inventory-and-delivery.md#removal)
  requires proof that this delivery created the live object and still owns
  it exclusively. Fleet does not infer ownership of older workloads from
  their field manager. Review objects named in a `partial` removal before
  cleaning them up manually.

### Other ways to run

| Path                 | What you launch                                                                | Guide                                                             |
| -------------------- | ------------------------------------------------------------------------------ | ----------------------------------------------------------------- |
| Podman compose stack | All-in-one image via compose/Nx (HTTPS origin, source builds, local-web watch) | [deploy/podman/](deploy/podman/README.md)                         |
| OpenShift example    | Cluster deployment using Routes and ImageStreams                               | [deploy/openshift/](deploy/openshift/README.md)                   |
| Keycloak (OpenShift) | External OIDC for cluster deploy or AIO compose (`OIDC_ISSUER_URL` in `.env`)  | [deploy/openshift/keycloak/](deploy/openshift/keycloak/README.md) |
| Nx remote cache      | Shared build cache backed by MinIO                                             | [docs/nx-remote-cache.md](docs/nx-remote-cache.md)                |

## Develop in this repo

### Prerequisites

- **Go 1.26.6**
- **Node.js 24** — for Nx and UI packages
- **buf** — for protobuf generation (`brew install bufbuild/buf/buf`)
- `.env` file — copy from `.env.template` for the Podman and OpenShift examples

Deployment-specific tools (podman, oc, kind, etc.) are listed in each
deployment guide.

### Setup

```bash
npm ci                      # install locked workspace dependencies (from repo root)
```

All UI packages are npm workspaces declared at the root. A single `npm ci`
at the repo root handles everything — no separate install needed per package.

`npm ci` also installs the pre-commit hook. It checks staged contents through Nx,
automatically formats and stages fully staged files when safe, and preserves
unstaged/untracked work. See [staged verification](docs/precommit.md) for behavior,
cache reuse, and bypassing the hook.

Before opening a pull request, run the relevant build and test targets below
and update affected tests and documentation. Follow the
[API conventions](docs/api-design.md) for API changes.

### Monorepo

This workspace uses [Nx](https://nx.dev) for build orchestration — caching,
dependency graph, affected detection, and parallel execution.

```bash
npx nx show projects        # list all projects
npx nx graph                # visualize dependency graph
npx nx run server:test      # run a single target
npx nx run-many -t test     # run target across all projects (parallel)
npx nx affected -t test     # only test what changed
```

Nx builds our custom Go linter from the isolated
[`tools/golangci-lint`](tools/golangci-lint) module into
`bin/tools/golangci-lint`. Its Go dependencies and source hashes are committed in
`go.mod` and `go.sum`, and its compiler is pinned separately from application Go
versions. The linter also uses that compiler for package loading, so a newer
installed Go does not change its analysis environment. The
[tooling rationale](tools/golangci-lint/README.md#why-a-dedicated-module)
explains the alternatives and provenance tradeoffs.

```bash
npx nx run ocm-fleet:verify # format/import fixes, then checks across projects
npx nx run ocm-fleet:fmt    # formatting and import organization only
npx nx run ocm-fleet:fix    # also apply broader linter fixes, then check
npx nx run ocm-fleet:lint   # lint across projects without editing source
npx nx run ocm-fleet:check  # all checks without formatting first

# Select a project or subset with standard Nx commands:
npx nx run server:fix
npx nx run cli:fix
npx nx run-many --targets=fix --projects=web,plugins
npx nx run ocm-fleet:fix:go # Go-only aliases remain available
```

For quieter workspace verification with failed diagnostics inline, use:

```bash
NX_DEFAULT_OUTPUT_STYLE=static-failures-only npx nx run-many --targets=verify --projects=ocm-fleet
```

`run-many` collapses successful task output even when selecting just one project.
`nx run` also prints the full output of successful tasks in the selected project,
which includes the workspace tooling tests for `ocm-fleet`. The output setting is
inherited by nested Nx commands. Set it in your local `.env` to keep that default
(the [environment template](.env.template) includes it). Set
`NX_DEFAULT_OUTPUT_STYLE=static` for full output throughout verification or
`NX_DEFAULT_OUTPUT_STYLE=summary` for counts and failure log paths.
The [pre-commit hook](docs/precommit.md) defaults to failures-only output.

The workspace targets collect each project's supported checks: Go uses our
custom golangci-lint; JavaScript/TypeScript uses Prettier and ESLint; styles use
Prettier and stylelint; protobuf uses Buf. Shared scripts and configuration have
workspace formatting and lint targets too. Verification includes normal tests,
browser component tests, and existing type checks where available. Install
Playwright's Chromium browser with `npx playwright install chromium` for component
tests. Integration and end-to-end suites remain explicit.

Run `fix` for the affected projects before staging a commit and review its diff.
It applies formatting, import organization, and supported linter edits before
running the same checks as `verify`. Use `verify` to apply formatting and import
edits only, then run the checks. Both workflows fail if findings or test failures
remain. Existing lint backlogs have scoped, temporary exclusions tracked in
[FM-144](https://redhat.atlassian.net/browse/FM-144); unsuppressed lint errors fail CI.
Existing ESLint warning severities are unchanged.

Shared lifecycle definitions live in `nx.json`, scoped to `type:go-module`,
`type:js-project`, and `lang:proto` as appropriate. Projects opt in with target
entries in their Nx configuration. `check` collects available lint, formatting, style, test,
component test, and typecheck targets; `fix:lint` applies broader fixes before
that check. Nx handles project selection and ordering without a task wrapper.
Generated files and analyzer `testdata` fixtures retain their formatting;
standalone `poc/` modules are outside this workflow.
For new projects, follow [the Nx project setup guide](docs/nx-projects.md).
CI's `ocm-fleet:lint:nx-projects` checks registration, lifecycle targets, and
participation in the resolved task graph.

Go quality tasks build or restore the cached tool and validate the shared config
automatically. The checked-in [`.golangci.yaml`](.golangci.yaml) starts from OCM's
config, with its source revision recorded in the file. It checks linters and
Go/import formatting in production and tests; generated code is excluded.
Upstream exclusion presets are disabled. Temporary backlog exclusions are scoped
and explained in the config; remove them as cleanup lands. They also hide new
findings that match those scopes. Standalone `poc/` modules are not included.

Nx caches the tool build and successful lint results using source, configuration,
dependency pins, and Go environment. Go's build cache and golangci-lint's analysis
cache also reduce repeated work. Concurrent lint tasks wait for the linter's
shared lock. Source-rewriting tasks always run and refresh Nx's file-hash metadata;
verification starts a fresh Nx invocation so checks hash the resulting files.
Prettier and ESLint use content-based file caches within those rewrite stages.
Tooling regression tests are cached against their scripts, task definitions,
configuration, and tool versions. UI unit tests run per project, with dependency
sources included in their cache keys. Component tests consume source directly
and generate the icon manifest. Plugin component tests also build `common` for
their Node-side imports; application bundles are unnecessary. Server tests,
including Postgres checks, are cached against source, assets, dependencies, and
Go/test settings. Use `npx nx run server:test --skip-nx-cache` for a fresh run.
CI runs `ocm-fleet:check` once, without source rewrites: application and tooling
linters, formatting (including shared configuration and docs), normal tests,
component tests, and available type checks. Backend integration tests run in a
parallel job; end-to-end tests retain their separate workflow. The final `CI`
check fails if either quality job fails or is skipped. After the workflow's first
run, add `CI` to main's required status checks alongside the existing image checks.

External GitHub Actions in workflows and local composite actions use full commit
SHAs with release version comments. Dependabot checks both weekly and opens update
PRs. Review each proposed commit in the intended upstream repository and its
release changes before merging. The `ocm-fleet:test:ci-policy` check enforces pins,
version comments, and update coverage for local actions. When adding a local
action, include its directory in [the Dependabot configuration](.github/dependabot.yml).
Keep local action manifests under `.github/actions/` or at the repository root;
the policy rejects local references whose manifests it does not check.
After the initial pins merge and quality, CodeQL, and E2E runs pass, enable
**Require actions to be pinned to a full-length commit SHA** under repository
**Settings → Actions → General → Actions permissions**. Keep that policy enabled
for subsequent changes. See [GitHub's action security guidance](https://docs.github.com/en/actions/reference/security/secure-use#using-third-party-actions).

Go compilation/modules, npm downloads, and golangci-lint analysis are cached across
CI runs. Nx shares setup within the job; optional HTTP caching can also reuse
task results across runners (see [cache setup](docs/nx-remote-cache.md#github-actions)).
CI limits Nx to three concurrent tasks, limits component-test builds to required
packages, and cancels superseded pull-request runs. No cache is required to pass.

To update the linter, select an explicit stable v2 release:

```bash
npx nx run ocm-fleet:update:golangci-lint --release=v2.15.0
npx nx run go-lint-tool:verify
```

Replace the example version with your chosen release, review the module diff and
upstream release notes, and run the tests before committing. See the
[tooling guide](tools/golangci-lint/README.md#working-with-the-tool) for adding
analyzers and updating the compiler.

### Build

```bash
npx nx run server:build     # server
npx nx run cli:build        # package build; also updates bin/fleetctl
npx nx run fleetctl         # shortcut for the package build
npx nx run deploy-aio:build # AIO packaging binaries
npx nx run common:build     # shared UI types/helpers
npx nx run plugins:build    # all MF remote plugins
npx nx run web:build        # SPA shell
npx nx run-many -t build    # build all (parallel, cached)

```

Builds are cached — unchanged sources skip recompilation entirely.

CLI guide: [client/cli/README.md](client/cli/README.md).

### Server debugging in VS Code

Select `resource-manager serve` (debug logging) or `resource-manager serve (info)`
in Run and Debug. Both launch the API server with a fresh temporary SQLite
database, HTTP on `127.0.0.1:8090`, and gRPC on `127.0.0.1:50052`.

The fresh database requires a running OIDC issuer. The launch prompts for its URL
and CA file; defaults use the [local Podman stack](deploy/podman/README.md), which
must be started first. CA paths are relative to `server/` or absolute; leave the
CA input empty for an issuer trusted by the system. These profiles serve the API
only; the Podman stack continues to serve its own API and console.

### UI development

Local UI development serves the shell and selected plugin packages from Rspack
dev servers with HMR, behind a local TLS edge that keeps the AIO origin
(`https://ocm-fleet.localhost:8085`). The AIO container runs on the alternate
port `8444` and keeps serving the API, identity provider, and unselected plugins. See
[docs/ui/local-development.md](docs/ui/local-development.md) for routing,
package selection, and troubleshooting.

```bash
# starts the AIO stack on host port 8444 if needed, then the dev edge and dev servers
npx nx run ocm-fleet:dev --projects plugins
```

If the stack is not running, the orchestrator starts it with the prebuilt image.
The container is republished on `8444` because the dev edge owns `8085`; its
internal port and all resource manager, Dex, and OIDC configuration are
unchanged. An already-running stack on `8085` is reported, never stopped
automatically.

The stack starts with `LOCAL_WEB=true`: repo-root `web/` supplies the
container's WebDir. The orchestrator extracts the baked assets and publishes a
registry pointing selected plugins at their dev servers. The `web` dev server
starts automatically.

Open **https://ocm-fleet.localhost:8085** (redirects to `/app`) and accept the
browser certificate warning. Dex is same-origin under `/idp`.

#### Component tests

```bash
npx nx run web:test:ct      # component tests (playwright)
npx nx run plugins:test:ct  # plugin component tests
```

UI packages: `web` (SPA shell), `common` (shared types), `build-utils` (rspack
helpers), `plugins` (core MF remotes), `@ocm-fleet/kind-plugin`, and `@ocm-fleet/ocm-plugin`.

### Test

```bash
npx nx run-many -t test     # unit tests for Nx projects
npx nx affected -t test     # only test what changed
npx nx run server:test      # Go server tests, including container checks
npx nx run deploy-aio:test  # AIO packaging unit tests
npx nx run common:test      # shared UI lib tests

npx nx test:e2e e2e-web      # Playwright UI journeys (starts a fresh AIO sandbox)
npx nx test:e2e e2e-cli      # Playwright CLI journeys (fleetctl, Kind, delivery)
```

Container-based tests need Podman and its compatible socket; see the
[E2E prerequisites](docs/testing/end-to-end.md). `deploy-aio:test` also fetches
the destination's live CI configuration from `openshift/release` to check the
AIO image graph and generated Prow jobs. The published Quay sanity job tests
`quay.io/stolostron/ocm-fleet:latest` nightly and on demand. Every PR runs full UI
and CLI E2E against its own image. Prow adds multi-architecture build checks for
build-sensitive changes; PR image publishing is available through explicit
`/test pr-image-mirror-*` commands. Main publishes all architectures automatically. See
[GitHub Actions](docs/testing/end-to-end.md#github-actions) for its scope.

Frontend e2e expects the sandbox origin
(`https://ocm-fleet.localhost:8085`). Playwright flags after `--`,
for example `npx nx test:e2e e2e-web -- --ui` — see
[e2e/web/README.md](e2e/web/README.md). CLI e2e builds fleetctl and starts
the same shared sandbox runner. How to add tests, Kind pool usage, and CI:
[docs/testing/end-to-end.md](docs/testing/end-to-end.md).

### Generate and images

```bash
npx nx run proto:generate   # regenerate protobuf and gRPC stubs

```

## Deployment stacks

### Podman

The Podman harness (`deploy:podman:*` Nx targets) runs the all-in-one image via
compose and is documented in [deploy/podman/README.md](deploy/podman/README.md).
Copy `.env.template` to `.env` first. Commands are also available through Nx;
env vars (`LOCAL_WEB`, `DEV`, `BUILD`, `NX_CACHE`, `OCM_RM_SERVER_HTTP_PORT`)
pass through to deployment scripts.

Open https://ocm-fleet.localhost:8085 after `deploy:podman:up` / `deploy:podman:dev`. If a
persisted volume still has the old `https://127.0.0.1:5556/dex` issuer, run
`npx nx run deploy:podman:clean` once.

```bash
npx nx run deploy:podman:dev                                    # build AIO from source, start stack
npx nx run deploy:podman:dev LOCAL_WEB=true                     # mount repo-root web/ over baked UI
npx nx run deploy:podman:up                                     # start stack (prebuilt image)
npx nx run deploy:podman:down                                   # stop stack
npx nx run deploy:podman:clean                                  # stop + remove volumes
npx nx run deploy:podman:status                                 # show container status
npx nx run deploy:podman:logs                                   # tail all logs
npx nx run deploy:podman:rebuild                                # rebuild and restart
npx nx run deploy:podman:clock-drift                            # check podman clock drift

```

Point at an external issuer by setting `OIDC_ISSUER_URL` in `.env` (peer Dex
then parks) — see the OIDC scope caveat in `.env.template`.

### OpenShift

The `deploy:openshift:*` targets use Nx and target remote clusters,
including the Keycloak and MinIO deployment workflows.
See [deploy/openshift/](deploy/openshift/README.md).
