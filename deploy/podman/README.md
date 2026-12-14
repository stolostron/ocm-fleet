# Local Podman compose stack

Compose launcher for the all-in-one image (`quay.io/stolostron/ocm-fleet`)
under `deploy/podman`: podman + docker-compose via Nx (`deploy:podman:*` targets). One container runs the TLS edge, API, baked-in
UI, and peer Dex.

Packaging internals and a raw `podman run` are documented in
[deploy/aio/README.md](../aio/README.md). Both paths use the same AIO image and
the same public origin:

```text
https://ocm-fleet.localhost:8085
```

That URL redirects to `/app`. Accept the browser certificate warning (unknown
sandbox CA). Dex is same-origin under `/idp`. Port `5556` is not published.
gRPC remains on `127.0.0.1:50051` (plaintext; known gap).

## Prerequisites

- **podman** — container runtime
- **docker-compose** — `podman-compose` is not supported
- **kind** — for local cluster provisioning
- `.env` file — copy from `.env.template`

Complete the [repository setup](../../README.md#develop-in-this-repo) first.

Create the kind network once: `podman network create kind`. Linux rootless:
`systemctl --user enable --now podman.socket` and
`export PODMAN_SOCKET=$XDG_RUNTIME_DIR/podman/podman.sock`.

## Quick Start

```bash
cp .env.template .env         # leave OIDC_ISSUER_URL unset for peer Dex
npx nx run cli:build          # build TypeScript fleetctl
npx nx run deploy:podman:dev  # build AIO from source and start
```

Open https://ocm-fleet.localhost:8085 and accept the certificate
warning. Demo users (login is the email): `ops@ocm-fleet.local` /
`ocm-fleet-ops` and `dev@ocm-fleet.local` / `ocm-fleet-dev`.

If `/data` was persisted from a pre-HTTPS AIO run, the AuthMethod issuer is
still `https://127.0.0.1:5556/dex`. Reset once:

```bash
npx nx run deploy:podman:clean
npx nx run deploy:podman:dev
```

`start.mjs` copies the sandbox CA to `deploy/podman/.certs/ca.crt` for fleetctl.
Do not install that CA into the host or browser trust store.

```bash
bin/fleetctl auth setup \
  --issuer-url https://ocm-fleet.localhost:8085/idp \
  --client-id fleetctl \
  --key-enrollment-client-id resource-manager-signing \
  --oidc-ca-file deploy/podman/.certs/ca.crt \
  --scopes 'openid,profile,email,audience:server:client_id:resource-manager'
bin/fleetctl auth login
```

Point at an external issuer by setting `OIDC_ISSUER_URL` in `.env` (peer Dex
then parks). Register `https://ocm-fleet.localhost:8085`,
`/app/auth/callback`, and `/app/silent-renew.html` on that IdP.
See [external-issuer configuration](../aio/README.md#external-issuer-dex-off) for client, audience, and scope settings.

Changing `.env` and restarting does not replace a persisted AuthMethod; configuration applies only to an empty store.

## Tasks

Commands for this Podman stack use Nx `deploy:podman:*` targets.

| Task                        | Description                              |
| --------------------------- | ---------------------------------------- |
| `deploy:podman:up`          | Start the AIO stack (prebuilt image)     |
| `deploy:podman:dev`         | Build the AIO image from source, then up |
| `deploy:podman:down`        | Stop containers, preserve data           |
| `deploy:podman:clean`       | Stop + delete volumes and `.certs`       |
| `deploy:podman:rebuild`     | Stop, rebuild the AIO image, restart     |
| `image:aio`                 | Build the AIO image without restarting   |
| `deploy:podman:pull`        | Pull the latest all-in-one image         |
| `deploy:podman:logs`        | Follow logs from all containers          |
| `deploy:podman:status`      | Show running containers                  |
| `deploy:podman:clock-drift` | Check Podman machine clock drift         |

## Full Stack Dev Mode

`npx nx run deploy:podman:dev` builds the AIO image from this repo (`npx nx run image:aio`) and
starts it. After changing Go or UI sources that are baked into the image, run
`npx nx run deploy:podman:rebuild`.

### Local UI Development

Local UI development uses the dev edge described in
[docs/ui/local-development.md](../../docs/ui/local-development.md). One command
starts everything, including this stack on host port `8444` when it is not
already running:

```bash
npx nx run ocm-fleet:dev --projects plugins
```

The edge owns the public origin port `8085`, so the container is republished to
`8444`; its internal port and configuration do not change. The dev flow starts
the stack with `LOCAL_WEB=true`, so repo-root `web/` becomes the container
WebDir and the orchestrator publishes the dev plugin registry into it. An
already-running stack on `8085` is reported, never stopped automatically. To run
this stack manually on the alternate port for dev, set
`OCM_RM_SERVER_HTTP_PORT=8444` and `LOCAL_WEB=true`, for example
`OCM_RM_SERVER_HTTP_PORT=8444 LOCAL_WEB=true npx nx run deploy:podman:up`.

The dev flow copies baked assets and generates a registry in `web/`. The local
`web` dev server always serves the shell, and the container serves unselected
plugins from that mount.

## Configuration

Copy `.env.template` to `.env` and edit. Command-line variables always override
`.env`. This stack uses AIO `OIDC_*` names; the OpenShift example uses different ones —
see [deploy/aio/README.md](../aio/README.md) and
[deploy/openshift/README.md](../openshift/README.md).

Leave `OIDC_UI_SCOPE` unset. Packaging picks Dex-on vs Dex-off from whether
`OIDC_ISSUER_URL` is set. Setting the portable scope on Dex-on drops
`aud=resource-manager` from access tokens.
