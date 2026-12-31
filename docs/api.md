# API Reference

Base URL: `https://pste.us` (official site) or your Cairnbin instance  
API version prefix: `/api/v1`

Protected native API routes accept credentials only through `Authorization: Bearer {token}`. Alternate token headers and `?token=` are ignored. Compatibility routes keep the credential formats required by their emulated protocols.

CORS defaults to `Access-Control-Allow-Origin: *`; configured allowlists echo only an allowed origin, and credentials are enabled only for explicit origins. See the CORS section in `docs/configuration.md`.

## Create Paste

```
POST https://pste.us/api/v1/pastes
```

**Request body** (JSON, form, or multipart):

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `content` | string | required | Paste body text. If the entire trimmed content is exactly one absolute `http://`/`https://` URL and nothing else, the paste is auto-detected as a link — there is no field to request this explicitly |
| `title` | string | `""` | Optional title |
| `language` | string | `text` | Chroma language identifier; ignored when content is auto-detected as a link |
| `visibility` | string | Saved owner default, or `public` for a new owner | `public` or `unlisted` |
| `expires_in` | string | `never` | `1h`, `1d`, `1w`, `1m`, `3m`, `6m`, `1y`, `18m`, `2y`, `never`, or seconds |
| `burn_after` | integer | `0` | Delete after N views; `0` = disabled; max `9999` |

**Response** (201 Created):

```json
{
  "ok": true,
  "data": {
    "id": "abc12345",
    "title": "",
    "language": "text",
    "visibility": 0,
    "is_link": false,
    "burn_after": 0,
    "expires_at": null,
    "views": 0,
    "created_at": "2025-01-01T00:00:00Z",
    "link": "https://pste.us/abc12345",
    "owner_token": "own_AbCdEfGh12345678ijklMNOP87654321"
  }
}
```

`visibility` is `0` for public and `1` for unlisted.

When a request is authenticated with an existing owner token and omits
`visibility`, it uses that owner's saved default. A new owner starts with
`public`. Every successful native create saves its effective visibility as
that owner's next default; the primary owner can change it in the web
Preferences page. The value follows the owner across linked tokens, primary
token rotation, and identity restore. Compatibility create routes retain their
protocol-defined behavior.

!!! warning
    A new owner receives an `owner_token` in the creation response. It remains viewable, masked by default, at `/server/preferences/tokens`; use a linked token for long-lived clients.

## Frontend Content Negotiation

Frontend resource routes use the same client detection as the API. Browsers receive HTML, known HTTP tools receive text, and explicit `Accept` values win in this order: `application/json`, `text/html`, then `text/plain`.

| Frontend route | JSON response |
|---------------|---------------|
| `GET /` with `Accept: application/json` | `{ "ok": true, "data": { "title": "...", "description": "...", "sections": [...] } }` with the localized homepage content model |
| `GET /pastes` | `{ "ok": true, "data": [...], "pagination": {...} }` with the requested list and pagination |
| `GET /pastes/{id}` | The same paste object envelope as `GET /api/v1/pastes/{id}`; link pastes redirect to their target |
| `POST /pastes` | JSON create response when `Accept: application/json` is sent |

Use `Accept: text/plain` for the CLI-friendly text representation, or `Accept: text/html` to force the browser page.

## Browser routes and assets

| Route | Behavior |
|-------|----------|
| `GET /recent` | Alias for the recent-paste list at `/pastes`; accepts the same query filters and pagination. |
| `GET /r/{id}` | Returns the literal paste content, like `/raw/{id}`. |
| `GET /dl/{id}`, `GET /download/{id}`, `GET /file/{id}` | Download the original paste content as an attachment. |
| `GET /qr/{id}` | Renders the QR code page. |
| `GET /qr/{id}/image` | Returns the QR code as a PNG image. Add `?download=1` to request it as an attachment. |
| `GET /server/tracking.js` | Returns the configured first-party tracking script only when the visitor has analytics consent and the selected provider needs one; otherwise returns `404`. |

The `/pastes/{id}/raw` route and the `/{id}/raw` Pastebin-compatible alias also return
literal paste content. Link pastes return their target URL as text on these
routes and never redirect.

## Get Paste

```
GET https://pste.us/api/v1/pastes/{id}
```

**Response** (200 OK):

```json
{
  "ok": true,
  "data": {
    "id": "abc12345",
    "title": "My Paste",
    "content": "Hello, World!",
    "content_type": "",
    "language": "text",
    "visibility": 0,
    "is_link": false,
    "burn_after": 0,
    "expires_at": null,
    "views": 3,
    "created_at": "2025-01-01T00:00:00Z",
    "updated_at": "2025-01-01T00:00:00Z"
  }
}
```

`visibility` is `0` for public and `1` for unlisted. `content_type` is empty for ordinary text pastes, set to the detected MIME type for typed uploads, and JSON remains readable text instead of being base64-encoded as binary. Multipart uploads use a broad file-signature registry and recognized filename extensions to identify formats Go's byte sniffer cannot distinguish, including DOCX and other Office documents. Raster images and browser-viewable PDFs render inline; Markdown files receive a sanitized preview. Formats the browser cannot display use the download endpoint.

If the paste is a link (`is_link: true`), the frontend and API view routes (`GET /pastes/{id}` and `GET /api/v1/pastes/{id}`) respond with a `302 Found` redirect to the target URL instead of the JSON body above. Use the `/raw` endpoint to retrieve the target URL as plain text without redirecting.

## Link Pastes

A paste automatically becomes a redirecting link when its entire trimmed content is exactly one absolute `http://` or `https://` URL and nothing else — no extra whitespace, no additional lines, no surrounding text. There is no request field, header, or checkbox to opt in or out; it is derived purely from content shape:

```bash
curl -q -LSsf -X POST https://pste.us/api/v1/pastes \
  --header "Content-Type: application/json" \
  --data '{"content":"https://example.com/some/long/path"}'
```

- Only `http://` and `https://` target URLs are accepted; anything else (extra text, multiple lines, other schemes) is stored as a normal text paste instead.
- Short IDs are auto-generated — there is no custom/vanity slug support.
- The target URL is never fetched server-side.
- `GET /pastes/{id}` (web and API) issues a `302 Found` redirect to the target.
- `GET /api/v1/pastes/{id}/raw` and `GET /pastes/{id}/raw` (plus `/view/raw` and `/dl`) always return the target URL as plain text, without redirecting, regardless of `is_link`.
- Expiry, burn-after-read, visibility, and owner-token deletion all work identically to text pastes.

## Delete Paste

```
DELETE https://pste.us/api/v1/pastes/{id}
Authorization: Bearer <owner-token>
```

Authenticate with the `owner_token` returned at creation by sending `Authorization: Bearer <owner-token>`. Owner tokens remain viewable, masked by default, at `/server/preferences/tokens`. The global operator `server.token` can delete any paste. Other headers and query parameters are ignored on native API routes.

**Response** (200 OK):

```json
{
  "ok": true,
  "data": {
    "message": "paste deleted"
  }
}
```

## Raw Paste Text

```
GET https://pste.us/api/v1/pastes/{id}/raw
```

Returns plain text.

## List Recent Pastes

```
GET https://pste.us/api/v1/pastes?page=1&limit=20&type=image
```

Returns paginated list of public (non-unlisted) pastes. `page` defaults to 1;
`limit` defaults to 250 and is capped at 250. The optional `search` parameter
matches paste ID, title, or content. The optional `type` parameter filters by
`text`, `image`, `audio`, `video`, or `file`.

Set `scope=owned` and send a valid owner or linked token to list that owner's
non-expired pastes, including unlisted ones:

```bash
curl -q -LSsf 'https://pste.us/api/v1/pastes?scope=owned' \
  -H 'Authorization: Bearer {owner_token}'
```

Without a valid owner token, `scope=owned` returns `401`. This option is also
available to MCP clients through the generated `getApiV1Pastes` tool's `scope`
argument.

## Health Check

```
GET https://pste.us/server/healthz
GET https://pste.us/api/v1/server/healthz
GET https://pste.us/api/healthz
```

`/server/healthz` and the optional `/healthz` root alias use the same content negotiation: `Accept: application/json` returns the health JSON (and takes precedence when the header also lists HTML or plain text), `Accept: text/html` returns HTML, and `Accept: text/plain` or a CLI user agent returns plain text. The API routes return JSON by default; `Accept: application/json` takes precedence over `Accept: text/plain`, while `.txt`, `Accept: text/plain`, or a curl-style client requests plain text. `/api/healthz` is a direct alias of `/api/v1/server/healthz` with no redirect.

Frontend text at `/server/healthz` and `/healthz` uses translated labels, human-readable timestamps and durations, and locale-formatted counts. API text keeps the machine-readable dotted keys, RFC 3339 timestamps, compact uptime, and raw status values; JSON fields are machine-readable as well. A maintenance response includes `self_healing.exhausted` and always includes `last_attempt` and `next_attempt`, using `null` before the first attempt or after attempts are exhausted. The browser health page and frontend text show maintenance and pending-restart guidance only while those states apply.

## Homepage Data

`GET /api/v1/homepage` returns the localized content model used to render `/`:

```bash
curl -q -LSsf -H 'Accept: application/json' \
  'https://pste.us/api/v1/homepage?lang=es'
```

The success envelope contains `data.title`, `data.description`, and `data.sections`. Sections and their items have stable lowercase-slug IDs; each item includes a label, URL, and description. Human-readable fields use the request's resolved locale, following the same query, cookie, and `Accept-Language` rules as the HTML homepage.

### Server pages

```
GET  https://pste.us/api/v1/server/about
GET  https://pste.us/api/v1/server/privacy
GET  https://pste.us/api/v1/server/dpo
GET  https://pste.us/api/v1/server/help
GET  https://pste.us/api/v1/server/help/mcp   # MCP is always enabled
GET  https://pste.us/api/v1/server/terms
GET  https://pste.us/api/v1/server/contact
POST https://pste.us/api/v1/server/contact
GET  https://pste.us/api/v1/server/auth/check
```

`GET /api/v1/server/dpo` returns the public contact name and email plus the resolved absolute privacy-page URL. The email uses the configured DPO address, then the general contact address; the admin address is never exposed. If neither public address is configured, `email` is empty.

The GET routes return `{"ok": true, "data": {...}}` with the same facts the matching `/server/*` page shows. `GET /api/v1/server/contact` describes the report fields, conditional requirements, character limits, captcha provider, available types, security URL and public abuse email; it never returns recipient addresses. It also returns a signed `form_token`. Submit `type` as `abuse`, `dmca` or `privacy`, include the required fields for that type, and echo the form token. The `website` honeypot is browser-only and must not be sent to the API. Request bodies are limited to 256 KiB and email must be one address. Name, email, subject and message limits are 100, 254, 200 and 5000 Unicode characters after trimming. For the `simple` captcha, GET returns a one-use `captcha_id` and question; POST accepts `captcha_id` with `captcha_answer`. For provider captchas, send the provider token as `captcha_response`; the simple challenge is also available as the no-JavaScript fallback. A browser form POST must include a same-origin `Origin`, `Referer` or `Sec-Fetch-Site` header.

`GET /api/v1/server/help` returns the operator's Markdown help content in the resolved request language. A scalar applies to every language; a language map selects the resolved language, then `default`, then the built-in help text. It never falls back to an arbitrary map entry.

Submission takes two POSTs. The first includes `step: "submit"` and returns a `review` object, `review_token`, `confirm_after_seconds` and a fresh `form_token`; it never delivers the report. The second repeats the same report fields with `step: "confirm"`, that `review_token` and `confirmed: true`. The token is single-use, covers the normalized report fields, and enforces the configured review delay. Delivery happens only after confirmation. Abuse and DMCA reports go to the abuse recipient role; privacy requests go to the DPO role. Each accepted submission sends one plain-text email from the configured sender, with the reporter address only in `Reply-To`, and never sends an automatic reply.

`GET /api/v1/server/auth/check` accepts only `Authorization: Bearer {token}`. It returns `200` with `data.kind` set to `operator` or `owner` for a valid credential, and `401` for a missing or invalid token. The check is rate-limited, does not update token activity, and never returns the token.

When `GET /api/v1/server/contact?security_id={id}` returns security-report fields, submit them to `POST /api/v1/server/contact` with `security_id` and the report fields (`researcher_gpg`, `component`, `component_other`, `endpoint`, `severity`, `summary`, `steps`, `impact`, `suggested_fix`, `cve_requested`, `disclosure_days`, `credit_preference`, `credit_name`, and `agreement`). The server revalidates the ID and applies the same two-step review flow; only the confirmed request allocates a `tracking_id` and enters the encrypted report pipeline. GPG URLs are limited to 2048 characters; a pasted key may contain up to 16384 Unicode characters. `credit_name` is required only when `credit_preference` is `handle`; `name` uses the submitted reporter name, and other preferences ignore `credit_name`. A successful confirmation returns a `tracking_id`, sends one best-effort maintainer notification, and may send one researcher acknowledgment. The acknowledgment contains only the tracking ID and private status URL, uses the configured sender, and is never retried; its failure does not fail the report submission.

Security-report text limits are counted in Unicode characters after trimming:

| Field | Maximum |
|-------|---------|
| `name` / `email` | 100 / 254 |
| `researcher_gpg` | 16384 (2048 when it is an HTTPS URL) |
| `component` / `component_other` | 255 |
| `endpoint` | 2048 |
| `summary` / `credit_name` | 200 / 100 |
| `steps` | 10000 |
| `impact` / `suggested_fix` | 5000 |

Enum, checkbox, number, generated and hidden fields have `max_length: null` in the metadata. `credit_name` is required only when `credit_preference` is `handle`; the API descriptor currently reports `required: false` because the shared field schema has no conditional requirement.

## Guest Preferences

Guest UI preferences (theme, language, list preferences) are cookie-based. The JSON mirror of the preferences form:

```bash
# Current preferences
curl -q -LSsf -H 'Accept: application/json' https://pste.us/api/v1/server/preferences

# Partial update: only the fields you send are changed
curl -q -LSsf -X POST https://pste.us/api/v1/server/preferences \
  -H 'Content-Type: application/json' \
  -d '{"theme":"light","lang":"es","cairnbin_pref_sort":"name"}'

# Export and import (stateless; the code or URL IS the preference values)
curl -q -LSsf -H 'Accept: application/json' https://pste.us/api/v1/server/preferences/sync
curl -q -LSsf 'https://pste.us/api/v1/server/preferences/sync/import?code=bGFuZz1mciZ0aGVtZT1kYXJr'
```

Every response carries `{"ok":true,"data":{"theme","lang","prefs"}}`; `prefs` is keyed by the bare preference key and is `{}` when none are set. Export at `/server/preferences/sync` adds `url` and `code`. Import and save add `applied` and `ignored` arrays of parameter names. Invalid values are listed in `ignored` instead of failing the request; API save returns `400 VALIDATION_FAILED` only when no supplied value was valid. When the browser has not accepted the Preferences cookie category, valid writes are ignored and the API response includes `consent_required: true`; the web route redirects with `consent_required=1` and shows a notice linking to the cookie-consent toggle. This flag is omitted when consent is not the reason writes were blocked. Only `theme`, `lang` and `cairnbin_pref_*` are ever read or written; consent and credential cookies are never part of the exchange. A non-empty import `code` overrides preference fields on the sync import route. A `code` submitted to the save route is ignored. The web `GET /server/preferences/sync/import` and `POST /server/preferences` or `/server/preferences/sync` answer `303 See Other`.

### Owner Token Management

The HTML page is `GET /server/preferences/tokens`. Its web action forms use the primary owner cookie and CSRF protection. The API mirror requires the primary owner's Bearer token; linked tokens cannot manage tokens.

Web actions that display a token return `303 See Other` to the matching card. A
one-use, 60-second HttpOnly, Secure, SameSite=Strict cookie identifies that
card; the redirected page decrypts and displays only that token for the page
load, then clears the cookie. The page response uses `Cache-Control: no-store`.
API actions return token secrets in their JSON response body without a redirect.

| Method | API route | Purpose |
|--------|-----------|---------|
| `GET` | `/api/v1/server/preferences/tokens` | List masked owner tokens |
| `POST` | `/api/v1/server/preferences/tokens/primary/reveal` | Reveal the primary token |
| `POST` | `/api/v1/server/preferences/tokens/primary/rotate` | Rotate the primary token |
| `POST` | `/api/v1/server/preferences/tokens` | Create a linked token |
| `POST` | `/api/v1/server/preferences/tokens/{id}/reveal` | Reveal a linked token |
| `POST` | `/api/v1/server/preferences/tokens/{id}/rotate` | Rotate a linked token |
| `PATCH` | `/api/v1/server/preferences/tokens/{id}` | Rename or change expiry |
| `DELETE` | `/api/v1/server/preferences/tokens/{id}` | Revoke a linked token |

Restore by pasting the primary token is web-only (`POST /server/preferences/token/restore`).

### Browser privacy controls

These HTML form actions are available to browser visitors and require the
page's CSRF token:

| Method | Route | Form fields | Result |
|--------|-------|-------------|--------|
| `POST` | `/server/consent` | `choice=accept`, `decline`, or `save`; for `save`, optional `preferences` and `analytics` | Saves essential and selected cookie categories in `cookie_consent`, then redirects to the same-site referring page or `/` |
| `POST` | `/server/ccpa` | `choice=opt-in` to clear the opt-out; any other value opts out | Sets or clears the one-year `ccpa_opt_out` cookie, then redirects to the same-site referring page or the privacy page |
| `POST` | `/server/announcements/dismiss` | `id`; optional same-site relative `return_to` | Adds the banner ID to `dismissed_announcements` for one year and redirects to `return_to` or `/` |

The consent form always preserves essential storage. Analytics consent is only
recorded when server-side tracking is configured. Choosing a narrower consent
state can trigger the configured `Clear-Site-Data` behavior.

## Server Operations

### Version

```http
GET /api/v1/server/version
```

Returns the server version and build information in the standard success
envelope. The endpoint is public.

### Scheduler

Scheduler status and manual task control are available only through the server
binary's `--maintenance scheduler` commands. There is no scheduler API route;
see [CLI](cli.md#scheduler-maintenance).

### Browser reports

```http
POST /api/v1/server/reports/{name}
```

`name` is `csp`, `nel`, `default`, `deprecation`, `intervention`, `crash`, or
`error`. `csp` accepts legacy `application/csp-report`; `error` accepts
`application/json`; the other names accept `application/reports+json`. Both configured
per-IP limits apply together: 60 reports per 60-second weighted window and 10
per 10-second weighted window by default. Supported media types receive an
empty `204` for valid or malformed payloads. Rate-limited requests receive an
empty `429` with `Retry-After`; unsupported media types receive `415`. Report
bodies and URLs are never logged or echoed. See
[Configuration](configuration.md) for `web.reports.*` settings.

### Internal metrics

Metrics are available only when `metrics.enabled` is enabled. Each
service endpoint is protected by its configured service-specific Bearer token;
these endpoints are intended for internal scrapers and are not public paste
API routes.

| Service | Canonical route | Aliases |
|---------|----------------|---------|
| Prometheus | `/server/metrics/prometheus` | `/server/metrics`, `/api/v1/server/metrics/prometheus`, `/api/v1/server/metrics`, `/api/metrics/prometheus`, `/api/metrics`, and `/metrics` |
| Grafana | `/server/metrics/grafana` | `/api/v1/server/metrics/grafana`, `/api/metrics/grafana` |
| Loki delivery status | `/server/metrics/loki` | `/api/v1/server/metrics/loki`, `/api/metrics/loki`, and `/metrics/loki` |

Root aliases `/metrics[/{service}]` also require `metrics.root.enabled`. The
Loki route returns read-only delivery status and never exposes log content,
target URLs, or credentials. Each route uses its service-specific Bearer token
unless `metrics.allow_unauthenticated` is explicitly enabled for a firewalled
internal network. Configure pull tokens with `metrics.prometheus.token`,
`metrics.grafana.token`, and `metrics.loki.token.pull` in `secrets.yml`; see
[Security](security.md) and [Configuration](configuration.md).

## OpenAPI / Swagger

Interactive API docs (Swagger UI) at `https://pste.us/server/docs/swagger`. The OpenAPI document is served at `https://pste.us/api/v1/server/swagger` with the unversioned alias `https://pste.us/api/swagger`.

## GraphQL

Endpoint: `https://pste.us/api/v1/server/graphql` (unversioned alias: `https://pste.us/api/graphql`). Interactive GraphiQL UI: `https://pste.us/server/docs/graphql`.

GraphQL is a public, read-only view of the eligible GET routes. It never accepts
owner, operator, or service credentials. A REST failure returns a GraphQL error
with the REST error code and HTTP status in `extensions`; a REST redirect is
reported as an error and is not followed. GraphQL responses use
`Cache-Control: private, no-store` because one GraphQL request may combine
public data with per-request state.

| Query field | REST GET | Result |
|-------------|----------|--------|
| `api`, `apiV1` | `/api`, `/api/v1` | API discovery metadata |
| `autodiscover` | `/api/autodiscover` | Client discovery metadata |
| `homepage` | `/api/v1/homepage` | Localized homepage content model |
| `pastes` | `/api/v1/pastes` | Public paste list; pagination and search arguments are available |
| `paste`, `pasteRaw` | `/api/v1/pastes/{id}`, `/api/v1/pastes/{id}/raw` | Paste data or literal content; link reads from `paste` return a redirect error |
| `health` | `/api/v1/server/healthz` | Health payload; dynamic `checks` and `stats` are key-sorted entry lists |
| `serverVersion` | `/api/v1/server/version` | Version and build metadata |
| `apiV1ServerAbout`, `apiV1ServerDpo`, `apiV1ServerHelp`, `apiV1ServerHelpMcp`, `apiV1ServerPrivacy`, `apiV1ServerSecurity`, `apiV1ServerSecurityPolicy`, `apiV1ServerSecurityThanks`, `apiV1ServerTerms` | Corresponding `/api/v1/server/*` GET routes | Public server information and documentation data |

The complete typed schema is generated from the route annotations and is
available in the repository at `src/graphql/schema.graphql`.

```graphql
# Get a paste
query {
  paste(id: "abc12345") {
    id
    title
    content
    language
    viewCount
    createdAt
  }
}

# List recent pastes
query {
  pastes(page: 1, limit: 20) {
    id
    title
    language
    views
    createdAt
  }
}
```

Mutations are not available via GraphQL — use REST for create and delete.

## Raw Body (curl -q -LSsf pipe)

```bash
echo "Hello" | curl -q -LSsf -X POST https://pste.us/api/v1/pastes \
  --data-binary @- -H 'Content-Type: text/plain'
```
