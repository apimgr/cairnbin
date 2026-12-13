# Compatibility

Cairnbin is a drop-in replacement for pastebin.com, microbin, lenpaste,
stikked, hastebin/haste-server, dpaste, 0x0.st, sprunge.us, ix.io, and
termbin/fiche. Existing scripts, CLIs, and
integrations targeting any of those services work against this server without
modification. The service has no user accounts; unused API and user-key fields
are accepted and ignored, while protocol-specific delete tokens remain required
to delete compat-created pastes.

## pastebin.com Routes

| Route | Behavior |
|-------|----------|
| `GET https://pste.us/{key}` | View paste |
| `GET https://pste.us/raw/{key}` | Raw paste text |
| `GET https://pste.us/archive` | Recent public pastes |
| `GET https://pste.us/trends` | Recent public pastes |

## pastebin.com API

| Route | Behavior |
|-------|----------|
| `POST https://pste.us/api/api_login.php` | Returns `"ANONYMOUS"` (HTTP 200) |
| `POST https://pste.us/api/api_post.php` | Create, list, delete pastes |
| `GET https://pste.us/api/api_raw.php?i={id}` | Raw paste text |

All `api_dev_key` and `api_user_key` fields are accepted but ignored.

**`api_post.php` options:**

| `api_option` | Action |
|---|---|
| `paste` | Create paste |
| `list` | Return recent public pastes as XML |
| `delete` | Delete paste (token via `api_user_key`) |
| `userdetails` | Returns stub anonymous user record |

## microbin Routes

| Route | Behavior |
|-------|----------|
| `POST https://pste.us/api/v1/pasta` | Create paste (form, multipart, or JSON: `content`, `title`, `visibility`, `expiry`, `burn_after`); `curl -q -LSsf -d "content=Hello" https://pste.us/api/v1/pasta` |
| `GET https://pste.us/api/v1/pasta` | List pastes |
| `GET https://pste.us/api/v1/pasta/{id}` | Retrieve a paste |
| `DELETE https://pste.us/api/v1/pasta/{id}` | Delete a paste |
| `POST https://pste.us/upload` | Create paste from the MicroBin multipart form; redirects to `/upload/{id}` |
| `GET https://pste.us/upload/{id}` | View paste |
| `GET https://pste.us/p/{id}` | View paste |
| `GET https://pste.us/raw/{id}` | Raw text |
| `GET https://pste.us/url/{id}` | Redirect if content is URL |
| `GET https://pste.us/u/{id}` | Microbin short-link alias; redirect if content is URL |
| `GET https://pste.us/file/{id}` | Download paste |
| `GET https://pste.us/qr/{id}` | QR code page |
| `GET https://pste.us/qr/{id}/image` | QR code PNG image |
| `GET https://pste.us/recent` | Recent public pastes |
| `GET https://pste.us/list` | Recent public pastes |
| `GET https://pste.us/remove/{id}` | Delete the paste and redirect to `/list` |
| `POST https://pste.us/remove/{id}` | MicroBin-shaped not-found response (password deletion is unsupported) |
| `GET https://pste.us/guide` | MicroBin-shaped not-found page (HTTP 200) |

Routes that Cairnbin does not implement return MicroBin's not-found response
shape. The native paste view and deletion form are at `/pastes/{id}` and
`/pastes/{id}/delete`. The complete method-by-method route inventory is in
[`IDEA.md`](../IDEA.md#microbin-route-compatibility-inventory).

## lenpaste Routes

| Route | Behavior |
|-------|----------|
| `POST https://pste.us/` | Create paste; redirect to `/{id}` |
| `GET https://pste.us/{status}` on `mb.` host | Render the MicroBin create page with the path segment as status, regardless of whether it is a paste ID |
| `GET https://pste.us/{id}` on `pb.` or `lp.` host | View an existing paste ID |
| `GET https://pste.us/raw/{id}` | Raw text |
| `GET https://pste.us/dl/{id}` | Download |
| `GET https://pste.us/emb/{id}` | Embedded view |
| `POST https://pste.us/api/new`, `POST https://pste.us/api/v1/new` | Create paste (form: `title`, `body`, `syntax`, `expiration` seconds, `oneUse`); returns `{"id","url","deleteToken"}` — `curl -q -LSsf -d "body=Hello&expiration=86400" https://pste.us/api/new` |
| `GET https://pste.us/api/get?id=`, `GET https://pste.us/api/v1/get?id=` | Get paste JSON |
| `GET` or `DELETE https://pste.us/api/remove?id=&deleteToken=` | Delete with the compat delete token |
| `GET https://pste.us/api/list` | List pastes |
| `GET https://pste.us/api/v1/getServerInfo` | Server info JSON |
| `GET https://pste.us/about` | Redirect to `/server/about` |
| `GET https://pste.us/emb_help/` | Redirect to `/server/help` |

## stikked Routes

| Route | Behavior |
|-------|----------|
| `POST https://pste.us/api/create` | Create paste (form fields `text`, `title`, `lang`, `expire` minutes, `private=1`); responds with a plain-text `/view/{id}` URL, or `Error: <msg>` |
| `GET https://pste.us/api/paste/{id}` | Paste metadata + raw body as JSON |

`name` and `apikey` fields are accepted and ignored.

## hastebin / haste-server Routes

| Route | Behavior |
|-------|----------|
| `POST https://pste.us/documents` | Create from a raw request body or multipart `data` field; accepts empty content and responds `{"key": "{id}"}` |
| `GET https://pste.us/documents/{id}` | Responds `{"key": "{id}", "data": "..."}` |

`GET /raw/{id}` is shared by the raw-content compatibility routes. The native
raw page is at `/pastes/{id}/raw`; see the IDEA collision table for differences
in error bodies across targets.

The target default key length is 10; create bodies are capped at 400,000 characters.

## dpaste Routes

| Route | Behavior |
|-------|----------|
| `POST https://pste.us/api/` | Create paste (form fields `content`, `lexer`/`syntax`/`filename`, `expires` days) |
| `POST https://pste.us/api/v2/` | Same as `/api/` |

`format=url` returns a bare URL, `format=json` returns `{"url","content","lexer"}`, and the default returns a quoted URL string.

## curl-upload Family (sprunge / 0x0 / ix.io)

| Route | Behavior |
|-------|----------|
| `POST https://pste.us/` (field `file=@-`) | Create from multipart file; raw `/raw/{id}` URL returned, delete token in `X-Token` header |
| `POST https://pste.us/` (field `sprunge=` or `f:1=`) | Create from form field; returns the raw paste URL |

The `expires` field (hours) is honored for the file-upload form. Bodies are capped at 10 MiB.

## termbin / fiche (raw TCP)

A raw-TCP listener speaking the termbin/fiche protocol is enabled by default on port `9999`. Disable it with `termbin.enabled: false` in `server.yml` or a drop-in. Pipe content over a socket and receive the paste URL back:

```bash
echo "hello" | nc pste.us 9999
```

Uploads are capped at `termbin.max_size` bytes (default 32768), with an idle/read timeout of `termbin.timeout` (default `5s`). Configure via `termbin.enabled`, `termbin.port`, `termbin.max_size`, and `termbin.timeout`.

## Auth Stub Routes

These routes exist for clients that probe unsupported account or legacy
authentication paths. No authentication is performed; each route redirects
to `/`.

| Route | Response |
|-------|----------|
| `GET https://pste.us/login` | 302 → `/` |
| `GET https://pste.us/register` | 302 → `/` |
| `POST https://pste.us/login` | 302 → `/` |
| `POST https://pste.us/register` | 302 → `/` |
| `GET https://pste.us/logout` | 302 → `/` |
| `POST https://pste.us/logout` | 302 → `/` |
| `GET https://pste.us/settings` | 302 → `/` |
| `POST https://pste.us/settings` | 302 → `/` |
| `GET https://pste.us/server/auth/login` | 302 → `/` |
| `POST https://pste.us/server/auth/login` | 302 → `/` |
| `GET` or `POST https://pste.us/server/auth/register` | 302 → `/` |
| `GET` or `POST https://pste.us/server/auth/logout` | 302 → `/` |
| `GET` or `POST https://pste.us/server/auth/settings` | 302 → `/` |
| `GET https://pste.us/auth/{id}` | MicroBin-shaped not-found page (HTTP 200) |
| `GET https://pste.us/auth_raw/{id}` | MicroBin-shaped not-found page (HTTP 200) |
| `GET https://pste.us/auth_remove_private/{id}` | MicroBin-shaped not-found page (HTTP 200) |

## Authentication and CSRF

Every compat create route is anonymous and tokenless: no `Authorization` header, cookie, or CSRF token is needed, and any API key a protocol supplies is accepted and ignored. The whole `/api/*` tree, `POST /documents`, `POST /upload`, and `POST /` are exempt from CSRF validation; browser form routes such as `POST /pastes` still require the CSRF token.

Target-specific host labels select a target only from the trusted effective
Host, never from `Accept` or `User-Agent`: `pb`/`cairnbin`, `lp`/`lenpaste`,
`sk`/`stikked`, `hb`/`hastebin`, `dp`/`dpaste`, and `mb`/`microbin`. Curl
upload targets use `tb`/`termbin`, `ix`, `sprunge`, and `0x0`/`st`. These
labels are available to compatibility handlers when shared paths have
target-specific response shapes.
