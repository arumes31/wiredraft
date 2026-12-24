<div align="center">
<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/banner-dark.svg">
  <img src=".github/assets/banner-light.svg" width="100%" alt="WireDraft: Document network devices, ports and links in one workspace.">
</picture>
</div>

<h1 align="center">
  <img src="assets/readme/hero.svg?v=2" width="100%" alt="WireDraft: design racks, cable ports, model VLANs, and document it in one browser workspace">
</h1>

<div align="center">

**Design, cable, validate, and document physical network infrastructure in one browser workspace.**

[![Core CI](https://github.com/arumes31/wiredraft/actions/workflows/quality.yml/badge.svg?branch=main)](https://github.com/arumes31/wiredraft/actions/workflows/quality.yml)
[![Lint](https://github.com/arumes31/wiredraft/actions/workflows/lint.yml/badge.svg?branch=main)](https://github.com/arumes31/wiredraft/actions/workflows/lint.yml)
[![Security](https://github.com/arumes31/wiredraft/actions/workflows/security.yml/badge.svg?branch=main)](https://github.com/arumes31/wiredraft/actions/workflows/security.yml)
[![Supply Chain](https://github.com/arumes31/wiredraft/actions/workflows/supply-chain.yml/badge.svg?branch=main)](https://github.com/arumes31/wiredraft/actions/workflows/supply-chain.yml)
[![Go version](https://img.shields.io/github/go-mod/go-version/arumes31/wiredraft?logo=go&logoColor=white)](https://go.dev/)
[![GHCR](https://img.shields.io/badge/GHCR-ghcr.io%2Farumes31%2Fwiredraft-2496ED?logo=docker&logoColor=white)](https://github.com/arumes31/wiredraft/pkgs/container/wiredraft)
[![License: MIT](https://img.shields.io/github/license/arumes31/wiredraft)](LICENSE)

[Screenshots](#screenshots) · [Stack](#technology-stack) · [Quick start](#quick-start) · [First use](#first-use) · [Features](#features) · [Workspace guide](docs/reference.md#workspace-guide) · [Architecture](docs/reference.md#architecture) · [GHCR](#run-the-ghcr-image) · [Configuration](docs/reference.md#configuration) · [Entra login](docs/reference.md#microsoft-entra-id-login) · [HTTP API](docs/reference.md#http-api) · [MCP](docs/reference.md#mcp-server-for-ai-assistants) · [Development](docs/reference.md#development) · [Contributing](#contributing)

</div>

WireDraft is a self-hosted rack, cabling, and VLAN planning application. A single Go server embeds the browser UI and API; PostgreSQL stores complete topology documents, revision metadata, users, TOTP state, recovery codes, and organization access. Uploaded field photos live in a separate private media volume and are delivered only after map-organization authorization.

![WireDraft walkthrough: sign-in, a new map, two racks filled from the hardware catalog, VLANs, a FortiGate HA cluster and Aruba VSF stack, cabling through patch panels, port VLAN configuration, and a highlighted VLAN trace](assets/readme/usage.gif)

<p align="center">
  <img src="assets/readme/workflow.svg" width="100%" alt="How WireDraft works: place hardware in racks, draw port-to-port links, model VLANs and link groups, validate VLAN mismatches, loops and spanning tree, then export PDF, HTML, workbook, SVG, PNG, or JSON">
</p>

## Screenshots

Two 12U racks, front and rear: a FortiGate 100F HA pair and an Aruba CX 6300M VSF stack in rack A01, Dell PowerEdge servers and an APC Smart-UPS in rack B01, joined through Cat6 patch panels with rear permanent links.

![Racks A01 and B01 front and rear with firewalls, stacked switches, patch panels, servers and a UPS, cabled through the patch panels](assets/readme/screenshots/rack.png)

![VLAN 20 trace highlighting the path from the core switch through both patch panels to the server NIC](assets/readme/screenshots/trace.png)

![WireDraft workspace showing the topology navigator with the rack, its devices and VLANs, the rack elevations, and the minimap](assets/readme/screenshots/workspace.png)

| VLAN matrix | Hardware catalog |
| --- | --- |
| ![VLAN matrix dialog listing native, management, servers, and users VLANs with a form to add a network](assets/readme/screenshots/vlan-matrix.png) | ![Install device dialog placing a FortiGate 100F from the offline hardware catalog at rack unit 12](assets/readme/screenshots/hardware-catalog.png) |

## Technology stack

| Layer | Technology |
| --- | --- |
| Server | Go 1.27.5, standard-library `net/http` router, one static binary (`CGO_ENABLED=0`) |
| Persistence | PostgreSQL 14+ (17 in the Compose files) through `pgx` v5; embedded `golang-migrate` migrations |
| Authentication | Argon2id passwords, TOTP (`pquerna/otp`), AES-256-GCM sealed TOTP secrets, optional Microsoft Entra ID via `go-oidc` and OAuth 2 with PKCE |
| Frontend | Native ES modules, Canvas 2D and SVG, no framework and no CDN; embedded with `go:embed`, minified by `esbuild` at release time |
| Live updates and automation | Server-Sent Events per map; built-in MCP server (Streamable HTTP) |
| Tests | `go test` with race and fuzz runs, Node.js 24 test runner with `c8`, Playwright (Chromium, Firefox, WebKit) with axe-core |
| Delivery | `scratch` container image for amd64 and arm64 on GHCR, Docker Compose, SBOM and signed provenance |

## How it works

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/how-it-works-dark.svg">
  <img src=".github/assets/how-it-works-light.svg" width="100%" alt="WireDraft: Add devices, Connect ports, Inspect the map">
</picture>

## Quick start

The included Compose stack builds WireDraft locally, starts PostgreSQL, applies the initial schema to a new database, and retains data in host directories under `data/`.

### Requirements

- Docker Engine with Docker Compose v2
- Git

### Start the stack

```sh
git clone https://github.com/arumes31/wiredraft.git
cd wiredraft
cp .env.example .env
```

Open `.env` and set `POSTGRES_PASSWORD` and `WIREDRAFT_ADMIN_PASSWORD`; both are empty in the example, and the stack refuses to start until they are set. The administrator password must contain at least 12 characters. Then start the services:

```sh
mkdir -p data/postgres data/media
# Linux only: the application container runs as UID/GID 10001.
sudo chown -R 10001:10001 data/media
docker compose up --build -d
docker compose ps
```

Open <http://localhost:8080>. Session cookies are HTTPS-only by default; browsers accept them on `localhost`, but to sign in over plain HTTP from another host set `WIREDRAFT_BIND_ADDRESS=0.0.0.0` and `WIREDRAFT_COOKIE_SECURE=false` in `.env` (evaluation only). The port is published on `127.0.0.1` by default. View logs or stop the stack with:

```sh
docker compose logs -f wiredraft
docker compose down
```

`docker compose down`, including `docker compose down -v`, keeps the database and uploaded photos in the host directories `data/postgres` and `data/media`. Remove those directories only after making a backup.

> On PowerShell, use `Copy-Item .env.example .env` instead of `cp`.

## First use

1. Sign in with `WIREDRAFT_ADMIN_USER` and `WIREDRAFT_ADMIN_PASSWORD` from `.env`.
2. On the first administrator login, scan the QR code with a TOTP authenticator and enter its current six-digit code. If `WIREDRAFT_ADMIN_TOTP_SECRET` is already set, enrollment is skipped.
3. Download or copy the one-use recovery codes. They are displayed only when TOTP enrollment completes.
4. Open the demonstration map in the protected `Default` organization. Use **Identity Control > Organizations** to add organizations before assigning users or creating maps for them.
5. Choose **All unlocked** beside the canvas tools to add racks and devices or edit their settings. Choose **Cabling unlocked** to create, reconnect, configure, group, or delete connections while equipment stays fixed.

To create your own map, select **+** beside **Active map**, enter its name, organization, and location, then choose **Blank workspace** or **Starter topology**. Use the adjacent pencil button to edit the active map's metadata later.

Maps open in **Read only**, which still permits navigation, selection, inspection, and export. Either unlocked mode returns to Read only after 15 minutes without a completed edit; panning, zooming, inspecting, and unapplied form input do not reset the timer. Switching maps or reloading also relocks the editor. Completed changes remain intact, and an open form keeps its unapplied draft so you can explicitly unlock and continue.

Unsaved map changes are protected when switching maps, changing organization, importing a backup, opening administration, or signing out: choose **Save and leave**, **Discard changes**, or **Stay here**. Reloading or closing a tab with unsaved work triggers the browser's warning. The save menu shows persistent failures, a retry action, and the last successful save time.

Completed local edits also receive a recovery snapshot in this tab's session storage, scoped to the signed-in account. If a server update replaces those edits, or you reload before saving, the save menu shows **Recovery**. Download the recovery JSON, create a blank map, and import the file there; importing replaces the selected map. Recovery copies are retained until explicitly discarded or the tab is closed. If browser storage is unavailable or full, the menu explains that recovery is only available in memory and offers a download. These snapshots contain topology data and attachment metadata, not photo bytes or unapplied form input.

Accounts are global: a user may be granted one, several, or all organizations. The organization selector in Identity Control changes the current map view; administrators always retain access to every organization. Every map belongs to one registered organization, and `Default` cannot be renamed or deleted.

Open **Identity Control > Administration** for the dedicated user and organization management area. Search or filter the Users directory, then choose **Manage** to edit access or sign-in settings. **Add user** shows only the fields needed for local/TOTP or Microsoft Entra accounts. The Organizations directory links to everyone with effective access, including administrators and global grants. Use **Back to workspace** to return to the remembered map.

Guest access is disabled by default. Set `WIREDRAFT_GUEST_ENABLED=true` before startup to let anonymous visitors open the shared Guest workspace with read/write access; existing Guest maps are kept while it is disabled. Guests can view photos but cannot upload them. Guest sessions are limited to 10 new sessions per client address every 5 minutes, four times that many live sessions per client address, and 1024 live sessions in total (`WIREDRAFT_GUEST_SESSIONS_PER_CLIENT`, `WIREDRAFT_GUEST_SESSION_LIMIT`).

## Run the GHCR image

Images are published for `linux/amd64` and `linux/arm64`:

```sh
docker pull ghcr.io/arumes31/wiredraft:latest
```

Available tags include `latest`, `main`, `sha-<commit>`, `v<version>`, `<version>`, and `<major>.<minor>` according to the triggering branch or release tag. Use a version or digest instead of `latest` for repeatable production deployments.

The repository includes a standalone [GHCR Compose stack](docker-compose.ghcr.yml) with both the application and PostgreSQL. WireDraft embeds and applies pending schema migrations before serving requests, keeps the database and protected media in separate host directories, waits for database readiness, and runs with a read-only root filesystem and dropped Linux capabilities. The accompanying [.env.example](.env.example) lists every setting accepted by this stack with runnable defaults; the two passwords are left empty and must be set.

Start from a WireDraft checkout and create the environment file:

```sh
cp .env.example .env
```

Set `POSTGRES_PASSWORD` and `WIREDRAFT_ADMIN_PASSWORD` in `.env`. To pin the app image, also set `WIREDRAFT_IMAGE` **before** pulling or starting Compose. Use the full digest you verified in [GitHub Container Registry](https://github.com/arumes31/wiredraft/pkgs/container/wiredraft):

```dotenv
WIREDRAFT_IMAGE=ghcr.io/arumes31/wiredraft@sha256:<digest>
```

Replace `<digest>` with the verified value. If you leave `WIREDRAFT_IMAGE` unset, Compose uses the moving `:latest` reference.

```sh
mkdir -p data/postgres data/media
# Linux only: the application container runs as UID/GID 10001.
sudo chown -R 10001:10001 data/media
docker compose -f docker-compose.ghcr.yml pull
docker compose -f docker-compose.ghcr.yml up -d
```

Compose-specific settings are separate from the application configuration below:

| Environment variable | Default | Description |
| --- | --- | --- |
| `COMPOSE_PROJECT_NAME` | `wiredraft` | Compose project and generated resource-name prefix |
| `WIREDRAFT_IMAGE` | `ghcr.io/arumes31/wiredraft:latest` | Application image tag or digest |
| `POSTGRES_IMAGE` | pinned PostgreSQL 17 Alpine digest | PostgreSQL image tag or digest |
| `WIREDRAFT_BIND_ADDRESS` | `127.0.0.1` | Host address that publishes the web port. WireDraft serves plain HTTP, so keep the loopback default behind a TLS reverse proxy on the host; set `0.0.0.0` only when another trusted host terminates TLS |
| `WIREDRAFT_PUBLISHED_PORT` | `8080` | Host-side web port |
| `POSTGRES_DB` | `wiredraft` | Database initialized in a new PostgreSQL data directory |
| `POSTGRES_USER` | `wiredraft` | Database owner initialized in a new PostgreSQL data directory |
| `POSTGRES_PASSWORD` | required | Password for the bundled PostgreSQL container; replace the placeholder before startup |

The app connection defaults (`PGDATABASE`, `PGUSER`, and `PGPASSWORD`) must match the bundled PostgreSQL settings. `PGPASSWORD` may be left empty in `.env` to reuse `POSTGRES_PASSWORD`. For an external database, set `DATABASE_URL` or the five `PG*` connection variables; the included PostgreSQL service will still start unless you remove it from the copied deployment file. The configured database role must own the application schema or otherwise be allowed to apply its versioned DDL migrations.

`PORT` is the container-side listen port while `WIREDRAFT_PUBLISHED_PORT` is the host-side port. If `PORT` changes, update `HEALTHCHECK_URL` to the same container port. `WIREDRAFT_MEDIA_DIR` must be an absolute in-container path in this Compose deployment; the protected `data/media` host directory is mounted at that path automatically.

The published runtime image is `FROM scratch`, contains only the statically linked server, runs as numeric user `10001`, and has no shell or package manager. Its built-in `-healthcheck` command probes `/api/v1/health` without adding a second binary.

## Features

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/features-dark.svg">
  <img src=".github/assets/features-light.svg" width="100%" alt="WireDraft: Topology maps, Device inventory, Port links, Shared workspace, Import and export, Network analysis">
</picture>

- Build a network map and organize devices, ports and links in a shared workspace.
- Inspect physical and logical topology using the tools in the [workspace guide](docs/reference.md#workspace-guide).
- Keep configuration, backups and recovery separate from the editor: see [operations and architecture](docs/reference.md#architecture).

## Operator and developer reference

Read [configuration, Entra ID, HTTP API, MCP and development](docs/reference.md#configuration) in the full reference.

## Documentation

- [Hardware faceplates](FACEPLATES.md): evidence and fidelity rules, inventory compatibility, and geometry audits (`npm run audit:faceplates`).
- [Contributing](CONTRIBUTING.md): development conventions and the complete local CI workflow.
- [Security](SECURITY.md): private vulnerability reporting, supported deployment practices, and access audit events.
- [Example configuration](.env.example): deployment environment variables; the two passwords are left empty.

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md) before opening a pull request. Keep changes focused, add tests for behavioral changes, and call out persistence or API compatibility effects.

Security issues should be reported privately as described in [SECURITY.md](SECURITY.md).

## License

WireDraft is available under the [MIT License](LICENSE).
