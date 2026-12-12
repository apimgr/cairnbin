# Configuration

The server uses built-in defaults and merges optional configuration files with process settings and command-line flags.

## Files

| Platform | Config directory |
|----------|------------------|
| Linux system install | `/etc/apimgr/cairnbin/` |
| Linux user install | `~/.config/apimgr/cairnbin/` |
| macOS | `/Library/Application Support/apimgr/cairnbin/` (system) or `~/Library/Application Support/apimgr/cairnbin/` (user) |
| Container | `/config/cairnbin/` |

`--config /path/to/config-dir` overrides the directory. `server.yml` is the base and is created on first run. Optional `server.d/*.yml` and `server.d/*.yaml` regular files override it in byte-wise filename order; symlinks are followed only when their targets stay inside `server.d/`. Hidden files, backups, other extensions and subdirectories are ignored. `secrets.yml` is the single credentials file and is merged after the drop-ins. The server never creates files in `server.d/`.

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
| `contact.{role}.webhooks.{transport}_secret` | Generate a signing secret when that webhook URL is configured |
| `backup.encryption_password` | Store scheduled backups without encryption |
| `notify.email.smtp_password`, `cache.password`, `db.token`, `page.contact.captcha_secret_key`, `ssl.letsencrypt.dns_credentials`, `data.cve.api_key`, `metrics.loki.auth.*` | Leave externally issued credentials unset until the operator configures them |

## Where changes are saved

Server-generated changes and CLI-managed settings are saved to the file that currently supplies the setting. When only a built-in default supplies it, the server uses `server.yml`. Credentials are written to `secrets.yml`. The server preserves unrelated keys and comments, writes atomically with mode `0600`, and refuses a change when its supplying file is read-only. It does not move settings between files, except that credentials found outside `secrets.yml` are moved there.

## Environment variables

Every-start variables override files and are never stored. Init-only variables are read on first run only; later changes have no effect.

| Every-start variable | Effect |
|----------------------|--------|
| `CONFIG_DIR`, `DATA_DIR`, `LOG_DIR`, `DATABASE_DIR`, `BACKUP_DIR`, `CACHE_DIR` | Locate application files and directories |
| `PORT`, `LISTEN`, `DOMAIN`, `MODE`, `DEBUG`, `PID_FILE`, `TZ` | Configure listener, hostname, run mode, debug mode, PID file or server time zone |
| `NO_COLOR`, `TERM` | Shape terminal output |

| Init-only variable | Seeds |
|--------------------|-------|
| `APPLICATION_NAME`, `APPLICATION_TAGLINE` | `branding.title`, `branding.tagline` |
| `DATABASE_DRIVER`, `DATABASE_URL`, `CACHE_URL` | Saved database or cache connection |
| `I2P_ENABLED` | `i2p.enabled` |
| `SMTP_HOST`, `SMTP_PORT`, `SMTP_USERNAME`, `SMTP_TLS`, `SMTP_PASSWORD`, `SMTP_FROM_NAME`, `SMTP_FROM_EMAIL` | SMTP settings; password goes to `secrets.yml` |

## Upgrading

If `server.d/` is absent and legacy `yaml.d/` exists, startup renames it to `server.d/`. If both exist, `server.d/` wins and the legacy directory is ignored with one warning. A read-only config directory leaves `yaml.d/` in place and reads it as the drop-in directory. Legacy setting names are renamed in place in the file where they occur, with a byte-for-byte `.bak` copy beside that file.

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
--color {auto|yes|no}     Color output (default: auto)
--lang CODE               Language for output (default: auto)
--shell CMD [SHELL]       Shell integration (completions, init)
--service CMD             Service management
--maintenance CMD         Maintenance operations
--update [CMD]            Check/perform updates
```

`--status` reads the configured bind address, port, and API version, then reports the health response to stdout. It exits `0` only for `healthy`; `degraded`, `unhealthy`, invalid responses, and failed probes exit nonzero and include a concise reason on stderr. It does not create, migrate, or rewrite configuration files, so it is safe for container health checks.

## server.yml Reference

```yaml
server:
  address: "[::]"
  port: 64123
  mode: production
  baseurl: "/"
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
`server.daemonize`, and `server.pid` settings require a restart. Other
settings hot-reload after a configuration file change.

| Dotted path | Type | Built-in default | Restart required | Meaning |
|-------------|------|------------------|------------------|---------|
| `server.port` | `string` | `""` | Yes | Sets the port used by the server listener. |
| `server.address` | `string` | `'[::]'` | Yes | Sets the address used by the server listener. |
| `server.fqdn` | `string` | `""` | No (hot reload) | Sets fqdn for server. |
| `server.mode` | `string` | `production` | No (hot reload) | Sets mode for server. |
| `server.lang` | `string` | `""` | No (hot reload) | Sets lang for server. |
| `server.api_version` | `string` | `v1` | No (hot reload) | Sets api version for server. |
| `server.baseurl` | `string` | `""` | No (hot reload) | Sets baseurl for server. |
| `branding.title` | `string` | `Cairnbin` | No (hot reload) | Sets title for server branding. |
| `branding.tagline` | `string or language map` | `Drop-in compatibility for pastebin.com, microbin, lenpaste, stikked, hastebin/haste-server, dpaste, 0x0.st, sprunge.us, ix.io, and termbin/fiche.` | No (hot reload) | Sets tagline for server branding. |
| `branding.description` | `string or language map` | `Cairnbin is a public paste sharing service for code snippets, configuration files, logs, and other text. Create and share pastes without an account, or use compatible clients for pastebin.com, microbin, lenpaste, stikked, hastebin/haste-server, dpaste, 0x0.st, sprunge.us, ix.io, and termbin/fiche.` | No (hot reload) | Sets description for server branding. |
| `branding.favicon` | `string` | `""` | No (hot reload) | Sets favicon for server branding. |
| `branding.logo` | `string` | `""` | No (hot reload) | Sets logo for server branding. |
| `branding.features` | `list<string>` | `- Server-side syntax highlighting and safe media previews - Configurable expiry, per-owner visibility defaults, and burn-after-read deletion - Owner tokens for paste deletion and token management - Native REST API, OpenAPI/Swagger, GraphQL, and MCP support - Compatible with pastebin.com, microbin, lenpaste, stikked, hastebin/haste-server, dpaste, 0x0.st, sprunge.us, ix.io, and termbin/fiche clients - Optional Tor and I2P access - No accounts or paid tiers` | No (hot reload) | Sets features for server branding. |
| `branding.links` | `list<object>` | `- label: Source url: https://github.com/apimgr/cairnbin - label: apimgr url: https://github.com/apimgr` | No (hot reload) | Sets links for server branding. |
| `branding.content` | `map<string,object>` | `{}` | No (hot reload) | Sets content for server branding. |
| `seo.keywords` | `list<string>` | `[]` | No (hot reload) | Sets keywords for server seo. |
| `seo.author` | `string` | `""` | No (hot reload) | Sets author for server seo. |
| `seo.og_image` | `string` | `""` | No (hot reload) | Sets og image for server seo. |
| `seo.twitter_handle` | `string` | `""` | No (hot reload) | Sets twitter handle for server seo. |
| `seo.title_separator` | `string` | `' - '` | No (hot reload) | Sets title separator for server seo. |
| `seo.meta_tags` | `map<string,string>` | `{}` | No (hot reload) | Sets meta tags for server seo. |
| `seo.canonical` | `string` | `""` | No (hot reload) | Sets canonical for server seo. |
| `seo.noindex` | `bool` | `false` | No (hot reload) | Sets noindex for server seo. |
| `seo.opengraph.enabled` | `bool` | `true` | No (hot reload) | Enables or disables server seo opengraph. |
| `seo.opengraph.type` | `string` | `website` | No (hot reload) | Sets type for server seo opengraph. |
| `seo.opengraph.site_name` | `string` | `""` | No (hot reload) | Sets site name for server seo opengraph. |
| `seo.twitter.enabled` | `bool` | `true` | No (hot reload) | Enables or disables server seo twitter. |
| `seo.twitter.card` | `string` | `summary_large_image` | No (hot reload) | Sets card for server seo twitter. |
| `seo.twitter.creator` | `string` | `""` | No (hot reload) | Sets creator for server seo twitter. |
| `seo.verification.google` | `string` | `""` | No (hot reload) | Sets google for server seo verification. |
| `seo.verification.bing` | `string` | `""` | No (hot reload) | Sets bing for server seo verification. |
| `seo.verification.yandex` | `string` | `""` | No (hot reload) | Sets yandex for server seo verification. |
| `seo.verification.baidu` | `string` | `""` | No (hot reload) | Sets baidu for server seo verification. |
| `seo.verification.pinterest` | `string` | `""` | No (hot reload) | Sets pinterest for server seo verification. |
| `seo.verification.facebook` | `string` | `""` | No (hot reload) | Sets facebook for server seo verification. |
| `seo.verification.custom` | `list<object>` | `[]` | No (hot reload) | Sets custom for server seo verification. |
| `seo.sitemap.max_urls` | `int` | `50000` | No (hot reload) | Sets the maximum urls for server seo sitemap. |
| `seo.sitemap.include_images` | `bool` | `false` | No (hot reload) | Sets include images for server seo sitemap. |
| `seo.feed.max_items` | `int` | `50` | No (hot reload) | Sets the maximum items for server seo feed. |
| `seo.feed.title` | `string` | `Cairnbin` | No (hot reload) | Sets title for server seo feed. |
| `web.csrf.enabled` | `bool` | `true` | No (hot reload) | Enables or disables server csrf. |
| `web.csrf.token_length` | `int` | `32` | No (hot reload) | Sets token length for server csrf. |
| `web.csrf.cookie_name` | `string` | `csrf_token` | No (hot reload) | Sets cookie name for server csrf. |
| `web.csrf.header_name` | `string` | `X-CSRF-Token` | No (hot reload) | Sets header name for server csrf. |
| `web.csrf.secure` | `string` | `auto` | No (hot reload) | Sets secure for server csrf. |
| `web.csrf.exempt_paths` | `list<string>` | `[]` | No (hot reload) | Sets exempt paths for server csrf. |
| `server.pid` | `bool` | `true` | Yes | Sets pidfile for server. |
| `server.daemonize` | `bool` | `false` | Yes | Sets daemonize for server. |
| `scheduler.timezone` | `string` | `""` | No (hot reload) | Sets timezone for server scheduler. |
| `scheduler.catch_up_window` | `string` | `""` | No (hot reload) | Sets catch up window for server scheduler. |
| `scheduler.tasks` | `map<string,object>` | `{}` | No (hot reload) | Sets tasks for server scheduler. |
| `server.token` | `string` | `""` | No (hot reload) | Sets token for server. |
| `token.max_linked` | `int` | `25` | No (hot reload) | Sets the maximum linked for server tokens. |
| `token.cookie_max_age` | `string` | `1y` | No (hot reload) | Sets cookie max age for server tokens. |
| `token.idle_purge_days` | `int` | `0` | No (hot reload) | Sets idle purge days for server tokens. |
| `data.dir` | `string` | `""` | No (hot reload) | Sets data dir for server. |
| `metrics.enabled` | `bool` | `true` | No (hot reload) | Enables or disables server metrics. |
| `metrics.include_system` | `bool` | `true` | No (hot reload) | Sets include system for server metrics. |
| `metrics.include_runtime` | `bool` | `true` | No (hot reload) | Sets include runtime for server metrics. |
| `metrics.prometheus.token` | `string` | `""` | No (hot reload) | Sets token for server metrics. |
| `metrics.allow_unauthenticated` | `bool` | `false` | No (hot reload) | Sets allow unauthenticated for server metrics auth. |
| `metrics.prometheus.token` | `string` | `""` | No (hot reload) | Sets prometheus for server metrics auth tokens. |
| `metrics.grafana.token` | `string` | `""` | No (hot reload) | Sets grafana for server metrics auth tokens. |
| `metrics.root.enabled` | `bool` | `true` | No (hot reload) | Enables or disables server metrics root. |
| `metrics.duration_buckets` | `list<float64>` | `- 0.001 - 0.005 - 0.01 - 0.025 - 0.05 - 0.1 - 0.25 - 0.5 - 1 - 2.5 - 5 - 10` | No (hot reload) | Sets duration buckets for server metrics. |
| `metrics.size_buckets` | `list<float64>` | `- 100 - 1000 - 10000 - 100000 - 1e+06 - 1e+07` | No (hot reload) | Sets size buckets for server metrics. |
| `geoip.deny_countries` | `list<string>` | `[]` | No (hot reload) | Sets deny countries for server geoip. |
| `geoip.allow_countries` | `list<string>` | `[]` | No (hot reload) | Sets allow countries for server geoip. |
| `geoip.unknown_behavior` | `string` | `allow` | No (hot reload) | Sets unknown behavior for server geoip. |
| `geoip.tor_behavior` | `string` | `allow` | No (hot reload) | Sets tor behavior for server geoip. |
| `geoip.presets` | `map<string,[]string>` | `{}` | No (hot reload) | Sets presets for server geoip. |
| `geoip.content_restrictions` | `map<string,[]string>` | `{}` | No (hot reload) | Sets content restrictions for server geoip. |
| `tor.binary` | `string` | `""` | No (hot reload) | Sets binary for server tor. |
| `tor.expose` | `bool` | `false` | No (hot reload) | Sets expose for server tor. |
| `tor.use_network` | `bool` | `false` | No (hot reload) | Sets use network for server tor. |
| `tor.max_circuits` | `int` | `32` | No (hot reload) | Sets the maximum circuits for server tor. |
| `tor.circuit_timeout` | `int` | `60` | No (hot reload) | Sets circuit timeout for server tor. |
| `tor.bootstrap_timeout` | `int` | `180` | No (hot reload) | Sets bootstrap timeout for server tor. |
| `tor.safe_logging` | `bool` | `true` | No (hot reload) | Sets safe logging for server tor. |
| `tor.max_streams_per_circuit` | `int` | `100` | No (hot reload) | Sets the maximum streams per circuit for server tor. |
| `tor.close_circuit_on_stream_limit` | `bool` | `true` | No (hot reload) | Sets close circuit on stream limit for server tor. |
| `tor.bandwidth_rate` | `string` | `1 MB` | No (hot reload) | Sets bandwidth rate for server tor. |
| `tor.bandwidth_burst` | `string` | `2 MB` | No (hot reload) | Sets bandwidth burst for server tor. |
| `tor.max_monthly_bandwidth` | `string` | `100 GB` | No (hot reload) | Sets the maximum monthly bandwidth for server tor. |
| `tor.num_intro_points` | `int` | `3` | No (hot reload) | Sets num intro points for server tor. |
| `tor.virtual_port` | `int` | `80` | No (hot reload) | Sets virtual port for server tor. |
| `tor.contact_email` | `string` | `""` | No (hot reload) | Sets contact email for server tor. |
| `i2p.enabled` | `bool` | `true` | No (hot reload) | Enables or disables server i2p. |
| `i2p.expose` | `bool` | `false` | No (hot reload) | Sets expose for server i2p. |
| `i2p.binary` | `string` | `""` | No (hot reload) | Sets binary for server i2p. |
| `i2p.sam_address` | `string` | `127.0.0.1:7656` | No (hot reload) | Sets sam address for server i2p. |
| `i2p.virtual_port` | `int` | `80` | No (hot reload) | Sets virtual port for server i2p. |
| `i2p.inbound_length` | `int` | `3` | No (hot reload) | Sets inbound length for server i2p. |
| `i2p.outbound_length` | `int` | `3` | No (hot reload) | Sets outbound length for server i2p. |
| `i2p.inbound_quantity` | `int` | `5` | No (hot reload) | Sets inbound quantity for server i2p. |
| `i2p.outbound_quantity` | `int` | `5` | No (hot reload) | Sets outbound quantity for server i2p. |
| `i2p.signature_type` | `int` | `7` | No (hot reload) | Sets signature type for server i2p. |
| `i2p.bootstrap_timeout` | `string` | `5m` | No (hot reload) | Sets bootstrap timeout for server i2p. |
| `log.level` | `string` | `warn` | No (hot reload) | Sets level for server logs. |
| `log.defaults.custom` | `string` | `""` | No (hot reload) | Sets custom for server logs defaults. |
| `log.defaults.rotate` | `string` | `weekly,50MB` | No (hot reload) | Sets rotate for server logs defaults. |
| `log.defaults.keep` | `string` | `none` | No (hot reload) | Sets keep for server logs defaults. |
| `log.include_debug` | `bool` | `false` | No (hot reload) | Sets include debug for server logs remote. |
| `metrics.loki.enabled` | `bool` | `false` | No (hot reload) | Enables or disables server logs remote loki. |
| `metrics.loki.push_url` | `string` | `""` | No (hot reload) | Sets push url for server logs remote loki. |
| `metrics.loki.tenant_id` | `string` | `""` | No (hot reload) | Sets tenant id for server logs remote loki. |
| `metrics.loki.auth.type` | `string` | `none` | No (hot reload) | Sets type for server logs remote loki auth. |
| `metrics.loki.auth.bearer_token` | `string` | `""` | No (hot reload) | Sets bearer token for server logs remote loki auth. |
| `metrics.loki.auth.username` | `string` | `""` | No (hot reload) | Sets username for server logs remote loki auth. |
| `metrics.loki.auth.password` | `string` | `""` | No (hot reload) | Sets password for server logs remote loki auth. |
| `metrics.loki.labels.service` | `string` | `cairnbin` | No (hot reload) | Sets service for server logs remote loki labels. |
| `metrics.loki.labels.environment` | `string` | `""` | No (hot reload) | Sets environment for server logs remote loki labels. |
| `metrics.loki.batch_size` | `int` | `1000` | No (hot reload) | Sets batch size for server logs remote loki. |
| `metrics.loki.flush_interval` | `string` | `1s` | No (hot reload) | Sets flush interval for server logs remote loki. |
| `metrics.loki.queue_capacity` | `int` | `10000` | No (hot reload) | Sets queue capacity for server logs remote loki. |
| `log.syslog.enabled` | `bool` | `false` | No (hot reload) | Enables or disables server logs remote syslog. |
| `log.syslog.address` | `string` | `""` | No (hot reload) | Sets the address used by the server logs remote syslog listener. |
| `log.syslog.transport` | `string` | `udp` | No (hot reload) | Sets transport for server logs remote syslog. |
| `log.syslog.app_name` | `string` | `cairnbin` | No (hot reload) | Sets app name for server logs remote syslog. |
| `log.syslog.facility` | `string` | `user` | No (hot reload) | Sets facility for server logs remote syslog. |
| `log.syslog.tls.verify_peer` | `*bool` | `true` | No (hot reload) | Sets verify peer for server logs remote syslog tls. |
| `log.syslog.tls.ca_file` | `string` | `""` | No (hot reload) | Sets ca file for server logs remote syslog tls. |
| `log.syslog.tls.client_cert_file` | `string` | `""` | No (hot reload) | Sets client cert file for server logs remote syslog tls. |
| `log.syslog.tls.client_key_file` | `string` | `""` | No (hot reload) | Sets client key file for server logs remote syslog tls. |
| `log.access.filename` | `string` | `access.log` | No (hot reload) | Sets filename for server logs access. |
| `log.access.format` | `string` | `apache` | No (hot reload) | Sets format for server logs access. |
| `log.access.custom` | `string` | `""` | No (hot reload) | Sets custom for server logs access. |
| `log.access.rotate` | `string` | `monthly` | No (hot reload) | Sets rotate for server logs access. |
| `log.access.keep` | `string` | `none` | No (hot reload) | Sets keep for server logs access. |
| `log.server.filename` | `string` | `server.log` | No (hot reload) | Sets filename for server logs server. |
| `log.server.format` | `string` | `text` | No (hot reload) | Sets format for server logs server. |
| `log.server.custom` | `string` | `""` | No (hot reload) | Sets custom for server logs server. |
| `log.server.rotate` | `string` | `weekly,50MB` | No (hot reload) | Sets rotate for server logs server. |
| `log.server.keep` | `string` | `none` | No (hot reload) | Sets keep for server logs server. |
| `log.error.filename` | `string` | `error.log` | No (hot reload) | Sets filename for server logs error. |
| `log.error.format` | `string` | `text` | No (hot reload) | Sets format for server logs error. |
| `log.error.custom` | `string` | `""` | No (hot reload) | Sets custom for server logs error. |
| `log.error.rotate` | `string` | `weekly,50MB` | No (hot reload) | Sets rotate for server logs error. |
| `log.error.keep` | `string` | `none` | No (hot reload) | Sets keep for server logs error. |
| `log.app.filename` | `string` | `app.log` | No (hot reload) | Sets filename for server logs app. |
| `log.app.format` | `string` | `logfmt` | No (hot reload) | Sets format for server logs app. |
| `log.app.custom` | `string` | `""` | No (hot reload) | Sets custom for server logs app. |
| `log.app.rotate` | `string` | `weekly,50MB` | No (hot reload) | Sets rotate for server logs app. |
| `log.app.keep` | `string` | `none` | No (hot reload) | Sets keep for server logs app. |
| `log.auth.filename` | `string` | `auth.log` | No (hot reload) | Sets filename for server logs auth. |
| `log.auth.format` | `string` | `syslog` | No (hot reload) | Sets format for server logs auth. |
| `log.auth.custom` | `string` | `""` | No (hot reload) | Sets custom for server logs auth. |
| `log.auth.rotate` | `string` | `weekly,50MB` | No (hot reload) | Sets rotate for server logs auth. |
| `log.auth.keep` | `string` | `none` | No (hot reload) | Sets keep for server logs auth. |
| `log.audit.enabled` | `bool` | `true` | No (hot reload) | Enables or disables server logs audit. |
| `log.audit.filename` | `string` | `audit.log` | No (hot reload) | Sets filename for server logs audit. |
| `log.audit.format` | `string` | `json` | No (hot reload) | Sets format for server logs audit. |
| `log.audit.rotate` | `string` | `daily` | No (hot reload) | Sets rotate for server logs audit. |
| `log.audit.keep` | `string` | `none` | No (hot reload) | Sets keep for server logs audit. |
| `log.audit.compress` | `bool` | `false` | No (hot reload) | Sets compress for server logs audit. |
| `log.audit.include_user_agent` | `bool` | `true` | No (hot reload) | Sets include user agent for server logs audit. |
| `log.audit.mask_emails` | `bool` | `true` | No (hot reload) | Sets mask emails for server logs audit. |
| `log.audit.token_usage` | `bool` | `false` | No (hot reload) | Sets token usage for server logs audit. |
| `log.audit.events.configuration` | `bool` | `true` | No (hot reload) | Sets configuration for server logs audit events. |
| `log.audit.events.security` | `bool` | `true` | No (hot reload) | Sets security for server logs audit events. |
| `log.audit.events.backup` | `bool` | `true` | No (hot reload) | Sets backup for server logs audit events. |
| `log.audit.events.server` | `bool` | `true` | No (hot reload) | Sets server for server logs audit events. |
| `log.security.filename` | `string` | `security.log` | No (hot reload) | Sets filename for server logs security. |
| `log.security.format` | `string` | `fail2ban` | No (hot reload) | Sets format for server logs security. |
| `log.security.custom` | `string` | `""` | No (hot reload) | Sets custom for server logs security. |
| `log.security.rotate` | `string` | `weekly,50MB` | No (hot reload) | Sets rotate for server logs security. |
| `log.security.keep` | `string` | `none` | No (hot reload) | Sets keep for server logs security. |
| `log.debug.enabled` | `bool` | `false` | No (hot reload) | Enables or disables server logs debug. |
| `log.debug.filename` | `string` | `debug.log` | No (hot reload) | Sets filename for server logs debug. |
| `log.debug.format` | `string` | `text` | No (hot reload) | Sets format for server logs debug. |
| `log.debug.custom` | `string` | `""` | No (hot reload) | Sets custom for server logs debug. |
| `log.debug.rotate` | `string` | `weekly,50MB` | No (hot reload) | Sets rotate for server logs debug. |
| `log.debug.keep` | `string` | `none` | No (hot reload) | Sets keep for server logs debug. |
| `notify.webui.position` | `string` | `top-right` | No (hot reload) | Sets position for server notifications webui. |
| `notify.webui.duration` | `int` | `3` | No (hot reload) | Sets duration for server notifications webui. |
| `notify.webui.warning_duration` | `int` | `5` | No (hot reload) | Sets warning duration for server notifications webui. |
| `notify.email.enabled` | `bool` | `false` | No (hot reload) | Enables or disables server notifications email. |
| `notify.email.smtp_host` | `string` | `""` | No (hot reload) | Sets the SMTP server name for notifications. |
| `notify.email.smtp_port` | `int` | `587` | No (hot reload) | Sets the port used by the server notifications email smtp listener. |
| `notify.email.smtp_username` | `string` | `""` | No (hot reload) | Sets username for server notifications email smtp. |
| `notify.email.smtp_password` | `string` | `""` | No (hot reload) | Sets password for server notifications email smtp. |
| `notify.email.smtp_tls` | `string` | `auto` | No (hot reload) | Sets tls for server notifications email smtp. |
| `notify.email.from_name` | `string` | `""` | No (hot reload) | Sets name for server notifications email from. |
| `notify.email.from_email` | `string` | `""` | No (hot reload) | Sets email for server notifications email from. |
| `notify.email.reply_to` | `string` | `""` | No (hot reload) | Sets reply to for server notifications email. |
| `notify.email.template_dir` | `string` | `""` | No (hot reload) | Sets template dir for server notifications email. |
| `notify.email.events.startup` | `bool` | `false` | No (hot reload) | Sets startup for server notifications email events. |
| `notify.email.events.shutdown` | `bool` | `false` | No (hot reload) | Sets shutdown for server notifications email events. |
| `notify.email.events.backup_complete` | `bool` | `false` | No (hot reload) | Sets backup complete for server notifications email events. |
| `notify.email.events.backup_failed` | `bool` | `true` | No (hot reload) | Sets backup failed for server notifications email events. |
| `notify.email.events.ssl_expiring` | `bool` | `true` | No (hot reload) | Sets ssl expiring for server notifications email events. |
| `notify.email.events.ssl_renewed` | `bool` | `false` | No (hot reload) | Sets ssl renewed for server notifications email events. |
| `notify.email.events.ssl_renewal_failed` | `bool` | `true` | No (hot reload) | Sets ssl renewal failed for server notifications email events. |
| `notify.email.events.security_alert` | `bool` | `true` | No (hot reload) | Sets security alert for server notifications email events. |
| `notify.email.events.scheduler_error` | `bool` | `true` | No (hot reload) | Sets scheduler error for server notifications email events. |
| `notify.email.events.update_available` | `bool` | `false` | No (hot reload) | Sets update available for server notifications email events. |
| `notify.email.events.update_installed` | `bool` | `true` | No (hot reload) | Sets update installed for server notifications email events. |
| `notify.email.events.update_failed` | `bool` | `true` | No (hot reload) | Sets update failed for server notifications email events. |
| `notify.email.events.update_staged` | `bool` | `true` | No (hot reload) | Sets update staged for server notifications email events. |
| `notify.disk_low.enabled` | `bool` | `true` | No (hot reload) | Enables or disables server notifications disk low. |
| `notify.disk_low.threshold_percent` | `int` | `85` | No (hot reload) | Sets threshold percent for server notifications disk low. |
| `notify.disk_low.check_interval` | `string` | `5m` | No (hot reload) | Sets check interval for server notifications disk low. |
| `notify.disk_low.repeat` | `string` | `24h` | No (hot reload) | Sets repeat for server notifications disk low. |
| `notify.database_error.enabled` | `bool` | `true` | No (hot reload) | Enables or disables server notifications database error. |
| `notify.database_error.failures` | `int` | `3` | No (hot reload) | Sets failures for server notifications database error. |
| `notify.database_error.check_interval` | `string` | `1m` | No (hot reload) | Sets check interval for server notifications database error. |
| `notify.database_error.repeat` | `string` | `24h` | No (hot reload) | Sets repeat for server notifications database error. |
| `ssl.enabled` | `bool` | `false` | Yes | Enables or disables server ssl. |
| `ssl.cert` | `string` | `""` | Yes | Sets cert for server ssl. |
| `ssl.key` | `string` | `""` | Yes | Sets key for server ssl. |
| `ssl.min_version` | `string` | `TLS1.2` | Yes | Sets the minimum version for server ssl. |
| `ssl.letsencrypt.enabled` | `bool` | `false` | No (hot reload) | Enables or disables server ssl letsencrypt. |
| `ssl.letsencrypt.email` | `string` | `""` | No (hot reload) | Sets email for server ssl letsencrypt. |
| `ssl.letsencrypt.challenge` | `string` | `http-01` | No (hot reload) | Sets challenge for server ssl letsencrypt. |
| `ssl.letsencrypt.staging` | `bool` | `false` | No (hot reload) | Sets staging for server ssl letsencrypt. |
| `ssl.letsencrypt.dns_provider` | `string` | `""` | No (hot reload) | Sets dns provider for server ssl letsencrypt. |
| `ssl.letsencrypt.dns_credentials` | `map<string,string>` | `{}` | No (hot reload) | Sets dns credentials for server ssl letsencrypt. |
| `db.driver` | `string` | `sqlite` | Yes | Sets driver for server database. |
| `db.url` | `string` | `""` | Yes | Sets url for server database. |
| `db.token` | `string` | `""` | Yes | Sets token for server database. |
| `db.ssl_ca` | `string` | `""` | Yes | Sets ssl ca for server database. |
| `db.cache.path` | `string` | `{data_dir}/db/cache.db` | Yes | Sets the always-on SQLite mirror path for a remote database. |
| `db.cache.sync_interval` | `string` | `30s` | Yes | Sets the remote-to-mirror synchronization interval. |
| `db.cache.max_age` | `string` | `1h` | Yes | Sets the maximum age for mirrored tables before reads use the remote database. |
| `db.pool.max_open` | `int` | `5` | Yes | Sets the maximum open for server database pool. |
| `db.pool.max_idle` | `int` | `2` | Yes | Sets the maximum idle for server database pool. |
| `db.pool.max_lifetime` | `time.Duration` | `5m0s` | Yes | Sets the maximum lifetime for server database pool. |
| `db.pool.max_idle_time` | `time.Duration` | `1m0s` | Yes | Sets the maximum idle time for server database pool. |
| `backup.encryption.enabled` | `bool` | `false` | No (hot reload) | Enables or disables server backup encryption. |
| `backup.encryption_password` | `string` | `""` | No (hot reload) | Sets encryption password for server backup. |
| `backup.compliance.enabled` | `bool` | `false` | No (hot reload) | Enables or disables server backup compliance. |
| `backup.retention.max_backups` | `int` | `1` | No (hot reload) | Sets the maximum backups for server backup retention. |
| `backup.retention.keep_weekly` | `int` | `0` | No (hot reload) | Sets keep weekly for server backup retention. |
| `backup.retention.keep_monthly` | `int` | `0` | No (hot reload) | Sets keep monthly for server backup retention. |
| `backup.retention.keep_yearly` | `int` | `0` | No (hot reload) | Sets keep yearly for server backup retention. |
| `backup.retention.max_total_size` | `string` | `10%` | No (hot reload) | Sets the maximum total size for server backup retention. |
| `update.branch` | `string` | `stable` | No (hot reload) | Sets branch for server update. |
| `update.auto_install` | `bool` | `false` | No (hot reload) | Sets auto install for server update. |
| `update.defer_days` | `int` | `0` | No (hot reload) | Sets defer days for server update. |
| `update.cli_min_version` | `string` | `""` | No (hot reload) | Sets cli min version for server update. |
| `server.cli.binary_download.require_auth` | `bool` | `false` | No (hot reload) | Sets require auth for server cli binary download. |
| `server.i18n.enabled` | `bool` | `true` | No (hot reload) | Enables or disables server i18n. |
| `server.i18n.default_language` | `string` | `en` | No (hot reload) | Sets default language for server i18n. |
| `server.i18n.available_languages` | `list<string>` | `- ar - de - en - es - fr - it - ja - zh` | No (hot reload) | Sets available languages for server i18n. |
| `server.i18n.fallback_language` | `string` | `en` | No (hot reload) | Sets fallback language for server i18n. |
| `server.i18n.cookie_name` | `string` | `lang` | No (hot reload) | Sets cookie name for server i18n. |
| `server.i18n.cookie_max_age` | `string` | `365d` | No (hot reload) | Sets cookie max age for server i18n. |
| `cache.type` | `string` | `memory` | No (hot reload) | Sets type for server cache. |
| `cache.url` | `string` | `""` | No (hot reload) | Sets url for server cache. |
| `cache.host` | `string` | `localhost` | No (hot reload) | Sets the cache server name. |
| `cache.port` | `int` | `6379` | No (hot reload) | Sets the port used by the server cache listener. |
| `cache.username` | `string` | `""` | No (hot reload) | Sets username for server cache. |
| `cache.password` | `string` | `""` | No (hot reload) | Sets password for server cache. |
| `cache.db` | `int` | `0` | No (hot reload) | Sets db for server cache. |
| `cache.tls` | `bool` | `false` | No (hot reload) | Sets tls for server cache. |
| `cache.tls_skip_verify` | `bool` | `false` | No (hot reload) | Sets tls skip verify for server cache. |
| `cache.tls_ca` | `string` | `""` | No (hot reload) | Sets tls ca for server cache. |
| `cache.tls_cert` | `string` | `""` | No (hot reload) | Sets tls cert for server cache. |
| `cache.tls_key` | `string` | `""` | No (hot reload) | Sets tls key for server cache. |
| `cache.pool_size` | `int` | `10` | No (hot reload) | Sets pool size for server cache. |
| `cache.min_idle` | `int` | `2` | No (hot reload) | Sets the minimum idle for server cache. |
| `cache.timeout` | `string` | `5s` | No (hot reload) | Sets timeout for server cache. |
| `cache.prefix` | `string` | `'cairnbin:'` | No (hot reload) | Sets prefix for server cache. |
| `cache.ttl` | `string` | `1h` | No (hot reload) | Sets ttl for server cache. |
| `limit.max_body_size` | `int64` | `10485760` | No (hot reload) | Sets the maximum body size for server limits. |
| `limit.max_active_requests` | `*int` | `null` | No (hot reload) | Sets the maximum active requests for server limits. |
| `limit.read_timeout` | `string` | `30s` | No (hot reload) | Sets read timeout for server limits. |
| `limit.write_timeout` | `string` | `30s` | No (hot reload) | Sets write timeout for server limits. |
| `limit.idle_timeout` | `string` | `120s` | No (hot reload) | Sets idle timeout for server limits. |
| `proxy.additional` | `list<string>` | `[]` | No (hot reload) | Sets additional for server trusted proxies. |
| `server.url_detection.learning` | `bool` | `true` | No (hot reload) | Sets learning for server url detection. |
| `server.url_detection.min_samples` | `int` | `3` | No (hot reload) | Sets the minimum samples for server url detection. |
| `server.url_detection.sample_window` | `time.Duration` | `5m0s` | No (hot reload) | Sets sample window for server url detection. |
| `server.url_detection.log_changes` | `bool` | `true` | No (hot reload) | Sets log changes for server url detection. |
| `server.url_detection.live_reload` | `bool` | `true` | No (hot reload) | Sets live reload for server url detection. |
| `termbin.enabled` | `bool` | `true` | No (hot reload) | Enables or disables server termbin. |
| `termbin.port` | `int` | `9999` | No (hot reload) | Sets the port used by the server termbin listener. |
| `termbin.max_size` | `int64` | `32768` | No (hot reload) | Sets the maximum size for server termbin. |
| `termbin.timeout` | `string` | `5s` | No (hot reload) | Sets timeout for server termbin. |
| `server.maintenance.self_healing.retry_interval` | `string` | `30s` | No (hot reload) | Sets retry interval for server maintenance self healing. |
| `server.maintenance.self_healing.max_attempts` | `int` | `0` | No (hot reload) | Sets the maximum attempts for server maintenance self healing. |
| `server.maintenance.cleanup.disk_threshold` | `int` | `90` | No (hot reload) | Sets disk threshold for server maintenance cleanup. |
| `server.maintenance.cleanup.log_retention_days` | `int` | `7` | No (hot reload) | Sets log retention days for server maintenance cleanup. |
| `server.maintenance.cleanup.backup_keep_count` | `int` | `5` | No (hot reload) | Sets backup keep count for server maintenance cleanup. |
| `server.maintenance.notify.on_enter` | `bool` | `true` | No (hot reload) | Sets on enter for server maintenance notify. |
| `server.maintenance.notify.on_exit` | `bool` | `true` | No (hot reload) | Sets on exit for server maintenance notify. |
| `contact.admin.name` | `string` | `""` | No (hot reload) | Sets name for server contact admin. |
| `contact.admin.email` | `string` | `""` | No (hot reload) | Sets email for server contact admin. |
| `contact.admin.webhooks` | `map<string,string>` | `{}` | No (hot reload) | Sets webhooks for server contact admin. |
| `contact.security.name` | `string` | `""` | No (hot reload) | Sets name for server contact security. |
| `contact.security.email` | `string` | `security@{fqdn}` | No (hot reload) | Sets email for server contact security. |
| `contact.security.webhooks` | `map<string,string>` | `{}` | No (hot reload) | Sets webhooks for server contact security. |
| `contact.abuse.name` | `string` | `""` | No (hot reload) | Sets name for server contact abuse. |
| `contact.abuse.email` | `string` | `""` | No (hot reload) | Sets email for server contact abuse. |
| `contact.abuse.webhooks` | `map<string,string>` | `{}` | No (hot reload) | Sets webhooks for server contact abuse. |
| `contact.general.name` | `string` | `""` | No (hot reload) | Sets name for server contact general. |
| `contact.general.email` | `string` | `""` | No (hot reload) | Sets email for server contact general. |
| `contact.general.webhooks` | `map<string,string>` | `{}` | No (hot reload) | Sets webhooks for server contact general. |
| `contact.dpo.name` | `string` | `""` | No (hot reload) | Sets name for server contact dpo. |
| `contact.dpo.email` | `string` | `""` | No (hot reload) | Sets email for server contact dpo. |
| `contact.dpo.webhooks` | `map<string,string>` | `{}` | No (hot reload) | Sets webhooks for server contact dpo. |
| `page.contact.enabled` | `bool` | `true` | No (hot reload) | Enables or disables server pages contact. |
| `page.contact.captcha` | `string` | `simple` | No (hot reload) | Sets captcha for server pages contact. |
| `page.contact.captcha_site_key` | `string` | `""` | No (hot reload) | Sets captcha site key for server pages contact. |
| `page.contact.captcha_secret_key` | `string` | `""` | No (hot reload) | Sets captcha secret key for server pages contact. |
| `page.contact.antispam.honeypot` | `bool` | `true` | No (hot reload) | Sets honeypot for server pages contact antispam. |
| `page.contact.antispam.min_fill_seconds` | `int` | `3` | No (hot reload) | Sets the minimum fill seconds for server pages contact antispam. |
| `page.contact.antispam.max_age_seconds` | `int` | `43200` | No (hot reload) | Sets the maximum age seconds for server pages contact antispam. |
| `page.contact.antispam.per_ip` | `int` | `5` | No (hot reload) | Sets per ip for server pages contact antispam. |
| `page.contact.antispam.per_email` | `int` | `3` | No (hot reload) | Sets per email for server pages contact antispam. |
| `page.contact.antispam.global` | `int` | `60` | No (hot reload) | Sets global for server pages contact antispam. |
| `page.contact.antispam.window` | `string` | `1h` | No (hot reload) | Sets window for server pages contact antispam. |
| `page.contact.antispam.max_links` | `int` | `10` | No (hot reload) | Sets the maximum links for server pages contact antispam. |
| `page.contact.antispam.reject_markup` | `bool` | `true` | No (hot reload) | Sets reject markup for server pages contact antispam. |
| `page.contact.antispam.blocked_words` | `list<string>` | `[]` | No (hot reload) | Sets blocked words for server pages contact antispam. |
| `page.contact.antispam.blocked_email_domains` | `list<string>` | `[]` | No (hot reload) | Sets blocked email domains for server pages contact antispam. |
| `page.contact.antispam.blocked_link_domains` | `list<string>` | `[]` | No (hot reload) | Sets blocked link domains for server pages contact antispam. |
| `page.contact.antispam.strikes` | `int` | `3` | No (hot reload) | Sets strikes for server pages contact antispam. |
| `page.contact.antispam.ban_hours` | `int` | `24` | No (hot reload) | Sets ban hours for server pages contact antispam. |
| `page.contact.antispam.duplicate_window_hours` | `int` | `24` | No (hot reload) | Sets duplicate window hours for server pages contact antispam. |
| `page.contact.antispam.review_min_seconds` | `int` | `2` | No (hot reload) | Sets review min seconds for server pages contact antispam. |
| `page.contact.antispam.review_max_seconds` | `int` | `900` | No (hot reload) | Sets review max seconds for server pages contact antispam. |
| `page.contact.success_message` | `string` | `Thank you for your message. We'll respond soon.` | No (hot reload) | Sets success message for server pages contact. |
| `page.help.content` | `string or language map` | `""` | No (hot reload) | Sets content for server pages help. |
| `page.help.mcp` | `string` | `\|- ## cairnbin tools - `getApiV1Pastes`: list public pastes; `page` defaults to 1 and `limit` defaults to 20 (maximum 250). - `postApiV1Pastes`: create a paste; provide `content`, and optionally `title`, `language`, `visibility`, `expires_in`, and `burn_after`. An anonymous creation returns an `owner_token`; save it to manage that paste later. - `getApiV1PastesId`: retrieve a paste by ID; link pastes are returned as data; use the raw tool to read the target as text. - `getApiV1PastesIdRaw`: retrieve the raw paste content or link target as text. - `deleteApiV1PastesId`: delete a paste with its owner token in the Bearer header; use a linked token from `/server/preferences/tokens` for an assistant that needs access to existing pastes. - `getApiV1ServerHealthz` and `getApiV1ServerVersion`: check service health and version. Example prompts: - Create a paste containing this code and return its link. - Find recent public pastes and summarize their titles. - Check whether cairnbin is healthy and report its version. Paste operations follow the REST API's visibility, expiry, ownership, and rate limits. cairnbin exposes no additional MCP resources or prompts.` | No (hot reload) | Sets mcp for server pages help. |
| `privacy.data.sold` | `bool` | `false` | No (hot reload) | Sets sold for server privacy data. |
| `privacy.data.stored_on_server` | `bool` | `true` | No (hot reload) | Sets stored on server for server privacy data. |
| `privacy.data.sharing` | `list<object>` | `- condition: analytics when: Tracking configured (tracking.type set) AND user consents data: 'Anonymized: page views, browser type, country' - condition: email when: SMTP configured for sending emails data: Email address, message content - condition: user_initiated when: User creates a public paste or shares the URL of a public or unlisted paste data: The paste content and URL are accessible according to the selected visibility; public pastes may be listed, while unlisted pastes are accessible by URL` | No (hot reload) | Sets sharing for server privacy data. |
| `privacy.retention.period` | `string` | `Pastes remain available until their configured expiry, burn-after-read limit, or deletion. Native pastes can be deleted with their owner token; compatibility pastes use their protocol-specific delete token. Server logs and backups follow the operator's configured retention.` | No (hot reload) | Sets period for server privacy retention. |
| `privacy.retention.export_available` | `bool` | `true` | No (hot reload) | Sets export available for server privacy retention. |
| `privacy.retention.deletion_available` | `bool` | `true` | No (hot reload) | Sets deletion available for server privacy retention. |
| `privacy.consent.show_until_acknowledged` | `bool` | `true` | No (hot reload) | Sets show until acknowledged for server privacy consent. |
| `privacy.consent.default_enabled` | `bool` | `true` | No (hot reload) | Sets default enabled for server privacy consent. |
| `privacy.consent.message` | `string` | `In accordance with the EU GDPR law this message is being displayed. We use cookies for essential site functionality and, with your consent, for preferences and analytics. Your data is stored on our servers and is never sold.` | No (hot reload) | Sets message for server privacy consent. |
| `privacy.consent.message_if_sold` | `string` | `In accordance with the EU GDPR law this message is being displayed. We use cookies for essential site functionality and, with your consent, for preferences and analytics. Your data may be shared with or sold to third parties as described in our Privacy Policy.` | No (hot reload) | Sets message if sold for server privacy consent. |
| `privacy.consent.policy.text` | `string` | `Privacy Policy` | No (hot reload) | Sets text for server privacy consent policy. |
| `privacy.consent.policy.url` | `string` | `/server/privacy` | No (hot reload) | Sets url for server privacy consent policy. |
| `privacy.consent.policy.version` | `string` | `"1"` | No (hot reload) | Sets version for server privacy consent policy. |
| `privacy.consent.buttons.decline` | `string` | `Decline` | No (hot reload) | Sets decline for server privacy consent buttons. |
| `privacy.consent.buttons.accept` | `string` | `I Agree` | No (hot reload) | Sets accept for server privacy consent buttons. |
| `privacy.consent.position` | `string` | `bottom` | No (hot reload) | Sets position for server privacy consent. |
| `privacy.consent.show_preferences` | `bool` | `true` | No (hot reload) | Sets show preferences for server privacy consent. |
| `privacy.consent.preferences_text` | `string` | `Manage Preferences` | No (hot reload) | Sets preferences text for server privacy consent. |
| `privacy.cookies.essential.enabled` | `bool` | `true` | No (hot reload) | Enables or disables server privacy cookies essential. |
| `privacy.cookies.essential.description` | `string` | `Required for the site to function. Includes security tokens (CSRF) and site preferences. These cookies are strictly necessary and cannot be disabled.` | No (hot reload) | Sets description for server privacy cookies essential. |
| `privacy.cookies.preferences.enabled` | `bool` | `true` | No (hot reload) | Enables or disables server privacy cookies preferences. |
| `privacy.cookies.preferences.description` | `string` | `Remember your settings such as theme (dark/light), language, and UI preferences. Disabling will reset to defaults on each visit.` | No (hot reload) | Sets description for server privacy cookies preferences. |
| `privacy.cookies.analytics.cookiecategory.enabled` | `bool` | `true` | No (hot reload) | Enables or disables server privacy cookies analytics cookiecategory. |
| `privacy.cookies.analytics.cookiecategory.description` | `string` | `Help us understand how visitors use our site to improve the experience.` | No (hot reload) | Sets description for server privacy cookies analytics cookiecategory. |
| `privacy.cookies.analytics.description_suffix_not_sold` | `string` | `Analytics data is anonymized and never sold.` | No (hot reload) | Sets description suffix not sold for server privacy cookies analytics. |
| `privacy.cookies.analytics.description_suffix_sold` | `string` | `Analytics data may be shared with third parties.` | No (hot reload) | Sets description suffix sold for server privacy cookies analytics. |
| `privacy.third_party.services` | `list<object>` | `[]` | No (hot reload) | Sets services for server privacy third party. |
| `privacy.content.data_collection` | `string` | `\|- **Information handled to provide the service:** - Paste content and the optional title, language, expiry, visibility, and burn-after-read settings you submit - The owner's default paste visibility, stored with the anonymous owner identity and used for future native pastes - IP address and request details used for rate limiting, abuse prevention, and security logs - Owner tokens, stored as a SHA-256 hash with an encrypted recoverable copy; compatibility protocols may use their own delete tokens - Theme, language, and consent preferences stored in browser cookies - If an operator enables analytics and a visitor consents, the configured provider receives the analytics data described in the Cookies section GeoIP country information is derived from the IP address using a downloaded database; the visitor's IP is not sent to a GeoIP lookup service.` | No (hot reload) | Sets data collection for server privacy content. |
| `privacy.content.data_usage` | `string` | `\|- **Information is used to:** - Create, display, retrieve, and delete pastes according to their settings and the applicable owner or compatibility delete token - Apply expiry and burn-after-read deletion - Apply the saved owner visibility to future native paste creation and update it after successful creates - Operate the service, enforce rate limits, prevent abuse, and investigate security events - Store visitor preferences and record consent choices - Provide analytics only when an operator has configured a provider and the visitor has consented - Deliver contact-form messages to the configured recipient when email delivery is enabled Cairnbin has no user accounts, paid tiers, or targeted advertising.` | No (hot reload) | Sets data usage for server privacy content. |
| `privacy.content.data_usage_if_sold` | `string` | `\|- **Information is used to:** - Create, display, retrieve, and delete pastes according to their settings and the applicable owner or compatibility delete token - Apply expiry and burn-after-read deletion - Apply the saved owner visibility to future native paste creation and update it after successful creates - Operate the service, enforce rate limits, prevent abuse, and investigate security events - Store visitor preferences and record consent choices - Provide analytics only when an operator has configured a provider and the visitor has consented - Deliver contact-form messages to the configured recipient when email delivery is enabled The operator has configured this instance to sell or share data. The categories and conditions are listed in the data-sharing section below; use the opt-out control on this page to record a device-level opt-out.` | No (hot reload) | Sets data usage if sold for server privacy content. |
| `privacy.content.data_security` | `string` | `\| **How information is protected:** - Owner and compatibility delete tokens are stored as hashes; owner tokens also have an encrypted recoverable copy - Paste and token data are stored in the database configured by the operator (local SQLite by default, or remote libSQL/Turso when configured) - Public-site connections use HTTPS/TLS; Tor and I2P addresses use their overlay network transport - Operator actions are subject to access controls and audit logging - Backups can be encrypted by the operator` | No (hot reload) | Sets data security for server privacy content. |
| `tracking.type` | `string` | `""` | No (hot reload) | Sets type for server tracking. |
| `tracking.id` | `string` | `""` | No (hot reload) | Sets id for server tracking. |
| `tracking.url` | `string` | `""` | No (hot reload) | Sets url for server tracking. |
| `web.cors` | `string` | `*` | No (hot reload) | Allowed origins: `*`, `fqdn`, `remote`, an origin list, or a mix. Wildcard access never includes credentials. |
| `healthz.root.enabled` | `bool` | `false` | No (hot reload) | Enables or disables server healthz root. |
| `limit.read.requests` | `int` | `120` | No (hot reload) | Sets requests for server rate limit read. |
| `limit.read.window` | `int` | `60` | No (hot reload) | Sets window for server rate limit read. |
| `limit.write.requests` | `int` | `10` | No (hot reload) | Sets requests for server rate limit write. |
| `limit.write.window` | `int` | `60` | No (hot reload) | Sets window for server rate limit write. |
| `limit.health.requests` | `int` | `120` | No (hot reload) | Sets requests for server rate limit health. |
| `limit.health.window` | `int` | `60` | No (hot reload) | Sets window for server rate limit health. |
| `limit.strict.requests` | `int` | `10` | No (hot reload) | Sets requests for server rate limit strict. |
| `limit.strict.window` | `int` | `900` | No (hot reload) | Sets window for server rate limit strict. |
| `limit.auth_failures.requests` | `int` | `5` | No (hot reload) | Sets requests for server rate limit auth failures. |
| `limit.auth_failures.window` | `int` | `900` | No (hot reload) | Sets window for server rate limit auth failures. |
| `limit.auth_failures.prefix_requests` | `int` | `20` | No (hot reload) | Sets prefix requests for server rate limit auth failures. |
| `limit.auth_failures.global_requests` | `int` | `1000` | No (hot reload) | Sets global requests for server rate limit auth failures. |
| `limit.global_burst` | `int` | `240` | No (hot reload) | Sets global burst for server rate limit. |
| `compression.enabled` | `bool` | `true` | No (hot reload) | Enables or disables server compression. |
| `compression.level` | `int` | `5` | No (hot reload) | Sets level for server compression. |
| `compression.types` | `list<string>` | `- text/html - text/css - text/javascript - application/json - application/xml - text/plain` | No (hot reload) | Sets types for server compression. |
| `security.encryption_key` | `string` | `""` | No (hot reload) | Sets encryption key for server security. |
| `security.encryption_key_version` | `string` | `v1` | No (hot reload) | Sets encryption key version for server security. |
| `security.allowlist` | `list<object>` | `[]` | No (hot reload) | Sets allowlist for server security. |
| `security.blocked_ips` | `list<string>` | `[]` | No (hot reload) | Sets blocked ips for server security. |
| `security.abuse_detection.request_flood.multiplier` | `int` | `10` | No (hot reload) | Sets multiplier for server security abuse detection request flood. |
| `security.abuse_detection.request_flood.block_duration` | `string` | `1h` | No (hot reload) | Sets block duration for server security abuse detection request flood. |
| `security.abuse_detection.auto_block_ip` | `bool` | `true` | No (hot reload) | Sets auto block ip for server security abuse detection. |
| `security.abuse_detection.auto_alert` | `bool` | `true` | No (hot reload) | Sets auto alert for server security abuse detection. |
| `security.blocklists.enabled` | `bool` | `true` | No (hot reload) | Enables or disables server security blocklists. |
| `security.blocklists.extra_sources` | `list<object>` | `[]` | No (hot reload) | Sets extra sources for server security blocklists. |
| `security.reports.retention_days` | `int` | `365` | No (hot reload) | Sets retention days for server security reports. |
| `debug.pprof` | `bool` | `true` | No (hot reload) | Sets pprof for server debug. |
| `debug.log_queries` | `bool` | `true` | No (hot reload) | Sets log queries for server debug. |
| `debug.log_cache` | `bool` | `true` | No (hot reload) | Sets log cache for server debug. |
| `debug.log_bodies` | `bool` | `false` | No (hot reload) | Sets log bodies for server debug. |
| `debug.max_body_log_size` | `string` | `10KB` | No (hot reload) | Sets the maximum body log size for server debug. |
| `debug.block_profile_rate` | `int` | `1` | No (hot reload) | Sets block profile rate for server debug. |
| `debug.mutex_profile_fraction` | `int` | `1` | No (hot reload) | Sets mutex profile fraction for server debug. |
| `debug.runtime_endpoints` | `bool` | `true` | No (hot reload) | Sets runtime endpoints for server debug. |
| `restore.max_archive_size` | `string` | `1G` | No (hot reload) | Sets the maximum archive size for server restore. |
| `restore.max_expanded_size` | `string` | `4G` | No (hot reload) | Sets the maximum expanded size for server restore. |
| `restore.max_files` | `int` | `10000` | No (hot reload) | Sets the maximum files for server restore. |
| `restore.max_file_size` | `string` | `512M` | No (hot reload) | Sets the maximum file size for server restore. |
| `restore.max_ratio` | `int` | `100` | No (hot reload) | Sets the maximum ratio for server restore. |
| `compliance.enabled` | `bool` | `false` | No (hot reload) | Enables or disables server compliance. |
| `compliance.gdpr` | `bool` | `false` | No (hot reload) | Sets gdpr for server compliance. |
| `compliance.ccpa` | `bool` | `false` | No (hot reload) | Sets ccpa for server compliance. |
| `compliance.hipaa` | `bool` | `false` | No (hot reload) | Sets hipaa for server compliance. |
| `compliance.soc2` | `bool` | `false` | No (hot reload) | Sets soc2 for server compliance. |
| `compliance.pci_dss` | `bool` | `false` | No (hot reload) | Sets pci dss for server compliance. |
| `compliance.iso27001` | `bool` | `false` | No (hot reload) | Sets iso27001 for server compliance. |
| `compliance.fedramp` | `bool` | `false` | No (hot reload) | Sets fedramp for server compliance. |
| `compliance.lgpd` | `bool` | `false` | No (hot reload) | Sets lgpd for server compliance. |
| `compliance.pipeda` | `bool` | `false` | No (hot reload) | Sets pipeda for server compliance. |
| `compliance.appi` | `bool` | `false` | No (hot reload) | Sets appi for server compliance. |
| `compliance.pdpa` | `bool` | `false` | No (hot reload) | Sets pdpa for server compliance. |
| `paste.max_size` | `string` | `10mb` | No (hot reload) | Sets the maximum size for paste. |
| `paste.default_expiry` | `string` | `never` | No (hot reload) | Sets default expiry for paste. |
| `paste.default_language` | `string` | `text` | No (hot reload) | Sets default language for paste. |
| `paste.max_burn_after` | `int` | `9999` | No (hot reload) | Sets the maximum burn after for paste. |
| `paste.allow_unlisted` | `bool` | `true` | No (hot reload) | Sets allow unlisted for paste. |
| `web.ui.theme` | `string` | `dark` | No (hot reload) | Sets theme for web ui. |
| `web.ui.accent` | `string` | `""` | No (hot reload) | Sets accent for web ui. |
| `web.robots.allow` | `list<string>` | `- / - /api` | No (hot reload) | Sets allow for web robots. |
| `web.robots.deny` | `list<string>` | `[]` | No (hot reload) | Sets deny for web robots. |
| `web.robots.ai_bots.default` | `string` | `allow` | No (hot reload) | Sets default for web robots ai bots. |
| `web.robots.ai_bots.bots` | `map<string,string>` | `{}` | No (hot reload) | Sets bots for web robots ai bots. |
| `web.security.report_url` | `string` | `""` | No (hot reload) | Sets report url for web security. |
| `web.security.expires` | `string` | `""` | No (hot reload) | Sets expires for web security. |
| `web.security.contact_email` | `string` | `""` | No (hot reload) | Sets contact email for web security. |
| `web.security.keyservers` | `list<string>` | `[]` | No (hot reload) | Sets keyservers for web security. |
| `web.security.publish_pgp_key` | `string` | `""` | No (hot reload) | Sets publish pgp key for web security. |
| `web.hsts.enabled` | `bool` | `true` | No (hot reload) | Enables or disables web hsts. |
| `web.hsts.max_age_seconds` | `int64` | `63072000` | No (hot reload) | Sets the maximum age seconds for web hsts. |
| `web.hsts.include_subdomains` | `bool` | `true` | No (hot reload) | Sets include subdomains for web hsts. |
| `web.hsts.preload` | `bool` | `true` | No (hot reload) | Sets preload for web hsts. |
| `web.csp.enabled` | `bool` | `true` | No (hot reload) | Enables or disables web csp. |
| `web.csp.mode` | `string` | `enforce` | No (hot reload) | Sets mode for web csp. |
| `web.csp.script_src_extra` | `string` | `""` | No (hot reload) | Sets script src extra for web csp. |
| `web.csp.style_src_extra` | `string` | `""` | No (hot reload) | Sets style src extra for web csp. |
| `web.csp.img_src_extra` | `string` | `""` | No (hot reload) | Sets img src extra for web csp. |
| `web.csp.font_src_extra` | `string` | `""` | No (hot reload) | Sets font src extra for web csp. |
| `web.csp.connect_src_extra` | `string` | `""` | No (hot reload) | Sets connect src extra for web csp. |
| `web.csp.frame_src_extra` | `string` | `""` | No (hot reload) | Sets frame src extra for web csp. |
| `web.csp.form_action_extra` | `string` | `""` | No (hot reload) | Sets form action extra for web csp. |
| `web.csp.script_src_override` | `string` | `""` | No (hot reload) | Sets script src override for web csp. |
| `web.csp.style_src_override` | `string` | `""` | No (hot reload) | Sets style src override for web csp. |
| `web.csp.img_src_override` | `string` | `""` | No (hot reload) | Sets img src override for web csp. |
| `web.csp.font_src_override` | `string` | `""` | No (hot reload) | Sets font src override for web csp. |
| `web.csp.connect_src_override` | `string` | `""` | No (hot reload) | Sets connect src override for web csp. |
| `web.csp.frame_src_override` | `string` | `""` | No (hot reload) | Sets frame src override for web csp. |
| `web.csp.form_action_override` | `string` | `""` | No (hot reload) | Sets form action override for web csp. |
| `web.csp.reports_enabled` | `bool` | `true` | No (hot reload) | Sets reports enabled for web csp. |
| `web.csp.reports_sample_rate` | `float64` | `1` | No (hot reload) | Sets reports sample rate for web csp. |
| `web.csp.embed_frame_ancestors` | `string` | `'*'` | No (hot reload) | Sets embed frame ancestors for web csp. |
| `web.reports.rate_limit_per_minute` | `int` | `60` | No (hot reload) | Sets rate limit per minute for web reports. |
| `web.reports.rate_limit_per_ip_burst` | `int` | `10` | No (hot reload) | Sets rate limit per ip burst for web reports. |
| `web.headers.sec_fetch_validation` | `bool` | `true` | No (hot reload) | Sets sec fetch validation for web headers. |
| `web.headers.coop` | `string` | `unsafe-none` | No (hot reload) | Sets coop for web headers. |
| `web.headers.coep` | `string` | `unsafe-none` | No (hot reload) | Sets coep for web headers. |
| `web.headers.corp` | `string` | `cross-origin` | No (hot reload) | Sets corp for web headers. |
| `web.headers.origin_agent_cluster` | `bool` | `true` | No (hot reload) | Sets origin agent cluster for web headers. |
| `web.headers.cross_domain_policies` | `string` | `none` | No (hot reload) | Sets cross domain policies for web headers. |
| `web.headers.dns_prefetch_control` | `string` | `""` | No (hot reload) | Sets dns prefetch control for web headers. |
| `web.headers.honor_sec_gpc` | `bool` | `true` | No (hot reload) | Sets honor sec gpc for web headers. |
| `web.headers.honor_dnt` | `bool` | `false` | No (hot reload) | Sets honor dnt for web headers. |
| `web.headers.server_timing_in_debug_only` | `bool` | `true` | No (hot reload) | Sets server timing in debug only for web headers. |
| `web.headers.clear_site_data.on_token_revocation` | `bool` | `true` | No (hot reload) | Sets on token revocation for web headers clear site data. |
| `web.headers.clear_site_data.on_consent_withdrawal` | `bool` | `true` | No (hot reload) | Sets on consent withdrawal for web headers clear site data. |
| `web.headers.clear_site_data.execution_contexts` | `bool` | `false` | No (hot reload) | Sets execution contexts for web headers clear site data. |
| `web.headers.nel.enabled` | `bool` | `true` | No (hot reload) | Enables or disables web headers nel. |
| `web.headers.nel.max_age_seconds` | `int` | `2592000` | No (hot reload) | Sets the maximum age seconds for web headers nel. |
| `web.headers.nel.include_subdomains` | `bool` | `true` | No (hot reload) | Sets include subdomains for web headers nel. |
| `web.headers.nel.sample_rate` | `float64` | `1` | No (hot reload) | Sets sample rate for web headers nel. |
| `web.llms.enabled` | `bool` | `true` | No (hot reload) | Enables or disables web llms. |
| `web.llms.include_endpoints` | `bool` | `true` | No (hot reload) | Sets include endpoints for web llms. |
| `web.llms.include_schemas` | `bool` | `false` | No (hot reload) | Sets include schemas for web llms. |
| `web.llms.custom_sections` | `list<string>` | `[]` | No (hot reload) | Sets custom sections for web llms. |
| `web.announcements.enabled` | `bool` | `true` | No (hot reload) | Enables or disables web announcements. |
| `web.announcements.messages` | `list<object>` | `[]` | No (hot reload) | Sets messages for web announcements. |
| `data.cve.source` | `string` | `https://services.nvd.nist.gov/rest/json/cves/2.0` | No (hot reload) | Sets source for data cve. |
| `data.cve.filter_by_cpe` | `bool` | `false` | No (hot reload) | Sets filter by cpe for data cve. |
| `data.cve.api_key` | `string` | `""` | No (hot reload) | Sets api key for data cve. |
| `data.trivy.enabled` | `bool` | `false` | No (hot reload) | Enables or disables data trivy. |
| `data.trivy.source` | `string` | `ghcr.io/aquasecurity/trivy-db:2` | No (hot reload) | Sets source for data trivy. |

| Path | Settings | Purpose |
|------|----------|---------|
| `server` | `port`, `address`, `fqdn`, `mode`, `lang`, `api_version`, `baseurl`, `pidfile`, `daemonize`, `data_dir` | This node’s listener and data location. The system service identity is fixed by the project; the operator token is in `secrets.yml`. |
| `token` | `max_linked`, `cookie_max_age`, `idle_purge_days` | Owner-token limits and cleanup. |
| `contact.{admin,security,abuse,general}` | `email`, `webhooks` | Admin email is required for operator email alerts and has no generated default. Empty security email falls back to admin for internal delivery, while public security pages omit the email; abuse/general follow their documented delivery fallback and never publish admin. Webhook URLs and signing secrets are private and live in `secrets.yml`. |
| `contact.dpo` | `name`, `email` | Public data-protection contact. An empty email falls back to the general contact address; the administrator address is never shown on the public DPO page. |
| `page.contact` | `enabled`, `captcha`, `captcha_site_key`, `captcha_secret_key`, `antispam.*`, `success_message` | Contact form behavior. Help content remains configuration-driven; other page content uses `branding.content`. |
| `db` | `driver`, `url`, `token`, `ssl_ca`, `pool.max_open`, `pool.max_idle`, `pool.max_lifetime`, `pool.max_idle_time` | SQLite or remote libSQL/Turso storage and connection pooling. SQLite is the local default. `ssl_ca` is ignored by libSQL, which uses the system trust store. |
| `paste` | `max_size`, `default_expiry`, `default_language`, `max_burn_after`, `allow_unlisted` | Paste size, expiry, language, burn-after-read, and whether unlisted visibility is allowed. Per-owner default visibility is managed in Preferences. `max_size` defaults to `10mb`, hot-reloads from config files, and accepts `0` for unlimited native pastes. |
| `cache` | `type`, `url`, `host`, `port`, `username`, `password`, `db`, `tls`, `tls_skip_verify`, `tls_ca`, `tls_cert`, `tls_key`, `pool_size`, `min_idle`, `timeout`, `prefix`, `ttl` | In-memory or remote Redis/Valkey cache. `url` takes precedence over individual connection fields. TLS file paths are resolved inside `{config_dir}/ssl/`; referenced CA and client-certificate files are included in backups automatically, even without `--include-ssl`. |
| `metrics` | `enabled`, `include_system`, `include_runtime`, `token` (legacy Prometheus token), `auth.allow_unauthenticated`, `auth.tokens.{prometheus,grafana}`, `root.enabled`, `duration_buckets`, `size_buckets` | Prometheus and Grafana metrics services, their credentials, and optional `/metrics` alias. Empty per-service tokens are generated at startup and saved in owner-only `secrets.yml`. |
| `log.remote` | `include_debug`, `loki`, `syslog` | Optional asynchronous remote log delivery. Both sinks are disabled by default; Loki credentials are stored in owner-only `secrets.yml`, and referenced syslog TLS files are backed up automatically. |
| `geoip` | `deny_countries`, `allow_countries`, `unknown_behavior`, `tor_behavior`, `presets`, `content_restrictions` | Always-on GeoIP request classification. Country lists are empty by default; `content_restrictions` can deny configured public content IDs by country or the `UNKNOWN`/`TOR` selectors. Database paths and selection are fixed by the application. |
| `i2p` | `enabled`, `expose`, `binary`, `sam_address`, `virtual_port`, `inbound_length`, `outbound_length`, `inbound_quantity`, `outbound_quantity`, `signature_type`, `bootstrap_timeout` | Optional I2P eepsite; enabled by the computed default in containers and disabled elsewhere. `expose` defaults false and controls whether the live address appears in `/api/autodiscover`. A saved config value overrides the computed default; `I2P_ENABLED` seeds it only on first run, while `--i2p` can override it at every start. The `.b32.i2p` address is runtime state derived from the persisted destination key and is never written to configuration. Overlay startup is asynchronous and does not delay the HTTP listener. |
| `tor` | `binary`, `expose`, `use_network`, `max_circuits`, `circuit_timeout`, `bootstrap_timeout`, `safe_logging`, `max_streams_per_circuit`, `close_circuit_on_stream_limit`, `bandwidth_rate`, `bandwidth_burst`, `max_monthly_bandwidth`, `num_intro_points`, `virtual_port`, `contact_email` | Tor hidden-service settings; the service is auto-enabled when a Tor binary is found. A changed `tor.*` setting hot-reloads by restarting only the Tor child process while the HTTP server keeps serving. `expose` defaults false and controls whether the live onion address appears in `/api/autodiscover`. Overlay startup is asynchronous and does not delay the HTTP listener. When `use_network: true`, app-owned downloads and configured keyserver requests use Tor and fail closed until Tor is ready. Caller-supplied webhook/report destinations stay direct; branding URLs keep their SSRF-safe fetch path. The onion hostname is runtime state read from the Tor HiddenServiceDir `hostname` file, not a configuration setting. |
| `ssl` | `enabled`, `cert`, `key`, `min_version`, `letsencrypt.{enabled,email,challenge,staging,dns_provider,dns_credentials}` | HTTPS certificates and ACME. `cert` and `key` may name manually supplied files outside `{config_dir}/ssl/`; referenced external files are included in backups and restored under `{config_dir}/ssl/external/`, with the backed-up configuration paths rewritten accordingly. DNS credentials use a flat map of lego environment-variable names; plaintext values are atomically rewritten as `enc:v1:` ciphertext under `security.encryption_key`. |
| `notify.email` | `enabled`, `smtp.{host,port,username,password,tls}`, `from.{name,email}`, `reply_to`, `template_dir`, `events.{startup,shutdown,...}` | SMTP transport, sender identity, custom template directory, and per-event email switches. Startup and graceful-shutdown emails default off; TLS accepts `auto`, `starttls`, `tls`, or `none`. |
| `notify.webui` | `position`, `duration`, `warning_duration` | Visitor toast position (`top-right`, `top-left`, `bottom-right`, `bottom-left`) and auto-dismiss seconds. A duration of `0` disables auto-dismiss; errors always require manual dismissal. |
| `notify.disk_low` | `enabled`, `threshold_percent`, `check_interval`, `repeat` | Monitors data, log, and backup filesystems once per volume. Defaults: enabled, 85% used, every 5 minutes, repeat alerts every 24 hours while still above threshold; recovery is logged after usage falls 5 percentage points below threshold. |
| `notify.database_error` | `enabled`, `failures`, `check_interval`, `repeat` | Probes database connectivity on the built-in scheduler. Defaults: enabled, alert after 3 consecutive failures, check every minute, repeat at most every 24 hours; a successful probe logs recovery and resets the alert state. |
| `privacy` | `data.{sold,stored_on_server,sharing}`, `retention.{period,export_available,deletion_available}`, `consent.*`, `cookies.{essential,preferences,analytics}`, `third_party.services` | Data-disclosure and consent behavior. Privacy text is built in and may be extended with `branding.content.privacy`. |
| `tracking` | `type`, `id`, `url` | Optional analytics provider; empty or `none` disables tracking. |
| `security` | `encryption_key`, `allowlist`, `blocked_ips`, `abuse_detection.{request_flood,auto_block_ip,auto_alert}`, `blocklists.{enabled,extra_sources}`, `reports.retention_days`, `keyservers`, `publish_pgp_key`, `cve.*`, `trivy.*` | At-rest encryption key, IP controls, abuse response, and downloaded security data. Closed security reports are retained for 365 days by default; the built-in `firehol_level1` IPv4 source is always active, while `extra_sources` adds operator-managed lists. PGP keyserver submissions use `keyservers` when `publish_pgp_key` is enabled; transient failures are persisted under the security config directory for up to eight attempts, while permanent 4xx responses are not retried. |
| `limit` | `read.{requests,window}`, `write.{requests,window}`, `health.{requests,window}`, `strict.{requests,window}`, `auth_failures.{requests,window,prefix_requests,global_requests}`, `global_burst` | Always-on sliding-window request limits. Anonymous requests use per-IP counters; valid Bearer requests use per-token counters; failed authentication uses per-IP, per-existing-token-prefix, and server-wide budgets. Counters persist in `server.db` by default or use the configured Valkey/Redis cache. |
| `limit` | `max_body_size`, `read_timeout`, `write_timeout`, `idle_timeout` | HTTP request and connection limits. |
| `proxy` | `additional` | Additional trusted proxy IPs/CIDRs beyond the built-in private ranges. |
| `server.url_detection` | `learning`, `min_samples`, `sample_window`, `log_changes`, `live_reload` | Hostname learning behavior. |
| `termbin` | `enabled`, `port`, `max_size`, `timeout` | Raw-TCP termbin/fiche listener; enabled by default on port 9999. |
| `server.maintenance` | `self_healing.{retry_interval,max_attempts}`, `cleanup.{disk_threshold,log_retention_days,backup_keep_count}`, `notify.{on_enter,on_exit}` | Automatic recovery and cleanup after critical storage or disk problems. |
| `restore` | `max_archive_size`, `max_expanded_size`, `max_files`, `max_file_size`, `max_ratio` | Safety limits for backup restore extraction. |
| `compliance` | `enabled`, `gdpr`, `ccpa`, `hipaa`, `soc2`, `pci_dss`, `iso27001`, `fedramp`, `lgpd`, `pipeda`, `appi`, `pdpa` | Compliance behavior switches; each standard is off unless enabled. |
| `scheduler` | `timezone`, `catch_up_window`, `tasks.<task_id>.{schedule,retry_on_fail,retry_delay,max_retries,max_age,max_size,retention}` | Built-in scheduler timezone, missed-run window, and task-specific options. App-managed Let's Encrypt renewal uses a fixed 30-day threshold. |
| `web` | `robots.{allow,deny}`, `security.*`, `hsts.*`, `csp.*`, `reports.*`, `headers.*`, `llms.*`, `announcements.*`, `ui.{theme,accent}` | Crawler policy, transport/security headers, discovery content, site banners, and UI theme/accent. Branding and SEO are in `branding` and `seo`. |
| `web.cors` | `allowed_origins`, `allow_credentials`, `max_age` | Cross-origin access. Wildcard origins do not receive credentialed CORS. |
| `healthz.root.enabled` | boolean | Opt-in root `/healthz` alias; `/server/healthz` remains canonical. |
| `compression` | `enabled`, `level`, `types` | Response compression and MIME types. |
| `debug` | `pprof`, `log_queries`, `log_cache`, `log_bodies`, `max_body_log_size`, `block_profile_rate`, `mutex_profile_fraction`, `runtime_endpoints` | Debug-only profiling and diagnostics. These settings require debug mode. |

### Health checks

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

Credentials live in private `secrets.yml` and override the same key from other files. The server automatically migrates legacy monolithic settings at startup. For fields with special
validation or privacy behavior, see the relevant section above and the
[Security](security.md), [Integrations](integrations.md), and [API](api.md)
references.

`web.cors` defaults to `*`; configured origins are checked against the list. An explicit origin may receive `Access-Control-Allow-Credentials: true`; wildcard origins never do. Preflight responses list the exact supported content, authorization, CSRF, and fetch headers.

Operator page content lives under `branding.content` in `server.yml` or a `server.d/` drop-in; see [Branding and SEO](#branding-and-seo-serverbranding-serverseo) for formats and language selection.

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

### Branding and SEO (`branding`, `seo`)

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
server:
  csrf:
    # double-submit cookie protection for browser forms; Bearer requests are exempt
    enabled: true
    token_length: 32
    cookie_name: csrf_token
    header_name: X-CSRF-Token
    # auto sets Secure when the request is https; true | false force it
    secure: auto
    # glob patterns that skip CSRF validation
    exempt_paths: []
```

### Security blocklists (`security.blocklists`)

`extra_sources` configures additional operator-managed lists. Each source has
an `id`, `type` (`ip` or `domain`), an HTTPS `url` or local file, and an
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

### Tor (`tor`)

Tor hidden-service support is auto-enabled when a Tor binary is found —
there is no on/off toggle. The onion hostname is read from the HiddenServiceDir
`hostname` file after Tor publishes it; it is not stored in or configured by
`server.yml`. The only Tor contact key is:

| Key | Behavior |
|-----|----------|
| `tor.expose` | Defaults to `false`; when true, publishes the live onion address in `/api/autodiscover` while Tor is enabled and the address is available. |
| `tor.contact_email` | Contact address shown on Tor responses. When unset, no email is shown on Tor — the clearnet contact/security/abuse emails are never disclosed to Tor visitors. |

### Logging (`log`)

Each log file accepts `filename`, `format`, `custom` (only when
`format: custom`), `rotate`, and `keep`.

| Key | Default | Formats |
|-----|---------|---------|
| `logs.level` | `warn` | `debug`/`info`/`warn`/`error` (server.log, app.log gate) |
| `logs.access` | `access.log`, `apache`, rotate `monthly`, keep `none` | `apache`, `nginx`, `json`, `custom` |
| `logs.server` | `server.log`, `text`, rotate `weekly,50MB`, keep `none` | `text`, `json` |
| `logs.error` | `error.log`, `text`, rotate `weekly,50MB`, keep `none` | `text`, `json` |
| `logs.app` | `app.log`, `logfmt`, rotate `weekly,50MB`, keep `none` | `logfmt`, `json` |
| `logs.auth` | `auth.log`, `syslog`, rotate `weekly,50MB`, keep `none` | `syslog` (RFC 3164), `json` |
| `logs.audit` | `audit.log`, `json`, rotate `daily`, keep `none`, `compress: true` | `json` only |
| `logs.security` | `security.log`, `fail2ban`, rotate `weekly,50MB`, keep `none` | `fail2ban`, `syslog`, `cef`, `json`, `text` |
| `logs.debug` | `enabled: true`, `debug.log`, `text`, rotate `weekly,50MB`, keep `none` | `text`, `json`; only written when debug mode is active |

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
| `defer_days` | `0` | Scheduled task only: a release must be this many days old (0-365); ignored on `devel` |
| `cli_min_version` | empty | Minimum CLI version, returned as `cli_min_version` by `/api/autodiscover` |

Channels are cumulative: `beta` also sees stable releases, and `devel` also
sees beta and stable. `--update branch {name}` writes `update.branch`.
Updates are verified against the release's `sha256.txt` before install. Automatic
updates are staged for the privileged restart; the candidate is retained only
after listener readiness succeeds, otherwise the previous binary is restored.

### CLI distribution (`server.cli`)

The server hands out `cairnbin-cli` builds for CLI self-update. `/api/autodiscover`
lists each available build under `cli_versions` (`{os}-{arch}` → `version` and
`sha256`), and `GET /api/{api_version}/cli/binaries/cairnbin-cli-{os}-{arch}[.exe]` streams it.
Builds come from `{data_dir}/cli/binaries/` plus the `cairnbin-cli` installed
next to the server binary (the container image ships it).

| Key | Default | Meaning |
|-----|---------|---------|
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

`--maintenance backup` archives `server.yml`, `server.d/`, `secrets.yml`, `assets/`, `template/`, and `theme/`. It stores a local SQLite database as `server.db`; with libSQL/Turso, it stores the always-on local mirror snapshot as `server.db`. The remote database itself is never copied; the backup logs one informational line naming its driver. `app_secrets.json` contains the application-secret rows needed to restore cryptographic state even when no database snapshot is included. On restore, `server.db` seeds a remote database only if every remote table is empty; populated remote data is left untouched, while the exported app-secret rows are restored. The archived copy of `secrets.yml` has `server.token` blanked; restore preserves the target installation's token or generates and prints one if none exists. The source file is unchanged. Add `--include-ssl` for the full `{config_dir}/ssl/` directory and `--include-data` for `{data_dir}/` (excluding `db/` and the backup directory).

The individual files referenced by `cache.tls_ca`, `cache.tls_cert`, and `cache.tls_key` are always included from `{config_dir}/ssl/`, whether or not `--include-ssl` is set. When `ssl.cert` or `ssl.key` points outside that directory, only the referenced file is included under `ssl-external/`; restore places it in `{config_dir}/ssl/external/`, keeps the key owner-only, and rewrites the restored setting to that path. Files inside `{config_dir}/ssl/` are covered by `--include-ssl` instead.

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

Settings live under `server.i18n`:

| Key | Meaning |
|-----|---------|
| `enabled` | Turn language negotiation on or off |
| `default_language` | Language used when nothing else matches |
| `available_languages` | Supported languages from the registry; the required six cannot be disabled |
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
| `PORT`   | Override listen port (dual format `"8090,8443"` supported) |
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
| `DATABASE_DRIVER` | First-run database driver when `DATABASE_URL` is unset (`sqlite`, `libsql`) |
| `DATABASE_URL` | First-run database connection string; its scheme selects the driver |
| `CACHE_URL` | First-run cache connection string (`valkey://`, `redis://`, or `unix://`); its scheme selects the type |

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
