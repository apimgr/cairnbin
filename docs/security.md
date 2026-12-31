# Security

## Design Principles

- **No user accounts**: eliminates credential stuffing and privilege escalation entirely
- **Anonymous creation**: paste creation is public; owner and operator actions require the appropriate Bearer credential
- **Fail closed**: invalid or missing tokens deny access; no silent allows
- **Crypto/rand everywhere**: paste IDs and delete tokens use `crypto/rand`, never `math/rand`

## Owner Tokens

- Generated from cryptographically secure randomness as `own_` plus 32 base62 characters
- Stored as a SHA-256 hash and an AES-256-GCM encrypted copy; plaintext is never logged or stored unencrypted
- Returned in the response when a new owner is created and viewable, masked by default, at `/server/preferences/tokens`
- Native API credentials use `Authorization: Bearer {token}` only; alternate headers and query tokens are ignored
- Comparisons use constant-time checks; web management forms can use the HttpOnly owner cookie with CSRF protection

## Operator Token

The server operator token (`server.token`) is stored in `secrets.yml` with
owner-only permissions. If it is absent or blank, the server generates and
persists a stable token before serving requests. The startup banner discloses
a token only on the start that generated it. Regular layouts show
`token: ... (shown once)`; the small layout prints the token value on its own
line. Later starts do not disclose the token. To recover a token, read it from
`secrets.yml`; remove only the `server.token` key and restart to invalidate it
and generate a replacement, which is disclosed once. A successful restore
prints a newly generated target token only when the target has no existing
token.

## Paste Content

- HTML-escaped in all web views
- Chroma highlighting output is sanitized HTML
- Never executed or evaluated
- Size-capped at the HTTP layer before reading into memory (10 MiB by default; configurable with hot-reloaded `paste.max_size`, where `0` disables the native paste limit). Compatibility request bodies use the lower of that setting and their fixed 10 MiB cap.
- Never logged

## Transport

- CORS defaults to `*`; configured origins are checked against the allowlist, and credentialed CORS is only enabled for explicit origins
- Native API credentials use the `Authorization` header; query tokens are not accepted for API authentication. Security-report status links use a separate one-shot token that can be used once per UTC day and expires 30 days after the report closes. `HEAD` validates the same token and response status without consuming that daily use.
- HTTPS strongly recommended in production (use a reverse proxy or `--tls`)

## Framing & Embeds

- All routes send `X-Frame-Options: SAMEORIGIN` and CSP `frame-ancestors 'self'` — third-party sites cannot iframe the app
- **Exception:** `/emb/{id}` is the designated embeddable endpoint — it omits `X-Frame-Options` and sends a configurable `frame-ancestors` directive instead
- Default embed policy is `*` (any site may iframe an embed); restrict it via `web.csp.embed_frame_ancestors` in the merged configuration, e.g. `'self' https://example.com`
- Defense in depth: when a browser sends `Sec-Fetch-Dest: iframe|frame|embed|object` cross-site for any endpoint other than `/emb/{id}`, the request is rejected with 403 (requires `web.headers.sec_fetch_validation`)
- The paste view page offers copy-ready HTML (`<iframe>` of `/emb/{id}`) and Markdown embed snippets

## Security Header Configuration

- `web.headers`: `coop`, `coep`, `corp`, `origin_agent_cluster`, `cross_domain_policies`, `dns_prefetch_control`, `honor_sec_gpc`, `honor_dnt`, `clear_site_data.*`, and `nel.*` tune the cross-origin, privacy, and reporting headers; defaults are the broad-compatibility values
- `Permissions-Policy` is fixed by the project's declared features and cannot be changed in deployment configuration
- `web.csp` supports `*_src_extra` (append), `*_src_override` (replace), `reports_enabled`, and `reports_sample_rate` (0.0-1.0 fraction of CSP reports logged, default 1.0); `{request_nonce}` inside any `*_src_override` is replaced per response with a fresh nonce that is also rendered on server-side `<script>` tags
- `Sec-GPC: 1` is honored as a privacy opt-out, suppresses non-essential cookies and tracking, and is recorded as `compliance.gpc_honored` in the audit log. `DNT: 1` is ignored unless `web.headers.honor_dnt` is enabled; honored DNT suppresses non-essential behavior without being reported as GPC.
- Browser reports use `/api/v1/server/reports/{name}`. Supported names are `csp`, `nel`, `default`, `deprecation`, `intervention`, `crash`, and `error`; `csp` accepts legacy `application/csp-report`, `error` accepts `application/json`, and the others accept `application/reports+json`. The server applies the configured minute and 10-second limits together across all report types. Valid and malformed supported payloads receive an empty `204`; rate-limited requests receive an empty `429` with `Retry-After`. Logs contain only the report route, media type, count, and client IP; report bodies and URLs are never logged.
- Requests arriving over Tor or I2P never receive HSTS, `upgrade-insecure-requests`, or clearnet reporting URLs; clearnet HTML responses advertise the onion service with `Onion-Location`
- `web.robots.ai_bots` (`default` and per-bot `allow`/`deny`) controls AI-crawler stanzas in `robots.txt`; `web.llms` (`enabled`, `include_endpoints`, `include_schemas`, `custom_sections`) controls `llms.txt`

## Rate Limiting

- Rate limiting is always on. Defaults: 120 reads/minute, 10 writes/minute, 120 health checks/minute, and a 240/minute global burst. Anonymous requests use per-IP counters; valid Bearer requests use per-token counters; failed Bearer authentication is counted per IP.
- `limit.strict` limits token reveal, rotation, and restore to 10 attempts per IP or owner per 15 minutes. `auth_failures` locks an IP after 5 invalid, revoked, or expired Bearer tokens in 15 minutes, and also applies a 20-attempt budget to each existing token prefix and a 1,000-attempt server-wide budget. Valid credentials are never blocked by the shared prefix or global budgets.
- Configure all classes under `limit`. Sliding-window counters persist in `server.db` by default or use the configured Redis/Valkey cache. If an external cache fails, the server falls back to per-instance memory counters and reports degraded cache health.
- Abuse detection is always on and has no configuration settings. Within 60 seconds, an IP is blocked for one hour when its requests exceed 10 times a read, write, or health limit, or 10 times the global burst limit. Requests rejected with `429` still count; allowlisted IPs are never counted. The server audits `abuse.request_flood` and sends a security alert.
- A valid Bearer token that exceeds 10 times its endpoint-class limit in 60 seconds is throttled for one hour and triggers a security alert. This signal is scoped to the token and never blocks a shared IP by itself. Anonymous requests do not trigger token abuse detection.
- Rate limiting protects the server against abuse — it is not a usage cap

## Public Security Endpoints

| Endpoint | Purpose |
|----------|---------|
| `/.well-known/security.txt` | RFC 9116 contact and policy file (canonical path only; bare `/security.txt` returns 404) |
| `/.well-known/pgp-key.asc` | Coordinated-disclosure PGP public key; `404` until a keypair exists |
| `/.well-known/llms.txt` (alias `/llms.txt`) | Generated description of the service for AI agents |
| `/server/security` | Human-readable overview of `security.txt` and how to report |
| `/server/security/policy` | Disclosure policy |
| `/server/security/thanks` | Acknowledgment after a report is received |
| `/server/security/report/{tracking_id}` | Researcher status page; the acknowledgment email's token can be used once per day and expires 30 days after the report closes |
| `/api/v1/server/reports/{name}` | Browser report intake: `csp`, `nel`, `default`, `deprecation`, `intervention`, `crash`, or `error`; route-specific media types and shared per-IP rate limits |
| `/server/dpo` | Public data-protection contact page; shows the configured DPO address or general contact address, and never exposes the admin address |
| `/server/healthz` | Health page (HTML, text or JSON by content negotiation) |
| `/api/v1/server/healthz`, `/api/healthz` | Health as JSON by default; text via `.txt`, `Accept: text/plain` or curl-style clients (same handler, no redirect) |

Health responses never include connection strings, paths or configuration. Tor and I2P checks report `ok` while starting or healthy and `degraded` after startup failure or timeout; an unavailable overlay makes overall health `degraded` but does not stop clearnet service. Disabled overlays are omitted from checks. Frontend health text and HTML localize labels, format durations and timestamps for people, and show maintenance or pending-restart guidance only while those states apply; API JSON and API text retain machine-readable values. `/healthz` is an optional root alias for `/server/healthz`, mounted only when `healthz.root.enabled: true`. `/server/metrics` and `/metrics` are internal only; restrict them at the firewall or reverse proxy and protect them with the per-service bearer tokens under `metrics`.

Database connection and schema initialization failures keep the HTTP listener and health endpoint available. A connection failure enters maintenance and self-healing retries the connection; a schema initialization failure remains in maintenance and is retried at the next start. Failed browser form submissions during maintenance receive a themed 503 page; API writes receive the canonical 503 JSON envelope with the maintenance reason in `details` and response headers. When configured TLS cannot start, the server continues over HTTP, reports `checks.certificates_tls` as `error` (overall `degraded`), and retries certificate work through its scheduler.

The browser owner token is carried by an `HttpOnly`, `SameSite=Strict` cookie. Its `Secure` attribute is omitted only when the request Host matches the configured `.b32.i2p` address, because I2P sites use plain HTTP; other requests keep the secure cookie behavior.

Each GeoIP MMDB file and blocklist source appears as an ordered `checks.geoip_*` or `checks.blocklist_*` field. NVD and enabled Trivy data appear as `checks.cve_nvd` and `checks.trivy_db`. Their cached status is `ok`, `degraded`, or `error`; the health request itself does not scan or parse data files. CVE data older than 72 hours and GeoIP data older than 21 days are degraded; a failed data update degrades its check while the last valid copy remains in use.

GeoIP uses the `origin-asn` and `user-country` PDDL databases plus the DB-IP
Lite IPv4 and IPv6 city databases from the `latest` release at
`sapics/ip-location-db`. Downloads use the GitHub Release assets; replacement
files must pass MMDB metadata checks and a known public-IP lookup before atomic
installation. Upstream checksum files are intentionally not used.
DB-IP attribution is always shown on `/server/about`; license and source details are
in `LICENSE.md`.

GeoIP only denies requests when the configured country, successful-unknown
lookup, or runtime onion-traffic policy explicitly matches. Missing databases and
lookup errors fail open, and private, internal, and loopback addresses are
never looked up or country-blocked. GeoIP runs after the blocklist and rate
limiter; every request that passes it still requires normal authentication and
authorization.

Each blocklist source has a separate `{id}.last_updated` UTC timestamp beside
its list file. A successful update refreshes only that source's timestamp; a
failed update retains its last good file and timestamp. Health becomes
degraded after 72 hours without a successful update, and reports error when a
source has never loaded.

## Domain Blocklists

Operator-managed domain sources match the authority from `Origin`, or `Referer` if
`Origin` is absent, plus submitted email domains and URL-valued request fields.
They do not match the request `Host` header and do not use reverse DNS. Domains are
trimmed, lowercased, converted to ASCII IDNA form, and stripped of a trailing
dot, port, and URL userinfo; IP literals are ignored by domain lists. Exact
entries match only themselves. A `*.example.com` entry matches subdomains at
label boundaries but not the apex, and wildcards over public suffixes are
invalid. A match is rejected with `403` before the request handler runs.

## Security Reporting

- Researchers read `/.well-known/security.txt` for the contact address, policy link and PGP key.
- `/server/contact?security_id=...` opens the contact form pre-filled as a security report; the submitter receives a tracking id and can follow progress at `/server/security/report/{tracking_id}`.
- Each accepted security report sends exactly one best-effort maintainer notification and may send one researcher acknowledgment. The acknowledgment contains only the tracking ID and private status URL, uses the configured server sender, and is never retried. SMTP disabled or delivery failure does not invalidate the report.
- Contact fields are length-checked after trimming by Unicode character count. Standard name/email/subject/message limits are 100/254/200/5000. Security reports cap GPG input at 16384 characters (2048 for an HTTPS URL), component/free text at 255, endpoint at 2048, summary at 200, steps at 10000, impact/suggested fix at 5000, and credit handle at 100. A handle is required only for the handle credit choice and is stored only for that choice.
- `/server/security` explains the process in plain language and `/server/security/policy` states the disclosure policy.
- The operator manages reports with `cairnbin --maintenance security list [--status STATUS]`, `show TRACKING_ID`, `export TRACKING_ID [--output FILE]`, and `update TRACKING_ID [--status STATUS] [--comment TEXT] [--disclosure-date YYYY-MM-DD] [--severity LEVEL] [--cve CVE-ID]`. These commands require root or the operator token. List and show expose metadata only; export writes encrypted content to a new mode-0600 file and does not overwrite existing files. Updates advance status monotonically and send a content-free status or CVE notice when SMTP and the encrypted researcher contact are available. Notices are PGP-encrypted to the researcher's supplied key; invalid keys prevent delivery rather than downgrading the message to plaintext.
- Closed reports (`disclosed` or `wont_fix`) are removed after `security.reports.retention_days` (365 days by default); open reports are never purged. The daily `security_cleanup` task runs at 03:30 and also removes a rotated PGP private key after its 30-day in-flight grace period.
- PGP key metadata lives in the `security_pgp_key_metadata` database row; key material remains in `{config_dir}/security/`. If the public key file exists without metadata, startup adopts its fingerprint and lifetime before recovering any staged rotation. PGP key rotation re-encrypts retained PGP-protected report bodies and stores the new fingerprint commit marker in one database transaction. Key files are staged before that transaction; startup recovery completes a committed file swap or discards uncommitted staging before reports are accepted. If any report cannot be decrypted and re-encrypted, rotation aborts and the old key remains active. A second rotation replaces the prior `.old` key and restarts its 30-day grace period.
- The public key is submitted to each configured `web.security.keyservers` endpoint on generation and rotation, and can also be published with `--maintenance pgp publish`. Transient network, rate-limit, and server errors are saved in `security/keyservers.state` and retried by the `keyserver_retry` task, up to eight attempts with exponential backoff capped at six hours; permanent 4xx responses are recorded as final. The state file is written with owner-only permissions so retries survive restarts.

## Audit Records

Audit events are written as append-only JSON Lines to the configured audit log and synced before a best-effort insert into the database `audit_log` mirror. Mirror rows retain the event ULID as `details.audit_id`; a failed insert creates an `audit.mirror_failed` audit entry and never replaces the file record. Each JSONL record includes an actor type, a top-level source when applicable, and a `prev` SHA-256 link to the prior line. Rotation stores the final line hash in the mode-0600 `audit.anchor`, so the chain continues when old files are pruned. Autonomous events use `actor.type: system` and omit actor IP; network events include the client IP. Configuration reload records include changed or rejected key names only and never include configuration values or credentials.

## Well-Known Namespace

Only these `/.well-known/*` entries are served: `security.txt`, `pgp-key.asc` (when enabled) and `llms.txt`. Every other path under `/.well-known/` returns `404`. WebFinger, OpenID Provider metadata, Android App Links, Apple app-site association and MTA-STS are not enabled.

## Tor Privacy

Requests whose `Host` matches the runtime onion hostname read from Tor's
HiddenServiceDir `hostname` file are
treated as Tor hidden-service traffic:

- All absolute URLs (base URL, `security.txt` links, pagination, API
  docs) use `http://{onion}` — the clearnet FQDN never appears
- `/.well-known/security.txt` serves a Tor variant: onion URLs only,
  `Contact: mailto:` uses `tor.contact_email` (omitted entirely when
  unset — never the clearnet email), and `Preferred-Languages` is
  omitted to reduce fingerprinting; on clearnet it is derived from the
  configured available languages with the default first, and omitted when
  only one language is available
- CORS headers answer with the onion origin; the clearnet or
  operator-configured origin is never emitted on Tor responses
- Contact, abuse, and security emails shown on Tor pages come from
  `tor.contact_email` only; when unset, no email is disclosed

## Secret Rotation

Two secrets can be rotated manually from the command line. There is no web UI or API route for this.

```bash
cairnbin --maintenance secret rotate installation_secret
cairnbin --maintenance secret rotate encryption_key
```

Both require root, or the operator token (`server.token`) when run as the service user, plus typing `rotate` to confirm. Restart the server afterwards.

- `installation_secret`: generates a new secret and re-wraps the PGP private key under it. The previous secret keeps validating in-flight `security_id` URLs for 7 days. Logged as `security.installation_secret_rotated`.
- `encryption_key`: generates a new AES-256-GCM key, then re-encrypts the stored copies of owner and linked tokens, AES-sealed security report bodies and researcher contact records, and the DNS-01 credentials. The previous key stays available for 30 days to decrypt anything not yet re-encrypted. Logged as `security.encryption_key_rotated`.

`cookie_signing_key` and `csrf_token_secret` rotate automatically and are rejected by this command.

## Reporting Vulnerabilities

See [SECURITY.md](https://github.com/apimgr/cairnbin/blob/main/.github/SECURITY.md) for the responsible disclosure process.
Do NOT file public issues for security vulnerabilities.
