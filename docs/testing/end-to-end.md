# End-to-end tests

Product coverage against the packaged all-in-one (AIO) image: HTTPS UI,
bundled Dex, gRPC, and the Kind addon on the host container engine. Suites
live under `e2e/`.

Do not use this for unit tests, Playwright component tests (`*.ct.tsx`), or
server `//go:build integration` tests. Those stay next to the code they
cover. Write an e2e test when the claim is about the assembled product.

| Suite | Nx project | Proves                                      | Who starts the AIO |
| ----- | ---------- | ------------------------------------------- | ------------------ |
| CLI   | `e2e-cli`  | fleetctl, gateway, Kind, delivery, indexing | shared Node runner |
| UI    | `e2e-web`  | console journeys                            | shared Node runner |

Do not run these suites at once. They need the sandbox HTTPS and gRPC ports
(8085 and 50051) and will refuse to start if either port is taken.

Orchestration stress tests are separate; see
[orchestration_stress_test.md](./orchestration_stress_test.md).

## Quick start

```bash
# UI: builds the packaged AIO image, then starts the sandbox
npx nx test:e2e e2e-web
npx nx test:e2e e2e-web -- --ui
npx nx test:e2e e2e-web -- --project=chromium
npx nx test:e2e e2e-web -- tests/login.spec.ts

# CLI: builds TypeScript fleetctl and the packaged AIO image
npx nx test:e2e e2e-cli
npx nx test:e2e e2e-cli -- tests/scenarios/gateway.spec.ts
```

Flags after `--` go to Playwright.

Short CLI cheat sheet: [e2e/cli/README.md](../../e2e/cli/README.md).

Short UI cheat sheet: [e2e/web/README.md](../../e2e/web/README.md).

## Prerequisites

- `podman`, `npx`, and `npm ci` at the repo root
- `ocm-fleet.localhost` resolving to loopback (a `.localhost` name;
  do not add `/etc/hosts`)
- Linux: `systemctl --user enable --now podman.socket` so Kind can use the
  host engine. Override with `PODMAN_SOCKET` if needed. On macOS, a live
  Docker-compatible socket or `podman machine` is enough.

### Inotify instance limit (rootless Podman)

Parallel rootless Kind nodes share the Podman user's inotify instance quota.
E2E requires `fs.inotify.max_user_instances >= 1280` on the host running
the node containers. A low limit can prevent kubelet from starting its
watchers, leaving clusters `CREATING` until the readiness timeout. Node logs
report `inotify_init: too many open files` or
`unable to create inotify: too many open files`.

CI host setup raises a low limit, preserves higher values, and verifies the
effective kernel value before provisioning clusters. It does not rely on
runner-image settings in `/etc/sysctl.conf` having been applied. The local
sandbox runner does not change this setting. To inspect it on native Linux:

```bash
sysctl fs.inotify.max_user_instances
```

If it is below 1280, raise it temporarily (until reboot):

```bash
sudo sysctl -w fs.inotify.max_user_instances=1280
```

For Podman machine, run the commands inside the VM instead:

```bash
podman machine ssh -- sysctl fs.inotify.max_user_instances
podman machine ssh -- sudo sysctl -w fs.inotify.max_user_instances=1280
```

### Kernel keyring quotas (rootless Podman)

Rootless Kind node containers consume kernel keys from the Podman user's
per-user quota. Kernel defaults (`kernel.keys.maxkeys=200` and
`kernel.keys.maxbytes=20000`) typically support only about 7–8 simultaneous
Kind node containers. Exhaustion looks like filesystem failure but is not:

```text
crun: join keyctl: Disk quota exceeded
```

E2E requires `maxkeys >= 2000` and `maxbytes >= 200000`. CI raises these on
the ephemeral runner. Locally, the sandbox runner checks before it builds the
image and does not change your machine.

Native Linux, temporary (until reboot):

```bash
sudo sysctl -w kernel.keys.maxkeys=2000
sudo sysctl -w kernel.keys.maxbytes=200000
```

Native Linux, persistent. Use a late-sorting `zz-` filename: sysctl.d
applies files in lexicographic order, so a pre-existing `99-keys.conf` is
applied after an earlier `99-...` file and restores the kernel defaults.

```bash
sudo tee /etc/sysctl.d/zz-ocm-fleet-e2e-keys.conf <<'EOF'
kernel.keys.maxkeys = 2000
kernel.keys.maxbytes = 200000
EOF
sudo sysctl -p /etc/sysctl.d/zz-ocm-fleet-e2e-keys.conf
sysctl -n kernel.keys.maxkeys
sysctl -n kernel.keys.maxbytes
```

On a shared Linux system, ask an administrator rather than changing
system-wide limits casually.

Podman machine (macOS or Linux), temporary. Substitute a custom machine name
for `podman-machine-default` when needed:

```bash
podman machine ssh -- sudo sysctl -w kernel.keys.maxkeys=2000
podman machine ssh -- sudo sysctl -w kernel.keys.maxbytes=200000
podman machine ssh <machine-name> -- sudo sysctl -w kernel.keys.maxkeys=2000
podman machine ssh <machine-name> -- sudo sysctl -w kernel.keys.maxbytes=200000
```

Persistent inside the VM (survives machine restart, not deletion or reset).
Use the same late-sorting `zz-` filename:

```bash
printf '%s\n' 'kernel.keys.maxkeys = 2000' 'kernel.keys.maxbytes = 200000' \
  | podman machine ssh -- sudo tee /etc/sysctl.d/zz-ocm-fleet-e2e-keys.conf >/dev/null
podman machine ssh -- sudo sysctl -p /etc/sysctl.d/zz-ocm-fleet-e2e-keys.conf
podman machine ssh -- sysctl -n kernel.keys.maxkeys
podman machine ssh -- sysctl -n kernel.keys.maxbytes
```

To continue anyway on a local machine (ignored in CI; you may still hit
`Disk quota exceeded` once Kind nodes fill the quota):

```bash
OCM_FLEET_E2E_ALLOW_LOW_KEYRING=1 npx nx test:e2e e2e-cli
```

The sandbox CA is private. Playwright uses `ignoreHTTPSErrors`; do not
`update-ca-trust` on the host.

Dex personas are `ops` and `dev`. Emails, passwords, and masthead labels live
in [`e2e/shared/personas.ts`](../../e2e/shared/personas.ts)
(public sandbox fixtures). The console does not yet distinguish their roles;
CLI tests still use them for token isolation and Kind OIDC (ops can write;
dev is forbidden on the cluster API).

### Shared sandbox runner

The UI and CLI Nx targets invoke `e2e/sandbox/run.mjs`. By default it builds
the AIO image, starts one fixed-port sandbox, waits for its private CA and
readiness, runs Playwright, prints sanitized diagnostics on failure, and always
removes the AIO plus Kind nodes carrying that run's unique cluster prefix. CI
sets `OCM_FLEET_E2E_AIO_PREBUILT=1` after restoring the image; the runner then
requires that image without rebuilding it.

Host Kind cluster names are `ocm-fleet--<resource-id>`; resource IDs stay
unprefixed in APIs. The 11-character ownership prefix leaves 39 characters for
the resource ID under the addon's 50-character provider-name limit.

The published-image workflow sets `OCM_FLEET_E2E_AIO_PULL=1` so the runner
pulls `quay.io/stolostron/ocm-fleet:latest` instead of building, then runs a
**sanity** (start, Dex login, console masthead/Clusters) — not the full UI
suite. That path tests the **already published** Quay AIO, not
the image that would be built from the current branch. After pull or restore,
`podman run` uses `--pull=never` and `-e LOG_LEVEL=debug` (the image default
is `error`) so OCM Fleet, Dex, and s6 diagnostics reach CI logs and the
failure dump. `LOG_LEVEL` in the GitHub job env is forwarded; unset local
runs still use debug. Set `OCM_FLEET_E2E_KEEP=1` only for local debugging
when the sandbox should remain after the command exits.

Tests receive connection facts through `BASE_URL`, `OCM_RM_GRPC_TARGET`,
`OCM_RM_CA_FILE`, `OCM_FLEET_E2E_WORK_DIR`, and
`OCM_RM_KIND_PREFIX`; they do not manage the AIO lifecycle.

---

## CLI

Invoke, fast checks, and the secrets rule:
[e2e/cli/README.md](../../e2e/cli/README.md).

```
e2e/cli/
  playwright.config.ts   # five workers, no retries
  tests/fixtures.ts      # worker login + test-scoped Kind pool leases
  tests/scenarios/       # product stories
  tests/steps/           # fleetctl/Kind/query actions and asserts
  tests/support/         # pool, sandbox, fleetctl, cleanup
```

`npx nx test:e2e e2e-cli` starts the shared sandbox runner, then Playwright.
Workers share one AIO and one Kind pool under `OCM_FLEET_E2E_WORK_DIR`. Each
worker still gets a private Fleetctl config directory.

### Kind cluster declarations

Every test must pass `kindClusters` to the `test` helper exported from
`tests/fixtures.ts`. The automatic fixture leases that many clusters before
the body runs:

| Declaration                                                       | Use when                                               |
| ----------------------------------------------------------------- | ------------------------------------------------------ |
| `[{ access: "read-only", spec: "any", state: "any" }]`            | query-only work; any topology                          |
| `[{ access: "modifiable", spec: "any", state: "any" }]`           | delivery, persona, or Kind API writes; any topology    |
| `[{ access: "read-only", spec: { nodes: [...] }, state: "any" }]` | need that create spec                                  |
| `[{ access: "read-only", spec: {}, state: "any" }]`               | need the default create spec                           |
| two modifiable requests                                           | fan-out                                                |
| `[]`                                                              | gateway, login, bootstrap, or a private Kind lifecycle |

`spec` is required. `"any"` is unconstrained: the fixture may lease any
already-provisioned topology, and a newly created cluster uses the default
empty spec. `spec: {}` pins that default topology. `state: "clean"` is only for
assertions that need a baseline cluster. Pool identity is
`kind-e2e-<run-id>-pool-<id>`; private lifecycle IDs stay outside that prefix.
Continue using unique namespace and deployment IDs — the pool does not isolate
test data.

Failed tests discard their leased records for the rest of the run. Final
sandbox teardown still removes every Kind node with the run prefix.
`OCM_FLEET_E2E_KEEP=1` retains the sandbox, clusters, and pool state.

### Add a CLI scenario

```ts
import { test } from "../fixtures";

test(
  "resource query returns Kubernetes objects",
  { kindClusters: [{ access: "read-only", spec: "any", state: "any" }] },
  async ({ cli, kindClusters: [cluster] }) => {
    await cli.query.indexedKubernetesObjectsExist(cluster.id);
  },
);
```

Import `test` and `expect` from `./fixtures`. Put product waits in
`tests/steps/`. Copy the closest file under `tests/scenarios/`.

---

## Frontend

Playwright against `https://ocm-fleet.localhost:8085` (SPA under
`/app`). Dex is same-origin under `/idp` on that port; do not talk to Dex
on 5556.

```
e2e/web/
  playwright.config.mts          # nx test:e2e e2e-web
  tests/auth-setup.ts            # Dex login once per persona
  tests/fixtures.ts              # restores oidc sessionStorage
  tests/clusters.ts              # Kind create/delete list helpers
  tests/*.spec.ts
```

### Auth for specs

A `setup` project logs each persona in through Dex and writes `.auth/`.
Playwright `storageState` does not persist `sessionStorage`, where the OIDC
client keeps the user, so `fixtures.ts` re-injects a sibling `*-session.json`.

Import `test` and `expect` from `./fixtures`, not `@playwright/test`.
Projects default to ops. Override per describe:

```ts
import { expect, test } from "./fixtures";
import { DEVELOPER } from "../../shared/personas";

test.describe("developer persona", () => {
  test.use({ storageState: ".auth/dev.json" });

  test("lands on the console identified as the developer", async ({ page }) => {
    await page.goto("/app/");
    await expect(
      page.getByRole("button", { name: DEVELOPER.usernameLabel }),
    ).toBeVisible();
  });
});
```

Logged-out screens: `test.use({ storageState: { cookies: [], origins: [] } })`.

### Add a UI spec

1. New file under `e2e/web/tests/`. Import from `./fixtures`.
2. Prefer role locators. Put repeated wizard or table steps in
   purpose-named files next to the specs (see `tests/clusters.ts`).
3. Kind create/delete is slow. Give that journey a wide `test.setTimeout`.
   Do not add another Kind lifecycle unless the UI path is different —
   `e2e-cli` already covers delivery and indexing.
4. Poll live data with `expect.poll` when the page already refreshes in
   place; a reload just replays the skeleton.
5. CI this-checkout e2e (`e2e.yml`) runs Chromium only, including Kind.
   Published Quay sanity (`e2e-published.yml`) uses project `chromium-sanity`
   (`tests/login.spec.ts` plus Dex `auth-setup`). Firefox and WebKit are
   local extras.

Traces, screenshots, and video on failure go under `e2e/web/test-results/`
and `playwright-report/`. `.auth/` is gitignored.

---

## GitHub Actions

Workflow commands use [`tools/ci-output.sh`](../../tools/ci-output.sh) as their
shell. Successful commands produce no tool output. A failed command creates an
error annotation and a job summary entry; expand **Complete failure output** in
the failed step to read its full stdout and stderr. The `ci-logs-*` artifacts
retain the original logs for seven days, including partial logs left by interrupted
commands when the runner can still upload them. Playwright reports and traces
remain in the existing test-results artifacts. GitHub-managed action setup and
artifact messages remain visible.

Nx uses `static-failures-only` output inside this shell, including nested
invocations: failed tasks include their full diagnostics, and successful tasks
collapse to one line. Failure logs do not point to temporary Nx cache files.
Logs stream to disk while commands run; successful logs are discarded.
New command steps inherit the workflow shell after checkout; composite actions
must select it explicitly. Steps without a checkout (the final CI and E2E gates) use Bash
and emit their own failure annotations.

Two workflows run against an AIO. They are not interchangeable: one runs the
full UI/CLI e2e on **this checkout's** image; the other runs a **sanity** on
the **already published** Quay AIO that end users `podman run`.

The live `openshift/release` AIO image-graph contract test in
`deploy-aio:test` checks the image build dependencies, mirror destinations,
and generated Prow presubmit/postsubmit jobs against the local Dockerfile.
It requires network access to `raw.githubusercontent.com`.

[`.github/workflows/e2e.yml`](../../.github/workflows/e2e.yml) plus
[`.github/actions/setup-e2e`](../../.github/actions/setup-e2e/) test **this
checkout's** AIO image (Nx `image:aio`). A failure there is a problem with
the current branch. Every PR and push to `main` runs the full Chromium UI and
CLI suites. The stable `E2E` check passes only when the image job and both suites
succeed. Failed, cancelled, or skipped dependencies fail the gate.

Branch protection requires `CI` (quality, unit/component tests, and backend
integration) and `E2E`. Prow adds multi-architecture image builds for changes to
Dockerfiles, container ignore files, package/Go dependency manifests, Nx and
TypeScript/build configuration, build tools, AIO packaging, CI workflows/actions,
and architecture-specific Go/assembly files. Ordinary application source and
documentation changes use GitHub Actions validation. The file filter is maintained
in [openshift/release's ci-operator configuration](https://github.com/openshift/release/blob/main/ci-operator/config/stolostron/ocm-fleet/stolostron-ocm-fleet-main.yaml).
Tide requires `ci/prow/images` when the filter matches; `/test images` requests
the build explicitly for other changes. Building images does not publish PR tags.

PR image publication is optional and runs only when explicitly requested in a
PR comment. Each command publishes its named image for amd64 and arm64:

```text
/test pr-image-mirror-server
/test pr-image-mirror-local
/test pr-image-mirror-web
/test pr-image-mirror-aio
```

The tags are `PR<number>-<head-SHA>` in the corresponding
`quay.io/stolostron/ocm-fleet[-server|-server-local|-web]` repository. Publication
does not block merging. Main still automatically publishes all four images for
both architectures with commit-SHA and `latest` tags, plus scheduled republishing.

[`.github/workflows/e2e-published.yml`](../../.github/workflows/e2e-published.yml)
pulls **`quay.io/stolostron/ocm-fleet:latest`** from Quay and runs a UI
**sanity** only (`chromium-sanity`: container starts, Dex login, masthead and
Clusters). It is not a re-run of the full UI suite (no Kind journey, a11y, or
other specs); `e2e.yml` covers those on this checkout. It does **not**
build or use the AIO from the current branch, PR, or commit. A failure does
**not** mean the current branch is broken. It means the **active, already
published** AIO on Quay failed basic function (will not start, or
login/console fails). That is what users get from the README `podman run`
command. Treat it as a live product incident and investigate immediately:
confirm `podman run quay.io/stolostron/ocm-fleet:latest`, check OpenShift CI
image mirror/republish jobs, and restore a working `:latest`.

Unit/component CI (`.github/workflows/test.yml`) runs
`npx nx test e2e-cli` and Playwright **component** tests. It does not
run these suites.

```
aio-image           # role: cache — build or restore this-checkout AIO tar
 ├── e2e-playwright # role: e2e — UI and CLI matrix, one runner each
 └── dev-edge-smoke # role: e2e — HTTP/2 and remote Fast Refresh in Chromium
E2E                 # required result for the image and all three suites

e2e-published      # role: published — pull quay:latest, UI sanity only
```

| Workflow            | Image under test                                      | What it runs                           | A failure means                                                      |
| ------------------- | ----------------------------------------------------- | -------------------------------------- | -------------------------------------------------------------------- |
| `e2e.yml`           | This checkout, built by Nx                            | Full UI + CLI e2e (including Kind)     | The current branch's AIO is broken                                   |
| `e2e-published.yml` | `quay.io/stolostron/ocm-fleet:latest` already on Quay | Sanity only: start, Dex login, console | The live published AIO failed basic function; users are affected now |

`e2e-published.yml` runs nightly at 03:00 UTC, 30 minutes after OpenShift CI's
first scheduled republish, and through `workflow_dispatch`. Its result is about
Quay `:latest`. Fix or republish that image when it fails.

The Playwright matrix entries and dev-edge smoke job restore the same
tree-keyed tar and run in parallel. Each job owns its own container.

`setup-e2e` is the only place that should install Node or Playwright,
load or pull the image, start user `podman.socket`, ensure the `kind`
network, and configure the inotify and keyring quotas for rootless Kind.
The `cache` role never starts OCM Fleet. For the `e2e` role, the UI and CLI
jobs use `OCM_FLEET_E2E_AIO_PREBUILT=1` and the smoke job starts the loaded
image through `ocm-fleet:dev`.
The `published` role never restores the checkout tar; it pulls the published
tag. The test job sets `OCM_FLEET_E2E_AIO_PULL=1` and runs Playwright
`chromium-sanity` only (not the full UI project). Both e2e jobs set
`LOG_LEVEL=debug` so the sandbox runner forwards it into the AIO. The CLI suite
uses the TypeScript fleetctl build; the `published` job only exercises the
published image.

The shared runner starts unique UI and CLI sandboxes and uploads Playwright
artifacts through their jobs. Do not add `podman run`, log dump, or
`podman rm` steps to the standard E2E matrix: a second AIO fights over ports
and the `kind` network alias. The separate dev-edge smoke job owns its Compose
stack and takes it down after the test.

The image cache is a **multi-image** archive. Saving without that makes the
AIO tag an alias of the server image; `setup-e2e` refuses to load that tar.
Any tracked-file change busts the key (git tree hash). Bump the key prefix
in the action only if the tar format itself changes.
