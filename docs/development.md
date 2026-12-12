# Development

## Prerequisites

- Docker (all builds and tests run in the `casjaysdev/go:latest` toolchain
  image, which always carries the latest stable Go — no host Go install is
  required or supported)
- make

## Building

```bash
# Build all binaries (uses Docker toolchain image)
make build

# Build production binaries for all supported platforms
make release

# Run tests
make test

# Build and publish the multi-architecture Docker image
make docker
```

`make build` writes debug binaries to `$PROJECT_TMP_DIR/go/bin/`, and
`make release` writes production binaries, checksums, and a source archive to
`$PROJECT_TMP_DIR/go/release/`. The `docker` target builds and loads the image
locally; CI publishes images to the configured registry.

## Project Structure

```
src/
  main.go          — server binary entry point
  client/          — cairnbin-cli client binary
  config/          — configuration loading
  database/        — SQLite and libSQL database layer
  handler/         — HTTP request handlers
  model/           — data models
  paths/           — platform-aware path resolution
  pid/             — PID file management
  scheduler/       — built-in scheduler
  task/            — scheduled task implementations
  server/          — HTTP server, pages, templates, and routing
  server/static/   — embedded CSS and JavaScript
  server/template/ — embedded HTML and email templates
  common/          — shared i18n, terminal, theme, URL, and HTTP utilities
  client/tui/      — interactive terminal client
  client/gui/      — graphical client
  graphql/         — GraphQL API and browser UI
  swagger/         — OpenAPI generation and browser UI
  mcp/             — Model Context Protocol API
  geoip/           — GeoIP database and request filtering
  tor/, i2p/       — optional overlay network services
  service/         — operating-system service management
  maintenance/     — administrative maintenance operations
  updater/         — binary update support
  shell/           — shell completion generation
docker/
  Dockerfile       — production container (:latest)
  Dockerfile.dev   — development container (:devel)
docs/              — MkDocs documentation
tests/             — integration test scripts
```

## Running Locally

```bash
# Build and start in development mode inside a container
export PROJECT_TMP_DIR="${TMPDIR:-$HOME/.local/tmp}/apimgr/cairnbin"
make build
docker run --rm -p 8080:8080 \
  -v "$PROJECT_TMP_DIR/go/bin:/app:ro" \
  alpine:latest /app/cairnbin --mode development --port 8080

# Docker Compose must run from a project-scoped temporary directory so its
# relative volume mounts do not write runtime data into the source checkout.
mkdir -p "${TMPDIR:-/tmp}/apimgr"
DEV_DIR=$(mktemp -d "${TMPDIR:-/tmp}/apimgr/cairnbin-XXXXXX")
cp docker/docker-compose.dev.yml "$DEV_DIR/docker-compose.yml"
(cd "$DEV_DIR" && docker compose up -d)

# Stop the stack and remove its temporary runtime data when finished.
if [[ -n "${DEV_DIR:-}" && "$DEV_DIR" == "${TMPDIR:-/tmp}/apimgr/cairnbin-"* ]]; then
  (cd "$DEV_DIR" && docker compose down)
  rm -rf -- "$DEV_DIR"
fi
```

## Testing

```bash
# Unit tests
make test

# Docker-only basic binary validation
bash tests/run_tests.sh

# Full application and systemd integration tests in an Incus container
bash tests/incus.sh
```

Go build and test commands run inside the project Docker toolchain image;
use the Makefile targets instead of running `go` directly on the host.

## Scheduler Tasks

The built-in scheduler runs the following tasks automatically:

| Task | Schedule | Description |
|------|----------|-------------|
| `expire-pastes` | Every 10 min | Remove expired and burned pastes |
| `ssl_renewal` | Daily 03:00 | Renew app-managed Let's Encrypt certificates when 30 days or fewer remain; warn and alert on expiring certificates |
| `blocklist_update` | Daily 04:00 | Update IP/domain blocklists |
| `security_cleanup` | Daily 03:30 | Remove expired closed security reports and retired PGP private keys |
| `cve_update` | Daily 05:00 | Update CVE/NVD and Trivy vulnerability databases |
| `update_check` | Daily 06:00 | Check the configured release channel; notify only unless automatic installation is enabled |
| `backup_daily` | Daily 02:00 | Full backup and daily incremental backup |
| `backup_hourly` | Hourly (disabled) | Hourly incremental backup |
| `geoip_update` | Sunday 03:00 | Update each GeoIP database independently |
| `log_rotation` | Daily 00:00 | Rotate and compress logs |
| `public_ip_refresh` | Every 12 hours | Resolve one external IPv4 and IPv6 address (also runs at startup); use a local global-unicast IPv6 interface address only when external IPv6 lookup fails |
| `ip_block_cleanup` | Every minute | Release expired temporary IP blocks |
| `token_cleanup` | Every 15 min | Expire CAPTCHA challenges and apply owner-token idle-purge policy |
| `keyserver_retry` | Every 15 min | Retry due PGP public-key submissions |
| `disk_check` | Every 5 min | Check available disk space and report low-space conditions |
| `database_check` | Every minute by default | Probe the database and report configured consecutive failures |
| `healthcheck_self` | Every 5 min | Self-health check |
| `dataset_health` | Every 60 sec | Refresh cached data-set health checks without making health requests read data files |
| `tor_health` | Every 10 min | Tor connectivity check |
| `i2p_health` | Every 10 min when I2P is enabled | I2P connectivity check; startup is asynchronous and failure degrades health without stopping the HTTP listener |

Configurable cron schedules use `scheduler.timezone` (default
`America/New_York`) and can be overridden under `scheduler.tasks` in
`server.yml` or the file supplying the scheduler setting. `log_rotation` always uses UTC, and
`public_ip_refresh` requests each family over HTTP from `ifcfg.us`, then
`ifconfig.co`, `ifconfig.me`, `api.ipify.org`, `icanhazip.com`, and
`checkip.amazonaws.com`. A response must be HTTP 200 with a bare public address
of the requested family; any failure falls through to the next service. Local
global-unicast IPv6 interfaces are considered only when no external IPv6
lookup succeeds. Task state and execution history persist in the configured
database; inspect or run tasks with the server binary's
`--maintenance scheduler` commands.

Remote branding images refresh lazily when a cached image is requested after
24 hours. This fixed interval is part of the branding cache and is not a
scheduler task or operator setting.
