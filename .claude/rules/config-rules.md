# Configuration Rules (PART 5, 6, 12)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER store generated runtime server.yml/secrets.yml in the repository.
- NEVER put secrets in server.yml; secret values belong in secrets.yml and must be redacted.
- NEVER replace unreadable `secrets.yml`; malformed or unfixable world-writable secrets degrade startup without using or regenerating those values.

## CRITICAL - ALWAYS DO
- ALWAYS follow the per-setting precedence and reload behavior specified in PART 5; do not assume a universal override order.
- ALWAYS validate configuration and apply documented sane defaults for invalid values.
- Parse every boolean with `config.ParseBoolOrDefault()` for configuration inputs, `config.ParseBool()` for request inputs, or `config.IsTruthy()`/`config.IsFalsy()` only for empty-or-invalid-means-no checks; never call `strconv.ParseBool()` directly.
- ALWAYS use exact documented server.* configuration keys and environment variable names.
- Use `app_name` from IDEA.md as the display-name default for `branding.title`; `project_name` is the fallback only when `app_name` is absent.
- Database drivers are SQLite, libSQL/Turso, PostgreSQL, MySQL/MariaDB, and MSSQL. Connection values from `DATABASE_URL` or `DB_*` seed files only on first run; credentials are kept in `secrets.yml`, and database TLS files resolve under `config_dir/ssl/`.
- Metrics auth uses `metrics.allow_unauthenticated` and service tokens at `metrics.prometheus.token`, `metrics.grafana.token`, and `metrics.loki.token`.
- No migration steps are active; the empty migration runner remains. `SPEC.md` enables the destructive reset at cutoff `202701010102`. Node and database `spec_version` records are evaluated independently: stale database state drops application tables, while stale node state wipes owned config/data/database/cache/log/backup contents. Remote non-Cairnbin tables, DB connection settings, config SSL/Tor/I2P, data Tor/I2P, and audit logs are kept. External configured directories stay untouched. Operators must configure again; no backup remains to restore.
- Keep canonical `server.yml`, `server.d/` drop-ins, and `secrets.yml` permissions at the PART 5 values; secrets remain encrypted at rest and unavailable through APIs.
- Filesystem directory flags preserve absolute paths and use `SafeDirPath`; URL prefixes and resource names use their separate validation contracts.
- Validate every user-derived filesystem path remains within its permitted base, then check the resolved path's type before use; do not assume an in-bounds path is the right file type.
- Resolve app-owned symlink paths once at startup and use the target; never replace a symlink, and never follow or mutate symlinks found inside app trees during recursive permission repair.
- A malformed operator token is preserved, logged by key only, and makes operator auth fail closed; it degrades health without stopping startup.
- An unreadable or unparseable secrets.yml is never replaced or regenerated over; start degraded with its secrets unavailable.
- Keep development mode sanitized; debug endpoints require explicit debug activation.
- The mode enum has exactly `Production`, `Development`, and `Debug`; `Debug` behaves as development but reports as `debug`, appending ` [debugging]` only when debug is enabled.
- `MODE=debug` defaults debug on, but an explicit `--debug` or non-empty `DEBUG` value (true or false) wins regardless of application order; an empty `DEBUG` is unset.
- Resolve each comma-separated `DOMAIN` candidate independently, skip invalid and overlay-network values, and use the first valid candidate. Debug mode uses development host validation.
- Normalize `DOMAIN` values before validation: strip only an `http://` or `https://` scheme, URL path/query/fragment, port and trailing dot; lowercase and deduplicate hosts. Reject other schemes and URL userinfo.
- Resolve one public IPv4 and IPv6 through the documented HTTP lookup order: `ifcfg.us`, `ifconfig.co`, `ifconfig.me`, `api.ipify.org`, `icanhazip.com`, then `checkip.amazonaws.com`. Require HTTP 200 and a bare public address of the requested family; use local global-unicast IPv6 interfaces only when external IPv6 lookup fails.
- Keep server configuration file-based and hot-reloaded; do not add runtime mutation APIs.
- Dual ports accept a falsey HTTP half for HTTPS-only service (for example `0:8443`); a lone `0` or `none` is invalid, and HTTPS-only mode does not create an HTTP redirect listener.

## KEY RULES SUMMARY
- Unknown config keys follow the PART 5 warning-and-ignore behavior.
- Health reports `server_token_invalid` and `secrets_unreadable` in every format when applicable.
- When no public origin resolves, absolute-URL consumers fail closed: email is not sent and warns once; OAuth sign-in for that provider is unavailable with an admin notice; Swagger omits `servers`; page links use relative paths.

---
For complete details, see AI.md PART 5, 6, 12
