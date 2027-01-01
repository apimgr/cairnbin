# Configuration

The server uses built-in defaults and merges optional configuration files with process settings and command-line flags.

## Files

| Platform | Config directory |
|----------|------------------|
| Linux system install | `/etc/apimgr/cairnbin/` |
| Linux user install | `~/.config/apimgr/cairnbin/` |
| macOS | `/Library/Application Support/apimgr/cairnbin/` (system) or `~/Library/Application Support/apimgr/cairnbin/` (user) |
| Container | `/config/cairnbin/` |

`--config /path/to/config-dir` overrides the directory. `server.yml` is the base and is created on first run. Optional `server.d/*.yml` and `server.d/*.yaml` regular files override it in byte-wise filename order. `server.d/` may itself be a symlink; an individual drop-in symlink may point anywhere and is read through the link without being changed, but its target must be private. Hidden files, backups, other extensions and subdirectories are ignored. `secrets.yml` is the single credentials file and is merged after the drop-ins. The server never creates files in `server.d/`.

`server.yml`, `secrets.yml` and each drop-in use mode `0600`; `server.d/` uses `0700`. Startup repairs modes when it can. If a file cannot be changed, the server accepts it only when group and other users have no access, with one warning. A group/world-readable file or directory that cannot be secured stops startup. During reload, an insecure edit is rejected and the last good configuration remains active.

## Precedence (lowest to highest)

Built-in defaults → `server.yml` → `server.d/` drop-ins in byte-wise filename order → `secrets.yml` → every-start environment variables → command-line flags.

Maps merge recursively by key; a scalar or list replaces the lower value. For example, if `server.yml` sets `server.port: 8080`, `server.d/20-listener.yml` sets it to `9090`, and `PORT=7000` is present, the effective port is `7000`. Removing `PORT` makes the drop-in's `9090` effective.

## Missing, empty and invalid values

Missing and `null` values do not override lower layers. Empty values (`""`, `[]`, `{}`), invalid types, out-of-range values and values rejected by validation fall through to the next lower layer; invalid values produce one warning naming the file, line and key. An unparseable file is skipped at startup and retains its last good copy during reload.

These settings define an explicit meaning for empty values:

| Setting | Empty meaning |
|---------|---------------|
| `server.port` | Select a random unused port on first run, or the context default when no saved port exists |
| `db.url` | Use the selected driver's default location; SQLite defaults to `{data_dir}/db/server.db` |
| `branding.title` | Use the project name |
| `branding.logo`, `branding.favicon`, `seo.og_image` | Use the embedded image |
| `contact.security.email` | Omit from public pages; internal delivery may fall back to the admin contact |
| `contact.admin.email` | Leave operator email notifications unavailable until a valid address is configured |
| `contact.abuse.email` | Fall back to general, then admin, for internal delivery |
| `contact.general.email` | Fall back to admin for internal delivery; omit public contact when no role address is available |
| `contact.dpo.email` | Fall back to the general contact; otherwise show only the security contact link |
| `contact.dpo.name` | Omit the optional contact name |
| `tor.contact_email` | Do not disclose an email address on Tor responses |
| `notify.email.smtp_host` | Use SMTP endpoint auto-detection |
| `tracking.type` | Disable analytics |
| `geoip.deny_countries`, `geoip.allow_countries` | Do not apply that country-list restriction |
| `privacy.retention.period` | Use the translated built-in retention text |
| `i2p.enabled` | Use the computed default: enabled in application containers and disabled elsewhere |
| `log.audit.group` | Keep the audit log owner-only without a shared group |
| `seo.feed.title` | Use the application title |
| `update.cli_min_version` | Enforce no minimum CLI version |
| `web.announcements.messages` | Show no announcement banners |
| `server.token` | Generate and persist a new operator token before serving requests |
| `security.encryption_key` | Generate and persist a new encryption key before serving requests |
| `metrics.prometheus.token`, `metrics.grafana.token`, `metrics.loki.token.pull` | Generate and persist the service token before serving requests |
| `contact.{role}.webhooks_{transport}_secret` | Generate a signing secret when that webhook URL is configured |
| `backup.encryption.password` | Store scheduled backups without encryption |
| `notify.email.smtp_password`, `cache.password`, `db.token`, `page.contact.captcha_secret_key`, `ssl.letsencrypt.dns_credentials`, `metrics.loki.token.push`, `metrics.loki.username`, `metrics.loki.password` | Leave externally issued credentials unset until the operator configures them |

## Where changes are saved

Server-generated changes and CLI-managed settings are saved to the file that currently supplies the setting. When only a built-in default supplies it, the server uses `server.yml`. Credentials are written to `secrets.yml`. The server preserves unrelated keys and comments, writes atomically with mode `0600`, and refuses a change when its supplying file is read-only. It does not move settings between files, except that credentials found outside `secrets.yml` are moved there.

The `geoip_update`, `blocklist_update`, `cve_update` and `update_check` tasks get independent cryptographically random start minutes from 03:00 through 05:59. Their schedules are saved on first run and remain stable across restarts. GeoIP runs weekly on Sunday; the other tasks run daily. A missing schedule is generated. Any configured schedule is preserved.

## Environment variables

Every-start variables override files and are never stored. Init-only variables are read on first run only; later changes have no effect.

`cairnbin --maintenance config show` lists `DATABASE_DIR`, when set, in a separate `environment` group because it has no configuration key. The row shows the effective directory and `source: environment`.

| Every-start variable | Effect |
|----------------------|--------|
| `CONFIG_DIR`, `DATA_DIR`, `LOG_DIR`, `DATABASE_DIR`, `BACKUP_DIR`, `CACHE_DIR` | Locate application files and directories |
| `PORT`, `LISTEN`, `DOMAIN`, `MODE`, `DEBUG`, `PID_FILE`, `TZ` | Configure listener, hostname, run mode, debug mode, PID file or server time zone |
| `NO_COLOR`, `TERM` | Shape terminal output |

| Init-only variable | Seeds |
|--------------------|-------|
| `APPLICATION_NAME`, `APPLICATION_TAGLINE` | `branding.title`, `branding.tagline` |
| `DB_TYPE`, `DB_HOST`, `DB_PORT`, `DB_NAME`, `DB_USER`, `DB_PASSWORD`, `DB_TOKEN`, `DATABASE_URL` | Saved database connection (`DATABASE_DRIVER` is a deprecated alias for `DB_TYPE`; credentials are stored in `secrets.yml`) |
| `CACHE_URL`, `CACHE_TYPE`, `CACHE_HOST`, `CACHE_PORT`, `CACHE_DB`, `CACHE_USER`, `CACHE_PASSWORD` | Saved cache connection |
| `I2P_ENABLED` | `i2p.enabled` |
| `SMTP_HOST`, `SMTP_PORT`, `SMTP_USERNAME`, `SMTP_TLS`, `SMTP_PASSWORD`, `SMTP_FROM_NAME`, `SMTP_FROM_EMAIL` | SMTP settings; password goes to `secrets.yml` |

## Configuration and database reset

Cairnbin has no migration steps. This project enables the destructive reset in `SPEC.md`. Startup checks the node's `server.spec_version` in `server.yml` and the database's `spec_version` in `server_state` independently against cutoff `202612311651`. A stale database record resets the application tables; a stale node record wipes the owned config, data, database, cache, log, and backup contents. A first run with no prior application state records the current version in both stores and is not reset. The database reset clears application cache keys before dropping Cairnbin tables; a remote database itself and its unrelated tables remain. The reset keeps database connection settings, `{config_dir}/ssl/`, the `tor/` and `i2p/` directories under config and data, and `audit.log`, its `.anchor`, and `{log_dir}/audit/`. Symlinks found inside a tree are removed without following their targets; symlinks that are themselves app paths remain, with only the specified contents of their targets cleaned. Configured external directories are left untouched. There is no backup to restore after the reset; the operator must configure the application again.

## Reference

The sections below document Cairnbin's settings, defaults, behavior, and reload requirements. This project defines no well-known settings. Public health endpoint toggles are listed under [Health checks](#health-checks).

## CLI Flags

```
--help / -h               Show help
--version / -v            Show version
--status                  Show server status and health
--mode {production|development|debug}  Application mode (default: production)
--config DIR              Config directory
--data DIR                Data directory
--log DIR                 Log directory
--cache DIR               Cache directory
--backup DIR              Backup directory
--pid FILE                PID file path
--address ADDR            Listen address (default: [::], dual-stack)
--port PORT               Listen port (default: random 64xxx local, 80 container)
--baseurl PATH            URL path prefix (default: /)
--debug                   Enable debug mode
--daemon                  Run as daemon
--color {auto|on|off}     Color output (default: auto)
--lang CODE               Language for output (default: auto)
--shell CMD [SHELL]       Shell integration (completions, init)
--service CMD             Service management
--maintenance CMD         Maintenance operations
--update [CMD]            Check/perform updates
```

`--status` reads the configured bind address, port, and API version, then reports the health response to stdout. It exits `0` only for `healthy`; `degraded`, `unhealthy`, invalid responses, and failed probes exit nonzero and include a concise reason on stderr. It does not create or rewrite configuration files, so it is safe for container health checks.

## server.yml Reference

```yaml
server:
  address: "[::]"
  port: 64123
  mode: production
  base_path: "/"
web:
  cors: "fqdn"
  csrf:
    enabled: true
contact:
  admin:
    email: admin@example.com
termbin:
  enabled: true
  port: 9999
db:
  driver: sqlite
  url: ""
```

`web.reports.*` tunes the browser-report intake at
`/api/v1/server/reports/{name}`. Non-positive or invalid values warn at load
and fall back to the defaults above.

## Complete Settings Index

### Per-key schema, defaults, and reload behavior

The table lists every statically named YAML key in the application schema. Map
entries accept operator-defined keys; their entry shape is described in the
relevant section below. The `ssl.letsencrypt.*` ACME settings hot-reload;
the TLS listener settings (`enabled`, `cert`, `key`, `min_version`) require a
restart. All `db.*`, `server.port`, `server.address`,
`server.daemonize`, `server.pid`, and directory settings require a restart.
Other settings hot-reload after a configuration file change.

| Dotted path | Type | Built-in default | Restart required | Meaning |
|-------------|------|------------------|------------------|---------|
| `backup.dir` | `string` | &#96;{backup_dir}&#96; | Yes | Backup directory (`--backup`, then `BACKUP_DIR`, then this key) |
| `backup.encryption.enabled` | `bool` | &#96;true&#96; | No | `true` exactly when a backup password is set (derived, read-only) |
| `backup.encryption.password` | `string` | &#96;&#96; | No | Scheduled-backup password, stored in `secrets.yml`. |
| `backup.retention.keep_monthly` | `int` | &#96;0&#96; | No | Monthly backups kept (0-12) |
| `backup.retention.keep_weekly` | `int` | &#96;0&#96; | No | Weekly backups kept (0-52) |
| `backup.retention.keep_yearly` | `int` | &#96;0&#96; | No | Yearly backups kept (0-10) |
| `backup.retention.max_backups` | `int` | &#96;1&#96; | No | Most backups kept (1-365) |
| `backup.retention.max_total_size` | `string` | &#96;"10%"&#96; | No | Hard cap on the total size of all backups |
| `branding.content.about_body_default` | `string` | &#96;Run by the Example team.&#96; | No | One string for every language, or a map from language code to string with an optional `default` key |
| `branding.content.about_body_fr` | `string` | &#96;Géré par l'équipe Example.&#96; | No | About page text, French |
| `branding.content.about_format` | `string` | &#96;md&#96; | No | md (default), html or txt |
| `branding.content.footer_body` | `string` | &#96;'<p>Powered by <strong>Example</str...&#96; | No | Footer content |
| `branding.content.footer_format` | `string` | &#96;html&#96; | No | `html` or `markdown` |
| `branding.description` | `string` | &#96;""&#96; | No | Longer description for SEO/about |
| `branding.favicon` | `string` | &#96;""&#96; | No | https URL, data |
| `branding.logo` | `string` | &#96;""&#96; | No | https URL, data |
| `branding.tagline` | `string` | &#96;""&#96; | No | Short slogan: one string, or a map of language tag to string |
| `branding.title` | `string` | &#96;"{project_name}"&#96; | No | Display name (e.g., "Jokes API") |
| `cache.db` | `int` | &#96;0&#96; | No | Cache database number |
| `cache.dir` | `string` | &#96;{cache_dir}&#96; | Yes | Cache directory (`--cache`, then `CACHE_DIR`, then this key) |
| `cache.host` | `string` | &#96;localhost&#96; | No | Individual connection settings (alternative to url) |
| `cache.min_idle` | `int` | &#96;2&#96; | No | Minimum idle connections |
| `cache.password` | `string` | &#96;""&#96; | No | Cache password (secret) |
| `cache.pool_size` | `int` | &#96;10&#96; | No | Connection pool |
| `cache.port` | `int` | &#96;6379&#96; | No | Cache port |
| `cache.prefix` | `string` | &#96;"{project_name}:"&#96; | No | Key prefix to avoid collisions (use unique prefix per app) |
| `cache.timeout` | `string` | &#96;5s&#96; | No | Operation timeout |
| `cache.tls` | `bool` | &#96;false&#96; | No | TLS settings (for secure connections) |
| `cache.tls_ca` | `string` | &#96;""&#96; | No | Private CA and client certificate |
| `cache.tls_cert` | `string` | &#96;""&#96; | No | Client certificate for TLS |
| `cache.tls_key` | `string` | &#96;""&#96; | No | Client key for TLS |
| `cache.tls_skip_verify` | `bool` | &#96;true&#96; | No | true = accept any certificate (self-signed) |
| `cache.ttl` | `string` | &#96;1h&#96; | No | Default TTL |
| `cache.type` | `string` | &#96;memory&#96; | No | `none`, `memory`, `valkey` or `redis` (use valkey or redis for cluster mode) |
| `cache.url` | `string` | &#96;""&#96; | No | Connection URL; when set it wins over host, port, password and db |
| `cache.username` | `string` | &#96;""&#96; | No | ACL username (Redis 6+) |
| `cli.binary_download.dir` | `string` | &#96;{data_dir}/cli&#96; | No | Operator-provisioned CLI release directory containing binaries, `version.txt` and `sha256.txt` |
| `cli.binary_download.require_auth` | `bool` | &#96;false&#96; | No | Require the operator bearer token to download CLI binaries |
| `compliance.appi` | `bool` | &#96;false&#96; | No | Declare APPI compliance |
| `compliance.ccpa` | `bool` | &#96;false&#96; | No | Declare CCPA compliance |
| `compliance.fedramp` | `bool` | &#96;false&#96; | No | Declare FEDRAMP compliance |
| `compliance.gdpr` | `bool` | &#96;false&#96; | No | All disabled by default - enable individually |
| `compliance.hipaa` | `bool` | &#96;false&#96; | No | Declare HIPAA compliance |
| `compliance.iso27001` | `bool` | &#96;false&#96; | No | Declare ISO27001 compliance |
| `compliance.lgpd` | `bool` | &#96;false&#96; | No | Declare LGPD compliance |
| `compliance.pci_dss` | `bool` | &#96;false&#96; | No | Declare PCI_DSS compliance |
| `compliance.pdpa` | `bool` | &#96;false&#96; | No | Declare PDPA compliance |
| `compliance.pipeda` | `bool` | &#96;false&#96; | No | Declare PIPEDA compliance |
| `compliance.soc2` | `bool` | &#96;false&#96; | No | Declare SOC2 compliance |
| `compression.enabled` | `bool` | &#96;true&#96; | No | Compress responses (gzip, brotli) when the client accepts it |
| `compression.level` | `int` | &#96;5&#96; | No | Compression level 1-9 |
| `compression.types` | `list` | &#96;- text/html - text/css - text/javas...&#96; | No | MIME types to compress |
| `config.dir` | `string` | &#96;{config_dir}&#96; | Yes | Configuration directory (`--config`, then `CONFIG_DIR`, then this key) |
| `contact.abuse.email` | `string` | &#96;""&#96; | No | RFC 2142 standard role mailbox is abuse@{fqdn} — opt in explicitly |
| `contact.abuse.webhooks_discord` | `string` | &#96;""&#96; | No | Discord webhook URL for abuse contact messages |
| `contact.abuse.webhooks_generic` | `string` | &#96;""&#96; | No | Generic webhook URL for abuse contact messages |
| `contact.abuse.webhooks_slack` | `string` | &#96;""&#96; | No | Slack webhook URL for abuse contact messages |
| `contact.abuse.webhooks_telegram` | `string` | &#96;""&#96; | No | Telegram webhook URL for abuse contact messages |
| `contact.admin.email` | `string` | &#96;"webmaster@{fqdn}"&#96; | No | Server-internal recipient (RFC 2142 role mailbox, never public); empty is the same as unset. |
| `contact.admin.webhooks_discord` | `string` | &#96;""&#96; | No | Discord webhook URL for admin contact messages |
| `contact.admin.webhooks_generic` | `string` | &#96;""&#96; | No | Generic webhook URL for admin contact messages |
| `contact.admin.webhooks_slack` | `string` | &#96;""&#96; | No | Slack webhook URL for admin contact messages |
| `contact.admin.webhooks_telegram` | `string` | &#96;""&#96; | No | Telegram webhook URL for admin contact messages |
| `contact.{role}.webhooks_{transport}_secret` | `string` | &#96;&#96; | No | Generated webhook signing secret stored in `secrets.yml`. |
| `contact.dpo.email` | `string` | &#96;""&#96; | No | Data protection officer e-mail |
| `contact.dpo.name` | `string` | &#96;""&#96; | No | Data protection officer name |
| `contact.general.email` | `string` | &#96;""&#96; | No | General contact e-mail; empty = none |
| `contact.general.webhooks_discord` | `string` | &#96;""&#96; | No | Discord webhook URL for general contact messages |
| `contact.general.webhooks_generic` | `string` | &#96;""&#96; | No | Generic webhook URL for general contact messages |
| `contact.general.webhooks_slack` | `string` | &#96;""&#96; | No | Slack webhook URL for general contact messages |
| `contact.general.webhooks_telegram` | `string` | &#96;""&#96; | No | Telegram webhook URL for general contact messages |
| `contact.security.email` | `string` | &#96;"security@{fqdn}"&#96; | No | RFC 2142 standard role mailbox |
| `contact.security.webhooks_discord` | `string` | &#96;""&#96; | No | Discord webhook URL for security contact messages |
| `contact.security.webhooks_generic` | `string` | &#96;""&#96; | No | Generic webhook URL for security contact messages |
| `contact.security.webhooks_slack` | `string` | &#96;""&#96; | No | Slack webhook URL for security contact messages |
| `contact.security.webhooks_telegram` | `string` | &#96;""&#96; | No | Telegram webhook URL for security contact messages |
| `data.cve.source` | `string` | &#96;"https://nvd.nist.gov/feeds/json/cve/2.0"&#96; | No | NVD JSON 2.0 data feed root |
| `data.dir` | `string` | &#96;{data_dir}&#96; | Yes | Data directory (`--data`, then `DATA_DIR`, then this key) |
| `data.trivy.enabled` | `bool` | &#96;false&#96; | No | Aqua Trivy vulnerability database (optional, for container scanning) |
| `data.trivy.source` | `string` | &#96;"ghcr.io/aquasecurity/trivy-db:2"&#96; | No | Trivy OCI source (schema version 2); extracts `trivy.db` and `metadata.json` and refreshes after `NextUpdate` |
| `db.cache.max_age` | `string` | &#96;1h&#96; | Yes | Mirror age after which a read goes to the remote while it is reachable |
| `db.cache.path` | `string` | &#96;{data_dir}/db/cache.db&#96; | Yes | Local SQLite mirror file kept beside a remote primary database |
| `db.cache.sync_interval` | `string` | &#96;30s&#96; | Yes | How often the mirror pulls changes from the remote |
| `db.driver` | `string` | &#96;sqlite&#96; | Yes | `sqlite`, `libsql`, `postgres`, `mysql` (`mariadb`) or `mssql`; empty keeps the SQLite default (MongoDB is only a project-specific block, never `db.driver`) |
| `db.host` | `string` | &#96;localhost&#96; | Yes | Remote database host or IP; SQLite uses `db.url` |
| `db.name` | `string` | &#96;{project_name}&#96; | Yes | Remote database name |
| `db.password` | `string` | &#96;""&#96; | Yes | Remote database password (secret, kept in `secrets.yml`) |
| `db.port` | `int` | &#96;""&#96; | Yes | Remote database port; empty uses the driver default |
| `db.sslmode` | `string` | &#96;""&#96; | Yes | `disable`, `prefer`, `require`, `verify-ca` or `verify-full`; empty enables TLS only when requested by the connection string |
| `db.ssl_ca` | `string` | &#96;""&#96; | Yes | Private CA certificate path under `{config_dir}/ssl/` |
| `db.ssl_cert` | `string` | &#96;""&#96; | Yes | Client certificate path under `{config_dir}/ssl/` (mutual TLS) |
| `db.ssl_key` | `string` | &#96;""&#96; | Yes | Client key path under `{config_dir}/ssl/` (mutual TLS) |
| `db.token` | `string` | &#96;""&#96; | Yes | libSQL auth token (secret, kept in `secrets.yml`; "Secrets File") |
| `db.username` | `string` | &#96;{project_name}&#96; | Yes | Remote database user |
| `db.url` | `string` | &#96;""&#96; | Yes | Full database connection string; credentials are stored in `secrets.yml`; empty uses SQLite at `{db_dir}/server.db` |
| `db.pool.max_idle` | `int` | &#96;5&#96; | Yes | Max idle connections |
| `db.pool.max_idle_time` | `string` | &#96;1m&#96; | Yes | Max idle time before close |
| `db.pool.max_lifetime` | `string` | &#96;5m&#96; | Yes | Max connection lifetime |
| `db.pool.max_open` | `int` | &#96;25&#96; | Yes | Max open connections |
| `debug.block_profile_rate` | `int` | &#96;1&#96; | No | Block profile rate (0 = off) |
| `debug.log_bodies` | `bool` | &#96;false&#96; | No | Log request and response bodies in debug mode |
| `debug.log_cache` | `bool` | &#96;true&#96; | No | Log cache operations in debug mode |
| `debug.log_queries` | `bool` | &#96;true&#96; | No | Log SQL queries in debug mode |
| `debug.max_body_log_size` | `string` | &#96;10KB&#96; | No | Largest body logged |
| `debug.mutex_profile_fraction` | `int` | &#96;1&#96; | No | Mutex profile fraction (0 = off) |
| `debug.pprof` | `bool` | &#96;true&#96; | No | Serve pprof under `/debug/pprof/` in debug mode |
| `debug.runtime_endpoints` | `bool` | &#96;true&#96; | No | Serve runtime endpoints in debug mode |
| `geoip.allow_countries` | `list` | &#96;[]&#96; | No | Allow only these ISO country codes (wins over deny) |
| `geoip.content_restrictions` | `map` | &#96;{}&#96; | No | Map of ISO country code to restricted content IDs |
| `geoip.deny_countries` | `list` | &#96;[]&#96; | No | Block these ISO country codes |
| `geoip.presets` | `map` | &#96;{}&#96; | No | Named country lists reused in allow and deny |
| `geoip.tor_behavior` | `string` | &#96;allow&#96; | No | `allow` or `block` Tor exit nodes |
| `geoip.unknown_behavior` | `string` | &#96;allow&#96; | No | Keep these unrestricted even when an allowlist is set unless overridden |
| `healthz.root.enabled` | `bool` | &#96;false&#96; | No | Also mount `/healthz` on the same handler as `/server/healthz` |
| `i18n.available_languages` | `list` | &#96;[en, es, fr, de, it, zh, ar, ja]&#96; | No | Enabled locales; defaults to every embedded locale and may be narrowed to the required six-language minimum |
| `i18n.default_language` | `string` | &#96;en&#96; | No | Language used when the visitor has no preference |
| `i2p.binary` | `string` | &#96;""&#96; | No | Path of `i2pd`; empty = detect |
| `i2p.enabled` | `bool` | &#96;false&#96; | No | Truthy or falsy; the default is true in an application container and false elsewhere |
| `i2p.expose` | `bool` | &#96;false&#96; | No | Publish the `.b32.i2p` address in public pages and `/api/autodiscover`, and its hostname in `/server/healthz` |
| `i2p.sam_address` | `string` | &#96;""&#96; | No | External SAM bridge `host:port`, used only when no `i2pd` binary exists |
| `import.max_archive_size` | `string` | &#96;1G&#96; | No | Largest archive accepted by a user-facing import (only when IDEA.md declares one) |
| `import.max_expanded_size` | `string` | &#96;4G&#96; | No | Largest total expanded size of an import |
| `import.max_file_size` | `string` | &#96;512M&#96; | No | Largest single extracted file |
| `import.max_files` | `int` | &#96;10000&#96; | No | Most files in an import archive |
| `import.max_ratio` | `int` | &#96;100&#96; | No | Largest expanded-to-compressed ratio (100 = 100:1) |
| `limit.auth_failures.global_requests` | `int` | &#96;1000&#96; | No | failed attempts server-wide |
| `limit.auth_failures.prefix_requests` | `int` | &#96;20&#96; | No | Failed comparisons against one token prefix, all IPs together |
| `limit.auth_failures.requests` | `int` | &#96;5&#96; | No | Failed authentications per IP before lockout |
| `limit.auth_failures.window` | `int` | &#96;900&#96; | No | Window in seconds of the `auth_failures` class |
| `limit.global_burst` | `int` | &#96;240&#96; | No | per minute per IP (per token when authenticated) (absolute ceiling across all endpoint types) |
| `limit.health.requests` | `int` | &#96;120&#96; | No | per minute per IP (per token when authenticated) (health/status endpoints) |
| `limit.health.window` | `int` | &#96;60&#96; | No | Window in seconds of the `health` class |
| `limit.idle_timeout` | `string` | &#96;120s&#96; | No | HTTP keep-alive idle timeout |
| `limit.max_active_requests` | `int` | &#96;128&#96; | No | Optional override |
| `limit.max_body_size` | `string` | &#96;10MB&#96; | No | Largest accepted request body |
| `limit.read.requests` | `int` | &#96;120&#96; | No | per minute per IP (per token when authenticated) |
| `limit.read.window` | `int` | &#96;60&#96; | No | Window in seconds of the `read` class |
| `limit.read_timeout` | `string` | &#96;30s&#96; | No | HTTP read timeout |
| `limit.strict.requests` | `int` | &#96;10&#96; | No | Token issue, reveal, rotate and revoke: requests per window |
| `limit.strict.window` | `int` | &#96;900&#96; | No | Window in seconds of the `strict` class |
| `limit.write.requests` | `int` | &#96;10&#96; | No | per minute per IP (per token when authenticated) |
| `limit.write.window` | `int` | &#96;60&#96; | No | Window in seconds of the `write` class |
| `limit.write_timeout` | `string` | &#96;30s&#96; | No | HTTP write timeout |
| `log.access.file` | `string` | &#96;access.log&#96; | No | Access log file name inside `log.dir` |
| `log.access.rotate` | `string` | &#96;monthly&#96; | No | Rotation policy of the access log, overriding `log.rotate` |
| `log.access.type` | `string` | &#96;apache&#96; | No | Access log layout: `apache`, `nginx`, `json` or `custom` |
| `logging.compress` | `bool` | &#96;true&#96; | No | Gzip rotated log files; live logs stay uncompressed |
| `logging.audit_log.file` | `string` | &#96;audit.log&#96; | No | Safe file name inside `logging.dir` |
| `logging.audit_log.format` | `string` | &#96;ocsf&#96; | No | OCSF 1.10 JSON Lines or `cef` |
| `logging.audit_log.group` | `string` | &#96;""&#96; | No | System installs: existing OS group that may read `audit.log` |
| `logging.audit_log.include_user_agent` | `bool` | &#96;true&#96; | No | Record a request's user agent in its audit event |
| `logging.audit_log.mask_usernames` | `bool` | &#96;false&#96; | No | Mask usernames in audit events; email addresses are always masked |
| `logging.audit_log.retention` | `string` | &#96;0&#96; | No | `0`, a file count, age (`30d`, `4w`, `6mo`) or `forever` |
| `logging.audit_log.rotate` | `string` | &#96;daily&#96; | No | Rotation policy for the audit log |
| `logging.audit_log.format` | `string` | &#96;ocsf&#96; | No | OCSF 1.10 JSON Lines or `cef` |
| `log.custom` | `string` | &#96;""&#96; | No | Format string used when a kind's `type` is `custom` |
| `log.debug.enabled` | `bool` | &#96;false&#96; | No | Debug log has an enabled flag since it's for troubleshooting only |
| `log.debug.type` | `string` | &#96;text&#96; | No | Debug log format |
| `log.dir` | `string` | &#96;{log_dir}&#96; | Yes | Log directory (`--log`, then `LOG_DIR`, then this key) |
| `log.error.file` | `string` | &#96;error.log&#96; | No | Error log file name inside `log.dir` |
| `log.error.type` | `string` | &#96;text&#96; | No | Error log format |
| `log.include_debug` | `bool` | &#96;false&#96; | No | Include debug lines in remote log delivery |
| `log.keep` | `string` | &#96;none&#96; | No | Rotated files kept; `none` keeps what the rotation policy leaves |
| `log.level` | `string` | &#96;""&#96; | No | `debug`, `info`, `warn` or `error`; empty follows the mode |
| `log.rotate` | `string` | &#96;weekly,50MB&#96; | No | Rotation policy for every log: `{daily\|weekly\|monthly}[,{size}]` |
| `log.security.type` | `string` | &#96;fail2ban&#96; | No | Security log format |
| `log.server.type` | `string` | &#96;text&#96; | No | Server log format |
| `log.syslog.address` | `string` | &#96;""&#96; | No | Syslog target `host:port` or Unix socket path; empty = no syslog |
| `log.syslog.app_name` | `string` | &#96;"{project_name}"&#96; | No | Syslog APP-NAME |
| `log.syslog.enabled` | `bool` | &#96;false&#96; | No | requires a valid address when enabled |
| `log.syslog.facility` | `string` | &#96;user&#96; | No | Syslog facility |
| `log.syslog.forward_debug` | `bool` | &#96;false&#96; | No | true also forwards the debug stream to this sink only |
| `log.syslog.tls_ca_file` | `string` | &#96;""&#96; | No | CA bundle for the syslog server |
| `log.syslog.tls_client_cert_file` | `string` | &#96;""&#96; | No | Client certificate for mutual TLS to syslog |
| `log.syslog.tls_client_key_file` | `string` | &#96;""&#96; | No | Client key for mutual TLS to syslog |
| `log.syslog.tls_verify_peer` | `bool` | &#96;true&#96; | No | Verify the syslog server certificate (TLS only) |
| `log.syslog.transport` | `string` | &#96;udp&#96; | No | `udp`, `tcp` or `tls` |
| `maintenance.cleanup.disk_threshold` | `int` | &#96;90&#96; | No | Start cleanup above this used-disk percent |
| `maintenance.cleanup.log_retention_days` | `int` | &#96;7&#96; | No | Days of logs kept by cleanup |
| `maintenance.notify.on_enter` | `bool` | &#96;true&#96; | No | Notify when maintenance mode starts |
| `maintenance.notify.on_exit` | `bool` | &#96;true&#96; | No | Notify when maintenance mode ends |
| `maintenance.self_healing.max_attempts` | `int` | &#96;0&#96; | No | Attempts before giving up; 0 = unlimited |
| `maintenance.self_healing.retry_interval` | `string` | &#96;30s&#96; | No | Time between recovery attempts |
| `metrics.allow_unauthenticated` | `bool` | &#96;false&#96; | No | Skip metrics token checks, for firewalled internal networks only |
| `metrics.duration_buckets` | `list` | &#96;[0.001, 0.005, 0.01, 0.025, 0.05, 0...&#96; | No | Histogram buckets for request duration (seconds) |
| `metrics.enabled` | `bool` | &#96;true&#96; | No | Serve the metrics endpoint |
| `metrics.grafana.token` | `string` | &#96;""&#96; | No | Bearer token for Grafana scrapes (secret) |
| `metrics.include_runtime` | `bool` | &#96;true&#96; | No | Include runtime metrics |
| `metrics.include_system` | `bool` | &#96;true&#96; | No | Include system metrics (CPU, memory, disk) |
| `metrics.loki.debug` | `bool` | &#96;false&#96; | No | true also forwards the debug stream to this sink only |
| `metrics.loki.enabled` | `bool` | &#96;false&#96; | No | Forward logs to Loki; requires a valid `metrics.loki.url` |
| `metrics.loki.environment` | `string` | &#96;""&#96; | No | Value of the `environment` label |
| `metrics.loki.password` | `string` | &#96;""&#96; | No | secret for Basic authentication |
| `metrics.loki.tenant` | `string` | &#96;""&#96; | No | Loki tenant ID (`X-Scope-OrgID`) |
| `metrics.loki.token.pull` | `string` | &#96;""&#96; | No | Token that protects `/server/metrics/loki` (secret, generated into `secrets.yml` when unset) |
| `metrics.loki.token.push` | `string` | &#96;""&#96; | No | Bearer token sent to Loki on every push (secret, set by the operator, never generated) |
| `metrics.loki.url` | `string` | &#96;""&#96; | No | Loki push URL; empty = no Loki forwarding |
| `metrics.loki.username` | `string` | &#96;""&#96; | No | secret for Basic authentication |
| `metrics.prometheus.token` | `string` | &#96;""&#96; | No | Per-service bearer tokens - generated into secrets.yml when unset |
| `metrics.root.enabled` | `bool` | &#96;true&#96; | No | Also serve metrics at the root path |
| `metrics.size_buckets` | `list` | &#96;[100, 1000, 10000, 100000, 1000000,...&#96; | No | Histogram buckets for request size (bytes) |
| `notify.database_error.enabled` | `bool` | &#96;true&#96; | No | Notify on repeated database errors |
| `notify.database_error.failures` | `int` | &#96;3&#96; | No | Failures before notifying |
| `notify.database_error.repeat` | `string` | &#96;24h&#96; | No | Minimum time between repeats |
| `notify.disk_low.enabled` | `bool` | &#96;true&#96; | No | Notify when free disk space is low |
| `notify.disk_low.repeat` | `string` | &#96;24h&#96; | No | Minimum time between repeats |
| `notify.disk_low.threshold_percent` | `int` | &#96;85&#96; | No | Used-space percent that triggers it |
| `notify.email.events_backup_complete` | `bool` | &#96;false&#96; | No | E-mail on backup complete |
| `notify.email.events_backup_failed` | `bool` | &#96;true&#96; | No | E-mail on backup failed |
| `notify.email.events_ip_blocked` | `bool` | &#96;false&#96; | No | E-mail on an IP block (through the `security_alert` template) |
| `notify.email.events_scheduler_error` | `bool` | &#96;true&#96; | No | E-mail on scheduler error |
| `notify.email.events_security_alert` | `bool` | &#96;true&#96; | No | E-mail on security alert |
| `notify.email.events_shutdown` | `bool` | &#96;false&#96; | No | E-mail on shutdown |
| `notify.email.events_ssl_expiring` | `bool` | &#96;true&#96; | No | E-mail on ssl expiring |
| `notify.email.events_ssl_renewal_failed` | `bool` | &#96;true&#96; | No | E-mail on ssl renewal failed |
| `notify.email.events_ssl_renewed` | `bool` | &#96;false&#96; | No | E-mail on ssl renewed |
| `notify.email.events_startup` | `bool` | &#96;false&#96; | No | E-mail on startup |
| `notify.email.events_update_available` | `bool` | &#96;false&#96; | No | E-mail on update available |
| `notify.email.events_update_failed` | `bool` | &#96;true&#96; | No | E-mail on update failed |
| `notify.email.events_update_installed` | `bool` | &#96;true&#96; | No | E-mail on update installed |
| `notify.email.events_update_staged` | `bool` | &#96;true&#96; | No | E-mail on update staged |
| `notify.email.from_email` | `string` | &#96;""&#96; | No | Sender address; empty = `no-reply@{fqdn}` |
| `notify.email.from_name` | `string` | &#96;""&#96; | No | Sender name; empty = the application title |
| `notify.email.reply_to` | `string` | &#96;""&#96; | No | Reply-To address of outgoing e-mail; empty = none |
| `notify.email.smtp_host` | `string` | &#96;""&#96; | No | SMTP host; empty autodetects a local server |
| `notify.email.smtp_password` | `string` | &#96;""&#96; | No | SMTP password (secret) |
| `notify.email.smtp_port` | `int` | &#96;587&#96; | No | SMTP port |
| `notify.email.smtp_tls` | `string` | &#96;auto&#96; | No | `auto`, `starttls`, `tls` or `none` |
| `notify.email.smtp_username` | `string` | &#96;""&#96; | No | SMTP user |
| `notify.webui.duration` | `int` | &#96;3&#96; | No | Success and info toast seconds (0 = manual) |
| `notify.webui.position` | `string` | &#96;top-right&#96; | No | Toast position |
| `notify.webui.warning_duration` | `int` | &#96;5&#96; | No | Warning toast seconds (0 = manual) |
| `page.contact.captcha` | `string` | &#96;simple&#96; | No | Captcha type: `simple`, `recaptcha` or `hcaptcha` |
| `page.contact.captcha_secret_key` | `string` | &#96;""&#96; | No | Captcha secret (secret) |
| `page.contact.captcha_site_key` | `string` | &#96;""&#96; | No | Provider keys, required only for recaptcha and hcaptcha (ignored for simple) |
| `page.contact.enabled` | `bool` | &#96;true&#96; | No | Enable the report form (security, abuse, DMCA, privacy) |
| `page.contact.success_message` | `string` | &#96;"Thank you for your message. We'll ...&#96; | No | Success message after form submission |
| `page.help.content` | `string` | &#96;""&#96; | No | Help page content (markdown supported) Project-specific - must be defined per application |
| `page.help.mcp` | `string` | &#96;""&#96; | No | MCP help section (#project), appended after the base MCP help sections |
| `privacy.consent.buttons_accept` | `string` | &#96;"I Agree"&#96; | No | Accept button text |
| `privacy.consent.buttons_decline` | `string` | &#96;"Decline"&#96; | No | Decline button text |
| `privacy.consent.message` | `string` | &#96;"In accordance with the EU GDPR law...&#96; | No | Non-essential cookies and tracking are OPT-IN |
| `privacy.consent.message_if_sold` | `string` | &#96;"In accordance with the EU GDPR law...&#96; | No | Banner message when `privacy.data.sold` is `true` (dynamic) |
| `privacy.consent.policy_text` | `string` | &#96;"Privacy Policy"&#96; | No | Privacy policy link |
| `privacy.consent.policy_url` | `string` | &#96;"/server/privacy"&#96; | No | Privacy policy URL |
| `privacy.consent.policy_version` | `string` | &#96;"1"&#96; | No | Policy version recorded with every consent event |
| `privacy.consent.preferences_text` | `string` | &#96;"Manage Preferences"&#96; | No | Preferences link text |
| `privacy.consent.show_preferences` | `bool` | &#96;true&#96; | No | Show "Manage Preferences" link for granular control |
| `privacy.consent.show_until_acknowledged` | `bool` | &#96;true&#96; | No | Show the banner until the visitor acts |
| `privacy.cookies.analytics_enabled` | `bool` | &#96;true&#96; | No | Offer the analytics cookie category |
| `privacy.cookies.preferences_enabled` | `bool` | &#96;true&#96; | No | Offer the preferences cookie category |
| `privacy.data.sharing` | `list` | &#96;- condition: "analytics" when: "Tra...&#96; | No | When data MAY be shared with third parties |
| `privacy.data.sold` | `bool` | &#96;false&#96; | No | Declare that user data is sold (true selects the sale notice) |
| `privacy.data.stored_on_server` | `bool` | &#96;true&#96; | No | Where is user data stored? All data on this server (not third-party cloud) |
| `privacy.retention.deletion_available` | `bool` | &#96;true&#96; | No | Can users delete their account? |
| `privacy.retention.export_available` | `bool` | &#96;true&#96; | No | Can users export their data? |
| `privacy.retention.period` | `string` | &#96;"Account data is retained while you...&#96; | No | How long user data is kept (shown on privacy page) |
| `privacy.third_party.services` | `list` | &#96;[]&#96; | No | Third-party services declared to visitors (list) |
| `proxy.ip_header` | `string` | &#96;auto&#96; | No | Header that carries the client IP |
| `proxy.trusted` | `list` | &#96;[]&#96; | No | Additional IPs/CIDRs to trust (the always-trusted ranges are never listed here) |
| `restore.max_archive_size` | `string` | &#96;20GB&#96; | No | Largest disaster-recovery archive file |
| `restore.max_expanded_size` | `string` | &#96;50GB&#96; | No | Largest total size of the expanded base plus incremental |
| `restore.max_files` | `int` | &#96;1000000&#96; | No | Most entries in the expansion |
| `restore.max_path_length` | `int` | &#96;4096&#96; | No | Longest entry path in bytes |
| `scheduler.backup_daily.enabled` | `bool` | &#96;true&#96; | No | Run the backup daily task |
| `scheduler.backup_daily.schedule` | `string` | &#96;"0 2 * * *"&#96; | No | Cron expression or `@every {duration}` |
| `scheduler.backup_hourly.enabled` | `bool` | &#96;false&#96; | No | Run the backup hourly task |
| `scheduler.backup_hourly.schedule` | `string` | &#96;"@hourly"&#96; | No | Cron expression or `@every {duration}` |
| `scheduler.blocklist_update.enabled` | `bool` | &#96;true&#96; | No | Run the blocklist update task |
| `scheduler.blocklist_update.retry_delay` | `string` | &#96;1h&#96; | No | Wait before the retry |
| `scheduler.blocklist_update.retry_on_fail` | `bool` | &#96;true&#96; | No | Retry the blocklist update task after a failure |
| `scheduler.blocklist_update.schedule` | `string` | randomized minute from 03:00 through 05:59, saved at first run; `@manual` when `security.blocklists.auto_update` is false | No | Cron expression, `@every {duration}`, or `@manual` |
| `scheduler.catch_up_window` | `string` | &#96;1h&#96; | No | Catch-up window |
| `scheduler.cve_update.enabled` | `bool` | &#96;true&#96; | No | Run the cve update task |
| `scheduler.cve_update.retry_delay` | `string` | &#96;5m&#96; | No | Wait before the retry |
| `scheduler.cve_update.retry_on_fail` | `bool` | &#96;true&#96; | No | Retry the cve update task after a failure |
| `scheduler.cve_update.schedule` | `string` | randomized minute from 03:00 through 05:59, saved at first run | No | Cron expression or `@every {duration}` |
| `scheduler.database_check.schedule` | `string` | &#96;"@every 1m"&#96; | No | Cron expression or `@every {duration}` |
| `scheduler.disk_check.schedule` | `string` | &#96;"@every 5m"&#96; | No | Cron expression or `@every {duration}` |
| `scheduler.geoip_update.enabled` | `bool` | &#96;true&#96; | No | Run the geoip update task |
| `scheduler.geoip_update.retry_delay` | `string` | &#96;1h&#96; | No | Wait before the retry |
| `scheduler.geoip_update.retry_on_fail` | `bool` | &#96;true&#96; | No | Retry the geoip update task after a failure |
| `scheduler.geoip_update.schedule` | `string` | randomized minute from 03:00 through 05:59 on Sunday, saved at first run | No | Cron expression or `@every {duration}` |
| `scheduler.healthcheck_self.enabled` | `bool` | &#96;true&#96; | No | Run the healthcheck self task |
| `scheduler.healthcheck_self.schedule` | `string` | &#96;"@every 5m"&#96; | No | Cron expression or `@every {duration}` |
| `scheduler.keyserver_retry.enabled` | `bool` | &#96;true&#96; | No | Run the keyserver retry task |
| `scheduler.keyserver_retry.schedule` | `string` | &#96;"@every 15m"&#96; | No | Cron expression or `@every {duration}` |
| `scheduler.log_rotation.enabled` | `bool` | &#96;true&#96; | No | Run the log rotation task |
| `scheduler.log_rotation.schedule` | `string` | &#96;"0 0 * * *"&#96; | No | Cron expression or `@every {duration}` |
| `scheduler.public_ip_refresh.enabled` | `bool` | &#96;true&#96; | No | Run the public ip refresh task |
| `scheduler.public_ip_refresh.schedule` | `string` | &#96;"@every 12h"&#96; | No | Cron expression or `@every {duration}` |
| `scheduler.ssl_renewal.enabled` | `bool` | &#96;true&#96; | No | Run the ssl renewal task |
| `scheduler.ssl_renewal.schedule` | `string` | &#96;"0 3 * * *"&#96; | No | Cron expression or `@every {duration}` |
| `scheduler.update_check.schedule` | `string` | randomized minute from 03:00 through 05:59, saved at first run | No | Cron expression or `@every {duration}` |
| `scheduler.timezone` | `string` | &#96;America/New_York&#96; | No | Timezone of scheduled tasks |
| `scheduler.token_cleanup.enabled` | `bool` | &#96;true&#96; | No | Run the token cleanup task |
| `scheduler.token_cleanup.schedule` | `string` | &#96;"@every 15m"&#96; | No | Cron expression or `@every {duration}` |
| `scheduler.tor_health.enabled` | `bool` | &#96;true&#96; | No | Run the tor health task |
| `scheduler.tor_health.schedule` | `string` | &#96;"@every 10m"&#96; | No | Cron expression or `@every {duration}` |
| `scheduler.update_check.enabled` | `bool` | &#96;true&#96; | No | Run the update check task |
| `scheduler.update_check.schedule` | `string` | &#96;"0 6 * * *"&#96; | No | Cron expression or `@every {duration}` |
| `security.encryption_key` | `string` | &#96;(generated)&#96; | No | At-rest encryption key, generated and stored in `secrets.yml`. |
| `security.encryption_key_version` | `string` | `1` | No | Version of the generated at-rest encryption key, stored in `secrets.yml`. |
| `security.allowlist` | `string` | &#96;# IPv4 - cidr: 10.0.0.0/8 descripti...&#96; | No | IPs and CIDR ranges that bypass blocklists and country blocking |
| `security.blocked_ips` | `list` | &#96;[]&#96; | No | IPs and CIDR ranges blocked at start (list) |
| `security.blocklists.enabled` | `bool` | &#96;true&#96; | No | Master enable/disable for all blocklists |
| `security.blocklists.auto_update` | `bool` | &#96;true&#96; | No | Enable recurring daily refreshes; missing sources are still fetched once at startup |
| `security.blocklists.extra_sources` | `list` | &#96;[]&#96; | No | Additional blocklist sources (the built-in firehol_level1 is active when enabled) |
| `security.reports.retention_days` | `int` | &#96;365&#96; | No | Days closed security reports are kept |
| `seo.author` | `string` | &#96;""&#96; | No | Author/organization name |
| `seo.canonical` | `string` | &#96;""&#96; | No | Absolute https URL that replaces the request origin in canonical and og:url links |
| `seo.feed.max_items` | `int` | &#96;50&#96; | No | Entries per feed |
| `seo.feed.title` | `string` | &#96;""&#96; | No | Channel/feed title |
| `seo.keywords` | `list` | &#96;[]&#96; | No | Meta keywords (list) |
| `seo.meta_tags` | `map` | &#96;{}&#96; | No | Extra <meta name="..." content="..."> tags |
| `seo.noindex` | `bool` | &#96;false&#96; | No | true = every page is marked noindex,nofollow (a private instance) |
| `seo.og_image` | `string` | &#96;""&#96; | No | OpenGraph image URL for social sharing |
| `seo.opengraph.enabled` | `bool` | &#96;true&#96; | No | false = no og:* tags |
| `seo.opengraph.site_name` | `string` | &#96;""&#96; | No | og:site_name |
| `seo.opengraph.type` | `string` | &#96;website&#96; | No | og:type |
| `seo.sitemap.include_images` | `bool` | &#96;false&#96; | No | Add <image:image> entries for each page's images (see "Sitemap images") |
| `seo.sitemap.max_urls` | `int` | &#96;50000&#96; | No | Sitemap protocol limit |
| `seo.title_separator` | `string` | &#96;" - "&#96; | No | Separator between the title and the tagline in <title> |
| `seo.twitter.card` | `string` | &#96;summary_large_image&#96; | No | summary or summary_large_image |
| `seo.twitter.creator` | `string` | &#96;""&#96; | No | @handle of the content creator |
| `seo.twitter.enabled` | `bool` | &#96;true&#96; | No | false = no twitter:* tags |
| `seo.twitter_handle` | `string` | &#96;""&#96; | No | Twitter @handle for cards |
| `seo.verification.baidu` | `string` | &#96;""&#96; | No | Baidu Webmaster |
| `seo.verification.bing` | `string` | &#96;""&#96; | No | Bing Webmaster Tools |
| `seo.verification.custom` | `list` | &#96;[]&#96; | No | Custom meta tags (see below) |
| `seo.verification.facebook` | `string` | &#96;""&#96; | No | Facebook domain verification |
| `seo.verification.google` | `string` | &#96;""&#96; | No | Google Search Console verification code |
| `seo.verification.pinterest` | `string` | &#96;""&#96; | No | Pinterest verification |
| `seo.verification.yandex` | `string` | &#96;""&#96; | No | Yandex Webmaster |
| `server.address` | `string` | &#96;"[::]"&#96; | Yes | Listen address; quote it, a bare `[::]` is a YAML list (default dual-stack) |
| `server.api_version` | `string` | &#96;v1&#96; | No | API version prefix of `/api/{api_version}/` routes |
| `server.base_path` | `string` | &#96;/&#96; | No | Path prefix when served below a sub-path; empty or `/` serves from the root |
| `server.daemonize` | `bool` | &#96;false&#96; | Yes | Detach from the terminal at start (a service manager is the normal way) |
| `server.fqdn` | `string` | &#96;{hostname}&#96; | No | Host name detected at first run, informational: `DOMAIN` fixes the public host |
| `server.mode` | `string` | &#96;production&#96; | No | `production`, `development` or `debug` (explicit opt-in) |
| `server.pid` | `bool` | &#96;true&#96; | Yes | Create and check the PID file at start (false: none outside containers) |
| `server.port` | `string` | &#96;{random}&#96; | Yes | Listen port; empty picks a free port in the 64xxx range at first run, then keeps it |
| `server.token` | `string` | &#96;(generated)&#96; | No | Operator token (secret): generated at first run when empty, kept in `secrets.yml` |
| `ssl.cert` | `string` | &#96;""&#96; | Yes | Manual certificate path (user managed, no auto-renewal) |
| `ssl.enabled` | `bool` | &#96;false&#96; | Yes | Serve HTTPS directly (false: plain HTTP behind a reverse proxy) |
| `ssl.key` | `string` | &#96;""&#96; | Yes | Manual key path (optional) |
| `ssl.letsencrypt.challenge` | `string` | &#96;http-01&#96; | No | http-01, tls-alpn-01, dns-01 |
| `ssl.letsencrypt.dns_credentials` | `map` | &#96;{}&#96; | No | Provider credentials as `KEY: value` pairs (secrets) |
| `ssl.letsencrypt.dns_credentials_DNSUPDATE_NAMESERVER` | `string` | &#96;"ns1.example.com:53"&#96; | No | DNS provider credential `DNSUPDATE_NAMESERVER` (secret) |
| `ssl.letsencrypt.dns_credentials_DNSUPDATE_TSIG_ALGORITHM` | `string` | &#96;"hmac-sha256."&#96; | No | DNS provider credential `DNSUPDATE_TSIG_ALGORITHM` (secret) |
| `ssl.letsencrypt.dns_credentials_DNSUPDATE_TSIG_KEY` | `string` | &#96;"acme"&#96; | No | DNS provider credential `DNSUPDATE_TSIG_KEY` (secret) |
| `ssl.letsencrypt.dns_credentials_DNSUPDATE_TSIG_SECRET` | `string` | &#96;"{base64_secret}"&#96; | No | DNS provider credential `DNSUPDATE_TSIG_SECRET` (secret) |
| `ssl.letsencrypt.dns_credentials_{NAME}` | `string` | (provider) | No | One provider credential per `NAME` (for example `DNSUPDATE_TSIG_KEY`), kept in `secrets.yml` |
| `ssl.letsencrypt.dns_provider` | `string` | &#96;""&#96; | No | DNS provider ID; used by the `dns-01` challenge only |
| `ssl.letsencrypt.domains` | `list` | &#96;[]&#96; | No | Certificate domains |
| `ssl.letsencrypt.email` | `string` | &#96;""&#96; | No | ACME account e-mail; empty uses `contact.admin.email` |
| `ssl.letsencrypt.enabled` | `bool` | &#96;false&#96; | No | Obtain and renew certificates from Let's Encrypt |
| `ssl.letsencrypt.staging` | `bool` | &#96;false&#96; | No | Use staging server for testing |
| `ssl.min_version` | `string` | &#96;"TLS1.2"&#96; | Yes | TLS1.2, TLS1.3 |
| `third_party.maps.attribution` | `string` | &#96;"© OpenStreetMap contributors"&#96; | No | Map attribution text |
| `third_party.maps.enabled` | `bool` | &#96;false&#96; | No | The project's source sets the default |
| `third_party.maps.geocoder_url` | `string` | &#96;"https://nominatim.openstreetmap.org"&#96; | No | Geocoder URL |
| `third_party.maps.provider` | `string` | &#96;openstreetmap&#96; | No | openstreetmap or custom |
| `third_party.maps.proxy` | `bool` | &#96;false&#96; | No | `true`: the server fetches the tiles and no browser contacts the provider (required for Tor and I2P visitors) |
| `third_party.maps.tile_url` | `string` | &#96;"https://tile.openstreetmap.org/{z}...&#96; | No | Map tile URL template |
| `token.cookie_max_age` | `string` | &#96;1y&#96; | No | Owner cookie lifetime; sliding, refreshed on use |
| `token.idle_purge_days` | `int` | &#96;0&#96; | No | Delete owners with no resources after this many idle days; 0 = never |
| `token.max_linked` | `int` | &#96;25&#96; | No | Most active linked tokens per owner |
| `termbin.enabled` | `bool` | &#96;true&#96; | Yes | Enable the raw-TCP termbin/fiche listener |
| `termbin.max_size` | `int64` | &#96;32768&#96; | No | Maximum bytes accepted per connection |
| `termbin.port` | `int` | &#96;9999&#96; | Yes | TCP port for the raw-TCP listener |
| `termbin.timeout` | `string` | &#96;5s&#96; | No | Read timeout for one upload |
| `tor.binary` | `string` | &#96;""&#96; | No | Path to Tor binary (auto-detected if empty) Leave empty for auto-detection (recommended) |
| `tor.contact_email` | `string` | &#96;""&#96; | No | E-mail shown on Tor responses; empty = none |
| `tor.enabled` | `bool` | &#96;true&#96; | No | Truthy or falsy: start the hidden service when the `tor` binary exists; false never starts Tor |
| `tor.expose` | `bool` | &#96;false&#96; | No | Publish the `.onion` address in public pages and `/api/autodiscover`, and its hostname in `/server/healthz` |
| `tor.use_network` | `bool` | &#96;false&#96; | No | Send outbound requests through Tor |
| `tracking.id` | `string` | &#96;""&#96; | No | Tracking/Site ID (format depends on type) |
| `tracking.type` | `string` | &#96;""&#96; | No | `google`, `matomo`, `piwik`, `owa`, `fathom`, `plausible`, `umami`, `simple`, `cloudflare` or `none` |
| `tracking.url` | `string` | &#96;""&#96; | No | Self-hosted analytics URL (required for matomo, piwik, owa, umami) |
| `update.auto_install` | `bool` | &#96;false&#96; | No | Install updates the update check finds (false: notify only) |
| `update.branch` | `string` | &#96;stable&#96; | No | Release channel |
| `update.cli_min_version` | `string` | &#96;""&#96; | No | Lowest CLI version the server accepts; empty = no minimum |
| `update.defer` | `duration (bare number is days)` | &#96;0&#96; | No | Delay scheduled stable and beta update checks; a bare number means days |
| `url_detection.learning` | `bool` | &#96;true&#96; | No | Enable smart domain learning |
| `url_detection.live_reload` | `bool` | &#96;true&#96; | No | Allow live reload without restart |
| `url_detection.log_changes` | `bool` | &#96;true&#96; | No | Log domain changes to application log |
| `url_detection.min_samples` | `int` | &#96;3&#96; | No | Trusted-proxy requests before a learned host counts; accepted range 1-1000, otherwise the default is used |
| `url_detection.sample_window` | `string` | &#96;5m&#96; | No | Time window for pattern analysis; accepted range 1m-24h, otherwise the default is used |
| `web.announcements.enabled` | `bool` | &#96;true&#96; | No | Show announcement banners |
| `web.announcements.messages` | `list` | &#96;[]&#96; | No | List of announcement messages |
| `web.cors` | `string` | &#96;"*"&#96; | No | `*` (default: origin resolution continues), `fqdn`, `remote`, an origin list or a mix; empty = no CORS |
| `web.csp.enabled` | `bool` | &#96;true&#96; | No | Send the `Content-Security-Policy` header |
| `web.csp.mode` | `string` | &#96;enforce&#96; | No | enforce \| report-only |
| `web.csp.reports_enabled` | `bool` | &#96;true&#96; | No | Accept and store CSP violation reports |
| `web.csp.reports_sample_rate` | `float` | &#96;1.0&#96; | No | Share of CSP violation reports that are stored, `0.0` to `1.0` |
| `web.csrf.enabled` | `bool` | &#96;true&#96; | No | CSRF protection; disable only for an API-only deployment with no browser forms |
| `web.csrf.exempt_paths` | `list` | &#96;[]&#96; | No | Frontend paths exempt from CSRF (globs); `/api/**` never needs one |
| `web.csrf.secure` | `string` | &#96;auto&#96; | No | `Secure` flag of the CSRF cookie: `auto` follows the scheme |
| `web.headers.clear_site_data_execution_contexts` | `bool` | &#96;false&#96; | No | set true to also reload SPA tabs on logout |
| `web.headers.clear_site_data_on_consent_withdrawal` | `bool` | &#96;true&#96; | No | Send `Clear-Site-Data` when consent is withdrawn |
| `web.headers.clear_site_data_on_token_revocation` | `bool` | &#96;true&#96; | No | Send `Clear-Site-Data` when a token is revoked |
| `web.headers.coep` | `string` | &#96;"unsafe-none"&#96; | No | Cross-Origin-Embedder-Policy |
| `web.headers.coop` | `string` | &#96;"unsafe-none"&#96; | No | Modern / privacy / cross-origin headers — see subsections below |
| `web.headers.corp` | `string` | &#96;"cross-origin"&#96; | No | Cross-Origin-Resource-Policy |
| `web.headers.cross_domain_policies` | `string` | &#96;"none"&#96; | No | X-Permitted-Cross-Domain-Policies |
| `web.headers.dns_prefetch_control` | `string` | &#96;""&#96; | No | "" = omit (browser default) |
| `web.headers.honor_dnt` | `bool` | &#96;false&#96; | No | DNT is dead in modern browsers — off by default |
| `web.headers.honor_sec_gpc` | `bool` | &#96;true&#96; | No | Treat a `Sec-GPC: 1` request as an opt-out of sale and sharing |
| `web.headers.nel_enabled` | `bool` | &#96;true&#96; | No | Send Network Error Logging headers |
| `web.headers.nel_include_subdomains` | `bool` | &#96;true&#96; | No | NEL covers subdomains |
| `web.headers.nel_max_age_seconds` | `int` | &#96;2592000&#96; | No | NEL `max_age` in seconds (30 days) |
| `web.headers.nel_sample_rate` | `float` | &#96;1.0&#96; | No | 0.0..1.0 — sample failures to control volume |
| `web.headers.origin_agent_cluster` | `bool` | &#96;true&#96; | No | Send the `Origin-Agent-Cluster` header |
| `web.headers.sec_fetch_validation` | `bool` | &#96;true&#96; | No | Reject cross-site state-changing requests on frontend routes only (a CSRF defense layer) |
| `web.headers.server_timing_in_debug_only` | `bool` | &#96;true&#96; | No | never emit Server-Timing in production |
| `web.hsts.enabled` | `bool` | &#96;true&#96; | No | Send the `Strict-Transport-Security` header |
| `web.hsts.include_subdomains` | `bool` | &#96;true&#96; | No | Add `includeSubDomains` to the HSTS header |
| `web.hsts.max_age_seconds` | `int` | &#96;63072000&#96; | No | HSTS lifetime in seconds (2 years, preload-list eligible) |
| `web.hsts.preload` | `bool` | &#96;true&#96; | No | Add `preload` to the HSTS header |
| `web.llms.custom_sections` | `list` | &#96;[]&#96; | No | Sections appended after the generated ones, in this order |
| `web.llms.include_endpoints` | `bool` | &#96;true&#96; | No | Auto-generate endpoint list from routes |
| `web.llms.include_schemas` | `bool` | &#96;false&#96; | No | Include request/response schemas (verbose) |
| `web.reports.rate_limit_per_ip_burst` | `int` | &#96;10&#96; | No | Token-bucket capacity per IP |
| `web.reports.rate_limit_per_minute` | `int` | &#96;60&#96; | No | Public reports endpoints: refill rate per IP |
| `web.robots.allow` | `list` | &#96;- / - /api&#96; | No | `robots.txt` Allow lines |
| `web.robots.deny` | `list` | &#96;- /server/{admin_path}&#96; | No | `robots.txt` Disallow lines |
| `web.security.expires` | `string` | &#96;"{1year}"&#96; | No | Auto-calculated 1 year from generation |
| `web.security.keyservers` | `list` | &#96;- keys.openpgp.org&#96; | No | PGP keyservers the security key is published to |
| `web.security.policy` | `string` | &#96;""&#96; | No | Disclosure policy page body (Markdown); empty uses the built-in safe-harbor text |
| `web.security.report_url` | `string` | &#96;"https://github.com/{project_org}/{...&#96; | No | Primary contact — GitHub private vulnerability reporting |
| `web.ui.accent` | `string` | &#96;""&#96; | No | Brand color `#RRGGBB`; empty = built-in |
| `web.ui.theme` | `string` | &#96;dark&#96; | No | Default theme for visitors without a theme cookie |
### Health checks {#health-checks}

`healthz.root.enabled` is the public health-route toggle. It defaults to
`false`; when enabled, `/healthz` directly serves the same response as
`/server/healthz`. The canonical `/server/healthz` route is always available.

### Paste size

Set the native create-body limit in `server.yml`; changes take effect on the next config reload:

```yaml
paste:
  max_size: 10mb # Default: 10 MiB; use 0 for no native paste-size limit.
```

Size suffixes are binary (`kb`, `mb`, `gb`, or `tb`). Bare numbers mean MiB. The limit applies to JSON, raw, URL-encoded, and multipart create requests. Compatibility endpoints use the lower of `paste.max_size` and their fixed 10 MiB request-body cap.

A first run creates only `server.yml` and `secrets.yml`. Existing values remain in the file where the operator placed them; the server does not assign sections to named drop-in files. Any setting may appear in `server.yml` or any `server.d/*.yml` file.

Credentials live in private `secrets.yml` and override the same key from other files. For fields with special
validation or privacy behavior, see the relevant section above and the
[Security](security.md), [Integrations](integrations.md), and [API](api.md)
references.

`web.cors` defaults to `*`; configured origins are checked against the list. An explicit origin may receive `Access-Control-Allow-Credentials: true`; wildcard origins never do. Preflight responses list the exact supported content, authorization, CSRF, and fetch headers.

Operator page content lives under `branding.content` in `server.yml` or a `server.d/` drop-in; see [Branding and SEO](#branding-and-seo) for formats and language selection.

`page.contact` configures the contact form. Its antispam settings control signed form tokens, rate limits, blocked content, strikes, and duplicate detection. About, privacy, terms, header, and footer content use `branding.content`; help Markdown remains under `page.help.content` and may be one string for every language or a language map. A map selects the resolved request language, then `default`, then the built-in help content; it never falls back to an arbitrary map entry.

Configuration may be split between `server.yml` and the optional `server.d/`
directory beside it. The server loads `server.yml` first, then regular `*.yml`
and `*.yaml` drop-ins in byte-wise filename order, then `secrets.yml`, runtime
environment overrides and command-line flags. Maps merge recursively; later
scalars and lists replace earlier values. Hidden files, backups, other
extensions and subdirectories are ignored. Invalid values fall through to the
next lower layer with a warning naming the source, line and key. An unreadable
YAML file is skipped at startup and keeps its last good copy during reload.
The server never splits settings between files. Backups include `server.d/`,
`secrets.yml`, and `assets/` when present.

Unknown keys and invalid field types are ignored with one sanitized warning per entry naming its file, line, and key. Invalid values use the configured default, and the source file is left unchanged; these entries do not block startup or maintenance commands.

### Branding and SEO (`branding`, `seo`) {#branding-and-seo}

```yaml
server:
  branding:
    # display name; empty falls back to the project name
    title: "cairnbin"
    # One string applies to every language; a map is resolved per request.
    tagline: {en: "Share pastes quickly", de: "Pastes schnell teilen"}
    description: {en: "A public paste service", de: "Ein öffentlicher Paste-Dienst"}
  seo:
    keywords: []
    author: ""
    og_image: ""
    twitter_handle: ""
    # only valid, non-empty codes are rendered; invalid ones are logged at startup
    verification:
      google: ""
      bing: ""
      custom: []
    sitemap:
      # 1-50000; out-of-range values warn and use 50000
      max_urls: 50000
      # add the OpenGraph image to the homepage entry
      include_images: false
    feed:
      # Entries per feed; 1-200
      max_items: 50
      # defaults to the application title
      title: ""
```

Branding images may use embedded defaults, local files or validated remote
URLs. Remote sources fall back to the embedded image when fetching or decoding
fails. Scaled variants are cached locally; remote images refresh lazily when
requested after 24 hours. This interval is fixed and is not a scheduler
setting.

`/sitemap.xml` is always served and contains only anonymous public HTML pages
allowed by the robots allow and deny rules. `/feed.xml` (Atom 1.0) and
`/rss.xml` (RSS 2.0) are also always served with the same recent public pastes;
they use a five-minute public cache, ETag and Last-Modified validators.

### CSRF (`web.csrf`)

```yaml
web:
  csrf:
    enabled: true
    secure: auto
    exempt_paths: []
```

### Security blocklists (`security.blocklists`)

`extra_sources` configures additional operator-managed lists. Each source has
an `id`, `type` (`ip` or `domain`), an HTTPS `url`, and an
`enabled` flag. Domain entries are normalized to lowercase ASCII IDNA names;
`example.com` matches exactly, while `*.example.com` matches its subdomains
only. Wildcards over public suffixes are rejected. Domain filtering checks the
authority from `Origin`, or `Referer` when no `Origin` exists, submitted email
domains, and URL-valued request fields. It never checks the request `Host` or
performs reverse DNS. A match rejects the request with `403` before its
handler runs. The built-in `firehol_level1` IP source remains active.

Each successful source update writes its own UTC RFC 3339 freshness file as
`{id}.last_updated` beside `{id}.txt`. Health checks use that timestamp, so one
source's successful update never refreshes another source's health. Sources
that fail an update keep their previous list and timestamp.

`enabled: false` disables every source: no download, request match, health
check, or cached source summary is produced. `auto_update: false` gives the
update task an `@manual` schedule while still downloading any source without a
usable copy once at startup; a manual scheduler run remains available.

### Tor (`tor`)

Tor hidden-service support is controlled by `tor.enabled` when a Tor binary is
available. The onion hostname is read from the HiddenServiceDir
`hostname` file after Tor publishes it; it is not stored in or configured by
`server.yml`. The only Tor contact key is:

| Key | Behavior |
|-----|----------|
| `tor.expose` | Defaults to `false`; when true, publishes the live onion address on public pages and in `/api/autodiscover`, and its hostname in `/server/healthz`, while Tor is enabled and the address is available. |
| `tor.contact_email` | Contact address shown on Tor responses. When unset, no email is shown on Tor — the clearnet contact/security/abuse emails are never disclosed to Tor visitors. |

### Logging (`log`)

Log file paths use `file`; formats use `type`. `custom` applies only when a
log kind's type is `custom`. Global `log.rotate` and `log.keep` values provide
defaults that per-log settings can override.

| Key | Default | Formats |
|-----|---------|---------|
| `log.level` | `info` | `debug`/`info`/`warn`/`error` |
| `log.access` | `access.log`, `apache`, rotate `monthly`, keep `none` | `apache`, `nginx`, `json`, `custom` |
| `log.server` | `server.log`, `text`, rotate `weekly,50MB`, keep `none` | `text`, `json` |
| `log.error` | `error.log`, `text`, rotate `weekly,50MB`, keep `none` | `text`, `json` |
| `log.audit` | required, `audit.log`, `ocsf`, rotate `daily`, retention `0` | `ocsf` or `cef` |
| `log.security` | `security.log`, `fail2ban`, rotate `weekly,50MB`, keep `none` | `fail2ban`, `syslog`, `cef`, `json`, `text` |
| `log.debug` | `enabled: false`, `debug.log`, `text`, rotate `weekly,50MB`, keep `none` | `text`, `json`; only written when debug mode is active |

**`rotate` values:** `never`, `daily`, `weekly`, `monthly`, `yearly`,
`{N}MB`, `{N}GB`, or a time+size combo like `weekly,50MB` (whichever
hits first). Rotation renames the file to `{name}.YYYY-MM-DD` and
reopens a fresh file.

**`keep` values:** `none` (delete rotated files immediately), `{N}`
(keep newest N rotated files), `{N}d`/`{N}w`/`{N}m` (age-based), or
`forever`.

**`format: custom`** (access log) substitutes these variables in
`custom`: `{time}` `{date}` `{datetime}` `{remote_ip}` `{method}`
`{path}` `{query}` `{status}` `{bytes}` `{latency}` `{latency_ms}`
`{user_agent}` `{referer}` `{request_id}` `{fqdn}` `{protocol}`
`{tls_version}` `{country}` `{asn}`.

All log lines are strict raw text: ANSI escape sequences, control
characters, and emoji are stripped before writing. Invalid `rotate`,
`keep`, or `format` values warn and fall back to defaults — startup
never fails. Rotation is checked on every write (size) and by the
`log_rotation` scheduler task (time + retention pruning).

### Updates (`update`)

| Key | Default | Meaning |
|-----|---------|---------|
| `branch` | `stable` | Release channel: `stable`, `beta`, or `devel` (aliases `daily`, `rolling`, `dev`, `development`) |
| `auto_install` | `false` | Let the `update_check` task install eligible releases; off means notify only |
| `cli_min_version` | empty | Minimum CLI version, returned as `cli_min_version` by `/api/autodiscover` |

Channels are cumulative: `beta` also sees stable releases, and `devel` also
sees beta and stable. `--update branch {name}` writes `update.branch`.
Updates are verified against the release's `sha256.txt` before install. Automatic
updates are staged for the privileged restart; the candidate is retained only
after listener readiness succeeds, otherwise the previous binary is restored.

### CLI distribution (`cli`)

The server hands out `cairnbin-cli` builds for CLI self-update. `/api/autodiscover`
lists each available build under `cli_versions` (`{os}-{arch}` → `version` and
`sha256`), and `GET /api/{api_version}/cli/binaries/cairnbin-cli-{os}-{arch}[.exe]` streams it.
Builds come from the operator-provisioned `cli.binary_download.dir` directory,
which defaults to `{data_dir}/cli/` and contains the release binaries,
`version.txt` and `sha256.txt`.

| Key | Default | Meaning |
|-----|---------|---------|
| `binary_download.dir` | `{data_dir}/cli` | Directory containing the operator-provisioned binaries and release manifests |
| `binary_download.require_auth` | `false` | Require the server token (bearer) for `/api/{api_version}/cli/binaries/*`; public by default so new users can install the CLI first |

### Backups (`backup`)

Retention keys under `backup.retention`:

| Key | Default | Meaning |
|-----|---------|---------|
| `max_backups` | `1` | Daily full backups kept (at least 1; zero/falsey values warn and use `1`) |
| `keep_weekly` | `0` | Sunday backups kept |
| `keep_monthly` | `0` | First-of-month backups kept |
| `keep_yearly` | `0` | Jan 1st backups kept |
| `max_total_size` | `10%` | Hard size cap on retained backups |

`max_total_size` accepts a percent of the backup volume (`10%`) or an
absolute size (`50G`, `500MB`); falsey values (`0`, `off`, `none`)
disable the cap. The cap counts full backups and rolling incrementals,
then prunes the oldest full archives first. Daily and hourly incrementals
remain in their fixed replacement slots, and a full named as an incremental
base is protected. The newest full can be removed when the hard cap requires
it and it is not a protected base. If protected backup pairs alone exceed the
cap, the server logs `backup.cap_exceeded_protected_base` and keeps the pair.

Before each daily backup the server checks free disk space: the backup
is skipped (with a `backup.skipped_disk_full` audit event) when free
space is less than 2x the last backup size or disk usage exceeds
`maintenance.cleanup.disk_threshold` (default 90%).

`--maintenance backup` archives `server.yml`, `server.d/`, `secrets.yml`, `assets/`, `template/`, `theme/`, and the security directory, including the PGP key files and keyserver publish state. With SQLite, it stores the local database as `server.db`. With any remote driver (libSQL/Turso, PostgreSQL, MySQL/MariaDB, or MSSQL), the remote database and its derived local SQLite mirror are not copied; the backup records the normalized driver as `source_driver` and exports application-secret rows to `app_secrets.json`. On restore to a remote database, those rows are applied only when its application-secret rows are absent, and existing remote data is left untouched. A remote restore compares the archived installation secret and PGP fingerprint with the live remote values; if either differs, it preserves the live `secrets.yml` and security files. A SQLite backup may seed an empty remote database; `source_driver` only controls this seeding decision and never skips validation. The archived copy of `secrets.yml` has `server.token` blanked; restore preserves the target installation's token or generates and prints one if none exists. The source file is unchanged. Add `--include-ssl` for the full `{config_dir}/ssl/` directory and `--include-data` for `{data_dir}/` (excluding `db/` and the backup directory).

The individual files referenced by `db.ssl_ca`, `db.ssl_cert`, `db.ssl_key`, `cache.tls_ca`, `cache.tls_cert`, `cache.tls_key`, and the syslog TLS file keys are always included from `{config_dir}/ssl/`, whether or not `--include-ssl` is set. When `ssl.cert` or `ssl.key` points outside that directory, only the referenced file is included under `ssl-external/`; restore places it in `{config_dir}/ssl/external/`, keeps the key owner-only, and rewrites the restored setting to that path. Files inside `{config_dir}/ssl/` are covered by `--include-ssl` instead.

Encrypted archives use the authenticated `BKUP1` header: it records the salt,
Argon2id memory/iteration/parallelism values as big-endian 32-bit integers,
nonce, eight-character key ID, and an optional UTF-8 base filename (maximum
255 bytes). The complete header is authenticated as AES-GCM additional data.

Restore applies hard limits from `restore`, aborting extraction
when any is crossed. For an incremental restore, expanded size, file count,
and expansion ratio are counted across the base full plus the incremental;
the archive-size limit applies to their combined compressed size.

| Key | Default | Meaning |
|-----|---------|---------|
| `max_archive_size` | `1G` | Largest accepted archive |
| `max_expanded_size` | `4G` | Largest total expanded size |
| `max_files` | `10000` | Largest file count |
| `max_file_size` | `512M` | Largest single extracted file |
| `max_ratio` | `100` | Largest expanded-to-compressed ratio (`100:1`) |

`--maintenance restore [file]` and `--maintenance backup test [file]` use the
full backup with the latest UTC date in its filename when `file` is omitted;
files with the same date are ordered by modification time. Naming an
incremental restores or tests its full base and then applies the incremental
changes and deletions. Backup testing performs the restore in an isolated
temporary directory and checks the security keypair using that archive's own
installation secret.

`--maintenance setup` initializes an incomplete first run or gives root-only,
read-only recovery guidance. It creates `server.yml` only when missing and
never resets existing configuration, credentials, database contents, or
runtime data. Root confirms before a missing configuration file is created.
The `restore` and `mode` subcommands have separate authorization requirements.

## Languages and Accessibility

The server, web UI, API messages, and CLI are translated into English (`en`),
Spanish (`es`), French (`fr`), German (`de`), Italian (`it`), Chinese
(`zh`), Arabic (`ar`, right-to-left), and Japanese (`ja`). Unsupported values silently fall back to
English.

Web language order: `?lang=` (sets a one-year `lang` cookie) -> `lang`
cookie -> `Accept-Language` -> `en`. CLI and server order: `--lang` flag ->
config file -> `LANG` / `LC_ALL` -> `en`.

Settings live under `i18n`:

| Key | Meaning |
|-----|---------|
| `enabled` | Turn language negotiation on or off |
| `default_language` | Language used when nothing else matches |
| `available_languages` | Languages from the registry; defaults to all eight shipped locales and may be narrowed to the required six-language minimum |
| `fallback_language` | Language used when a key is missing |
| `cookie_name` | Name of the language cookie (default `lang`) |
| `cookie_max_age` | Lifetime of the language cookie (default one year) |

The web UI targets WCAG 2.1 AA: skip links, keyboard navigation, visible focus
indicators, ARIA live regions for notifications, and 4.5:1 text contrast in
both the dark and light themes.

## Environment Variables

Environment variables are read individually; no `.env` file is loaded.
Only deployment-scoped variables override configuration at every startup.
Identity, connection, mail and I2P variables seed configuration on first run
only and are ignored on later starts.

### Server

`server.fqdn` records the hostname detected on first run for operator
reference. It does not control public URL generation. Set `DOMAIN` to choose
the primary public hostname; with multiple entries, the first entry is used.
Without `DOMAIN`, hostname resolution checks the request, `os.Hostname()`,
then the OS or container-provided `HOSTNAME` fallback. Do not set `HOSTNAME`
for this application. If no hostname can be resolved, generated absolute URLs
remain empty rather than substituting `localhost`.

| Variable | Description |
|----------|-------------|
| `PORT`   | Override listen port (dual format `"8090,8443"` or `"8090:8443"`; a falsey HTTP half such as `"0:8443"` selects HTTPS-only mode) |
| `LISTEN` | Listen address (default `[::]`, dual-stack; falls back only if IPv6 is unsupported; `0.0.0.0` is IPv4-only) |
| `DOMAIN` | Optional comma-separated domain list for public URLs and certificates; an `http://` or `https://` scheme, path, query, fragment, port, and trailing dot are removed, names are lowercased and deduplicated, and the first valid entry is primary. Other schemes and URL userinfo are invalid. Without it, the server detects a domain from a trusted request source, machine hostname, `HOSTNAME`, or a public IP. |
| `HOSTNAME` | OS/container-provided fallback after `os.Hostname()`; never set by the operator for this application and never persisted |
| `MODE`   | Application mode (`production`, `development`, or `debug`) |
| `DEBUG`  | Enable debug endpoints when truthy |
| `PID_FILE` | PID file path |
| `NO_COLOR` | Disable ANSI color when set and non-empty |
| `TERM` | Terminal behavior; `dumb` disables control sequences and forces CLI mode |
| `CONFIG_DIR` | Config directory (`--config` overrides it) |
| `DATA_DIR` | Data directory (`--data` overrides it) |
| `LOG_DIR` | Log directory (`--log` overrides it) |
| `DATABASE_DIR` | Directory for SQLite database files |
| `CACHE_DIR` | Cache directory |
| `BACKUP_DIR` | Backup directory (`--backup` overrides it) |
| `TZ`     | Timezone (default: `America/New_York`) |

### Identity and limits

| Variable | Description |
|----------|-------------|
| `APPLICATION_NAME` | Application name (About/Help pages) |
| `APPLICATION_TAGLINE` | Application tagline |
| `I2P_ENABLED` | First-run value for `i2p.enabled` |

### Database and cache

| Variable | Description |
|----------|-------------|
| `DB_TYPE` | First-run database driver when `DATABASE_URL` is unset (`sqlite`, `libsql`, `postgres`, `mysql`, `mssql`; see aliases below) |
| `DATABASE_DRIVER` | Deprecated alias for `DB_TYPE`; `DB_TYPE` wins when both are set |
| `DB_HOST` | First-run database host, SQLite file path, or Unix socket when `DATABASE_URL` is unset; sockets require `DB_TYPE=postgres` or `DB_TYPE=mysql` |
| `DB_PORT`, `DB_NAME`, `DB_USER` | First-run remote database port, name, and username |
| `DB_PASSWORD` | First-run database password, stored in `secrets.yml` |
| `DB_TOKEN` | First-run libSQL token, stored in `secrets.yml` |
| `DATABASE_URL` | First-run database connection string; its scheme selects the driver |
| `CACHE_URL` | First-run cache connection string; its scheme selects the type |
| `CACHE_TYPE`, `CACHE_HOST`, `CACHE_PORT`, `CACHE_DB`, `CACHE_USER`, `CACHE_PASSWORD` | First-run separate cache settings used when `CACHE_URL` is unset; password is stored in `secrets.yml` |

For a local Valkey or Redis socket, use `unix:///run/valkey/valkey.sock?db=0`. The optional password form is `unix://:{password}@/run/valkey/valkey.sock?db=0`; Unix socket connections do not use TLS.

### SMTP (email notifications)

| Variable | Description |
|----------|-------------|
| `SMTP_HOST` | SMTP server name (empty = autodetect) |
| `SMTP_PORT` | SMTP server port (default: `587`) |
| `SMTP_USERNAME` | SMTP auth username |
| `SMTP_PASSWORD` | SMTP auth password |
| `SMTP_TLS` | TLS mode (`auto`, `starttls`, `tls`, `none`) |
| `SMTP_FROM_NAME` | From display name (default: app name) |
| `SMTP_FROM_EMAIL` | From address (default: `no-reply@{fqdn}`) |

Verify the SMTP setup with `cairnbin --maintenance email test [--to ADDRESS]`. It requires root or the configured operator token, checks the SMTP handshake, sends the `test` template (subject prefixed `[TEST]`) to the configured reply-to address or the given recipient, and records the result in the audit log. `--dry-run` validates and renders every email template without sending. Without SMTP configured a real send exits 1 with "email features require SMTP configuration".

Custom email templates in `{config_dir}/template/email/{name}.txt` are validated when loaded. A file with an unknown `{variable}` (the log suggests the closest match), an empty subject or body, or a missing `Subject:` line or `---` separator is logged and ignored, and the built-in default is used instead. Subjects over 78 characters only log a warning.

Built-in email subjects and bodies use the server's configured `server.lang`;
when it is empty or `auto`, the server locale fallback applies (`LC_ALL`, then
`LANG`, then English). Custom templates remain operator-authored text.

### Command-scoped variables

These variables are read only by the named command. They are not applied to
the running server and are never written to configuration files.

| Variable | Read by | Effect |
|----------|---------|--------|
| `CAIRNBIN_BACKUP_PASSWORD` | `--maintenance restore`, `--maintenance backup test` | Archive password; never logged |
| `CAIRNBIN_BACKUP_PASSWORD_NEW` | `--maintenance restore` | New scheduled-backup password after restoring an encrypted archive; never logged |
| `CAIRNBIN_OUTPUT_COLOR` | Binary terminal output | Sets `output.color` |
| `CAIRNBIN_OUTPUT_EMOJI` | Binary terminal output | Sets `output.emoji` |
