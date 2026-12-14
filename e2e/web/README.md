# Web e2e tests

Playwright journeys against the packaged AIO image (HTTPS origin
`https://ocm-fleet.localhost:8085`, SPA under `/app`). How to add
UI or CLI e2e tests, and how CI runs them:
[docs/testing/end-to-end.md](../../docs/testing/end-to-end.md).

The Nx target uses the shared sandbox runner, which builds the AIO image before
startup and owns diagnostics and cleanup. CI (`e2e.yml`) sets
`OCM_FLEET_E2E_AIO_PREBUILT=1` after restoring a **this-checkout** image; a
failure there is a problem with the current branch.

`e2e-published.yml` sets `OCM_FLEET_E2E_AIO_PULL=1` and pulls
`quay.io/stolostron/ocm-fleet:latest`. That job is a **sanity** of the
**already published** Quay AIO (start, Dex login, masthead/Clusters), not a
re-run of the full UI suite and not the image from current changes. Playwright
project `chromium-sanity` only; no Kind journey. A failure does not indicate a
bug in the current branch. It indicates the live published image failed basic
function and end users are affected; investigate immediately (confirm
`podman run` of `:latest`, OpenShift CI mirror/republish, restore a working
tag). Set `OCM_FLEET_E2E_KEEP=1` to retain the sandbox after a local run.

```bash
npx nx test:e2e e2e-web
npx nx test:e2e e2e-web -- --ui
npx nx test:e2e e2e-web -- --project=chromium
OCM_FLEET_E2E_AIO_PULL=1 npx nx test:e2e e2e-web -- --project=chromium-sanity
```

The runner sets `BASE_URL` to the branded HTTPS origin. Playwright uses
`ignoreHTTPSErrors` for the sandbox private CA; do not `update-ca-trust` on
the host. CI asserts Dex port 5556 is not published.

## Dev edge smoke

`npx nx test:dev-edge e2e-web` runs one Chromium spec against the real
developer flow: Playwright starts `npx nx run ocm-fleet:dev` as its web
server (docs/ui/local-development.md covers the topology), logs in through
the bundled Dex, and proves an Overview source edit hot-applies into the live
page over the edge without a document reload — the exact reader-facing
regression this flow exists to prevent. It is not part of `test:e2e`: the
specs in `e2e/web/dev-edge/` edit UI source files, and the sandbox runner's
AIO container would collide with the dev edge on host port 8085.

Requirements mirror the dev flow: Go for the dev-edge binary and a stopped
dev edge before running (`reuseExistingServer: false` — the run must own
port 8085). CI runs it as its own job in `e2e.yml` (`dev-edge-smoke`) after
`setup-e2e` loads the checkout-built AIO image, plus `actions/setup-go` from
`deploy/aio/go.mod` and an empty `.env` for the Compose start the dev flow
uses.
