## Project description

Cairnbin is a full-stack Go web application for creating and sharing text snippets anonymously. It supports selected compatible routes for pastebin.com, MicroBin, Lenpaste (fork: forkmgr/lcomrade-lenpaste), Stikked, Hastebin/haste-server, dpaste, the curl-upload family (0x0.st, sprunge.us, ix.io), and Termbin/fiche (raw TCP, enabled by default). Clients using the listed implemented routes work without modification; this project does not claim full API parity with those services. Users submit text or upload a file and receive a short shareable URL. No user accounts. Fully public. Deployed as a single self-contained static binary with local SQLite by default or one optional remote SQL database (libSQL/Turso, PostgreSQL, MySQL/MariaDB, or MSSQL). The companion CLI (`cairnbin-cli`) provides full API access from the terminal.

## Project variables

project_name: cairnbin
project_org: apimgr
# STABLE — set at creation, defaults to project_org; not changed by a rename
internal_org: apimgr
# STABLE — equals project_name on first install; reset only on an explicit org/repo rename or a fork's first setup
internal_name: cairnbin
app_name: Cairnbin
official_site: https://pste.us
maintainer_name: apimgr
maintainer_email: git-admin@casjaysdev.pro
repo: https://github.com/apimgr/cairnbin
license: MIT
binary: cairnbin
client_binary: cairnbin-cli
api_version: v1
owner_token: xxxxx
owner_token_legacy: xxxxx
tagline: Selected route compatibility for pastebin.com, MicroBin, Lenpaste, Stikked, Hastebin, dpaste, 0x0.st, sprunge.us, ix.io, and Termbin.

## Business logic

### Target users

- Developers and sysadmins sharing logs, diffs, config snippets, and stack traces
- Terminal and script users who pipe output straight from a shell (`curl`, `nc`, `cairnbin-cli`)
- Operators who need selected pastebin.com / hastebin / dpaste / microbin / lenpaste / stikked / termbin routes for existing scripts, CLIs, and bots
- Self-hosters wanting a single-binary, account-free paste service they can run on their own hardware, optionally reachable over Tor or I2P
- Privacy-conscious users who want anonymous, expiring, or burn-after-read snippets with no registration

### Product scope & non-goals

**In scope:**
- Anonymous paste creation via web form, JSON API, raw body (curl pipe), or multipart file upload
- Correctly identify common image, text, Markdown, archive, and office document uploads, including DOC and DOCX files
- Preview safe raster images and Markdown; display readable text and syntax-highlighted source, and provide original document and unsupported-file downloads
- Show users a useful detected format label (such as PNG image, Markdown, DOCX document, or PDF document) instead of misclassifying supported uploads as generic text or binary
- Server-side syntax highlighting — rendered on the server, no client-side JS library required
- Language auto-detection from file extension on upload; manual selection otherwise
- Expiry options: `1h`, `1d`, `1w`, `1m`, `3m`, `6m`, `1y`, `18m`, `2y`, `never` (default), or a custom duration in seconds
- Burn after N reads: paste is permanently deleted once its view count reaches a user-set threshold (1–9999); `0` = disabled
- Visibility: public (listed in recent pastes) or unlisted (URL-only, not listed)
- Owner token: an `own_`-prefixed cryptographically random token issued on first resource creation or explicit request and returned as `owner_token`; reusable across pastes created by the same caller; stored as a SHA-256 hash with an encrypted recoverable copy; required to delete the paste before natural expiry and viewable, masked by default, in `/server/preferences/tokens`
- Token reuse: callers may supply an existing owner token on paste creation to link the new paste to that token; the web UI reuses the primary token from the `cairnbin_owner_token_karmassz` HttpOnly cookie and offers manual token entry when restoring access; raw tokens are never stored in JavaScript-readable browser storage
- Raw paste view, file download, iframe-embeddable view with copy-ready HTML and Markdown embed snippets offered on the paste view page, and a QR code available as both a page and a PNG image
- View count tracking; automatic background cleanup of expired and burned pastes
- Full web frontend (server-side Go templates, dark/light/auto theme, installable PWA with offline recovery at the root or under a mounted base path, mobile-first)
- Static info pages: about, help, health check, privacy, data protection officer contact, terms
- CLI client (`cairnbin-cli`) — full API access from the terminal
- OpenAPI/Swagger docs
- GraphQL read-only query interface (create and delete are REST-only)
- MCP (Model Context Protocol) endpoint so AI clients can use the paste API as tools: Streamable HTTP JSON-RPC at `/api/v1/server/mcp` (aliases `/api/mcp`, `/mcp`), always enabled with no configuration toggle; every request requires an API Bearer token (no MCP-specific token); tools are generated from the API routes (create/get/list/delete paste, health, version); list pastes defaults to public and supports `scope=owned` with a valid owner or linked Bearer token to retrieve that owner's non-expired public and unlisted pastes; owner-token issuance is only available through the REST API or web token page and is never a tool; token management is never exposed as a tool
- Selected compatible routes for pastebin.com, MicroBin, Lenpaste, Stikked, Hastebin/haste-server, dpaste, the curl-upload family (0x0.st, sprunge.us, ix.io), and Termbin/fiche (raw TCP listener, enabled by default; disable via `server.termbin.enabled: false`) — implemented create/delete routes use their protocol delete token separately from the owner-token system
- Two-tier operator token: the server operator token allows deleting any paste unconditionally and is stored in `secrets.yml`
- i18n: 8 supported locales (en, es, fr, de, it, zh, ar, ja); automatic language selection via `Accept-Language` header; RTL layout for Arabic (`dir="rtl"` on `<html>`); fallback to English when locale unknown
- Tor hidden service: auto-enabled when the `tor` binary is present; the site is reachable at a persistent v3 `.onion` address; non-fatal when Tor is absent — see PART 31.1 for HOW
- I2P eepsite: enabled by the computed default in application containers and disabled elsewhere; the canonical setting is `i2p.enabled`, with `I2P_ENABLED` used only to seed it on first run. When active and a provider is available the site is reachable at a persistent `.b32.i2p` address; provider failure never stops clearnet — see PART 31.2 for HOW
- GeoIP: always-on local ASN, country, and city classification with optional request-country and operator-authored content restrictions; missing data fails open — see PART 19 for HOW
- Internal metrics: Prometheus exposition (`cairnbin_` namespace), Grafana dashboard JSON, and read-only Loki delivery status; bearer-token protected and never exposed publicly — see PART 20 for HOW
- Built-in task scheduler (no external cron): the PART 18 mandated task set plus a project-specific `expire-pastes` task that removes expired and burned pastes
- Backup and restore: encrypted when a backup password is set, integrity-verified before any restore, scheduled hourly and daily, CLI-triggerable — see PART 21 for HOW
- Self-update: checks GitHub Releases for new versions, verifies checksums, applies updates through the privileged staging flow, and rolls back an update that does not pass startup readiness — see PART 22 for HOW
- Service lifecycle management: `--install`/`--uninstall` (requires root privilege; uninstall prompts interactive `[y/N]` confirmation before data purge); `--start`/`--stop`/`--restart`/`--reload`/`--disable`/`--enable`; systemd unit (Linux), launchd plist (macOS), SCM service (Windows)
- Rate limiting: per-endpoint, IP-based, configurable; proxy-aware (`X-Forwarded-For`, `CF-Connecting-IP`, `True-Client-IP`)
- IP/CIDR/domain/country blocklists: operator-managed IP and domain sources are loaded from configured HTTPS sources and refreshed by `blocklist_update`. Domain checks use submitted Origin/Referer, email domains and URL fields, never request Host or reverse DNS
- Email notifications: SMTP; 17 built-in template types (`backup_complete`, `backup_failed`, `contact`, `database_error`, `disk_low`, `scheduler_error`, `security_alert`, `security_report_ack`, `security_report_status`, `server_started`, `server_stopped`, `ssl_expiring`, `ssl_renewal_failed`, `ssl_renewed`, `test`, `update_available`, `update_installed`); silently disabled when unconfigured; startup and shutdown messages are opt-in
- Security report system: `/server/security` report submission flow with optional PGP-encrypted reports and researcher credit by real name, handle, anonymity or no credit; operators triage reports through authenticated maintenance commands, and researcher status/CVE notices are encrypted to a supplied researcher key; `security.txt` (RFC 9116) at `/.well-known/security.txt`, and operator PGP key at `/.well-known/pgp-key.asc`. Public security pages show only the configured security contact and never fall back to the private admin address; internal report delivery may use the admin address. When keyserver publishing is enabled, failed transient submissions are persisted and retried up to eight times with exponential backoff, while permanent 4xx responses are final
- Cookie consent and CCPA opt-out: consent banner (works without JavaScript) plus a do-not-sell opt-out submission; guest UI preferences are stored in browser cookies while consent and CCPA state are server-owned; owner-scoped default visibility is persisted with the anonymous owner identity and is available only when that identity is restored by its primary owner token; consent changes are recorded in the compliance audit log, and behavioral analytics run only when configured
- App-specific guest preferences (AI.md "Client-Side Preferences"): the `/pastes` recents list's sort column, sort direction, and page size are remembered across visits via `cairnbin_pref_sort` (`date`\|`name`\|`views`, default `date`), `cairnbin_pref_order` (`asc`\|`desc`, default `desc`), and `cairnbin_pref_per_page` (`20`\|`50`\|`100`\|`250`, default `20`) cookies — set whenever the visitor changes a filter-bar control, read as the default on the next visit when no explicit query param is given, editable on `/server/preferences`, and included in preference export/import like every other `cairnbin_pref_*` key
- Owner-scoped paste visibility default: `public` for a new owner; the owner can change it on `/server/preferences` while authenticated by the primary owner token. A successful native paste creation saves that paste's selected visibility as the owner's next default; when a native create request omits visibility, the saved owner default is used. The setting is shared by the primary and linked tokens, survives primary-token rotation and identity restore, is deleted when the owner is revoked, and is not part of guest preference export/import. Reset on `/server/preferences` restores the current owner's default to `public` without revoking the token or deleting pastes. A tokenless first create uses the submitted visibility or `public` and stores that result for its newly issued owner. Compatibility create routes keep their protocol-defined behavior
- URL shortening: `is_link` is auto-detected from content, never a client-settable flag — a paste becomes a link when its entire (trimmed) content is exactly one absolute `http://`/`https://` URL and nothing else (no extra whitespace, no additional lines, no surrounding text); no checkbox, form field, JSON field, or header controls it; auto-generated short ID only (no vanity or custom slugs); visiting the short link, from the web or the API, redirects to the target — the target is never fetched or validated server-side beyond scheme and format, so there is no SSRF exposure; if no title is supplied, a link paste's title defaults to the target URL itself rather than the generic "Untitled" fallback; the raw, download, and paste-detail views never redirect regardless of `is_link` — they always render or return the literal stored content, so the target URL stays retrievable as text and viewable as a normal paste; link pastes share the paste record, expiry, burn-after, visibility, owner-token deletion, and view-count tracking unchanged; language and syntax highlighting do not apply to links

**Non-goals:**
- No user accounts, registration, or login of any kind
- No admin web panel — server configured through `server.yml` and its YAML drop-ins; no runtime configuration API. Scheduler status and manual task control use the server binary's `--maintenance scheduler` commands.
- No paste editing after creation — pastes are immutable
- No password-protected pastes (microbin per-paste encryption not implemented)
- No paid tiers, no rate-limited access tiers, no feature gating
- No cluster mode, no horizontal scaling, no node election — single instance only

### Features

- **Anonymous paste creation** — web form, JSON API, raw body (curl pipe), or multipart file upload; no account required
- **File format handling** — identify common images, text, Markdown, archives, and office documents including DOC/DOCX; preview raster images and sanitized Markdown; keep other uploaded documents available for download with clear format labels
- **Server-side syntax highlighting** — language auto-detected from file extension or manually selected
- **Expiry options** — `1h`, `1d`, `1w`, `1m`, `3m`, `6m`, `1y`, `18m`, `2y`, `never` (default), or a custom duration in seconds
- **Burn after N reads** — paste is permanently deleted once its view count reaches a user-set threshold (1–9999)
- **Visibility control** — public (listed in recent pastes) or unlisted (URL-only)
- **Owner-scoped visibility default** — set the default in `/server/preferences`; each successful native create saves its effective visibility for the owner identity, shared by its primary and linked tokens
- **Owner token deletion** — a `own_`-prefixed token returned at creation; reusable across pastes by the same caller; required to delete a paste before natural expiry and viewable, masked by default, in token management
- **URL shortening** — a paste whose entire content is exactly one `http`/`https` URL auto-becomes a redirecting short link; the raw and download views always return the literal stored URL text instead of redirecting
- **Raw view, file download, and embeds** — raw content view, download-as-file, an iframe-embeddable view with copy-ready HTML/Markdown snippets, and a QR code page plus PNG image for every paste
- **View count tracking** with automatic background cleanup of expired and burned pastes
- **Full web frontend** — server-rendered Go templates, dark/light/auto theme, installable PWA with offline recovery at the root or under a mounted base path, mobile-first, fully usable without JavaScript
- **CLI client** (`cairnbin-cli`) — full API access from the terminal; first-run interactive setup detects GUI or terminal mode, tests the server and optional API token, and can save the connection or set it as the default; GUI setup can enable login autostart on Linux, macOS, and Windows
- **OpenAPI/Swagger docs**, a **read-only GraphQL query interface** (create/delete remain REST-only), and published product documentation linked from the site footer
- **Public discovery** — `/sitemap.xml` lists anonymous pages allowed by robots rules; Atom `/feed.xml` and RSS `/rss.xml` list recent public pastes
- **Machine token check** — `GET /api/{api_version}/server/auth/check` identifies an operator or owner Bearer token without updating activity or returning the credential
- **Selected compatibility routes** for pastebin.com, MicroBin, Lenpaste, Stikked, Hastebin/haste-server, dpaste, the curl-upload family (0x0.st, sprunge.us, ix.io), and Termbin/fiche (raw TCP, enabled by default) — see Compat targets below; this is not full API parity
- **i18n** — 8 locales (en, es, fr, de, it, zh, ar, ja), automatic selection via `Accept-Language`, RTL layout for Arabic, fallback to English
- **Tor hidden service** — auto-enabled when the `tor` binary is present; persistent v3 `.onion` address via torrc `HiddenServiceDir`
- **I2P eepsite** — computed container default with explicit configuration override; persistent `.b32.i2p` address via dedicated i2pd process or SAM bridge
- **Always-on GeoIP classification** — local ASN, country, and city data; optional country and Tor request denial; missing or failed data does not deny requests
- **Internal metrics** — Prometheus exposition, Grafana dashboard JSON, and read-only Loki delivery status; bearer-token protected and never exposed publicly (see PART 20)
- **Built-in task scheduler** — no external cron; expiry/burn cleanup, backups, SSL renewal, GeoIP/blocklist/CVE updates, health checks
- **Encrypted backup and restore** — AES-256-GCM + Argon2id, manifest-verified before extraction
- **Self-update** — checksum-verified updates from GitHub Releases, with privileged staging and startup-readiness rollback
- **Service lifecycle management** — install/uninstall/start/stop/restart across systemd, launchd, and Windows SCM

### Homepage

- Title: `Paste Sharing`
- Description: `Share code snippets, text, and files instantly. Syntax highlighting, expiration options, and powerful API for automation.`
- Action `create` — label `Create Paste`, URL `/create`, primary
- Action `recent` — label `Recent Pastes`, URL `/recent`
- Sections: none

Action, section, and item IDs are stable lowercase slugs. English strings are source values; every shipped locale resolves them through the corresponding `homepage.*` translation keys. The homepage contains no feature or benefits list; product capabilities are described on `/server/about`.

### Compat targets

The server implements the explicitly listed compatible routes below. This is a selected route subset, not full API parity; routes outside the inventory are not implemented and use Cairnbin's normal not-found response:

| Target | Guarantee |
|--------|-----------|
| **pastebin.com public API** | Paste creation, retrieval, and login-stub endpoints match the pastebin.com wire protocol (URL paths, request fields, response fields, HTTP status codes, content types) |
| **lenpaste** (protocol reference: `forkmgr/lcomrade-lenpaste`) | `POST /` on the Lenpaste target Host accepts its form fields (`title`, `body`, `syntax`, `expiration`, `oneUse`, `lineEnd`, `author`, `authorEmail`, `authorURL`) and redirects 302 to `/{id}`; `POST /api/v1/new` accepts the same content and metadata fields and returns `id`, `createTime`, and `deleteTime`; `GET /api/v1/get?id=` returns the paste record and supports `openOneUse=true`; `GET /api/v1/getServerInfo` returns server metadata. The target's `GET /api/v1/` JSON not-found response is shadowed by AI.md's fixed trailing-slash normalization for the canonical API root. |
| **microbin** | `POST /api/v1/pasta` (form-urlencoded, multipart, or JSON with `content`/`title`/`visibility`/`expiry`/`burn_after`) creates a paste — e.g. `curl -d "content=Hello" {base}/api/v1/pasta`; `GET /api/v1/pasta` lists, `GET /api/v1/pasta/{id}` retrieves, `DELETE /api/v1/pasta/{id}` deletes; text for plain clients, JSON when `Accept: application/json` |
| **stikked** | `POST /api/create` (form-urlencoded `text`/`title`/`name`/`lang`/`expire`/`private`; `apikey` accepted and ignored) returns the view URL `{base}/view/{id}` or `Error: <msg>` with a trailing newline and `application/json; charset=utf-8`; `GET /view/raw/{id}` returns raw content; `GET /view/{id}` uses Cairnbin's normal negotiated paste page, including its link-paste redirect; `GET /api/paste/{id}` is unsupported and uses Cairnbin's normal API not-found response because Stikked returns a deployment-dependent record with rendered syntax output, reply metadata, and configuration-derived URL fields that are not represented by the shared paste model. The pinned sources are [`Api.php`](https://github.com/claudehohl/Stikked/blob/6d2313d3a26269e4d49084bbd038855bd74a2309/htdocs/application/controllers/Api.php), [`Pastes.php`](https://github.com/claudehohl/Stikked/blob/6d2313d3a26269e4d49084bbd038855bd74a2309/htdocs/application/models/Pastes.php), and [`view/api.php`](https://github.com/claudehohl/Stikked/blob/6d2313d3a26269e4d49084bbd038855bd74a2309/htdocs/themes/default/views/view/api.php). |
| **hastebin / haste-server** | `POST /documents` accepts a raw request body or multipart `data` field and returns `{"key":"<id>"}`; empty documents are accepted; the default key length is 10 and the default maximum is 400,000 characters. `GET /documents/{key}` returns `{"data":"...","key":"..."}` (404 `{"message":"Document not found."}`); `GET /raw/{key}` shares the raw-content compatibility route; see the collision table for target-specific error-shape limits |
| **dpaste** | Current documented API: `POST /api/v2/` creates a paste and returns HTTP 201, `Location`, and the item URL body; `GET /api/item_detail/{id}` returns public metadata. User-item listing and authenticated deletion routes are listed as unsupported because Cairnbin has no user accounts. |
| **curl-upload family** (0x0.st, sprunge.us, ix.io) | `POST /` dispatches by field: multipart `file` (0x0.st, returns an `X-Token` header), form `sprunge` (sprunge.us), or form `f:1` (ix.io); each returns a bare raw-content URL `{base}/raw/{id}` followed by a newline. Absent any of these fields, the request falls through to the native paste-create handler |
| **termbin / fiche** (raw-TCP) | Plain-TCP listener (enabled by default; disable via `server.termbin.enabled: false`, default port `9999`): client connects, streams content, half-closes the write side; server stores the paste and responds with `{base}/{id}\n`, then closes. Max payload `server.termbin.max_size` (default 32768 bytes); idle/read timeout `server.termbin.timeout` (default `5s`). Wire-compatible with the `termbin.com` netcat workflow (`echo text \| nc host 9999`) and the fiche server protocol |

Compatibility is wire-level only: URL paths, request/response field names, HTTP status codes, and content types must match. Internal implementation details (storage, ID format, auth mechanism, delete convention) do not need to match. Compat-created pastes use each target's own deletion convention — not the native owner token system — and the two systems must never be mixed.

#### Compatibility route collisions

Compatibility target Host labels are selected only from the trusted effective Host and never from `Accept` or `User-Agent`. Use `pb`/`cairnbin` for Pastebin, `lp`/`lenpaste` for Lenpaste, `sk`/`stikked` for Stikked, `hb`/`hastebin` for Haste, `dp`/`dpaste` for dpaste, and `mb`/`microbin` for MicroBin. The shared curl-upload root POST aliases are `tb`/`termbin`, `ix`, `sprunge`, and `0x0`/`st`.

The root `POST /` selectors are exact: Lenpaste is selected by its `lp`/`lenpaste` Host label; curl-upload form requests use the documented multipart `file`, `sprunge`, or `f:1` field; a fieldless raw body uses only the documented curl-upload Host labels. No target is selected from `Accept` or `User-Agent`. MicroBin `POST /upload` is selected by that exact method and path and accepts the target multipart upload form.

| Target route | Owner | Resolution | New path |
|--------------|-------|------------|----------|
| Lenpaste `GET /api/v1/` | AI.md-fixed API-root trailing-slash route | The fixed route returns its canonical `301` redirect to `/api/v1`; Lenpaste's JSON not-found response is unsupported here. | None |
| `GET /raw/{id}` | Host-selected compatibility handler | Haste and MicroBin retain their distinct target not-found responses; other compatibility hosts use Cairnbin's native raw handler and canonical not-found response. The native paste view raw action and copied URL append a recognized title suffix only when it matches the stored media type. The native route accepts common text/source suffixes (`.md`, `.markdown`, `.txt`, `.text`, `.html`, `.htm`, `.php`, `.js`, `.mjs`, `.cjs`, `.css`, `.scss`, `.sass`, `.json`, `.xml`, `.yaml`, `.yml`, `.toml`, `.ini`, `.conf`, `.env`, `.sql`, `.py`, `.go`, `.rs`, `.java`, `.c`, `.h`, `.cpp`, `.hpp`, `.cs`, `.rb`, `.sh`, `.bash`, `.zsh`, `.lua`, `.r`, `.swift`, `.kt`, `.dart`, `.ex`, `.exs`, `.erl`, `.hs`, `.clj`, `.scala`, `.pl`, `.diff`, `.patch`), common raster image suffixes (`.png`, `.jpg`, `.jpeg`, `.gif`, `.webp`, `.avif`, `.bmp`, `.ico`), `.svg`, and generic binary suffixes (`.bin`, `.dat`) only when each suffix matches the stored media type. Text and source suffixes return `text/plain; charset=utf-8`; `.json` returns `application/json; charset=utf-8`; raster image suffixes return their matching image media type and display inline. User-controlled HTML, JavaScript, SVG, XML and other active MIME types use `Content-Disposition: attachment`, including when a safe text extension selects `text/plain; charset=utf-8`; this prevents browser execution while preserving a readable downloaded source. `.bin` and `.dat` identify `application/octet-stream` and download as attachments. Every response includes `X-Content-Type-Options: nosniff`. Raw URLs without an extension normalize text and active content to `text/plain; charset=utf-8`, and active types remain attachments; supported images remain inline, while `application/octet-stream` and unknown binary types download as attachments. The target is selected from the effective Host, never from `Accept` or `User-Agent`. | None |

### MicroBin route compatibility inventory

This inventory is based on MicroBin [`src/main.rs`](https://github.com/szabodanika/microbin/blob/5268924116f87139dc83459893457d8f02ad1149/src/main.rs), endpoint declarations under [`src/endpoints/`](https://github.com/szabodanika/microbin/tree/5268924116f87139dc83459893457d8f02ad1149/src/endpoints), the upload handler in [`src/endpoints/create.rs`](https://github.com/szabodanika/microbin/blob/5268924116f87139dc83459893457d8f02ad1149/src/endpoints/create.rs), the removal handler in [`src/endpoints/remove.rs`](https://github.com/szabodanika/microbin/blob/5268924116f87139dc83459893457d8f02ad1149/src/endpoints/remove.rs), and the create-page contract in [`templates/index.html`](https://github.com/szabodanika/microbin/blob/5268924116f87139dc83459893457d8f02ad1149/templates/index.html) at commit `5268924116f87139dc83459893457d8f02ad1149`. `Frontend` means the path uses Cairnbin's normal smart frontend behavior and is not a protocol adapter. Implemented program routes use the target wire contract; not-supported routes use Cairnbin's normal not-found response.

| Method | Path | Status | Reason or mapped behavior |
|--------|------|--------|--------------------------|
| POST | `/api/v1/pasta` | Implemented | Fixed MicroBin compatibility path; uses the shared paste service and compatibility delete token. |
| GET | `/api/v1/pasta` | Implemented | Fixed MicroBin compatibility path; returns the target's list representation. |
| GET | `/api/v1/pasta/{id}` | Implemented | Fixed MicroBin compatibility path; retrieves through the shared paste service. |
| DELETE | `/api/v1/pasta/{id}` | Implemented | Fixed MicroBin compatibility path; verifies the compatibility delete token. |
| GET | `/` | Frontend | Renders Cairnbin's homepage with normal smart content negotiation. |
| GET | `/{status}` | Frontend | Uses Cairnbin's normal root paste-page behavior; an unknown paste ID receives the regular not-found page. MicroBin's HTML create page is not a protocol adapter. |
| GET | `/admin` | Frontend | No Cairnbin admin page exists; normal frontend not-found behavior applies. |
| POST | `/admin` | Frontend | No Cairnbin admin action exists; normal frontend not-found behavior applies. |
| GET | `/archive/{id}` | Frontend | No Cairnbin archive-detail page exists; normal frontend not-found behavior applies. |
| GET | `/auth_admin` | Frontend | No Cairnbin admin-auth page exists; normal frontend not-found behavior applies. |
| GET | `/auth_admin/{status}` | Frontend | No Cairnbin admin-auth page exists; normal frontend not-found behavior applies. |
| GET | `/auth/{id}` | Frontend | No Cairnbin paste-password page exists; normal frontend not-found behavior applies. |
| GET | `/auth/{id}/{status}` | Frontend | No Cairnbin paste-password page exists; normal frontend not-found behavior applies. |
| GET | `/auth_edit_private/{id}` | Frontend | No Cairnbin private-edit page exists; normal frontend not-found behavior applies. |
| GET | `/auth_edit_private/{id}/{status}` | Frontend | No Cairnbin private-edit page exists; normal frontend not-found behavior applies. |
| GET | `/auth_file/{id}` | Frontend | No Cairnbin password-protected file page exists; normal frontend not-found behavior applies. |
| GET | `/auth_file/{id}/{status}` | Frontend | No Cairnbin password-protected file page exists; normal frontend not-found behavior applies. |
| GET | `/auth_raw/{id}` | Frontend | No Cairnbin password-protected raw page exists; normal frontend not-found behavior applies. |
| GET | `/auth_raw/{id}/{status}` | Frontend | No Cairnbin password-protected raw page exists; normal frontend not-found behavior applies. |
| GET | `/auth_remove_private/{id}` | Frontend | No Cairnbin password-protected deletion page exists; normal frontend not-found behavior applies. |
| GET | `/auth_remove_private/{id}/{status}` | Frontend | No Cairnbin password-protected deletion page exists; normal frontend not-found behavior applies. |
| GET | `/edit/{id}` | Frontend | No Cairnbin edit page exists; normal frontend not-found behavior applies. |
| GET | `/edit/{id}/{status}` | Frontend | No Cairnbin edit page exists; normal frontend not-found behavior applies. |
| POST | `/edit/{id}` | Frontend | No Cairnbin edit action exists; normal frontend not-found behavior applies. |
| POST | `/edit_private/{id}` | Frontend | No Cairnbin private-edit action exists; normal frontend not-found behavior applies. |
| POST | `/submit_edit_private/{id}` | Frontend | No Cairnbin private-edit action exists; normal frontend not-found behavior applies. |
| GET | `/recent` | Frontend | Uses Cairnbin's shared recent-paste page and smart content negotiation. |
| GET | `/list` | Frontend | Uses Cairnbin's shared recent-paste page and smart content negotiation. |
| GET | `/file/{id}` | Frontend | Uses Cairnbin's normal smart frontend download behavior. |
| GET | `/p/{id}` | Frontend | Uses Cairnbin's normal paste view and smart content negotiation. |
| POST | `/p/{id}` | Frontend | No Cairnbin password-auth action exists; normal frontend not-found behavior applies. |
| GET | `/qr/{id}` | Frontend | Uses Cairnbin's shared QR page and smart content negotiation. |
| GET | `/qr/{id}/image` | Frontend | Returns Cairnbin's shared QR image response. |
| GET | `/raw/{id}` | Implemented | Returns raw text with MicroBin's `text/plain; charset=utf-8` success header and its pinned 404 HTML body and status for missing content. |
| POST | `/raw/{id}` | Not supported | Password-protected raw access is not implemented. |
| GET | `/u/{id}` | Frontend | Uses Cairnbin's normal smart frontend URL-paste redirect behavior. |
| GET | `/url/{id}` | Frontend | Uses Cairnbin's normal smart frontend URL-paste redirect behavior. |
| GET | `/upload/{id}` | Frontend | Uses Cairnbin's normal negotiated paste page. |
| POST | `/upload/{id}` | Not supported | Password-protected paste retrieval is not implemented. |
| POST | `/secure_file/{id}` | Not supported | Password-protected file access is not implemented. |
| GET | `/remove/{id}` | Frontend | Renders Cairnbin's owner-token deletion confirmation page; GET does not mutate state. |
| POST | `/upload` | Implemented | Exact method/path selector for the target multipart upload form; creates through the shared service and returns HTTP 302 to `/upload/{id}`. Browser requests use normal frontend behavior. |

### Other compatibility route inventories

These rows enumerate the documented HTTP route surface for each declared target.

#### Pastebin.com

Target documentation: [Pastebin API documentation](https://pastebin.com/doc_api).

| Method | Path | Status | Reason or mapped behavior |
|--------|------|--------|--------------------------|
| GET | `/{key}` | Frontend | Uses Cairnbin's normal root paste-page behavior and smart content negotiation. |
| GET | `/raw/{key}` | Implemented | Returns raw content through the declared program compatibility route. |
| GET | `/archive` | Frontend | Uses the shared recent-paste page and smart content negotiation. |
| GET | `/trends` | Frontend | Uses the shared recent-paste page and smart content negotiation. |
| POST | `/api/api_post.php` | Implemented | Supports the documented create, list, delete, and user-details options. |
| GET | `/api/api_raw.php` | Implemented | Returns raw content or the Pastebin protocol error. |
| POST | `/api/api_login.php` | Implemented | Returns the documented anonymous login stub. |

#### Lenpaste

Target source: [forkmgr/lcomrade-lenpaste at `e68a86b06b8b4a6e63a392335939cce5cf6236ec`](https://github.com/forkmgr/lcomrade-lenpaste/tree/e68a86b06b8b4a6e63a392335939cce5cf6236ec).

| Method | Path | Status | Reason or mapped behavior |
|--------|------|--------|--------------------------|
| POST | `/` | Implemented | On the Lenpaste target Host, accepts `title`, `body`, `syntax`, `expiration`, `oneUse`, `lineEnd`, `author`, `authorEmail`, and `authorURL`; creates through the shared paste service and redirects 302 to `/{id}`. |
| GET | `/{id}` | Frontend | Uses Cairnbin's normal root paste-page behavior and smart content negotiation. |
| GET | `/raw/{id}` | Implemented | Returns raw content; see collision table for shared target-route limitations. |
| GET | `/dl/{id}` | Implemented | Uses the shared download route. |
| GET | `/emb/{id}` | Frontend | Uses Cairnbin's shared embed page and normal frontend behavior. |
| POST | `/api/v1/new` | Implemented | Accepts `title`, `body`, `syntax`, `expiration`, `oneUse`, `lineEnd`, `author`, `authorEmail`, and `authorURL`; persists shared-paste data and returns the target's `id`, `createTime`, and `deleteTime` fields. |
| GET | `/api/v1/get` | Implemented | Retrieves the paste in the Lenpaste storage-record JSON shape. |
| GET | `/api/v1/getServerInfo` | Implemented | Returns the lenpaste server-info shape. |
| GET | `/api/v1/` | Not supported | Shadowed by AI.md's fixed trailing-slash normalization for the canonical API root, so Lenpaste's JSON 404 response cannot be returned. |

#### Stikked

Target source: [Stikked at `6d2313d3a26269e4d49084bbd038855bd74a2309`](https://github.com/claudehohl/Stikked/tree/6d2313d3a26269e4d49084bbd038855bd74a2309).

| Method | Path | Status | Reason or mapped behavior |
|--------|------|--------|--------------------------|
| POST | `/api/create` | Implemented | Creates a paste and returns its view URL. |
| GET | `/api/paste/{id}` | Not supported | Stikked returns deployment-specific record fields, syntax-rendered content and reply metadata absent from the shared paste model; Cairnbin returns its normal API not-found response. |
| GET | `/view/raw/{id}` | Implemented | Returns raw paste content. |
| GET | `/view/{id}` | Frontend | Uses Cairnbin's normal paste view and link redirect behavior. |

#### Hastebin / haste-server

Target source: [haste-server npm package `0.2.1`](https://registry.npmjs.org/haste-server/0.2.1), whose repository metadata points to [jirutka/haste-server at `24856669317db088a150d2a227fc717262753d9e`](https://github.com/jirutka/haste-server/tree/24856669317db088a150d2a227fc717262753d9e), a fork of the original `seejohnrun/haste-server` repository. The route and response fixtures are taken from its pinned `server.js` and `lib/document_handler.js`.

| Method | Path | Status | Reason or mapped behavior |
|--------|------|--------|--------------------------|
| POST | `/documents` | Implemented | Creates a paste from a raw body or multipart `data` field and returns its 10-character key. |
| GET | `/documents/{key}` | Implemented | Returns the documented key and content fields. |
| HEAD | `/documents/{key}` | Implemented | Returns the Haste-compatible document headers without a response body. |
| GET | `/raw/{key}` | Implemented | Returns raw content; see collision table for shared target-route limitations. |

#### dpaste

Target documentation, checked 2026-12-13: [dpaste API v2](https://dpaste.com/api/v2/). The official docs now describe the current API below; old form-format aliases are not part of the documented surface.

| Method | Path | Status | Reason or mapped behavior |
|--------|------|--------|--------------------------|
| POST | `/api/v2/` | Implemented | Creates from `content`, with optional `syntax`, `title`, and `expiry_days`; returns HTTP 201, `Location`, and the created item URL body. |
| DELETE | `/api/delete/{ITEM_ID}` | Not supported | Requires dpaste account authentication and ownership; Cairnbin has no user-account backend, so the route uses Cairnbin's normal API not-found response. |
| GET | `/api/item_detail/{ITEM_ID}` | Implemented | Returns the documented keyed JSON metadata object for an accessible public paste. |
| GET | `/api/user_items/{USER_ID}` | Not supported | Requires dpaste user accounts and owner-specific item collections; Cairnbin has no user-account backend, so the route uses Cairnbin's normal API not-found response. |
| GET | `/api/user_items_detail/{USER_ID}` | Not supported | Requires dpaste user accounts and owner-specific item collections; Cairnbin has no user-account backend, so the route uses Cairnbin's normal API not-found response. |

#### Curl-upload services

Each service has its own host and request format; the shared path is dispatched by host or distinguishing form field. Sources: [0x0.st](https://0x0.st/), [sprunge.us](https://sprunge.us/), and [ix.io](https://ix.io/).

| Target | Method | Path | Status | Reason or mapped behavior |
|--------|--------|------|--------|--------------------------|
| 0x0.st | POST | `/` | Implemented | Multipart file upload; returns a raw URL and `X-Token`. |
| sprunge.us | POST | `/` | Implemented | Form-field upload; returns a raw URL. |
| ix.io | POST | `/` | Implemented | Form-field upload; returns a raw URL. |

#### Termbin / fiche

Targets: [Termbin](https://termbin.com/) and [fiche at `4bba916e0f4a54d98a3947df7e2d0714d92a8bab`](https://github.com/solusipse/fiche/tree/4bba916e0f4a54d98a3947df7e2d0714d92a8bab). This is a raw TCP protocol rather than an HTTP route, so it is documented separately from the method/path inventory above. The listener accepts a stream, stores it after the client half-closes, and returns the paste URL followed by a newline.

### Help Page Structure

`/server/help` presents the native REST API first (route table, envelope, Swagger/GraphiQL links, create/get/delete examples), then the web and curl workflows, then a dedicated **Compatibility** section. The Compatibility section documents every compat target (pastebin.com, microbin, lenpaste, stikked, hastebin, dpaste, the curl-upload family, termbin/fiche) with a copyable example and route table per target, and a table of the subdomain routing labels. API paths on the page use the configured `{api_version}`, never a hardcoded version.

### Compat Subdomain Routing

Any of the compat targets above can also be reached by putting a recognized short/long label as the leftmost DNS label of the request Host, in addition to their normal path-based routes — no `server.yml` config is involved; recognition is automatic and hardcoded. The trusted-peer FQDN resolution order (reverse-proxy headers only when the peer is trusted) applies exactly as it does elsewhere in the app.

| Label(s) | Target |
|----------|--------|
| `pb`, `pastebin` | pastebin.com |
| `lp`, `lenpaste` | lenpaste |
| `sk`, `stikked` | stikked |
| `hb`, `hastebin` | hastebin / haste-server |
| `dp`, `dpaste` | dpaste |
| `mb`, `microbin` | microbin |
| `tb`, `termbin` | termbin (HTTP alias of the raw-TCP protocol) |
| `ix` | ix.io |
| `sprunge` | sprunge.us |
| `0x0`, `st` | 0x0.st |

Two different enforcement mechanisms apply depending on the target, because the two target groups don't share routes the same way:

- **pastebin/lenpaste/stikked/hastebin/dpaste/microbin** each own a distinct, non-overlapping set of routes. On a matched subdomain, every other target's compat-owned routes are hidden behind a themed 404 so the subdomain "mirrors the app routes exactly" for that one target. Native app routes (and the matched target's own routes) are unaffected.
- **termbin/ix.io/sprunge.us/0x0.st** (the curl-upload family) all share a single route, `POST /`, dispatched by request field (multipart `file`, form `sprunge`, form `f:1`). These four are therefore never listed as route-owners and are never blocked from each other's subdomains. Instead, a matched subdomain's resolved target is threaded through the request context; when `POST /` arrives with none of the distinguishing fields present, the raw body is treated as that subdomain's content instead of falling through to native paste creation. This is what makes plain `curl --data-binary @- https://tb.{fqdn}/` (or `ix.`, `sprunge.`, `0x0.`, `st.`) work without a distinguishing field, mirroring the netcat/curl UX of the real services.

Every subdomain-forced compat create path continues to honor the operator-configured `paste.max_size`, bounded at the HTTP body layer exactly like every other create path, and requires no auth token — compat create is anonymous/tokenless exactly like the field-dispatched routes, never gated on `server.token`.

### Business rules

- Paste IDs are 8-character random alphanumeric strings generated from a cryptographic random source; there are no vanity or user-chosen IDs
- Owner tokens are `own_` + 32 random base62 characters; a SHA-256 hash and encrypted recoverable copy are stored; raw values are shown at creation and remain viewable, masked by default, in token management
- Maximum paste size is operator-configured (`paste.max_size`, default 10 MiB, `0` = unlimited) and enforced at the HTTP body layer on every create path, native and compat alike, before the body is read into memory
- Compat request bodies are additionally capped at 10 MiB regardless of `paste.max_size`, because raw-body compat protocols read the whole body into memory
- Expiry is chosen at creation from `1h`, `1d`, `1w`, `1m`, `3m`, `6m`, `1y`, `18m`, `2y`, `never` (default), or a custom duration in seconds; pastes are immutable after creation, so expiry cannot be changed later
- Burn-after-reads is an integer 1–9999, or `0` to disable; the paste is deleted permanently once its view count reaches the threshold
- Visibility is public (listed in public recent pastes) or unlisted (reachable by URL and listed only in the authenticated owner's recent pastes); there is no private visibility, because there are no accounts. Native owner creation starts with `public`; a successful create stores its selected visibility as that owner's default, later omitted visibility inherits that default, and the owner can change it on `/server/preferences` with the primary owner token. The preference is keyed to the anonymous owner identity (shared by its primary and linked tokens), survives primary rotation and restore, is deleted when the owner is revoked, and is not part of guest cookie preference sync. A tokenless first create uses the submitted visibility or `public` and initializes the new owner's default
- A paste is a link when, and only when, its entire trimmed content is exactly one absolute `http://` or `https://` URL and nothing else; this is auto-detected and is never a client-settable field
- Link targets are validated for scheme and format only and are never fetched server-side
- A paste with no supplied title falls back to `Untitled`, except a link paste, which falls back to its target URL
- Recent-paste listings are paginated with a maximum page size of 250 items; requested page sizes above 250 are silently capped, never rejected
- Recent-paste listings support `search` (matches paste ID, title, and content, case-insensitive substring), `type` (`text`, `image`, `audio`, `video`, or `file`), `sort` (`date` (default), `name`, `views`, or `id`), and `order` (`desc` (default) or `asc`) query parameters, on both the frontend `/recent` page and the JSON API; unrecognized `sort` values fall back to `date` rather than erroring. Anonymous recent listings and the JSON API default list contain public pastes; the browser `/recent` page also includes the authenticated owner's unlisted pastes, in the same sort, search, filter, and pagination result set. Unlisted pastes belonging to other owners are never returned
- Guests may save their recents-list settings as client-side cookies: `cairnbin_pref_sort` (`date` \| `name` \| `views`), `cairnbin_pref_order` (`desc` \| `asc`), and `cairnbin_pref_per_page` (`20` \| `50` \| `100` \| `250`), each editable from `/server/preferences` and never persisted server-side
- Saved preferences are a deliberate subset of what a `/pastes` query accepts: that query also permits `title` (an alias of `name`) and `id` as sort columns and any page size up to 250, but none of those are offered as a control on the preferences page, so none may be saved — a cookie must never hold a value the page has no control to render back, or the page would display one ordering while the list used another
- An explicit `?sort=`/`?order=`/`?limit=` on a recents request is persisted to its cookie only when the value passes the same allowlist the read path applies; a wider value applies to that one request and is not remembered. Ordering is a one-way door: preferences may narrow what a query accepts, never widen it
- Deletion before natural expiry requires the paste's owner token; the operator token deletes any paste unconditionally; compat-created pastes use their protocol's own delete token and the two systems are never mixed
- An owner token may be reused across multiple pastes by the same caller; the server verifies the token is active before linking a new paste to it
- The termbin/fiche raw-TCP listener is enabled by default on port 9999, capped at `server.termbin.max_size` (default 32768 bytes) with a `server.termbin.timeout` idle timeout (default `5s`)
- Compat API routes use the protocol anonymous and tokenless behavior and never receive or require CSRF tokens or cookies. The server excludes `/api/**` and compatibility-handler routes from CSRF and Sec-Fetch validation directly; they are not entries in frontend-only `server.csrf.exempt_paths`. Program `POST /upload` uses the MicroBin compatibility handler and its compatibility delete token; browser requests use normal frontend handling. Program `POST /` is the curl-upload compatibility dispatcher. Browser form routes such as `POST /create`, `POST /pastes`, and `POST /pastes/{id}/delete` remain CSRF-protected.
- All token, hash, and signature comparisons are constant-time; plain equality comparison is never used for a security-sensitive value

### Endpoints (WHAT, not paths — see PART 14)

Native capabilities, exposed on both the API surface and the browser frontend:

- Create a paste — from a JSON body, an HTML form post, a raw request body (shell pipe), or a multipart file upload
- Retrieve a paste — rendered view page, raw content, and download-as-file variants; the raw and download variants never redirect, even for link pastes
- View a paste embedded — iframe-embeddable rendering of a paste
- Get a paste's QR code — as a page and as a PNG image
- Delete a paste — requires the paste's owner token, or the operator token which may delete any paste
- List recent public pastes anonymously; the browser `/recent` page combines those with the authenticated owner's unlisted pastes, while the browser frontend and API support `scope=owned` for the owner's full non-expired list — paginated (max 250/page), searchable by ID/title/content, filterable by content type, sortable by date/name/views/id in either order
- Scheduler status and manual task control through the server binary's `--maintenance scheduler` commands
- API documentation UIs — Swagger and GraphQL browsers

Compat endpoints are the one place where concrete paths, field names, status codes, and content types are business logic rather than implementation detail: they are external wire contracts owned by the services being emulated, not routes this project is free to choose. They are specified in the Compat targets table above, and in the raw-TCP termbin/fiche listener described there.

### API routes

The routes below are the Cairnbin paste API and the external wire-compatible API surface. `{api_version}` resolves to `v1`. Compatibility routes retain their protocol-specific authentication and response formats.

| Method | Path | Authentication | Purpose; request and response summary | GraphQL field |
|--------|------|----------------|-------------------------------------- |----------------|
| GET | `/api` | None | API discovery summary; returns service metadata, endpoint maps, and examples.  api |
| GET | `/api/{api_version}` | None | Versioned API discovery summary; returns the same service metadata for the selected API version.  apiV1 |
| GET | `/api/{api_version}/pastes` | None; `scope=owned` requires owner Bearer token | List recent public pastes or the authenticated owner's non-expired pastes; accepts pagination, search, type, sort, order, and scope query parameters; returns paste records and pagination metadata.  pastes |
| POST | `/api/{api_version}/pastes` | None; optional owner Bearer token links the paste to that owner | Create a paste from JSON or multipart input; returns the paste record and owner token.  - |
| GET | `/api/{api_version}/pastes/{id}` | None for public pastes; owner Bearer token for owned unlisted pastes | Retrieve one paste as JSON; returns its public fields and content.  paste |
| DELETE | `/api/{api_version}/pastes/{id}` | Paste owner token or operator Bearer token | Delete a paste before expiry; returns the deletion result.  - |
| GET | `/api/{api_version}/pastes/{id}/raw` | None | Retrieve literal paste content; returns raw bytes and the detected content type.  pasteRaw |
| GET | `/api/{api_version}/cli/binaries/{filename}` | None by default; optional operator Bearer token | Stream the published CLI binary for the requested platform.  - (Binary) |
| GET | `/api/{api_version}/server/auth/check` | Bearer token | Identify whether a presented token is an operator or owner token without returning the token or updating its activity; returns the token class.  - (Authenticated) |
| GET | `/api/{api_version}/server/contact` | None | Return public contact-form metadata and available verification options.  - (Stateful) |
| POST | `/api/{api_version}/server/contact` | None; anti-spam verification may be required by configuration | Submit a contact message; returns the submission result without exposing operator-only contact data.  - |
| POST | `/api/{api_version}/server/reports/{name}` | None | Submit a named security or abuse report; accepts the report fields and returns an acknowledgement.  - |
| POST | `/api/api_post.php` | Pastebin protocol fields; no account required | Create a paste using the pastebin.com public API form fields; returns the pastebin-compatible URL or error response.  - |
| GET | `/api/api_raw.php` | None | Retrieve a paste using pastebin.com API query fields; returns raw paste text or the protocol error response.  - (Compatibility) |
| POST | `/api/api_login.php` | None | Pastebin-compatible login stub; returns the anonymous protocol response.  - |
| POST | `/upload` | None; compatibility delete token is returned | Exact method/path selector for a MicroBin-compatible multipart upload; returns HTTP 302 to `/upload/{id}`. Program requests use this declared compatibility route; browser requests use normal frontend handling.  - |
| POST | `/api/v1/new` | None | Create a Lenpaste-compatible paste from the target fields and return `id`, `createTime`, and `deleteTime`.  - |
| GET | `/api/v1/get` | None | Retrieve the Lenpaste paste record by query ID; supports the target `openOneUse` behavior.  - (Compatibility) |
| GET | `/api/v1/getServerInfo` | None | Return the Lenpaste-compatible server information JSON.  - (Compatibility) |
| POST | `/api/v1/pasta` | None; compat delete token is returned for deletion | Create a MicroBin-compatible paste from JSON, form, or multipart input; returns the protocol response. This fixed target path does not move with Cairnbin's configured API version.  - |
| GET | `/api/v1/pasta` | None | List pastes using the MicroBin-compatible response format selected by `Accept`.  - (Compatibility) |
| GET | `/api/v1/pasta/{id}` | None | Retrieve a MicroBin-compatible paste using the response format selected by `Accept`.  - (Compatibility) |
| DELETE | `/api/v1/pasta/{id}` | Compat delete token | Delete a MicroBin-compatible paste; returns the protocol result.  - |
| POST | `/api/create` | None; supplied `apikey` is ignored | Create a stikked-compatible paste from form fields; returns a view URL or `Error: <message>`, newline-terminated with `application/json; charset=utf-8`.  - |
| GET | `/api/paste/{id}` | None | Unsupported; returns Cairnbin's normal API not-found response because the target response includes deployment-specific fields, rendered content and reply metadata absent from the shared paste model.  - (Compatibility) |
| GET | `/view/raw/{id}` | None | Retrieve literal content using the stikked-compatible raw route.  - (Compatibility) |
| POST | `/documents` | None | Create a hastebin-compatible paste from a raw body or multipart `data` field; accepts empty content and returns a 10-character JSON key.  - |
| GET | `/documents/{id}` | None | Retrieve a hastebin-compatible paste by key; returns JSON content and key.  - (Compatibility) |
| HEAD | `/documents/{id}` | None | Return the Haste-compatible document headers without a response body.  - |
| GET | `/raw/{id}` | None | Return literal content through the compatibility raw route shared by Pastebin, MicroBin, Haste and curl-upload clients; Cairnbin's native handler also accepts the common text/source, image and generic binary suffixes listed in the collision table only when they match the stored media type. Text/source suffixes use `text/plain; charset=utf-8`; `.json` uses `application/json; charset=utf-8`; raster image suffixes use their matching image media type inline. Active stored MIME types, including HTML, JavaScript, SVG and XML, retain `Content-Disposition: attachment` even when the response is normalized to plain text; source is never executed. `.bin` and `.dat` identify `application/octet-stream` and download as attachments. The no-suffix path also normalizes text and active source types to plain text, while active and binary types remain attachments and images remain inline. Every raw response sets `X-Content-Type-Options: nosniff`.  - (Compatibility) |
| POST | `/api/v2/` | None | Create a paste from the documented fields; returns HTTP 201 and the URL in both `Location` and the response body.  - |
| DELETE | `/api/delete/{id}` | None | Unsupported: requires dpaste account authentication and ownership; returns Cairnbin's normal API not-found response.  - |
| GET | `/api/item_detail/{id}` | None | Get public paste metadata in dpaste's keyed JSON format.  - (Compatibility) |
| GET | `/api/user_items/{user_id}` | None | Unsupported: requires dpaste user accounts; returns Cairnbin's normal API not-found response.  - (Compatibility) |
| GET | `/api/user_items_detail/{user_id}` | None | Unsupported: requires dpaste user accounts; returns Cairnbin's normal API not-found response.  - (Compatibility) |
| POST | `/` | None | Dispatch curl-upload compatibility requests by multipart `file`, form `sprunge`, or form `f:1`; returns a raw-content URL and the 0x0.st token header when applicable.  - |
| TCP | `:9999` | None | Accept a raw TCP stream, store it as a paste after the client half-closes, and return the paste URL followed by a newline.  - |

The legacy owner-token browser name remains usable during the configured cookie lifetime after startup so existing visitors can move to the current name without losing paste ownership.
### Page routes

| Method | Path | Page or action | Authentication | Purpose, form fields and paired API route |
|--------|------|----------------|----------------|--------------------------------------------|
| GET | `/server/tracking.js` | Tracking asset | None | Return the consent-gated first-party tracking script for the configured provider. |
| GET | `/` | Page | None | Render the paste creation homepage. |
| GET | `/feed.xml` | Feed | None | Return the Atom feed of recent public pastes. |
| GET | `/llms.txt` | Discovery file | None | Return the same generated AI-agent description as `/.well-known/llms.txt`. |
| GET | `/login` | Redirect action | None | Redirect the unsupported login page to the homepage. |
| GET | `/logout` | Redirect action | None | Redirect the unsupported logout page to the homepage. |
| GET | `/register` | Redirect action | None | Redirect the unsupported registration page to the homepage. |
| GET | `/rss.xml` | Feed | None | Return the RSS feed of recent public pastes. |
| GET | `/server` | Redirect action | None | Permanently redirect to `/server/about`. |
| GET | `/settings` | Redirect action | None | Redirect the unsupported settings page to the homepage. |
| GET | `/sitemap.xml` | Sitemap | None | Return the static URL set or an index for paginated sitemap files. |
| GET | `/sitemap-{page}.xml` | Sitemap | None | Return the requested paginated sitemap URL set. |
| GET | `/{id}` | Page | None | Render a paste by its short ID, or the normal not-found page for an unknown ID. |
| GET | `/pastes` | Page | None | Render recent public pastes and, when the browser owner token is valid, the owner's unlisted pastes in the same list. |
| POST | `/pastes` | Create action | None; optional owner cookie links the paste | Create a paste from the no-JavaScript web form; fields: `csrf_token`, `title`, `language`, `expires_in`, `visibility`, `burn_after`, `content`, `files`; paired API route: `POST /api/{api_version}/pastes`. |
| GET | `/recent` | Page | None | Compatibility alias for the recent-paste list. |
| GET | `/list` | Page | None | Microbin-compatible alias for the recent-paste list. |
| GET | `/archive` | Page | None | Pastebin-compatible alias for the recent-paste list. |
| GET | `/trends` | Page | None | Pastebin-compatible alias for the recent-paste list. |
| GET | `/create` | Page | None | Render the paste creation form compatibility page. |
| POST | `/create` | Compatibility action | None; optional owner token links the paste | Create a paste through the compatibility route; fields: `content`, `files`, `title`, `language`, `expires_in`, `visibility`, `burn_after`; paired API route: `POST /api/{api_version}/pastes`. |
| GET | `/r/{id}` | Page | None | Return literal paste content through the short raw alias. |
| GET | `/dl/{id}` | Page | None | Download the original paste content. |
| GET | `/download/{id}` | Page | None | Download the original paste content. |
| GET | `/file/{id}` | Page | None | Microbin-compatible download alias. |
| GET | `/emb/{id}` | Page | None | Render the paste for iframe embedding. |
| GET | `/qr/{id}` | Page | None | Render the paste QR code page. |
| GET | `/qr/{id}/image` | Page | None | Return the paste QR code as a PNG image. |
| GET | `/pastes/{id}` | Page | None | Render a paste by its short ID; link pastes redirect to their target. |
| GET | `/remove/{id}` | Page | None | Render the native owner-token deletion confirmation form; GET does not change paste state. |
| POST | `/remove/{id}` | Delete action | Owner token cookie or operator token | Delete the paste before expiry; fields: `csrf_token`; paired API route: `DELETE /api/{api_version}/pastes/{id}`. |
| GET | `/pastes/{id}/raw` | Page | None | Return literal content through the native raw route. |
| GET | `/pastes/{id}/delete` | Page | None | Render the native paste deletion form. |
| POST | `/pastes/{id}/delete` | Delete action | Owner token cookie or operator token | Delete the paste before expiry; fields: `csrf_token` (owner credential is supplied by the token cookie); paired API route: `DELETE /api/{api_version}/pastes/{id}`. |
| GET | `/upload/{id}` | Page | None | Render a microbin-compatible paste view. |
| GET | `/p/{id}` | Page | None | Render a paste through the Microbin short URL. |
| GET | `/{id}/raw` | Page | None | Return literal paste content through the Pastebin-compatible raw alias. |
| GET | `/url/{id}` | Page | None | Redirect a short link to its target. |
| GET | `/u/{id}` | Page | None | Redirect a short link through the Microbin alias. |
| GET | `/view/{id}` | Page | None | Render Cairnbin's normal negotiated paste page; link pastes redirect to their target. |
| GET | `/.well-known/llms.txt` | Page | None | Return the service's machine-readable description. |
| GET | `/server/about` | Page | None | Render server information. |
| GET | `/server/auth/login` | Page | None | Redirect the unsupported login route to the homepage. |
| POST | `/server/auth/login` | Redirect action | None | Redirect the unsupported login action to the homepage; fields: N/A; paired API route: N/A. |
| GET | `/server/auth/logout` | Page | None | Redirect the unsupported logout route to the homepage. |
| POST | `/server/auth/logout` | Redirect action | None | Redirect the unsupported logout action to the homepage; fields: N/A; paired API route: N/A. |
| GET | `/server/auth/register` | Page | None | Redirect the unsupported registration route to the homepage. |
| POST | `/server/auth/register` | Redirect action | None | Redirect the unsupported registration action to the homepage; fields: N/A; paired API route: N/A. |
| GET | `/server/auth/settings` | Page | None | Redirect the unsupported account settings route to the homepage. |
| POST | `/server/auth/settings` | Redirect action | None | Redirect the unsupported account settings action to the homepage; fields: N/A; paired API route: N/A. |
| GET | `/server/contact` | Page | None | Render the public contact form. |
| POST | `/server/contact` | Contact action | None; CSRF and configured anti-spam verification | Submit contact, security, or privacy information; browser fields: `csrf_token`, `form_token`, `step`, `website`, `type`, `security_id`, `name`, `email`, `researcher_gpg`, `component`, `component_other`, `endpoint`, `severity`, `summary`, `steps`, `impact`, `suggested_fix`, `cve_requested`, `disclosure_days`, `credit_preference`, `credit_name`, `agreement`, `reported_url`, `reason`, `copyrighted_work`, `good_faith`, `accuracy`, `signature`, `request_kind`, `subject`, `message`, `captcha_answer`, `captcha_id`, `review_token`, `confirmed`; JSON API omits `website` and accepts `captcha_response` or `captcha_id` with `captcha_answer`; paired API route: `POST /api/{api_version}/server/contact` or `POST /api/{api_version}/server/reports/{name}`. |
| GET | `/server/help` | Page | None | Render help and compatibility guidance. |
| GET | `/server/terms` | Page | None | Render the terms of service. |
| POST | `/login` | Redirect action | None | Redirect the unsupported login action to the homepage; fields: N/A; paired API route: N/A. |
| POST | `/logout` | Redirect action | None | Redirect the unsupported logout action to the homepage; fields: N/A; paired API route: N/A. |
| POST | `/register` | Redirect action | None | Redirect the unsupported registration action to the homepage; fields: N/A; paired API route: N/A. |
| POST | `/settings` | Redirect action | None | Redirect the unsupported settings action to the homepage; fields: N/A; paired API route: N/A. |
### FAQ

**Do I need an account to create a paste?**
No. Cairnbin is fully anonymous — no registration, no login.

**How long are pastes stored?**
Until the expiry you choose at creation (`1h` up to `2y`), or forever if you pick `never` (the default).

**What's the maximum paste size?**
Operator-configured (`paste.max_size`, default 10 MiB, `0` = unlimited) and enforced at the HTTP body layer before the request is read into memory.

**Can I delete a paste I created?**
Yes — save the `owner_token` returned at creation and use it to delete the paste before it expires. Losing the token means the paste can't be deleted early.

**What's "burn after N reads"?**
An optional setting that permanently deletes the paste once its view count reaches a threshold you set (1–9999).

**Can I embed a paste on my website?**
Yes — every paste has an iframe-embeddable view, and the paste view page provides copy-ready HTML and Markdown embed snippets.

**Can I use this from the command line?**
Yes — pipe content to the create endpoint with `curl`, or use the `cairnbin-cli` client for full API access.

**Does it work with my existing pastebin.com/hastebin/dpaste scripts?**
The listed compatibility routes work with existing scripts and clients that use those routes. Cairnbin does not provide full API parity for these services; check the compatibility inventory for the supported subset.

**Is there a rate limit?**
Yes. Rate limiting is always on: anonymous requests use per-IP counters, valid Bearer requests use per-token counters, and failed authentication is counted per IP. Read, write, health, global-burst, strict token-action, and auth-failure limits are configurable under `server.rate_limit`. Counters persist in `server.db` by default or use the configured Redis/Valkey cache; cache failure falls back to per-instance memory and degrades cache health.

**Can I access it over Tor?**
Yes, when the `tor` binary is present the server auto-enables a persistent `.onion` hidden service address. Public pages and `/api/autodiscover` show it, and `/server/healthz` reports its hostname, only when `server.tor.expose: true` (default false).

**Can I access it over I2P?**
In application containers by default, and elsewhere only when the operator opts in through `i2p.enabled`. `I2P_ENABLED` seeds that setting only on first run. When enabled and a provider (i2pd or a local SAM bridge) is available, a persistent `.b32.i2p` eepsite address is available. Public pages and `/api/autodiscover` show it, and `/server/healthz` reports its hostname, only when `i2p.expose: true` (default false).

### Roles & permissions

No user roles exist. All native API endpoints are public. The only privilege distinction is the operator token configured server-side.

| Actor | Access |
|-------|--------|
| **Anonymous visitor (browser)** | Create pastes; view any public or unlisted paste by URL; browse recent public pastes and, with a valid owner cookie, own unlisted pastes; delete own paste with owner token |
| **Anonymous API client (curl / CLI)** | Create pastes; retrieve public paste content; delete paste with owner token; list recent public pastes |
| **Owner or linked token holder (API / MCP)** | Read and delete that owner's pastes, including unlisted pastes; create additional pastes under the same owner; list only owned pastes when `scope=owned` is selected; linked tokens cannot manage tokens |
| **Server operator** | Configures the server; holds the operator token from `secrets.yml`, which can delete any paste unconditionally |

### Data model & sensitivity

The project declares one GeoIP-restrictable public content resource type:
`paste`. Its canonical ID is the immutable `pastes.id` primary key, using the
stored ID exactly as issued. Paste slugs, titles, and URLs are not identifiers.

**Paste record** (no PII stored):

| Field | Sensitivity |
|-------|-------------|
| `id` | Public |
| `title` | Public (user-controlled) |
| `content` | Public (user-controlled; may contain sensitive data — service makes no confidentiality guarantee) |
| `language` | Public |
| `visibility` | Public |
| `burn_after` | Public |
| `expires_at` | Public |
| `delete_token_hash` | Internal — used only by compat layer deletion; never returned after creation |
| `views` | Public |
| `created_at` | Public |
| `is_link` | Public — when true, `content` is a redirect target (`http`/`https` only) and visiting the short link redirects instead of rendering |

**API token record** (owner token system, separate from compat delete tokens):

| Field | Sensitivity |
|-------|-------------|
| `token_hash` | Internal — SHA-256 hex of the raw token; never returned |
| `token_prefix` | Semi-public — first 12 chars of the raw token; used for CLI revoke lookup |
| `resource_type` | Internal |
| `resource_id` | Internal |
| `created_at`, `expires_at`, `last_used_at`, `revoked_at` | Internal |

**Owner token delivery** — returned in the `owner_token` field only when a native API create response issues a new owner; shown at creation and remains viewable, masked by default, on `/server/preferences/tokens`; browser access uses the HttpOnly cookie and raw tokens are never stored in JavaScript-readable browser storage.

**Owner default visibility** — stored with the anonymous owner identity; the value is `public` or `unlisted`, defaults to `public`, and is not exposed on public paste records. It is shared by the owner's primary and linked tokens and removed when the owner is revoked.

### Trust boundaries & external services

| Boundary | Trust | Notes |
|----------|-------|-------|
| SQLite or remote SQL database (libSQL/Turso, PostgreSQL, MySQL/MariaDB, MSSQL) | Trusted — local SQLite or the operator-configured remote database | Remote database connectivity is required only when a remote driver is configured |
| Incoming HTTP requests | **Untrusted** | Paste size capped at HTTP layer before reading |
| Paste content | **Untrusted** | Plain text is HTML-escaped in all web views; MIME-detected binary content is base64-stored with its detected media type; user content is never executed as markup |
| Multipart file uploads | **Untrusted** | MIME is detected from file bytes; text remains text, binary is base64-stored with its detected media type; filename supplies the title and syntax-language hint |
| Owner token (inbound) | **Untrusted** | Hashed before comparison; constant-time compare enforced |
| Operator token (inbound) | **Untrusted** | Hashed; constant-time compare against cached hash |
| Compat delete token (inbound) | **Untrusted** | Hashed before comparison |
| GitHub Releases API | **Untrusted network source** | Used by self-update; release checksums are independently verified before installation, and candidate startup readiness gates finalization |
| Tor binary (host-installed) | Trusted — operator-controlled binary | Forked as subprocess via `github.com/cretz/bine`; hidden service declared via torrc `HiddenServiceDir`; non-fatal when absent |
| I2P provider (i2pd binary or local SAM bridge) | Trusted — operator-controlled binary/service, enabled by default in containers and opt-in elsewhere | i2pd forked as subprocess, or raw SAMv3 session against `sam_address`; non-fatal when neither is available |
| SMTP server (operator-configured) | Semi-trusted — operator-controlled | Used for email notifications; credentials in `server.yml`; silently disabled when unconfigured |
| GeoIP data (ip-location-db GitHub Releases) | Semi-trusted network source | PDDL ASN/Country and CC BY 4.0 DB-IP City databases, independently validated as MMDB files and refreshed weekly; failed downloads preserve the installed file |
| `forkmgr/lcomrade-lenpaste` (protocol reference) | **Untrusted source** — wire protocol spec consulted at development time; no code imported at runtime | Failure mode: compat layer continues to function even if the upstream fork is deleted or unmaintained; the protocol is implemented independently from the published spec |

### Threat model & abuse cases

**Primary assets:** service availability; disk space; paste integrity (preventing unauthorized deletion).

**Attacker / abuser goals:**

| Threat | Required defense |
|--------|-----------------|
| DoS via high-rate paste creation to exhaust disk | Rate limiting on create endpoint |
| XSS via paste content rendered in browser | All paste content HTML-escaped; Chroma output is sanitized HTML |
| Owner token brute-force to delete others' pastes | `crypto/rand` generation; SHA-256 storage; constant-time comparison |
| Compat delete-token brute-force | Same protections as owner token |
| Operator / metrics token timing attack | `crypto/subtle.ConstantTimeCompare` for all token and hash comparisons — plain `==` is forbidden |
| Storing illegal or abusive content | Operator responsibility; acceptable-use policy via `server.yml`; country blocklist for geographic restrictions |
| Large paste upload to exhaust memory | Maximum paste size enforced at HTTP body layer before reading into memory |
| Malicious backup restore (corrupted or tampered archive) | `VerifyBackup()` validates the archive manifest's canonical `sha256` checksum and any incremental base before extraction; restore aborts if verification fails |
| Backup key compromise via weak derivation | Backup encryption password derives key via Argon2id (not bcrypt, not PBKDF2) |
| Unauthorized service install / data purge | `Install()` and `Uninstall()` require root privilege; `Uninstall()` requires interactive `[y/N]` confirmation |
| Self-update supply-chain attack (tampered release binary) | SHA-256 checksum verified against the official release manifest before replacement; a candidate that fails startup readiness is rolled back |
| Country-based abuse or legal/regulatory blocking requirement | Country denylist via GeoIP middleware; allowlist mode also supported; bypassed for RFC1918 and loopback |
| Open-redirect / phishing abuse of `is_link` short URLs | Scheme allow-list (`http`/`https` only) enforced on create; same rate limiting, GeoIP, and blocklist middleware as paste creation; operator token can delete any abusive link unconditionally |

### Security decisions & exceptions

- **No authentication on any native endpoint:** intentional — fully public anonymous service.
- **`api_dev_key` and `api_user_key` silently ignored in compat layer:** intentional — compatibility shim; these fields have no meaning on a keyless public instance.
- **`POST /api/api_login.php` returns `"ANONYMOUS"`:** intentional — allows pastebin.com API scripts to proceed without modification.
- **Auth web routes redirect to `/` rather than 404:** intentional — scripts probing `/login` should not hard-fail.
- **Owner token reuse across pastes:** intentional — one token may authorize deletion of multiple pastes created by the same caller; the server validates the token is active before linking it to a new paste.
- **Owner token stored as a SHA-256 hash with an encrypted recoverable copy:** the token is shown at creation and remains viewable, masked by default, in token management; compat-created pastes use their own delete-token mechanism.
- **Compat layer uses separate delete-token mechanism (paste row `delete_token_hash`):** intentional — compat protocols have their own delete conventions incompatible with the owner token system; the two systems must not be mixed.
- **stikked `apikey` / hastebin keyless creation accepted without auth:** intentional — these protocols are keyless on a public instance; any supplied API key is accepted and ignored so existing scripts proceed without modification.
- **`POST /` is a multiplexed dispatcher for the curl-upload family:** intentional — sprunge.us (`sprunge`), ix.io (`f:1`), and 0x0.st (multipart `file`) all upload to the bare root path with mutually exclusive field names; the handler dispatches on the present field and falls through to the native paste-create handler when none match, so native form posts are unaffected.
- **curl-upload family returns raw-content URLs (`{base}/raw/{id}`):** intentional — these tools expect the returned URL to serve content directly (for piping back into a shell), unlike stikked/dpaste which return human view URLs.
- **0x0.st `X-Token` header returned on create:** intentional — mirrors the 0x0.st management-token convention; the value is the paste's compat delete token, consistent with the separate compat delete-token mechanism above.
- **Compat request bodies capped at 10 MiB (`maxCompatBody`):** intentional — raw-body compat creators (hastebin) read the full body into memory; the cap bounds memory use and is enforced via `http.MaxBytesReader`.
- **All token and hash comparisons use `crypto/subtle.ConstantTimeCompare`:** intentional — prevents timing-based side-channel attacks on owner tokens, operator tokens, compat delete tokens, and metrics bearer tokens; plain `==` is never used for security-sensitive comparisons.
- **Backup encryption uses Argon2id (not bcrypt, not PBKDF2):** intentional — Argon2id is memory-hard, resists GPU brute-force; bcrypt is forbidden for this use case per spec.
- **`VerifyBackup()` is required before restore:** intentional — ensures backup archive integrity via `sha256_manifest.txt`; restore aborts on any mismatch rather than silently applying a corrupt or tampered archive.
- **`Install()` and `Uninstall()` require root privilege:** intentional — writing systemd units, launchd plists, and SCM entries requires elevated access; both commands check `isPrivileged()` and exit with an error if not root/admin.
- **`Uninstall()` requires interactive `[y/N]` confirmation:** intentional — destructive operation; cannot be triggered accidentally or by a non-interactive process without explicit acknowledgment.
- **Self-update uses atomic `os.Rename` after SHA-256 verification:** intentional — prevents a partially-written binary from replacing the running binary; aborts the update on checksum mismatch before `os.Rename` is called.
- **Paste content not encrypted at rest:** intentional for a public service; operators requiring encryption should use full-disk encryption at the host level.
- **`Access-Control-Allow-Origin: *` on all responses:** intentional — public API designed for cross-origin browser use.
- **Single server instance, no cluster:** intentional — single-binary deployment with local SQLite by default or one configured remote SQL database; no horizontal scaling or node election.
- **GeoIP loaded from local database file, not queried per-request to an external API:** intentional — avoids network latency on every request, preserves availability when CDN is unreachable, and prevents data leakage of client IPs to third parties.
- **Container runs as root:** intentional — the container binds on port 80 (< 1024), which requires root or `CAP_NET_BIND_SERVICE`. Per PART 26, the exception applies; no non-root user is created in the runtime stage. Operators who wish to use an unprivileged port should set `PORT` and map externally, then add a non-root USER in a derived image.
- **`!important` in the `@media (prefers-reduced-motion: reduce)` block (`common.css.tmpl`):** intentional and spec-sanctioned. The general PART 16 rule restricts `!important` to print styles, but the same PART supplies the reduced-motion override as canonical CSS that itself uses `!important` (AI.md lines 22061-22068). The declarations must win over every per-component animation/transition rule to honor the user's motion preference, which is only guaranteed with `!important`; this is the WCAG 2.1 AA "animation-from-interactions" technique. The exception is limited to `animation-duration`, `animation-iteration-count`, `transition-duration`, and `scroll-behavior` inside that single media query.
- **termbin port 9999 binds all interfaces in production compose (no `172.17.0.1:` prefix):** intentional — the PART 26 bridge-IP rule exists so a reverse proxy handles external HTTP traffic, but termbin/fiche is a raw-TCP protocol that an HTTP reverse proxy cannot front; netcat clients must reach the listener directly, so the mapping is `9999:9999` in the production, dev, and test compose files, and the image exposes `9999`. Only the HTTP port keeps the `172.17.0.1:` bridge binding. Operators can firewall or disable it with `server.termbin.enabled: false`.

### Data sources

- **User-submitted content** — every paste originates from an anonymous request; there is no seeded, curated, or imported paste corpus
- **SQLite or remote SQL database** — stores pastes, owner tokens, and server state; SQLite is local and created on first run, while libSQL/Turso, PostgreSQL, MySQL/MariaDB, and MSSQL are optional remote databases — see PART 10
- **ip-location-db ASN, Country, and DB-IP City databases** — downloaded from GitHub Release assets by `geoip_update`, refreshed weekly, and fail-open when unavailable — see PART 19
- **IP/CIDR/domain/country blocklists** — operator-managed IP and domain sources are loaded from configured HTTPS sources and refreshed by `blocklist_update`; domain matches use the request Origin or Referer, submitted email domains, and URL fields, never the request Host or reverse DNS
- **CVE feed** — refreshed by the `cve_update` scheduled task — see PART 19
- **GitHub Releases** — polled for self-update version checks — see PART 22
- **Embedded assets** — templates, CSS, JS, images, fonts, and the eight locale files are compiled into the binary at build time; no security database is ever embedded

### JavaScript features

| Feature | File | Page or component | User action | Why HTML and CSS cannot provide it |
|---------|------|------------------|-------------|------------------------------------|
| Live server-build detection and safe reload | `static/js/app.js` | All pages | A visitor keeps the page open while the server updates; the page reports connectivity or a new build and reloads only when the visitor accepts or has no unsaved form. | Detecting network recovery, polling the build stamp, preserving dirty-form state, and coordinating a reload with a waiting service worker require browser APIs and request handling. |
| Create-form feedback | `static/js/app.js` | Create page | A visitor selects paste options and receives immediate link-mode feedback while editing. | The hint depends on the live values of multiple form fields; the server-rendered form remains fully usable without it. |
| Paste-editor Tab indentation | `static/js/app.js` | Create page | A visitor presses Tab inside the paste-content editor to insert indentation. | A textarea cannot insert text at its current selection while preserving the caret without a browser event handler. |
| Accessible inline field feedback | `static/js/app.js` | Pages with forms | A visitor leaves an invalid field or submits an invalid form and receives the browser's validation message beside the field. | HTML validates fields but cannot place the validation message into the shared inline error element or focus the first invalid field after native submit blocking. |
| Preferences language selector enhancement | `static/js/app.js` | Preferences page | A visitor changes the language select on `/server/preferences` and the form submits immediately. | HTML has no native submit-on-select-change behavior; the regular submit button remains available without JavaScript. |
| API documentation viewers | `static/js/docs-swagger.js`, `static/js/docs-graphql.js` | OpenAPI and GraphQL documentation pages | A visitor opens an operation in the OpenAPI viewer or submits a GraphQL query and sees the response. | The viewer must fetch the OpenAPI schema and issue a user-triggered GraphQL request, then render the result in the current page. |
| Announcement dismissal enhancement | `static/js/app.js` | Pages with site announcements | A visitor dismisses a site announcement without leaving the current page. | The browser must submit the server-owned POST form in the background and remove the server-confirmed banner from the current document; the ordinary form redirect remains the no-JavaScript path. |
| Health-page auto-refresh | `static/js/pages/healthz.js` | Health page (`/server/healthz`) | A visitor can pause or resume the health page's 30-second refresh; visitors who prefer reduced motion start paused. | A timed refresh needs browser-side countdown and pause controls; the same-URL Refresh link remains available without JavaScript. |
