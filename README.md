<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/banner-dark.svg">
  <img src=".github/assets/banner-light.svg" width="100%" alt="WireDraft. Plan racks, cable ports, trace VLANs.">
</picture>

# WireDraft

**Self-hosted rack, cabling, and VLAN planning in your browser.**

[Quick start](#quick-start) · [Installation](#installation) · [Reference](docs/reference.md) · [Report a bug](https://github.com/arumes31/wiredraft/issues/new/choose)

[![Go version][go-badge]][go-link] [![CI][ci-badge]][ci-link] [![License][license-badge]][license-link] [![GHCR][ghcr-badge]][ghcr-link] [![Stars][stars-badge]][stars-link]

<picture>
  <source media="(prefers-reduced-motion: reduce)" srcset="assets/readme/screenshots/trace.png">
  <img src=".github/assets/demo.webp" width="100%" alt="Cables are drawn between firewalls, switches, a patch panel, and servers. Then WireDraft traces VLAN 20 from a switch port to a server port.">
</picture>

[Watch the full walkthrough](assets/readme/usage.gif) (61 seconds, 32 MB GIF)

</div>

<details>
<summary>Table of contents</summary>

- [Features](#features)
- [How it works](#how-it-works)
- [Quick start](#quick-start)
- [Installation](#installation)
- [Configuration](#configuration)
- [Documentation](#documentation)
- [Contributing](#contributing)
- [Support](#support)
- [Star history](#star-history)
- [License](#license)

</details>

## Features

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/features-dark.svg">
  <img src=".github/assets/features-light.svg" width="100%" alt="Rack planning with front and rear views. Port-level cabling through patch panels. VLANs on access and trunk ports. Validation of VLAN mismatches, loops, and spanning tree. Path tracing from port to port. Export to PDF, HTML, SVG, PNG, workbook, and JSON.">
</picture>

| Racks, front and rear | VLAN trace |
| --- | --- |
| ![Two racks with firewalls, stacked switches, patch panels, servers, and a UPS, cabled through the patch panels](assets/readme/screenshots/rack.png) | ![VLAN 20 highlighted from the core switch through both patch panels to the server](assets/readme/screenshots/trace.png) |
| **Workspace** | **Hardware catalog** |
| ![Topology navigator, rack elevations, and minimap](assets/readme/screenshots/workspace.png) | ![Dialog that places a FortiGate 100F from the offline catalog at a rack unit](assets/readme/screenshots/hardware-catalog.png) |
| **VLAN matrix** | **Also included** |
| ![List of native, management, servers, and users VLANs with a form to add a network](assets/readme/screenshots/vlan-matrix.png) | Undo and redo, live updates between editors, comments, field photos, read-only share links, organizations, TOTP, Microsoft Entra ID login, an HTTP API, and an MCP server for AI assistants |

## How it works

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/how-it-works-dark.svg">
  <img src=".github/assets/how-it-works-light.svg" width="100%" alt="Four steps: place hardware in racks, cable the ports, validate VLANs and loops, export the documentation.">
</picture>

You place devices from the offline hardware catalog in racks and connect their ports. The Go server checks each change and stores the map in PostgreSQL. You trace a path in the browser or export the map as documentation.

## Quick start

You need Git and Docker with Compose v2.

```sh
git clone https://github.com/arumes31/wiredraft.git && cd wiredraft
```

```sh
test -e .env || printf 'POSTGRES_PASSWORD=%s\nWIREDRAFT_ADMIN_PASSWORD=%s\n' "$(openssl rand -hex 24)" "$(openssl rand -hex 12)" > .env
```

```sh
mkdir -p data/postgres data/media && sudo chown 10001:10001 data/media && docker compose -f docker-compose.ghcr.yml up -d
```

On macOS and Windows, leave out the `sudo chown` part. On Windows, run the commands in Git Bash.

Open <http://localhost:8080>. Sign in as `admin` with the `WIREDRAFT_ADMIN_PASSWORD` value from `.env`, then scan the QR code with an authenticator app. The [first use guide](docs/reference.md#first-use) explains the next steps.

## Installation

<details open>
<summary><strong>Docker (GHCR image)</strong></summary>

The [quick start](#quick-start) runs [docker-compose.ghcr.yml](docker-compose.ghcr.yml) with the published image and PostgreSQL 17. To change other settings, copy the lines you need from [.env.example](.env.example) into `.env`.

**Without Compose**

```sh
DB_PASSWORD="$(openssl rand -hex 24)" ADMIN_PASSWORD="$(openssl rand -hex 12)"
docker network create wiredraft
docker run -d --name wiredraft-db --network wiredraft --restart unless-stopped \
  -e POSTGRES_USER=wiredraft -e POSTGRES_PASSWORD="$DB_PASSWORD" \
  -v wiredraft-db:/var/lib/postgresql/data postgres:17-alpine
docker run -d --name wiredraft --network wiredraft --restart unless-stopped \
  --read-only --cap-drop ALL --security-opt no-new-privileges -p 127.0.0.1:8080:8080 \
  -e PGHOST=wiredraft-db -e PGUSER=wiredraft -e PGPASSWORD="$DB_PASSWORD" \
  -e WIREDRAFT_ADMIN_PASSWORD="$ADMIN_PASSWORD" -e WIREDRAFT_MEDIA_DIR=/media \
  -v wiredraft-media:/media ghcr.io/arumes31/wiredraft:latest
echo "Sign in as admin with $ADMIN_PASSWORD"
```

The application container restarts until PostgreSQL accepts connections. In Git Bash on Windows, run `export MSYS_NO_PATHCONV=1` first.

**Image tags**

| Tag | Points to |
| --- | --- |
| `latest`, `edge`, `main` | Newest commit on `main` |
| `sha-<commit>` | One commit on `main` |
| `v<version>`, `<version>` | One release |
| `<major>.<minor>` | Newest patch release of that minor version |

Each image supports `linux/amd64` and `linux/arm64`. For production, set `WIREDRAFT_IMAGE` in `.env` to a release tag, a `sha-` tag, or a digest.

**Update**

[Back up the database and the photos](docs/reference.md#persistent-data) first. The new version applies its database migrations when it starts.

```sh
docker compose -f docker-compose.ghcr.yml pull && docker compose -f docker-compose.ghcr.yml up -d
```

**Troubleshooting**

| Problem | Solution |
| --- | --- |
| Compose reports `set POSTGRES_PASSWORD in .env` | Set `POSTGRES_PASSWORD` and `WIREDRAFT_ADMIN_PASSWORD` in `.env`. |
| `password must be at least 12 characters` | Use a longer `WIREDRAFT_ADMIN_PASSWORD`. |
| Photo uploads fail on Linux | Run `sudo chown -R 10001:10001 data/media`. |
| Sign-in fails from another computer | Put WireDraft behind HTTPS. For a test only, set `WIREDRAFT_COOKIE_SECURE=false`. |
| You lost the administrator password | Change `WIREDRAFT_ADMIN_PASSWORD` in `.env` and start the stack again. |
| Port 8080 is in use | Set `WIREDRAFT_PUBLISHED_PORT` in `.env`. |
| Something else | Read `docker compose -f docker-compose.ghcr.yml logs wiredraft`. |

</details>

<details>
<summary><strong>Build from source with Docker</strong></summary>

Follow the quick start, but start the default Compose file. It builds the image from your checkout.

```sh
docker compose up --build -d
```

</details>

<details>
<summary><strong>Build a binary</strong></summary>

You need Go 1.27.5 or later and PostgreSQL 14 or later.

```sh
make build
export PGHOST=127.0.0.1 PGDATABASE=wiredraft PGUSER=wiredraft PGPASSWORD='<database password>'
export WIREDRAFT_ADMIN_PASSWORD='<at least 12 characters>'
./wiredraft
```

The [development guide](docs/reference.md#development) covers PowerShell, tests, and the project layout.

</details>

## Configuration

WireDraft reads environment variables. Compose reads them from `.env`.

| Variable | Default | Required | Description |
| --- | --- | --- | --- |
| `POSTGRES_PASSWORD` | none | Yes | Password of the bundled PostgreSQL |
| `WIREDRAFT_ADMIN_PASSWORD` | none | Yes | Administrator password, at least 12 characters |
| `WIREDRAFT_ADMIN_USER` | `admin` | No | Administrator name |
| `WIREDRAFT_IMAGE` | `ghcr.io/arumes31/wiredraft:latest` | No | Image tag or digest |
| `WIREDRAFT_BIND_ADDRESS` | `127.0.0.1` | No | Host address that publishes the web port |
| `WIREDRAFT_PUBLISHED_PORT` | `8080` | No | Host port |
| `WIREDRAFT_COOKIE_SECURE` | `true` | No | Sends the session cookie over HTTPS only |
| `WIREDRAFT_TRUSTED_PROXIES` | empty | Behind a proxy | Addresses of your reverse proxies |
| `WIREDRAFT_GUEST_ENABLED` | `false` | No | Lets anonymous visitors edit the Guest maps |
| `WIREDRAFT_AUTH_SECRET_KEY_FILE` | empty | No | Key file that encrypts TOTP secrets outside the database |
| `WIREDRAFT_ENTRA_ENABLED` | `false` | No | Turns on Microsoft Entra ID login |
| `DATABASE_URL` | empty | No | External PostgreSQL instead of the `PG*` variables |

The reference lists [all variables and flags](docs/reference.md#configuration). Read the [production checklist](docs/reference.md#production-checklist) before you publish WireDraft on a network.

## Documentation

- [Reference](docs/reference.md): [workspace guide](docs/reference.md#workspace-guide), [architecture](docs/reference.md#architecture), [Entra ID login](docs/reference.md#microsoft-entra-id-login), [HTTP API](docs/reference.md#http-api), [MCP server](docs/reference.md#mcp-server-for-ai-assistants), and [development](docs/reference.md#development)
- [Hardware faceplates](FACEPLATES.md): sources and accuracy of the hardware panels
- [README visuals](.github/assets/README.md): how to regenerate the images on this page

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md) and the [code of conduct](CODE_OF_CONDUCT.md) before you open a pull request. New here? Look for a [good first issue][good-first-issue].

<a href="https://github.com/arumes31/wiredraft/graphs/contributors"><img src="https://contrib.rocks/image?repo=arumes31/wiredraft" alt="WireDraft contributors"></a>

## Support

Ask questions and report bugs in [GitHub issues](https://github.com/arumes31/wiredraft/issues). Report security problems privately as described in [SECURITY.md](SECURITY.md).

## Star history

<a href="https://www.star-history.com/#arumes31/wiredraft&Date">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=arumes31/wiredraft&type=Date&theme=dark">
    <img src="https://api.star-history.com/svg?repos=arumes31/wiredraft&type=Date" width="100%" alt="Chart of GitHub stars over time">
  </picture>
</a>

## License

WireDraft uses the [MIT License](LICENSE).

[go-badge]: https://img.shields.io/github/go-mod/go-version/arumes31/wiredraft?style=flat-square&labelColor=black&logo=go&logoColor=white
[go-link]: go.mod
[ci-badge]: https://img.shields.io/github/actions/workflow/status/arumes31/wiredraft/quality.yml?branch=main&style=flat-square&labelColor=black&label=CI
[ci-link]: https://github.com/arumes31/wiredraft/actions/workflows/quality.yml
[license-badge]: https://img.shields.io/github/license/arumes31/wiredraft?style=flat-square&labelColor=black
[license-link]: LICENSE
[ghcr-badge]: https://img.shields.io/badge/GHCR-amd64%20%7C%20arm64-2496ED?style=flat-square&labelColor=black&logo=docker&logoColor=white
[ghcr-link]: https://github.com/arumes31/wiredraft/pkgs/container/wiredraft
[stars-badge]: https://img.shields.io/github/stars/arumes31/wiredraft?style=flat-square&labelColor=black&logo=github
[stars-link]: https://github.com/arumes31/wiredraft/stargazers
[good-first-issue]: https://github.com/arumes31/wiredraft/issues?q=is%3Aissue+is%3Aopen+label%3A%22good+first+issue%22
