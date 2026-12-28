// Package swagger provides OpenAPI 3.0.3 spec generation and a self-contained
// Swagger UI viewer for the cairnbin API. No external CDN assets are used.
package swagger

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/apimgr/cairnbin/src/common/buildinfo"
	"github.com/apimgr/cairnbin/src/common/httputil"
	"github.com/apimgr/cairnbin/src/common/i18n"
)

//go:embed openapi.json
var openAPISnapshot embed.FS

// Handler serves OpenAPI-related endpoints.
// JSON spec: GET /api/v1/server/swagger
// HTML UI:   GET /server/docs/swagger
type Handler struct {
	title   string
	version string
	// apiVersion is the {api_version} route segment (PART 14); defaults to "v1".
	apiVersion string
	// Absolute static override; path-only baseurl values are handled by baseURLFn.
	baseURL string
	// Dynamic trusted resolver; used when baseURL is empty or a path prefix.
	baseURLFn func(*http.Request) string
	// assetPrefixFn resolves the {baseurl} path prefix (PART 12) for
	// static asset links (CSS/JS); returns "" when unset.
	assetPrefixFn func(*http.Request) string
	// runtimeCSSURLFn resolves runtime.css with the live configuration stamp.
	runtimeCSSURLFn func(string, string) string
	// themeFn resolves the project-wide theme (dark/light/auto) for the
	// current request so the viewer renders class="theme-{mode}" in sync
	// with the rest of the site; returns "dark" when unset.
	themeFn func(*http.Request) string
	// csrfTokenFn resolves the CSRF token bound to the request's csrf_token
	// cookie, used by the no-JS theme-toggle POST form; returns "" when unset.
	csrfTokenFn  func(*http.Request) string
	languageFn   func(*http.Request) string
	pageRenderer func(http.ResponseWriter, *http.Request, string, string, string, string)
}

// New creates a Handler. baseURL can be left empty to auto-detect from the request.
// apiVersion is the {api_version} route segment (e.g. "v1"); empty defaults to "v1".
func New(title, version, baseURL, apiVersion string) *Handler {
	if apiVersion == "" {
		apiVersion = "v1"
	}
	return &Handler{title: title, version: version, baseURL: baseURL, apiVersion: apiVersion}
}

// SetBaseURLResolver registers a trusted dynamic base-URL resolver.
// When set, it is called instead of the bare request-header fallback when
// baseURL is empty or a path prefix. The resolver is expected to honour
// the PART 12 trusted-proxy rules (e.g. Server.baseURL).
func (h *Handler) SetBaseURLResolver(fn func(*http.Request) string) {
	h.baseURLFn = fn
}

// SetAssetPrefixResolver registers the {baseurl} path-prefix resolver used to
// build the CSS/JS asset links emitted by the UI (PART 12 baseurl resolution).
func (h *Handler) SetAssetPrefixResolver(fn func(*http.Request) string) {
	h.assetPrefixFn = fn
}

// SetRuntimeCSSURLResolver registers the configuration-aware runtime.css URL.
func (h *Handler) SetRuntimeCSSURLResolver(fn func(string, string) string) {
	h.runtimeCSSURLFn = fn
}

func (h *Handler) runtimeCSSURL(prefix, path string) string {
	if h.runtimeCSSURLFn != nil {
		return h.runtimeCSSURLFn(prefix, path)
	}
	return buildinfo.AssetURL(prefix, path)
}

// assetPrefix returns the resolved baseurl path prefix, or "" when unset.
func (h *Handler) assetPrefix(r *http.Request) string {
	if h.assetPrefixFn == nil {
		return ""
	}
	return h.assetPrefixFn(r)
}

// SetThemeResolver registers the project-wide theme resolver (reads the same
// `theme` cookie the rest of the site uses) so the Swagger UI viewer stays
// synchronized with the site-wide theme toggle instead of keeping its own
// independent state.
func (h *Handler) SetThemeResolver(fn func(*http.Request) string) {
	h.themeFn = fn
}

// theme returns the resolved theme mode ("dark", "light", or "auto"),
// defaulting to "dark" when no resolver is registered.
func (h *Handler) theme(r *http.Request) string {
	if h.themeFn == nil {
		return "dark"
	}
	if t := h.themeFn(r); t != "" {
		return t
	}
	return "dark"
}

// SetCSRFTokenResolver registers the CSRF token resolver used by the no-JS
// theme-toggle POST form (double-submit cookie pattern, PART 16).
func (h *Handler) SetCSRFTokenResolver(fn func(*http.Request) string) {
	h.csrfTokenFn = fn
}

// SetLanguageResolver registers the request language used for human-readable
// OpenAPI annotation text. Operation IDs and schema property names stay stable.
func (h *Handler) SetLanguageResolver(fn func(*http.Request) string) {
	h.languageFn = fn
}

// SetPageRenderer lets the server place the interactive viewer inside its
// shared public page layout.
func (h *Handler) SetPageRenderer(fn func(http.ResponseWriter, *http.Request, string, string, string, string)) {
	h.pageRenderer = fn
}

// csrfToken returns the resolved CSRF token, or "" when unset.
func (h *Handler) csrfToken(r *http.Request) string {
	if h.csrfTokenFn == nil {
		return ""
	}
	return h.csrfTokenFn(r)
}

// ServeSpec writes the OpenAPI 3.0.3 JSON specification.
// SetEscapeHTML(false) prevents < > & in description fields from being mangled.
func (h *Handler) ServeSpec(w http.ResponseWriter, r *http.Request) {
	lang := "en"
	if h.languageFn != nil {
		lang = h.languageFn(r)
	}
	spec, specErr := h.embeddedSpec(h.resolveBase(r), lang)
	if specErr != nil {
		http.Error(w, i18n.Translate(lang, "swagger.spec_generation_error"), http.StatusInternalServerError)
		return
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(spec); err != nil {
		// The spec endpoint is consumed by machines, so the failure body is
		// the canonical PART 14 JSON envelope rather than bare text.
		httputil.WriteJSON(w, http.StatusInternalServerError, map[string]any{
			"ok":      false,
			"error":   "SERVER_ERROR",
			"message": i18n.Translate(lang, "swagger.spec_generation_error"),
		})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func (h *Handler) embeddedSpec(base, lang string) (map[string]interface{}, error) {
	asset, err := openAPISnapshot.ReadFile("openapi.json")
	if err != nil {
		return nil, err
	}
	var spec map[string]interface{}
	if err := json.Unmarshal(asset, &spec); err != nil {
		return nil, err
	}
	info, _ := spec["info"].(map[string]interface{})
	if info == nil {
		info = map[string]interface{}{}
		spec["info"] = info
	}
	info["title"], info["version"], info["description"] = h.title, h.version, i18n.Translate(lang, "swagger.info_description")
	if base == "" {
		delete(spec, "servers")
	} else {
		spec["servers"] = []map[string]interface{}{{"url": base, "description": i18n.Translate(lang, "swagger.this_server")}}
	}
	spec["tags"] = []map[string]interface{}{
		{"name": i18n.Translate(lang, annotationKey("pastes")), "description": i18n.Translate(lang, "swagger.tag_pastes")},
		{"name": i18n.Translate(lang, annotationKey("server")), "description": i18n.Translate(lang, "swagger.tag_server")},
	}
	paths, _ := spec["paths"].(map[string]interface{})
	for _, route := range LocalizedRoutes(h.apiVersion, lang) {
		pathItem, _ := paths[route.Path].(map[string]interface{})
		operation, _ := pathItem[strings.ToLower(route.Method)].(map[string]interface{})
		if operation == nil {
			continue
		}
		operation["summary"], operation["description"], operation["tags"] = route.Summary, route.Description, []string{route.Tag}
		params, _ := operation["parameters"].([]interface{})
		for _, item := range params {
			param, _ := item.(map[string]interface{})
			if param == nil {
				continue
			}
			for _, definition := range route.Params {
				if param["name"] == definition.Name && param["in"] == definition.In {
					param["description"], param["schema"] = definition.Description, definition.Schema
					break
				}
			}
		}
		if requestBody, ok := operation["requestBody"].(map[string]interface{}); ok && route.Body != nil {
			requestBody["description"] = route.Body.Description
			if content, ok := requestBody["content"].(map[string]interface{}); ok {
				if media, ok := content[route.Body.ContentType].(map[string]interface{}); ok {
					media["schema"] = route.Body.Schema
				}
			}
		}
		if responses, ok := operation["responses"].(map[string]interface{}); ok {
			for code, definition := range route.Responses {
				response, ok := responses[strconv.Itoa(code)].(map[string]interface{})
				if !ok {
					continue
				}
				response["description"] = definition.Description
				if definition.ContentType != "" && definition.Schema != nil {
					content, _ := response["content"].(map[string]interface{})
					if content == nil {
						content = map[string]interface{}{}
						response["content"] = content
					}
					media, _ := content[definition.ContentType].(map[string]interface{})
					if media == nil {
						media = map[string]interface{}{}
						content[definition.ContentType] = media
					}
					media["schema"] = definition.Schema
				}
			}
		}
	}
	return spec, nil
}

// ServeUI writes the HTML Swagger viewer shell. The server-rendered fallback
// remains visible to text browsers; interactive browsers load the pinned
// vendor bundle and route-specific startup file from same-origin static assets.
func (h *Handler) ServeUI(w http.ResponseWriter, r *http.Request) {
	specURL := h.assetPrefix(r) + "/api/swagger?lang=" + url.QueryEscape(i18n.LangFromRequest(r))
	if h.pageRenderer != nil {
		lang := i18n.LangFromRequest(r)
		var content string
		if httputil.IsTextBrowser(r) {
			content = `<p>` + html.EscapeString(i18n.Translate(lang, "docs.javascript_fallback")) + `</p>` + h.operationListHTML(lang)
		} else {
			content = `<div class="swagger-ui" id="app" data-spec-url="` + html.EscapeString(specURL) + `"><p class="loading-message">` + html.EscapeString(i18n.Translate(lang, "swagger.loading")) + `</p></div><noscript><p>` + html.EscapeString(i18n.Translate(lang, "docs.javascript_fallback")) + `</p>` + h.operationListHTML(lang) + `</noscript>`
		}
		h.pageRenderer(w, r, i18n.Translate(lang, "swagger.ui_title"), i18n.Translate(lang, "swagger.info_description"), h.title, content)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// HTML is never cached; the build-stamp ETag makes an intermediary that
	// ignores no-store revalidate anyway (AI.md PART 9, line 13287).
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("ETag", `"`+buildinfo.AssetStamp()+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, h.renderUI(r, specURL))
}

// operationListHTML renders the text-browser fallback from the same localized
// route annotations used to build the OpenAPI document.
func (h *Handler) operationListHTML(lang string) string {
	var out strings.Builder
	out.WriteString(`<ul>`)
	for _, route := range localizeRoutes(Routes(h.apiVersion), lang) {
		fmt.Fprintf(&out, `<li><strong>%s</strong> <code>%s</code> — %s</li>`, html.EscapeString(route.Method), html.EscapeString(route.Path), html.EscapeString(route.Summary))
	}
	out.WriteString(`</ul>`)
	return out.String()
}

// resolveBase returns the effective base URL for the current request.
// Absolute static baseURL takes priority, then the trusted resolver, then the
// request origin plus any path-only baseURL prefix.
// X-Forwarded-* headers are never read here; the resolver (e.g. Server.baseURL)
// applies the PART 12 trusted-proxy gate instead (header-spoofing guard).
func (h *Handler) resolveBase(r *http.Request) string {
	if h.baseURL != "" && !strings.HasPrefix(h.baseURL, "/") {
		return h.baseURL
	}
	if h.baseURLFn != nil {
		return h.baseURLFn(r)
	}
	if r.Host == "" {
		return ""
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host + strings.TrimRight(h.baseURL, "/")
}

// buildSpec generates the OpenAPI 3.0.3 document from the route annotations.
func (h *Handler) buildSpec(base string, languages ...string) map[string]interface{} {
	lang := "en"
	if len(languages) > 0 && languages[0] != "" {
		lang = languages[0]
	}
	paths := map[string]interface{}{}
	for _, route := range localizeRoutes(Routes(h.apiVersion), lang) {
		p, ok := paths[route.Path].(map[string]interface{})
		if !ok {
			p = map[string]interface{}{}
		}

		id := route.OperationID
		if id == "" {
			id = operationID(route.Method, route.Path)
		}
		op := map[string]interface{}{
			"summary":     route.Summary,
			"description": route.Description,
			"tags":        []string{route.Tag},
			"operationId": id,
		}

		if len(route.Params) > 0 {
			params := make([]map[string]interface{}, 0, len(route.Params))
			for _, param := range route.Params {
				p := map[string]interface{}{
					"name":        param.Name,
					"in":          param.In,
					"required":    param.Required,
					"description": param.Description,
					"schema":      param.Schema,
				}
				params = append(params, p)
			}
			op["parameters"] = params
		}

		if route.Body != nil {
			op["requestBody"] = map[string]interface{}{
				"required":    route.Body.Required,
				"description": route.Body.Description,
				"content": map[string]interface{}{
					route.Body.ContentType: map[string]interface{}{
						"schema": route.Body.Schema,
					},
				},
			}
		}

		if len(route.Responses) > 0 {
			responses := map[string]interface{}{}
			for code, resp := range route.Responses {
				r := map[string]interface{}{"description": resp.Description}
				if resp.ContentType != "" && resp.Schema != nil {
					r["content"] = map[string]interface{}{
						resp.ContentType: map[string]interface{}{
							"schema": resp.Schema,
						},
					}
				}
				responses[fmt.Sprintf("%d", code)] = r
			}
			op["responses"] = responses
		}

		p[strings.ToLower(route.Method)] = op
		paths[route.Path] = p
	}

	spec := map[string]interface{}{
		"openapi": "3.0.3",
		"info": map[string]interface{}{
			"title":       h.title,
			"version":     h.version,
			"description": i18n.Translate(lang, "swagger.info_description"),
			"license": map[string]interface{}{
				"name": "MIT",
				"url":  "https://opensource.org/licenses/MIT",
			},
		},
		"servers": []map[string]interface{}{
			{"url": base, "description": i18n.Translate(lang, "swagger.this_server")},
		},
		"tags": []map[string]interface{}{
			{"name": i18n.Translate(lang, annotationKey("pastes")), "description": i18n.Translate(lang, "swagger.tag_pastes")},
			{"name": i18n.Translate(lang, annotationKey("server")), "description": i18n.Translate(lang, "swagger.tag_server")},
		},
		"paths": paths,
	}
	if base == "" {
		delete(spec, "servers")
	}
	return spec
}

// SnapshotJSON returns the canonical English OpenAPI source snapshot without
// request-specific server URLs. Its output is stable and suitable for a
// generated candidate comparison.
func SnapshotJSON(title, version, apiVersion string) ([]byte, error) {
	if apiVersion == "" {
		apiVersion = "v1"
	}
	h := New(title, version, "", apiVersion)
	return json.MarshalIndent(h.buildSpec("", "en"), "", "  ")
}

// operationID produces a unique, human-readable operation ID from method + path.
func operationID(method, path string) string {
	// e.g. GET /api/v1/pastes/{id} → getApiV1PastesId
	parts := strings.Split(strings.Trim(path, "/"), "/")
	out := strings.ToLower(method)
	for _, p := range parts {
		p = strings.Trim(p, "{}")
		if p == "" {
			continue
		}
		out += strings.ToUpper(p[:1]) + p[1:]
	}
	if strings.HasSuffix(path, "/") && path != "/" {
		out += "TrailingSlash"
	}
	return out
}

// OperationID returns the deterministic operation identifier used when a
// route annotation does not provide an explicit identifier.
func OperationID(method, path string) string { return operationID(method, path) }

// renderUI returns the Swagger UI viewer shell. Component styling lives in
// the shared static/css/components.css stylesheet and behaviour in the
// site's single JS file (static/js/app.js) — PART 16 forbids inline
// <style>/<script> and inline event-handler attributes, and the CSP ships
// script-src 'self' only. The theme class and toggle form mirror the
// project-wide mechanism (server-rendered `theme` cookie + POST to
// /server/preferences) so this viewer never keeps independent theme state.
func (h *Handler) renderUI(r *http.Request, specURL string) string {
	rawAssetPrefix := h.assetPrefix(r)
	assetPrefix := html.EscapeString(rawAssetPrefix)
	theme := h.theme(r)
	lang := i18n.LangFromRequest(r)
	t := func(key string) string { return html.EscapeString(i18n.Translate(lang, key)) }
	title := html.EscapeString(h.title)
	version := html.EscapeString(h.version)
	specURL = html.EscapeString(specURL)
	return `<!DOCTYPE html>
<html lang="` + html.EscapeString(lang) + `" dir="` + html.EscapeString(i18n.Direction(lang)) + `" class="theme-` + html.EscapeString(theme) + `">
  <head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0">
    <title>` + title + ` — ` + t("swagger.ui_title") + `</title>
    <link rel="stylesheet" href="` + html.EscapeString(buildinfo.AssetURL(rawAssetPrefix, "/static/css/common.css")) + `">
    <link rel="stylesheet" href="` + html.EscapeString(h.runtimeCSSURL(rawAssetPrefix, "/static/css/runtime.css")) + `">
    <link rel="stylesheet" href="` + html.EscapeString(buildinfo.AssetURL(rawAssetPrefix, "/static/css/components.css")) + `">
    <link rel="stylesheet" href="` + html.EscapeString(buildinfo.AssetURL(rawAssetPrefix, "/static/css/swagger-theme.css")) + `">
  </head>
  <body class="swagger-page">
    <a href="#app" class="skip-link">` + t("nav.skip_to_content") + `</a>
    <header class="header">
      <nav class="nav" aria-label="` + t("nav.main_navigation") + `">
        <a href="` + assetPrefix + `/" class="nav-brand">
          <div class="nav-brand-icon">📋</div>
          <span>` + title + ` <span class="version">v` + version + `</span></span>
        </a>
        <div class="nav-links">
          <a href="` + assetPrefix + `/" class="nav-link">` + t("nav.home") + `</a>
          <a href="` + assetPrefix + `/create" class="nav-link">` + t("nav.create") + `</a>
          <a href="` + assetPrefix + `/recent" class="nav-link">` + t("nav.recent") + `</a>
          <a href="` + assetPrefix + `/server/docs/graphql" class="nav-link">` + t("nav.graphql") + `</a>
          <form class="theme-toggle-form" method="post" action="` + assetPrefix + `/server/preferences"><input type="hidden" name="csrf_token" value="` + html.EscapeString(h.csrfToken(r)) + `"><input type="hidden" name="theme" value="` + html.EscapeString(nextTheme(theme)) + `"><button type="submit" class="theme-button" data-theme-toggle aria-label="` + t("theme.toggle") + `">🌙</button></form>
        </div>
      </nav>
    </header>
    <main class="swagger-ui" id="app" data-spec-url="` + specURL + `">
      <p class="loading-message">` + t("swagger.loading") + `</p>
    </main>
    <footer class="footer">
      <div class="footer-content">
        <nav class="footer-links" aria-label="` + t("footer.navigation") + `">
          <a href="` + assetPrefix + `/server/about" class="footer-link">` + t("footer.about") + `</a>
          <span class="footer-sep" aria-hidden="true">·</span>
          <a href="` + assetPrefix + `/server/privacy" class="footer-link">` + t("footer.privacy") + `</a>
          <span class="footer-sep" aria-hidden="true">·</span>
          <a href="` + assetPrefix + `/server/contact" class="footer-link">` + t("footer.contact") + `</a>
          <span class="footer-sep" aria-hidden="true">·</span>
          <a href="` + assetPrefix + `/server/help" class="footer-link">` + t("footer.help") + `</a>
        </nav>
        <div class="footer-made">
          <a href="https://github.com/apimgr/cairnbin" target="_blank" rel="noopener noreferrer" class="footer-repo">` + t("footer.made_with") + ` Go</a> ❤️
          <span class="footer-sep" aria-hidden="true">·</span>
          <span class="footer-version">v` + version + `</span>
        </div>
      </div>
    </footer>
    <script src="` + html.EscapeString(buildinfo.AssetURL(rawAssetPrefix, "/static/js/app.js")) + `"></script>
  </body>
</html>
`
}
