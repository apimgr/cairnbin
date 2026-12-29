# Development

## Prerequisites

- Docker (all builds and tests run in the `casjaysdev/go:latest` toolchain
  image, which always carries the latest stable Go — no local Go install is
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

# Build and load the Docker image for the local platform (does not publish)
make docker
```

`make build` writes debug binaries to `$PROJECT_TMP_DIR/go/bin/`, and
`make release` writes production binaries, checksums, and a source archive to
`$PROJECT_TMP_DIR/go/release/`. The `docker` target builds and loads the image
locally; CI publishes images to the configured registry.

## Project Structure

```
src/
  main.go           — server binary entry point
  app/              — application startup and lifecycle
  client/           — CLI, TUI, GUI, and client setup
  common/           — shared i18n, HTTP, URL, theme, terminal, and display code
  config/           — configuration parsing, defaults, and migration
  database/         — SQLite and remote SQL storage (libSQL, PostgreSQL, MySQL/MariaDB, MSSQL)
  data/             — embedded reference data
  handler/          — reusable HTTP handlers
  model/            — shared data models
  server/           — routing, handlers, pages, templates, and embedded assets
    static/         — embedded frontend assets
    template/       — embedded server and email templates
  maintenance/      — operator commands, backups, updates, and security reports
  scheduler/        — scheduled task execution
  task/              — task implementations
  geoip/, tor/, i2p/ — GeoIP and overlay services
  graphql/, swagger/, mcp/ — API and protocol interfaces
  audit/, cache/, daemon/, health/, logging/, metric/, mode/, notify/, pgp/
  paths/, pid/, shell/, signal/, ssl/, svcmgr/, updater/ — shared subsystems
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
timeout -k 30 3600 docker run --rm --no-healthcheck \
  --name "cairnbin-$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8)" \
  --memory=8g --cpus=2 --cpu-shares=256 -p 8080:8080 \
  -v "$PROJECT_TMP_DIR/go/bin:/app:ro" \
  alpine:latest /app/cairnbin --mode development --port 8080

# Docker Compose must run from a project-scoped temporary directory so its
# relative volume mounts do not write runtime data into the source checkout.
TMP_ROOT="${TMPDIR:-$HOME/.local/tmp}"
PROJECT_TMP_DIR="$TMP_ROOT/apimgr/cairnbin"
mkdir -p "$PROJECT_TMP_DIR/runs"
DEV_DIR=$(mktemp -d "$PROJECT_TMP_DIR/runs/cairnbin-XXXXXX")
cp docker/docker-compose.dev.yml "$DEV_DIR/docker-compose.yml"
(cd "$DEV_DIR" && docker compose up -d)

# Stop the stack and remove its temporary runtime data when finished.
if [[ -n "${DEV_DIR:-}" && "$DEV_DIR" == "$PROJECT_TMP_DIR/runs/cairnbin-"* ]]; then
  (cd "$DEV_DIR" && docker compose down)
  rm -r -- "$DEV_DIR"
fi
```

## Testing

```bash
# Unit tests
make test

# Full application and systemd integration tests in an Incus container
./tests/incus.sh

# Live integration against one disposable remote database
export CAIRNBIN_TEST_DB_DRIVER=postgres
export CAIRNBIN_TEST_DB_URL  # Set to the disposable database's connection URL.
# Optional: set to the existing network used by a separate disposable DB stack.
./tests/database_test.sh
```

Go build and test commands run inside the project Docker toolchain image;
use the Makefile targets instead of running `go` directly on the local machine.
The live database test also runs in that toolchain image. It requires an
already-running disposable database reachable from Docker, and exercises the
legacy schema upgrade, integrity/schema probe, paste CRUD, and a second startup.
Run it separately for `libsql`, `postgres`, `mysql`, and `mssql`; set
`CAIRNBIN_TEST_DB_TOKEN` for an authenticated libSQL server. Never point this
test at production data because it creates and migrates database tables.

## OpenAPI and GraphQL snapshots

`src/swagger/openapi.json` and `src/graphql/schema.graphql` are committed source
snapshots embedded in the binaries. Builds, tests, and CI generate candidates
under the project temporary root and compare them with the snapshots; they do
not rewrite the checkout. After an intentional API contract change, run
`scripts/update-api-snapshots.sh` inside the `casjaysdev/go:latest` toolchain
container, then review and commit both generated files with the API change.
The update script writes candidates to the project temporary root before
promoting them; `scripts/check-api-snapshots.sh` performs the read-only drift
check used by the build and provider workflows.

## Scheduler Tasks

The built-in scheduler runs the following tasks automatically:

| Task | Schedule | Description |
|------|----------|-------------|
| `expire-pastes` | Every 10 min | Remove expired and burned pastes |
| `ssl_renewal` | Daily 03:00 | Renew app-managed Let's Encrypt certificates when 30 days or fewer remain; warn and alert on expiring certificates |
| `blocklist_update` | Daily, randomized minute from 03:00 to 05:59 | Update IP/domain blocklists |
| `security_cleanup` | Daily 03:30 | Remove expired closed security reports and retired PGP private keys |
| `cve_update` | Daily, randomized minute from 03:00 to 05:59 | Update CVE/NVD and Trivy vulnerability databases |
| `update_check` | Daily, randomized minute from 03:00 to 05:59 | Check the configured release channel; notify only unless automatic installation is enabled |
| `backup_daily` | Daily 02:00 | Full backup and daily incremental backup |
| `backup_hourly` | Hourly (disabled) | Hourly incremental backup |
| `geoip_update` | Sunday, randomized minute from 03:00 to 05:59 | Update each GeoIP database independently |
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
