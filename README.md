# Cairnbin

[![CI](https://github.com/apimgr/cairnbin/actions/workflows/ci.yml/badge.svg)](https://github.com/apimgr/cairnbin/actions/workflows/ci.yml)
[![Documentation](https://readthedocs.org/projects/apimgr-cairnbin/badge/?version=latest)](https://apimgr-cairnbin.readthedocs.io/en/latest/)
[![Release](https://img.shields.io/github/v/release/apimgr/cairnbin)](https://github.com/apimgr/cairnbin/releases)
[![License](https://img.shields.io/badge/license-MIT%20source%20%7C%20GPL--3.0%20binaries-blue.svg)](LICENSE.md)

## About

A full-stack Go application for creating and sharing text snippets anonymously. It
provides selected compatible routes for pastebin.com, microbin, lenpaste, stikked,
hastebin/haste-server, dpaste, 0x0.st, sprunge.us, ix.io, and termbin/fiche; this is not
full API parity. See the compatibility documentation for the supported route subset. It
runs as a self-contained static binary with local SQLite by default or an optional
remote libSQL/Turso, PostgreSQL, MySQL/MariaDB, or MSSQL database.

## Official Site

**[https://pste.us](https://pste.us)** — the official public instance. The CLI client
uses it as the default server; use `--server <url>` to target your own instance.

## Features

- Anonymous paste creation via web form, JSON API, raw body, or multipart file upload
- Upload detection recognizes common image, text, Markdown, archive, and office formats (including DOC/DOCX); raster images and sanitized Markdown preview in the browser, while unsupported documents remain downloadable
- Audio and video render as browser media; active formats such as SVG and HTML are served as downloads
- Server-side syntax highlighting via Chroma (no client-side JS required)
- Language auto-detection from file extension on upload
- Expiry options: `1h`, `1d`, `1w`, `1m`, `3m`, `6m`, `1y`, `18m`, `2y`, `never`, or custom seconds
- Burn after N reads — paste deleted once view count reaches threshold
- Public and unlisted visibility, with a persistent per-owner default managed in Preferences
- Link pastes — auto-detected when content is exactly one `http://`/`https://` URL and nothing else; visiting `/pastes/{id}` 302-redirects to the target (`/pastes/{id}/raw` returns the target URL as text instead)
- Owner token — cryptographically random `own_...` value issued with a new owner and returned as `owner_token`, required to delete a paste, and viewable masked by default in `/server/preferences/tokens`
- Manage all non-expired owner pastes from the Recent Pastes page, including unlisted pastes, with search, filtering, sorting, pagination, view, and delete confirmation
- Raw paste view at `/pastes/{id}/raw` and `/{id}/raw`; compatibility clients use `/raw/{id}` with matching file suffixes for common text, source, JSON, image, and binary formats; active content is never executed
- Download at `/dl/{id}`
- Embedded view at `/emb/{id}` (iframe-embeddable)
- QR code at `/qr/{id}`
- View count tracking
- Automatic background cleanup of expired and burned pastes
- Full web frontend (server-side Go templates, dark/light/auto theme, installable PWA with offline recovery at the root or under a mounted base path, user-controlled updates, mobile-first)
- Cookie-based preferences with inline export/import, consent controls, and local reset at `/server/preferences`; owner-token management at `/server/preferences/tokens`
- Server pages: `/server/about`, `/server/contact`, `/server/dpo`, `/server/help`, `/server/help/mcp`, `/server/healthz`, `/server/privacy`, `/server/security`, `/server/security/policy`, `/server/security/thanks`, `/server/security/report/{tracking_id}`, `/server/terms`
- Coordinated security reports can be triaged with authenticated maintenance commands; status and CVE notices use the researcher's submitted PGP key when provided.
- Machine-readable server API includes contact-form metadata and submissions plus a side-effect-free Bearer token check at `/api/v1/server/auth/check`
- Always-on `/sitemap.xml`, Atom `/feed.xml`, and RSS `/rss.xml` discovery endpoints for public pages and recent public pastes
- CLI client (`cairnbin-cli`)
- OpenAPI/Swagger docs at `/api/v1/server/swagger`
- Read-only GraphQL queries at `/api/v1/server/graphql` and `/api/graphql` (GraphiQL UI at `/server/docs/graphql`)
- MCP endpoint at `/api/v1/server/mcp` (aliases `/api/mcp`, `/mcp`) so AI clients can use the API as tools with the same Bearer tokens
- Selected compatible routes for pastebin.com, microbin, lenpaste, stikked, hastebin/haste-server, dpaste, the curl-upload family (sprunge/0x0/ix.io), and termbin/fiche (raw TCP on port 9999, enabled by default); see the compatibility inventory for the supported subset
- Built-in scheduler for expiry cleanup, backups, database health probes, low-disk alerts, security-database updates, and self-update checks (no external cron)
- Backup and restore with optional AES-256-GCM encryption (Argon2id key derivation)
- Self-update with SHA-256 verification, privileged staging, and startup-readiness rollback (stable/beta/devel channels)
- Internal Prometheus exposition, Grafana dashboard JSON, and read-only Loki delivery status at `/server/metrics`; the `/metrics[/{service}]` root aliases are gated by `metrics.root.enabled` (enabled by default)
- Always-on GeoIP request classification and country blocking
- Rate limiting per read/write/health class
- Tor hidden-service support (auto-enabled when the `tor` binary is present) and I2P eepsite support (enabled by default in containers when a provider is available; explicit configuration overrides the default). Both start asynchronously without delaying the HTTP listener.
- Internationalization: English, Spanish, French, German, Italian, Chinese, Arabic (RTL), and Japanese (8 locales; see the [translation guide](docs/translating.md))
- Operator email notifications with SMTP auto-detection (no email attempted without working SMTP), including database outage and low-disk alerts; signed webhook notifications are available for configured contact roles
- Cookie-consent banner and privacy/terms pages
- Cross-platform service management (systemd, OpenRC, SysVinit, runit, launchd, rc.d, Windows Service)
- Self-contained static binary with local SQLite by default or optional remote libSQL/Turso, PostgreSQL, MySQL/MariaDB, or MSSQL

### Scheduler maintenance

Inspect task state and history or control a task with the server binary:

```bash
cairnbin --maintenance scheduler list
cairnbin --maintenance scheduler history backup_daily
cairnbin --maintenance scheduler run backup_daily
```

The scheduler commands also support `show`, `enable`, and `disable`; see the
[CLI reference](docs/cli.md#scheduler-maintenance) for details. Scheduler
management is local to the server binary and is not exposed as an HTTP API.

### Configuration and Tor maintenance

Print the merged configuration with the source layer for each setting. Secret
values and credentials in connection URLs are masked:

```bash
cairnbin --maintenance config show
```

When set, `DATABASE_DIR` appears in its own `environment` group because it has
no configuration key.

Manage the Tor service owned by the running server through its loopback-only
control channel:

```bash
cairnbin --maintenance tor status
cairnbin --maintenance tor validate
cairnbin --maintenance tor restart
cairnbin --maintenance tor vanity start cairn
```

Tor control requires root or the operator token. Root reads the token from
`secrets.yml`; other operators enter it at the prompt. Tor status and
validation can inspect disk state when the server is stopped; mutating
operations require a running server.

## Production

### Docker (Recommended)

```bash
docker run -d \
  --name cairnbin \
  -p 172.17.0.1:64580:80 \
  -p 9999:9999 \
  -v cairnbin-config:/config:z \
  -v cairnbin-data:/data:z \
  ghcr.io/apimgr/cairnbin:latest
```

### Docker Compose

```bash
mkdir -p /srv/cairnbin
curl -q -LSsf -o /srv/cairnbin/docker-compose.yml https://raw.githubusercontent.com/apimgr/cairnbin/main/docker/docker-compose.yml
cd /srv/cairnbin && docker compose up -d
```

Compose uses zero-configuration defaults. Operators may override `IMAGE_TAG`,
`HOST_BIND`, `HTTP_PORT`, `TERMBIN_PORT`, `CONFIG_PATH`, and `DATA_PATH` through
their shell environment or a locally supplied `.env` file.
The termbin listener is enabled by default; set `termbin.enabled: false`
in `server.yml` to disable it.

### Binary

```bash
# Download latest release
curl -q -LSsf -O https://github.com/apimgr/cairnbin/releases/latest/download/cairnbin-linux-amd64

# Make executable and run
chmod +x cairnbin-linux-amd64
./cairnbin-linux-amd64
```

## Client

A companion client, `cairnbin-cli`, is available for interacting with the server API.

### Install

```bash
# Download latest release
curl -q -LSsf -O https://github.com/apimgr/cairnbin/releases/latest/download/cairnbin-cli-linux-amd64
chmod +x cairnbin-cli-linux-amd64
sudo mv cairnbin-cli-linux-amd64 /usr/local/bin/cairnbin-cli
```

### Configure

On first interactive launch, the client guides you through connecting to a
server. See the [CLI Reference](docs/cli.md#first-run-connection-setup) for
setup modes, saved connections, and login autostart.

```bash
# Target a custom server (default: https://pste.us)
cairnbin-cli --server https://your-server.example.com create myfile.txt
```

### Usage

```bash
# Create a paste from stdin
echo "Hello, World!" | cairnbin-cli create

# Create from file
cairnbin-cli create myfile.go --lang go --expiry 1d

# Fetch paste content
cairnbin-cli get abc12345

# Delete paste
cairnbin-cli delete abc12345 <owner-token>

# List recent pastes
cairnbin-cli list --limit 20
```

## Upgrade reset

Cairnbin has no migration steps. When `SPEC.md` enables app reset, startup checks the `server.spec_version` record in `server.yml` and the `spec_version` record in the database `server_state` table independently. A stale database record resets the application tables; a stale node configuration record wipes the owned config, data, database, cache, log, and backup contents. A first run with no prior application state records the current version in both stores and is not reset. The reset clears application cache keys before dropping Cairnbin tables; a remote database and its unrelated tables remain. Database connection settings, `{config_dir}/ssl/`, config and data `tor/` and `i2p/` directories, and `audit.log`, its `.anchor`, and `{log_dir}/audit/` are kept. Symlinks found inside a tree are removed without following their targets; symlinks that are themselves app paths remain, with only the specified contents of their targets cleaned. Configured external directories are left untouched. No backup remains to restore; configure Cairnbin again after startup.

## Configuration

The server reads `/etc/apimgr/cairnbin/server.yml` on Linux (created automatically on
first run). Deployment-scoped environment variables override matching settings
at every start. Identity, database, cache, mail, and I2P environment variables
seed saved configuration only on first run; `DATABASE_DRIVER` is a deprecated
alias for `DB_TYPE`.

### Server (`cairnbin`) Environment Variables

| Variable | Default | Description |
|----------|---------|-------------|
| `CONFIG_DIR` | Platform default | Configuration directory path |
| `DATA_DIR` | Platform default | Data directory path |
| `LOG_DIR` | Platform default | Log directory path |
| `CACHE_DIR` | Platform default | Cache directory path |
| `BACKUP_DIR` | Platform default | Backup directory path |
| `PID_FILE` | Platform default | PID file path |
| `PORT` | Random 64xxx | Listen port (80 in container) |
| `LISTEN` | `[::]` | Dual-stack listen address; falls back to IPv4 only when IPv6 is unsupported; `0.0.0.0` selects IPv4 only |
| `DOMAIN` | Hostname detection | Primary hostname for links and certificates; accepts a comma-separated list and uses the first entry |
| `MODE` | `production` | Application mode (`production`, `development`, or `debug`) |
| `DEBUG` | `false` | Enable development diagnostics and debug endpoints |
| `TZ` | `America/New_York` | Process timezone |
| `DB_TYPE` | `sqlite` (first run only) | Initial database driver when `DATABASE_URL` is unset: `sqlite`, `libsql`, `postgres`, `mysql`, or `mssql` (aliases are documented in the configuration reference) |
| `DATABASE_DRIVER` | Deprecated alias for `DB_TYPE` | Initial database driver; `DB_TYPE` takes precedence when both are set |
| `DB_HOST` | Unset (first run only) | Initial database host, SQLite file path, or Unix socket when `DATABASE_URL` is unset; sockets require `DB_TYPE=postgres` or `DB_TYPE=mysql` |
| `DB_PORT` | Driver default (first run only) | Initial remote database port |
| `DB_NAME` | `{project_name}` (first run only) | Initial remote database name |
| `DB_USER` | `{project_name}` (first run only) | Initial remote database username |
| `DB_PASSWORD` | Unset (first run only) | Initial remote database password; stored in `secrets.yml` |
| `DB_TOKEN` | Unset (first run only) | Initial libSQL token; stored in `secrets.yml` |
| `DATABASE_URL` | Unset (local SQLite path is used) | Initial database connection string; its scheme selects the driver |
| `DATABASE_DIR` | `{data_dir}/db` | Directory holding the SQLite database |
| `CACHE_URL` | In-memory cache (first run only) | Initial cache connection string; `valkey://`, `redis://`, or `unix://` selects the backend |
| `NO_COLOR` | unset | Set to any value to disable ANSI color output |
| `CAIRNBIN_OUTPUT_COLOR` | Automatic | Command-scoped color override (truthy or falsey; `TERM=dumb` remains disabled except for explicit `--color=on`) |
| `CAIRNBIN_OUTPUT_EMOJI` | Automatic | Command-scoped emoji override (`true` or `false`; `TERM=dumb` remains disabled) |
| `_DAEMON_CHILD` | unset | Internal: set by `--daemon` to mark the child process |
| `PROJECT_TMP_DIR` | `${TMPDIR:-$HOME/.local/tmp}/apimgr/cairnbin` | Optional override for the stable project temp root used for temporary update and maintenance runs |

The server's `--debug` flag accepts explicit boolean values. An explicit
`--debug=false` overrides `MODE=debug` or `--mode debug` and keeps debug
endpoints disabled; without an explicit flag, `MODE=debug` enables them by
default unless `DEBUG` is set to a non-empty false value.

The [Configuration Reference](docs/configuration.md#environment-variables) lists the complete server environment-variable set, including SMTP, termbin, and I2P settings.

Platform default paths:

| Platform | Config | Data | Logs |
|----------|--------|------|------|
| Linux (root/service) | `/etc/apimgr/cairnbin/` | `/var/lib/apimgr/cairnbin/` | `/var/log/apimgr/cairnbin/` |
| Linux (user) | `~/.config/apimgr/cairnbin/` | `~/.local/share/apimgr/cairnbin/` | `~/.local/log/apimgr/cairnbin/` |
| Container | `/config/cairnbin/` | `/data/cairnbin/` | `/data/log/cairnbin/` |
| macOS (user) | `~/Library/Application Support/apimgr/cairnbin/` | same | `~/Library/Logs/apimgr/cairnbin/` |
| Windows (user) | `%AppData%\apimgr\cairnbin\` | `%LocalAppData%\apimgr\cairnbin\` | `%LocalAppData%\apimgr\cairnbin\logs\` |

### Client (`cairnbin-cli`) Environment Variables

| Variable | Default | Description |
|----------|---------|-------------|
| `CAIRNBIN_SERVER_PRIMARY` | unset | Project-specific server URL, checked before `DOMAIN` |
| `DOMAIN` | unset | Server domain or full URL; a domain uses HTTPS unless `PORT=80` |
| `PORT` | unset | Port added to `DOMAIN` when it contains a domain rather than a full URL |
| `CAIRNBIN_TOKEN` | unset | Operator/owner API token; takes precedence over `TOKEN`, then `cli.yml` `auth.token` |
| `TOKEN` | unset | Generic API token fallback after `CAIRNBIN_TOKEN`; never saved to `cli.yml` |
| `CAIRNBIN_SERVER_TIMEOUT` | `cli.yml` value | Server request timeout override |
| `CAIRNBIN_OUTPUT_FORMAT` | `cli.yml` value | Output format override (`json`, `table`, `plain`) |
| `CAIRNBIN_OUTPUT_COLOR` | `auto` | Color output override (`auto`, or a truthy/falsey value) |
| `CAIRNBIN_OUTPUT_EMOJI` | Automatic | Emoji output override (truthy or falsey) |
| `CAIRNBIN_DEBUG` | `cli.yml` value | Debug output override (truthy/falsy) |
| `HOME`, `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_CACHE_HOME` | Platform defaults | Unix home and client config, data, and cache directories |
| `APPDATA`, `LOCALAPPDATA` | Platform defaults | Windows client config, data, cache, and log directories |
| `LC_ALL`, `LANG` | Platform locale | Locale fallback when no explicit client language is selected |
| `SHELL`, `TMPDIR`, `TERM` | Platform values | Shell detection, update temp files, and terminal capability detection |
| `NO_COLOR` | unset | Set to any value to disable ANSI color output |

See the [CLI Reference](docs/cli.md#global-flags) for environment-variable precedence and full client behavior.

## API

API documentation available at `https://pste.us/api/v1/server/swagger` when running.

| Endpoint | Description |
|----------|-------------|
| `GET https://pste.us/server/healthz` | Health check |
| `GET https://pste.us/api/v1/homepage` | Localized homepage content also rendered at `/` |
| `POST https://pste.us/api/v1/pastes` | Create a paste |
| `GET https://pste.us/api/v1/pastes/{id}` | Get a paste |
| `DELETE https://pste.us/api/v1/pastes/{id}` | Delete a paste |
| `GET https://pste.us/api/v1/pastes` | List recent pastes |

### Examples

```bash
# Create a paste
curl -q -LSsf -X POST https://pste.us/api/v1/pastes \
  -H 'Content-Type: application/json' \
  -d '{"content":"Hello","language":"text","expires_in":"1d"}'

# Get a paste
curl -q -LSsf https://pste.us/api/v1/pastes/{id}

# Delete a paste
curl -q -LSsf -X DELETE https://pste.us/api/v1/pastes/{id} \
  -H 'Authorization: Bearer <owner-token>'

# List recent pastes
curl -q -LSsf https://pste.us/api/v1/pastes

# List recent image pastes
curl -q -LSsf 'https://pste.us/api/v1/pastes?type=image'

# Pipe to paste (raw body)
curl -q -LSsf -X POST https://pste.us/api/v1/pastes \
  --data-binary @file.txt -H 'Content-Type: text/plain'
```

## Other

### Troubleshooting

- Check logs: `docker logs cairnbin-app`
- Health check: `curl -q -LSsf https://pste.us/server/healthz`

## Development

**Development instructions are for contributors only.**

### Prerequisites

- Go (latest stable)
- Docker (for containerized builds)

The server does not support cross-compilation to NetBSD arm64 because the upstream `modernc.org/libc` dependency currently provides no NetBSD arm64 `errno` implementation. NetBSD amd64 remains supported for cross-compilation.

### Build

Requires Docker (no local Go toolchain needed):

```bash
# Clone
git clone https://github.com/apimgr/cairnbin
cd cairnbin

# Full build (all 8 platforms, outputs to $PROJECT_TMP_DIR/go/bin/)
make build

# Run unit tests
make test

# Run the manual browser E2E suite (requires Docker and Chromium sidecar)
bash tests/e2e.sh

# Run remote database integration tests (starts disposable database containers)
bash tests/database_integration.sh

# Run one browser test by Go test name
E2E_TEST_REGEX=TestTier3LongLinePasteScrollsWithinViewport bash tests/e2e.sh
```

### Run a local build in Docker

```bash
PROJECT_TMP_DIR="${TMPDIR:-$HOME/.local/tmp}/apimgr/cairnbin"
docker run --rm --no-healthcheck \
  --name "cairnbin-$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)" \
  --memory=8g --cpus=2 --cpu-shares=256 \
  -v "$PROJECT_TMP_DIR/go/bin:/app:ro" alpine:latest /app/cairnbin --version
```

## Disclaimer

This software is provided "as is" without warranty of any kind. Use at your own risk.

- **No Warranty**: The authors are not responsible for any damages, data loss, or issues arising from use of this software
- **Not Professional Advice**: This software does not constitute legal, financial, medical, or other professional advice
- **Third-Party Services**: If this software connects to external APIs or services, their terms of service apply separately
- **Security**: While we strive to follow security best practices, no software is guaranteed to be free of vulnerabilities
- **Production Use**: Evaluate thoroughly before deploying in production environments

By using this software, you acknowledge that you have read and understood this disclaimer.

## License

Source code: MIT; built binaries and images: GPL-3.0-or-later — see [LICENSE.md](LICENSE.md).
