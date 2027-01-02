# WP Lighthouse

Self-hosted central management for WordPress sites: inventory, updates, a private plugin repository, security checks, backups and backend access – without additional open ports on the sites.

**Manual:** [yodaturtle.github.io/wp-lighthouse-docs](https://yodaturtle.github.io/wp-lighthouse-docs/) · **Image:** `ghcr.io/yodaturtle/wp-lighthouse`

> **Built with AI.** This software was developed with the help of AI. It is tested automatically but has not been audited independently. Review it yourself before productive use and only run it with backups. The application logo (the lighthouse on the blue tile) is AI-generated as well.

## Components

| Part | Folder | Description |
|---|---|---|
| **WP Lighthouse** | `cmd/`, `internal/`, `web/` | The central application: Go, one binary with an embedded interface (Svelte), SQLite. Runs as a container. |
| **WP Lighthouse Connector** | `plugins/lighthouse-connector/` | WordPress plugin on every managed site. Accepts only signed commands of the paired instance. |
| **WP Lighthouse Restore** | `plugins/lighthouse-restore/` | WordPress plugin that restores a backup onto a site without Lighthouse. |
| **Gateway** | command `lighthouse gateway` | Optional relay for sites the instance cannot reach directly. |

Lighthouse delivers both plugins itself in the matching version; they do not have to be obtained separately.

## Features

- **Sites and groups:** pairing with a one-time pairing package and fingerprint, modules per site (also for several sites at once), site groups with their own permissions
- **Inventory and updates:** WordPress, plugins, themes and translations; selection before installing, schedules per group, channels “Testing” and “Stable”, self-check of the site with automatic rollback
- **Own repository:** upload plugins and themes as ZIP, version, release and distribute them, with their updates also in the lists of WordPress; bundles, search in WordPress.org, external sources by address
- **Remote management:** content, comments, media, menus, users, roles, settings of WordPress and of prepared plugins, files of the site, sign-in to the backend with the own account
- **Security:** hardening checks, protection switches, security headers, file check, vulnerability advisories (CERT-Bund, WPVulnerability); each switchable per instance, site group and site
- **Backups:** incremental – only changed files and tables travel, every content is stored once, every backup is complete on its own; downloaded as ordinary ZIP archives; per site with schedule, encryption and regular checks; optionally on external storages (WebDAV/Nextcloud, SFTP, S3, Google Drive, Dropbox, OneDrive/SharePoint, a gateway) – central or per site group; restore, staging copy with transfer back to the site, move to another address
- **Monitoring:** availability, certificates, notifications in the interface and by email (SMTP, Microsoft 365), an overview every account arranges itself with key figures and charts
- **Activity log:** who did what on the sites – sign-ins, content, media, users, settings, plugins and themes –, the changed text on request, rules for notifications (at once or as a daily summary), CSV export
- **Sign-in:** local accounts with passkeys and second factor (optionally required), OpenID Connect (generic, Keycloak, Microsoft Entra ID)
- **Several instances:** instances can be coupled in one direction (use the sites and the repository of another instance); a site can belong to several instances
- **Privacy:** privacy report with retention periods, also for the plugins of the sites; per site a complete report of WordPress, all plugins and themes with their makers, the settings that matter and the reports of the plugins; export as PDF and Markdown
- **Languages:** English and German; the language of the instance is chosen at setup, every account can set another one for itself. The plugins follow the language of the WordPress site
- Light and dark mode

## Security model in brief

Lighthouse is a full remote administration: whoever may install plugins can run code on a site. A compromised instance affects all paired sites. It therefore belongs behind TLS, a strong sign-in with a second factor and, where possible, in a network with restricted access.

- Every command to a site is signed with the key of the instance (Ed25519), bound to the site, valid for a short time and usable only once. Packages from the repository are signed.
- A site has no access to the management. A site that was taken over can forge details about itself, but can neither create commands nor reach other sites.
- The connector uses neither application passwords nor XML-RPC. Nobody can sign in with its technical user.
- The key of the instance is kept apart from the database. Setup creates an emergency key that does not stay on the server.
- Credentials for connections are stored encrypted in the database.

Please report vulnerabilities confidentially: see [SECURITY.md](SECURITY.md).

## Requirements

- Docker with Compose; ready images for amd64, arm64 and armv7, or a build from the source code
- A reverse proxy with TLS in front of Lighthouse
- WordPress sites from version 6.2 with PHP 7.3 or later for the connector

## Installation

Take [`compose.example.yml`](compose.example.yml), adjust it and start:

```bash
docker compose -f compose.example.yml pull
docker compose -f compose.example.yml up -d
```

The image `ghcr.io/yodaturtle/wp-lighthouse` has the tags `latest`, `1` (all 1.x releases), `1.0` and the exact version such as `1.0.1`. Every image of a release is rebuilt once a week with the current base packages. To build it yourself, clone the repository and replace `image:` with `build: .`.

The example [`compose.example.yml`](compose.example.yml) creates two volumes (data and keys) and publishes Lighthouse on `127.0.0.1:8080` only. The reverse proxy forwards the public address (HTTPS) there; its address belongs in `LIGHTHOUSE_TRUSTED_PROXIES`.

Reachable from outside must be:

- for the sites: `/connector/`
- for coupled instances: `/api/remote/`
- for the identity provider (only with OpenID Connect): `/auth/oidc/`

## Initial setup

1. Open the public address in the browser. Setup asks for the language and the public address of the instance and creates the first administrator. Until it is completed, anyone who reaches the address can carry it out – so set it up right after the first start or restrict access at the reverse proxy until then.
2. Download the **emergency key** and keep it apart from the server. Only with it can sites be switched to a new instance key after the key directory was lost.
3. Setup is locked afterwards. If Lighthouse starts with an existing key directory and an empty database, setup can only be completed with the emergency key.

Connecting a site: create a site in Lighthouse under **Sites**, download the connector and install it in WordPress, then paste the pairing package in the connector and compare the fingerprint.

## Configuration

Almost everything is set in the interface (name, language, sign-in, permissions, groups, email, schedules, retention). Only details of the infrastructure come from the environment:

| Variable | Default | Meaning |
|---|---|---|
| `LIGHTHOUSE_LISTEN` | `:8080` | Address the service listens on |
| `LIGHTHOUSE_DATA_DIR` | `/data` | Database, packages and backups |
| `LIGHTHOUSE_KEY_DIR` | `<data directory>/keys` | Key files; mount apart from the data directory, writable for UID 10001 |
| `LIGHTHOUSE_TRUSTED_PROXIES` | empty | Addresses or networks of the reverse proxy (comma-separated) whose `X-Forwarded-For` is trusted |
| `LIGHTHOUSE_LOGIN_LOG` | off | `1` writes sign-in events to `<data directory>/login.log`, an absolute path to that file (can be evaluated with fail2ban) |
| `LIGHTHOUSE_RESET_TOTP` | off | `1` removes the second factor of local accounts at start; remove it again afterwards |
| `LIGHTHOUSE_SOURCES_ALLOW_PRIVATE` | off | `1` allows plugin sources (“Add from address”) in private networks (10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, 100.64.0.0/10, fc00::/7) |
| `LIGHTHOUSE_ALLOW_INSECURE` | off | `1` allows http instead of https; for development and tests only |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `TZ` | UTC | Time zone for schedules, e.g. `Europe/Berlin` |

Secrets can be entered in the interface or given from outside: `LIGHTHOUSE_OIDC_CLIENT_SECRET`, `LIGHTHOUSE_SMTP_PASSWORD`, `LIGHTHOUSE_M365_CLIENT_SECRET`, `LIGHTHOUSE_MSA_CLIENT_SECRET`. Each also exists with the suffix `_FILE` for a file holding the value (e.g. a Docker secret). A value given from outside takes precedence and locks the field in the interface.

### Gateway (optional)

If the instance cannot reach a site directly, a gateway elsewhere in the network relays. It uses the same image with the command `gateway`, see [`compose.gateway.example.yml`](compose.gateway.example.yml): `LIGHTHOUSE_GATEWAY_TOKEN` or `LIGHTHOUSE_GATEWAY_TOKEN_FILE` (from Lighthouse under Settings → Connections → Gateways) is all it needs. Lighthouse hands it the list of allowed targets: the assigned sites and further addresses entered there. The gateway never relays to its own machine and not to internal addresses. `LIGHTHOUSE_GATEWAY_ALLOW` (hosts or endings like `.example.org`) is an optional fixed limit; an internal address has to be named there. With `LIGHTHOUSE_GATEWAY_STORAGE` (a folder, for instance a mounted NAS share) the gateway also keeps backups for Lighthouse, as a storage of kind “Gateway”.

## Operation

- **Back up:** the data volume (`/data`) and the key directory (`/keys`), plus the emergency key in another place.
- **Update:** `docker compose pull` and `docker compose up -d` (or, when built yourself, fetch the new state, rebuild and restart). The database is adjusted at start.
- **Health:** `GET /healthz`; the container comes with a health check.

## Development

```bash
(cd web && npm ci && npm run build)   # build the interface
go build ./cmd/lighthouse             # build the server (Go 1.26)
go test ./...                         # tests
```

The texts of the interface are kept per language in `internal/lang/` (`de.json`, `en.json`; a test keeps both congruent), those of the plugins in their folder `languages/` (English source texts, German translation included).

## Licence

Copyright (C) 2026 Nassi

WP Lighthouse, WP Lighthouse Connector and WP Lighthouse Restore are licensed under the [GNU General Public License, version 3 or later](LICENSE) (`GPL-3.0-or-later`). The software is provided without any warranty.

Notes on third-party components shipped with it are in [THIRD_PARTY_LICENSES](THIRD_PARTY_LICENSES).

WordPress is a trademark of the WordPress Foundation. This project is not affiliated with the WordPress Foundation or with Google Lighthouse.
