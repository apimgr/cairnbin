# Configuration

The server uses built-in defaults and merges optional configuration files with process settings and command-line flags.

## Files

| Platform | Path |
|----------|------|
| Platform | Config directory |
|----------|------------------|
| Linux system install | `/etc/apimgr/cairnbin/` |
| Linux user install | `~/.config/apimgr/cairnbin/` |
| macOS | `/Library/Application Support/apimgr/cairnbin/` (system) or `~/Library/Application Support/apimgr/cairnbin/` (user) |
| Container | `/config/cairnbin/` |

`--config /path/to/config-dir` overrides the directory. `server.yml` is the base and is created on first run. Optional `server.d/*.yml` and `server.d/*.yaml` files override it in byte-wise filename order; hidden files, backups, other extensions and subdirectories are ignored. `secrets.yml` is the single credentials file and is merged after the drop-ins. The server never creates files in `server.d/`.

## Precedence (lowest to highest)

Built-in defaults → `server.yml` → `server.d/` drop-ins in byte-wise filename order → `secrets.yml` → every-start environment variables → command-line flags.

Maps merge recursively by key; a scalar or list replaces the lower value. For example, if `server.yml` sets `server.port: 8080`, `server.d/20-listener.yml` sets it to `9090`, and `PORT=7000` is present, the effective port is `7000`. Removing `PORT` makes the drop-in's `9090` effective.

## Missing, empty and invalid values

Missing and `null` values do not override lower layers. Empty values (`""`, `[]`, `{}`), invalid types, out-of-range values and values rejected by validation fall through to the next lower layer; invalid values produce one warning naming the file, line and key. An unparseable file is skipped at startup and retains its last good copy during reload. The empty-value exceptions are setting-specific; consult each setting's reference entry for its documented empty meaning.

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
| `APPLICATION_NAME`, `APPLICATION_TAGLINE` | `server.branding.title`, `server.branding.tagline` |
| `DATABASE_DRIVER`, `DATABASE_URL`, `CACHE_URL` | Saved database or cache connection |
| `I2P_ENABLED` | `server.i2p.enabled` |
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
  # Quote [::]; it enables dual-stack IPv4/IPv6 and falls back to IPv4 if IPv6 is unsupported.
  address: "[::]"
  # first run picks a random unused 64000-64999 port and saves it here; 0 and other invalid ports are replaced
  port: "64123"
  mode: "production"
  # URL path prefix; use / for the site root.
  baseurl: "/"
  cors:
    # List of origins; [""] disables CORS headers.
    allowed_origins: ["*"]
    # Effective only for explicitly allowed origins.
    allow_credentials: true
    max_age: 86400
  rate_limit:
    # Always on. Anonymous clients use per-IP counters; valid Bearer clients
    # use per-token counters. Failed authentication uses per-IP and shared budgets.
    read: {requests: 120, window: 60}
    write: {requests: 10, window: 60}
    health: {requests: 120, window: 60}
    strict: {requests: 10, window: 900}
    auth_failures: {requests: 5, window: 900, prefix_requests: 20, global_requests: 1000}
    global_burst: 240
  termbin:
    # Raw-TCP termbin/fiche listener (on by default).
    enabled: true
    port: 9999
    max_size: 32768
    timeout: "5s"
  contact:
    admin: {email: "admin@example.com"}
    general: {email: ""}
    abuse: {email: ""}
    dpo: {email: ""}
    security: {email: "security@example.com"}
  pages:
    contact:
      enabled: true
      captcha: simple
      antispam:
        honeypot: true
        min_fill_seconds: 3
        max_age_seconds: 43200
        per_ip: 5
        per_email: 3
        global: 60
        window: 1h
        max_links: 10
        reject_markup: true
        blocked_words: []
        blocked_email_domains: []
        blocked_link_domains: []
        strikes: 3
        ban_hours: 24
        review_min_seconds: 2
        review_max_seconds: 900
        duplicate_window_hours: 24

  database:
    driver: "sqlite"
    # Default: {data_dir}/db/server.db.
    url: ""
    # libSQL uses the host trust store instead of a per-connection CA.
    ssl_ca: ""

web:
  csp:
    # frame-ancestors for the embeddable /emb/{id} endpoint only
    # default "*" (any site may iframe embeds); restrict with origins,
    # e.g. "'self' https://example.com"
    embed_frame_ancestors: "*"
  reports:
    # max browser reports per 60-second weighted window per client IP
    rate_limit_per_minute: 60
    # simultaneous short-window ceiling per client IP (reports in 10 seconds)
    rate_limit_per_ip_burst: 10
```

`web.reports.*` tunes the browser-report intake at
`/api/v1/server/reports/{name}`. Non-positive or invalid values warn at load
and fall back to the defaults above.

## Complete Settings Index

The following settings use these dotted paths in the merged configuration. Runtime-generated addresses are maintained by the server. Operators may place any setting in `server.yml` or a drop-in.

| Path | Settings | Purpose |
|------|----------|---------|
| `server` | `port`, `address`, `fqdn`, `mode`, `lang`, `api_version`, `baseurl`, `pidfile`, `daemonize`, `data_dir` | This node’s listener and data location. The system service identity is fixed by the project; the operator token is in `secrets.yml`. |
| `server.tokens` | `max_linked`, `cookie_max_age`, `idle_purge_days` | Owner-token limits and cleanup. |
| `server.contact.{admin,security,abuse,general}` | `email`, `webhooks` | Admin email is required for operator email alerts and has no generated default. Empty security email falls back to admin for internal delivery, while public security pages omit the email; abuse/general follow their documented delivery fallback and never publish admin. Webhook URLs and signing secrets are private and live in `secrets.yml`. |
| `server.contact.dpo` | `name`, `email` | Public data-protection contact. An empty email falls back to the general contact address; the administrator address is never shown on the public DPO page. |
| `server.pages.contact` | `enabled`, `captcha`, `captcha_site_key`, `captcha_secret_key`, `antispam.*`, `success_message` | Contact form behavior. Help content remains configuration-driven; other page content uses `server.branding.content`. |
| `server.database` | `driver`, `url`, `token`, `ssl_ca`, `pool.max_open`, `pool.max_idle`, `pool.max_lifetime`, `pool.max_idle_time` | SQLite or remote libSQL/Turso storage and connection pooling. SQLite is the local default. `ssl_ca` is ignored by libSQL, which uses the host trust store. |
| `paste` | `max_size`, `default_expiry`, `default_language`, `max_burn_after`, `allow_unlisted` | Paste size, expiry, language, burn-after-read, and whether unlisted visibility is allowed. Per-owner default visibility is managed in Preferences. `max_size` defaults to `10mb`, hot-reloads from config files, and accepts `0` for unlimited native pastes. |
| `server.cache` | `type`, `url`, `host`, `port`, `username`, `password`, `db`, `tls`, `tls_skip_verify`, `tls_ca`, `tls_cert`, `tls_key`, `pool_size`, `min_idle`, `timeout`, `prefix`, `ttl` | In-memory or remote Redis/Valkey cache. `url` takes precedence over individual connection fields. TLS file paths are resolved inside `{config_dir}/ssl/`; referenced CA and client-certificate files are included in backups automatically, even without `--include-ssl`. |
| `server.metrics` | `enabled`, `include_system`, `include_runtime`, `token` (legacy Prometheus token), `auth.allow_unauthenticated`, `auth.tokens.{prometheus,grafana}`, `root.enabled`, `duration_buckets`, `size_buckets` | Prometheus and Grafana metrics services, their credentials, and optional `/metrics` alias. Empty per-service tokens are generated at startup and saved in owner-only `secrets.yml`. |
| `server.logs.remote` | `include_debug`, `loki`, `syslog` | Optional asynchronous remote log delivery. Both sinks are disabled by default; Loki credentials are stored in owner-only `secrets.yml`, and referenced syslog TLS files are backed up automatically. |
| `server.geoip` | `deny_countries`, `allow_countries`, `unknown_behavior`, `tor_behavior`, `presets`, `content_restrictions` | Always-on GeoIP request classification and country blocking. Database paths and selection are fixed by the application. `content_restrictions` is accepted for forward compatibility but is not enforced yet. |
| `server.i2p` | `enabled`, `expose`, `binary`, `sam_address`, `virtual_port`, `inbound_length`, `outbound_length`, `inbound_quantity`, `outbound_quantity`, `signature_type`, `bootstrap_timeout`, `b32_address` | Optional I2P eepsite; enabled by the computed default in containers and disabled elsewhere. `expose` defaults false and controls whether the live address appears in `/api/autodiscover`. An explicit config value, `I2P_ENABLED`, or `--i2p` overrides the enabled default. Overlay startup is asynchronous and does not delay the HTTP listener. |
| `server.tor` | `binary`, `expose`, `use_network`, `max_circuits`, `circuit_timeout`, `bootstrap_timeout`, `safe_logging`, `max_streams_per_circuit`, `close_circuit_on_stream_limit`, `bandwidth_rate`, `bandwidth_burst`, `max_monthly_bandwidth`, `num_intro_points`, `virtual_port`, `contact_email` | Tor hidden-service settings; the service is auto-enabled when a Tor binary is found. A changed `server.tor.*` setting hot-reloads by restarting only the Tor child process while the HTTP server keeps serving. `expose` defaults false and controls whether the live onion address appears in `/api/autodiscover`. Overlay startup is asynchronous and does not delay the HTTP listener. When `use_network: true`, app-owned downloads and configured keyserver requests use Tor and fail closed until Tor is ready. Caller-supplied webhook/report destinations stay direct; branding URLs keep their SSRF-safe fetch path. The onion hostname is runtime state read from the Tor HiddenServiceDir `hostname` file, not a configuration setting. |
| `server.ssl` | `enabled`, `cert`, `key`, `min_version`, `letsencrypt.{enabled,email,challenge,staging,dns_provider,dns_credentials}` | HTTPS certificates and ACME. `cert` and `key` may name manually supplied files outside `{config_dir}/ssl/`; referenced external files are included in backups and restored under `{config_dir}/ssl/external/`, with the backed-up configuration paths rewritten accordingly. DNS credentials use a flat map of lego environment-variable names; plaintext values are atomically rewritten as `enc:v1:` ciphertext under `server.security.encryption_key`. |
| `server.notifications.email` | `enabled`, `smtp.{host,port,username,password,tls}`, `from.{name,email}`, `reply_to`, `template_dir`, `events.{startup,shutdown,...}` | SMTP transport, sender identity, custom template directory, and per-event email switches. Startup and graceful-shutdown emails default off; TLS accepts `auto`, `starttls`, `tls`, or `none`. |
| `server.notifications.webui` | `position`, `duration`, `warning_duration` | Visitor toast position (`top-right`, `top-left`, `bottom-right`, `bottom-left`) and auto-dismiss seconds. A duration of `0` disables auto-dismiss; errors always require manual dismissal. |
| `server.notifications.disk_low` | `enabled`, `threshold_percent`, `check_interval`, `repeat` | Monitors data, log, and backup filesystems once per volume. Defaults: enabled, 85% used, every 5 minutes, repeat alerts every 24 hours while still above threshold; recovery is logged after usage falls 5 percentage points below threshold. |
| `server.notifications.database_error` | `enabled`, `failures`, `check_interval`, `repeat` | Probes database connectivity on the built-in scheduler. Defaults: enabled, alert after 3 consecutive failures, check every minute, repeat at most every 24 hours; a successful probe logs recovery and resets the alert state. |
| `server.privacy` | `data.{sold,stored_on_server,sharing}`, `retention.{period,export_available,deletion_available}`, `consent.*`, `cookies.{essential,preferences,analytics}`, `third_party.services` | Data-disclosure and consent behavior. Privacy text is built in and may be extended with `server.branding.content.privacy`. |
| `server.tracking` | `type`, `id`, `url` | Optional analytics provider; empty or `none` disables tracking. |
| `server.security` | `encryption_key`, `allowlist`, `blocked_ips`, `abuse_detection.{request_flood,auto_block_ip,auto_alert}`, `blocklists.{enabled,extra_sources}`, `reports.retention_days`, `keyservers`, `publish_pgp_key`, `cve.*`, `trivy.*` | At-rest encryption key, IP controls, abuse response, and downloaded security data. Closed security reports are retained for 365 days by default; the built-in `firehol_level1` IPv4 source is always active, while `extra_sources` adds operator-managed lists. PGP keyserver submissions use `keyservers` when `publish_pgp_key` is enabled; transient failures are persisted under the security config directory for up to eight attempts, while permanent 4xx responses are not retried. |
| `server.rate_limit` | `read.{requests,window}`, `write.{requests,window}`, `health.{requests,window}`, `strict.{requests,window}`, `auth_failures.{requests,window,prefix_requests,global_requests}`, `global_burst` | Always-on sliding-window request limits. Anonymous requests use per-IP counters; valid Bearer requests use per-token counters; failed authentication uses per-IP, per-existing-token-prefix, and server-wide budgets. Counters persist in `server.db` by default or use the configured Valkey/Redis cache. |
| `server.limits` | `max_body_size`, `read_timeout`, `write_timeout`, `idle_timeout` | HTTP request and connection limits. |
| `server.trusted_proxies` | `additional` | Additional trusted proxy IPs/CIDRs beyond the built-in private ranges. |
| `server.url_detection` | `learning`, `min_samples`, `sample_window`, `log_changes`, `live_reload` | Hostname learning behavior. |
| `server.termbin` | `enabled`, `port`, `max_size`, `timeout` | Raw-TCP termbin/fiche listener; enabled by default on port 9999. |
| `server.maintenance` | `self_healing.{retry_interval,max_attempts}`, `cleanup.{disk_threshold,log_retention_days,backup_keep_count}`, `notify.{on_enter,on_exit}` | Automatic recovery and cleanup after critical storage or disk problems. |
| `server.restore` | `max_archive_size`, `max_expanded_size`, `max_files`, `max_file_size`, `max_ratio` | Safety limits for backup restore extraction. |
| `server.compliance` | `enabled`, `gdpr`, `ccpa`, `hipaa`, `soc2`, `pci_dss`, `iso27001`, `fedramp`, `lgpd`, `pipeda`, `appi`, `pdpa` | Compliance behavior switches; each standard is off unless enabled. |
| `server.scheduler` | `timezone`, `catch_up_window`, `tasks.<task_id>.{schedule,retry_on_fail,retry_delay,max_retries,max_age,max_size,retention}` | Built-in scheduler timezone, missed-run window, and task-specific options. App-managed Let's Encrypt renewal uses a fixed 30-day threshold. |
| `web` | `robots.{allow,deny}`, `security.*`, `hsts.*`, `csp.*`, `reports.*`, `headers.*`, `llms.*`, `announcements.*`, `ui.{theme,accent}` | Crawler policy, transport/security headers, discovery content, site banners, and UI theme/accent. Branding and SEO are in `server.branding` and `server.seo`. |
| `server.cors` | `allowed_origins`, `allow_credentials`, `max_age` | Cross-origin access. Wildcard origins do not receive credentialed CORS. |
| `server.healthz.root.enabled` | boolean | Opt-in root `/healthz` alias; `/server/healthz` remains canonical. |
| `server.compression` | `enabled`, `level`, `types` | Response compression and MIME types. |
| `server.debug` | `pprof`, `log_queries`, `log_cache`, `log_bodies`, `max_body_log_size`, `block_profile_rate`, `mutex_profile_fraction`, `runtime_endpoints` | Debug-only profiling and diagnostics. These settings require debug mode. |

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

`server.cors.allowed_origins` defaults to `*`; configured origins are checked against the list. An explicit origin may receive `Access-Control-Allow-Credentials: true`; wildcard origins never do. Preflight responses list the exact supported content, authorization, CSRF, and fetch headers.

Operator page content lives under `server.branding.content` in `server.yml` or a `server.d/` drop-in; see [Branding and SEO](#branding-and-seo-serverbranding-serverseo) for formats and language selection.

`server.pages.contact` configures the contact form. Its antispam settings control signed form tokens, rate limits, blocked content, strikes, and duplicate detection. About, privacy, terms, header, and footer content use `server.branding.content`; help Markdown remains under `server.pages.help.content` and may be one string for every language or a language map. A map selects the resolved request language, then `default`, then the built-in help content; it never falls back to an arbitrary map entry.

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

### Branding and SEO (`server.branding`, `server.seo`)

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

### CSRF (`server.csrf`)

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

### Security blocklists (`server.security.blocklists`)

`extra_sources` configures additional operator-managed lists. Each source has
an `id`, `type` (`ip` or `domain`), an HTTPS `url` or local file, and an
`enabled` flag. Domain entries are normalized to lowercase ASCII IDNA names;
`example.com` matches exactly, while `*.example.com` matches its subdomains
only. Wildcards over public suffixes are rejected. Domain filtering checks the
host from `Origin`, or `Referer` when no `Origin` exists, submitted email
domains, and URL-valued request fields. It never checks the request `Host` or
performs reverse DNS. A match rejects the request with `403` before its
handler runs. The built-in `firehol_level1` IP source remains active.

Each successful source update writes its own UTC RFC 3339 freshness file as
`{id}.last_updated` beside `{id}.txt`. Health checks use that timestamp, so one
source's successful update never refreshes another source's health. Sources
that fail an update keep their previous list and timestamp.

### Tor (`server.tor`)

Tor hidden-service support is auto-enabled when a Tor binary is found —
there is no on/off toggle. The onion hostname is read from the HiddenServiceDir
`hostname` file after Tor publishes it; it is not stored in or configured by
`server.yml`. The only Tor contact key is:

| Key | Behavior |
|-----|----------|
| `server.tor.expose` | Defaults to `false`; when true, publishes the live onion address in `/api/autodiscover` while Tor is enabled and the address is available. |
| `server.tor.contact_email` | Contact address shown on Tor responses. When unset, no email is shown on Tor — the clearnet contact/security/abuse emails are never disclosed to Tor visitors. |

### Logging (`server.logs`)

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

### Updates (`server.update`)

| Key | Default | Meaning |
|-----|---------|---------|
| `branch` | `stable` | Release channel: `stable`, `beta`, or `devel` (aliases `daily`, `rolling`, `dev`, `development`) |
| `auto_install` | `false` | Let the `update_check` task install eligible releases; off means notify only |
| `defer_days` | `0` | Scheduled task only: a release must be this many days old (0-365); ignored on `devel` |
| `cli_min_version` | empty | Minimum CLI version, returned as `cli_min_version` by `/api/autodiscover` |

Channels are cumulative: `beta` also sees stable releases, and `devel` also
sees beta and stable. `--update branch {name}` writes `server.update.branch`.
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

### Backups (`server.backup`)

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

`--maintenance backup` archives `server.yml`, `server.d/`, `secrets.yml`, `assets/`, `template/`, and `theme/`. It stores a local SQLite database as `server.db`; with libSQL/Turso, it stores the local read-cache snapshot as `server.db` only when `server.database.cache.enabled` is true. The remote database itself is never copied; the backup logs one informational line naming its driver. `app_secrets.json` contains the application-secret rows needed to restore cryptographic state even when no database snapshot is included. On restore, `server.db` seeds a remote database only if every remote table is empty; populated remote data is left untouched, while the exported app-secret rows are restored. The archived copy of `secrets.yml` has `server.token` blanked; restore preserves the target host's token or generates and prints one if none exists. The source file is unchanged. Add `--include-ssl` for the full `{config_dir}/ssl/` directory and `--include-data` for `{data_dir}/` (excluding `db/` and the backup directory).

The individual files referenced by `server.cache.tls_ca`, `server.cache.tls_cert`, and `server.cache.tls_key` are always included from `{config_dir}/ssl/`, whether or not `--include-ssl` is set. When `server.ssl.cert` or `server.ssl.key` points outside that directory, only the referenced file is included under `ssl-external/`; restore places it in `{config_dir}/ssl/external/`, keeps the key owner-only, and rewrites the restored setting to that path. Files inside `{config_dir}/ssl/` are covered by `--include-ssl` instead.

Encrypted archives use the authenticated `BKUP1` header: it records the salt,
Argon2id memory/iteration/parallelism values as big-endian 32-bit integers,
nonce, eight-character key ID, and an optional UTF-8 base filename (maximum
255 bytes). The complete header is authenticated as AES-GCM additional data.

Restore applies hard limits from `server.restore`, aborting extraction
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
If no hostname can be resolved, generated absolute URLs remain empty rather
than substituting `localhost`.

| Variable | Description |
|----------|-------------|
| `PORT`   | Override listen port (dual format `"8090,8443"` supported) |
| `LISTEN` | Listen address (default `[::]`, dual-stack; falls back only if IPv6 is unsupported; `0.0.0.0` is IPv4-only) |
| `DOMAIN` | Optional comma-separated host list for public URLs and certificates; the first valid entry is primary. Without it, the server detects a host from the request, machine hostname, `HOSTNAME`, or a public IP. |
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
| `I2P_ENABLED` | First-run value for `server.i2p.enabled` |

### Database and cache

| Variable | Description |
|----------|-------------|
| `DATABASE_DRIVER` | First-run database driver when `DATABASE_URL` is unset (`sqlite`, `libsql`) |
| `DATABASE_URL` | First-run database connection string; its scheme selects the driver |
| `CACHE_URL` | First-run cache connection string (`valkey://` or `redis://`); its scheme selects the type |

### SMTP (email notifications)

| Variable | Description |
|----------|-------------|
| `SMTP_HOST` | SMTP server host (empty = autodetect) |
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
