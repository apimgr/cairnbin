package graphql

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"strings"

	"github.com/apimgr/cairnbin/src/common/buildinfo"
	"github.com/apimgr/cairnbin/src/common/httputil"
	"github.com/apimgr/cairnbin/src/common/i18n"
	graphqlgo "github.com/graphql-go/graphql"
)

// Handler handles both the GraphQL POST API and the GraphiQL browser UI.
type Handler struct {
	resolver   *Resolver
	title      string
	apiVersion string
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
	csrfTokenFn        func(*http.Request) string
	pageRenderer       func(http.ResponseWriter, *http.Request, string, string, string, string)
	contentRestriction func(*http.Request, string) bool
	publicGETHandler http.Handler
}

// SetPublicGETHandler installs the server's public router for field resolvers.
// The GraphQL layer calls only eligible annotated GET routes and never forwards
// cookies or authorization headers.
func (h *Handler) SetPublicGETHandler(handler http.Handler) { h.publicGETHandler = handler }

// New creates a Handler using the given database and site title.
func New(db DB, title string) *Handler {
	return &Handler{
		resolver:   NewResolver(db),
		title:      title,
		apiVersion: "v1",
	}
}

// SetAPIVersion sets the versioned endpoint used by the no-JavaScript query form.
func (h *Handler) SetAPIVersion(version string) {
	if version != "" {
		h.apiVersion = version
	}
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
// `theme` cookie the rest of the site uses) so the GraphiQL viewer stays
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

// SetPageRenderer lets the server place the interactive viewer inside its
// shared public page layout.
func (h *Handler) SetPageRenderer(fn func(http.ResponseWriter, *http.Request, string, string, string, string)) {
	h.pageRenderer = fn
}

// SetContentRestriction injects the request's GeoIP content policy.
func (h *Handler) SetContentRestriction(fn func(*http.Request, string) bool) {
	h.contentRestriction = fn
}

// csrfToken returns the resolved CSRF token, or "" when unset.
func (h *Handler) csrfToken(r *http.Request) string {
	if h.csrfTokenFn == nil {
		return ""
	}
	return h.csrfTokenFn(r)
}

// ServeHTTP dispatches GET (GraphiQL UI) and POST (GraphQL query) requests.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if q := r.URL.Query().Get("query"); q != "" {
			variables, err := parseGraphQLVariables(r.URL.Query().Get("variables"))
			if err != nil {
				writeGraphQLError(w, http.StatusBadRequest, "invalid variables JSON", "INVALID_REQUEST", http.StatusBadRequest, false)
				return
			}
			h.serveQuery(w, r, q, r.URL.Query().Get("operationName"), variables)
			return
		}
		if r.URL.Path == "/server/docs/graphql" {
			h.serveUI(w, r)
			return
		}
		writeGraphQLError(w, http.StatusUnprocessableEntity, "Missing required query parameter: query", "VALIDATION_FAILED", http.StatusUnprocessableEntity, false)
	case http.MethodPost:
		h.servePost(w, r)
	default:
		w.Header().Set("Allow", "GET, POST")
		writeGraphQLError(w, http.StatusMethodNotAllowed, "method not allowed", "METHOD_NOT_ALLOWED", http.StatusMethodNotAllowed, false)
	}
}

// servePost decodes a JSON-encoded GraphQL request and executes it.
func (h *Handler) servePost(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Query         string                 `json:"query"`
		OperationName string                 `json:"operationName"`
		Variables     map[string]interface{} `json:"variables"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&body); err != nil {
		writeGraphQLError(w, http.StatusBadRequest, "invalid JSON: "+err.Error(), "INVALID_REQUEST", http.StatusBadRequest, false)
		return
	}
	if body.Query == "" {
		writeGraphQLError(w, http.StatusBadRequest, "Missing required query parameter: query", "VALIDATION_FAILED", http.StatusBadRequest, false)
		return
	}
	h.serveQuery(w, r, body.Query, body.OperationName, body.Variables)
}

// serveQuery executes a query and writes the GraphQL response.
func (h *Handler) serveQuery(w http.ResponseWriter, r *http.Request, query, operationName string, vars map[string]interface{}) {
	var restricted func(string) bool
	if h.contentRestriction != nil {
		restricted = func(id string) bool { return h.contentRestriction(r, id) }
	}
	schema, extensionsFor, err := buildExecutableSchema(h.resolver, i18n.LangFromRequest(r), h.apiVersion, h.publicGETHandler, r, restricted)
	if err != nil {
		writeGraphQLError(w, http.StatusInternalServerError, "GraphQL schema is unavailable", "INTERNAL_ERROR", http.StatusInternalServerError, false)
		return
	}
	result := graphqlgo.Do(graphqlgo.Params{Schema: schema, RequestString: query, OperationName: operationName, VariableValues: vars, Context: r.Context()})
	resp := map[string]interface{}{"data": result.Data}
	if len(result.Errors) > 0 {
		errs := make([]map[string]interface{}, 0, len(result.Errors))
		for _, item := range result.Errors {
			err := map[string]interface{}{"message": item.Message}
			extensions := item.Extensions
			if len(extensions) == 0 && extensionsFor != nil {
				extensions = extensionsFor(item.Message)
			}
			if len(extensions) > 0 {
				err["extensions"] = extensions
			}
			errs = append(errs, err)
		}
		resp["errors"] = errs
	}
	w.Header().Set("Cache-Control", "public, max-age=60")
	writeJSON(w, http.StatusOK, resp)
}

func parseGraphQLVariables(raw string) (map[string]interface{}, error) {
	if strings.TrimSpace(raw) == "" { return nil, nil }
	variables := map[string]interface{}{}
	if err := json.Unmarshal([]byte(raw), &variables); err != nil { return nil, err }
	return variables, nil
}

func writeGraphQLError(w http.ResponseWriter, httpStatus int, message, code string, status int, includeData bool) {
	graphqlError := map[string]interface{}{
		"message": message,
		"extensions": map[string]interface{}{"code": code, "status": status},
	}
	response := map[string]interface{}{"errors": []map[string]interface{}{graphqlError}}
	if includeData {
		response["data"] = nil
	}
	writeJSON(w, httpStatus, response)
}

// serveUI renders the self-contained GraphiQL HTML interface.
func (h *Handler) serveUI(w http.ResponseWriter, r *http.Request) {
	if h.pageRenderer != nil {
		lang := i18n.LangFromRequest(r)
		content := h.renderViewerContent(r)
		title := i18n.TranslateFormat(lang, "graphql.title", i18n.Args("app_name", h.title))
		h.pageRenderer(w, r, title, i18n.Translate(lang, "graphql.description"), i18n.Translate(lang, "graphql.query"), content)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// HTML is never cached; the build-stamp ETag makes an intermediary that
	// ignores no-store revalidate anyway (AI.md PART 9, line 13287).
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("ETag", `"`+buildinfo.AssetStamp()+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, h.renderUI(r))
}

func (h *Handler) renderViewerContent(r *http.Request) string {
	prefix := h.assetPrefix(r)
	lang := i18n.LangFromRequest(r)
	t := func(key string) string { return escapeHTML(i18n.Translate(lang, key)) }
	endpoint := escapeHTML(prefix + "/api/" + h.apiVersion + "/server/graphql")
	fallback := `<p>` + t("docs.javascript_fallback") + `</p><form method="get" action="` + endpoint + `"><label class="form-group-label" for="graphql-query-fallback-input">` + t("graphql.query") + `</label><textarea class="input" id="graphql-query-fallback-input" name="query" required>{ pastes(page: 1, limit: 5) { id title language contentType views burnAfter createdAt } }</textarea><button class="btn btn-primary" type="submit">` + t("graphql.run") + `</button></form>`
	if httputil.IsTextBrowser(r) {
		return fallback
	}
	return `<div class="graphiql-mount" id="graphiql" data-api-url="` + endpoint + `"></div><noscript>` + fallback + `</noscript>`
}

// writeJSON encodes v as indented JSON and writes it to w.
// SetEscapeHTML(false) prevents < > & from being mangled to < > &.
func writeJSON(w http.ResponseWriter, code int, v interface{}) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		w.Header().Set("Content-Type", "application/graphql-response+json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"errors":[{"message":"internal server error"}]}` + "\n"))
		return
	}
	w.Header().Set("Content-Type", "application/graphql-response+json; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write(buf.Bytes())
}

// renderUI returns the standalone GraphiQL fallback shell. The public server
// renderer supplies the shared page chrome and route-specific viewer assets;
// this fallback keeps theme state in sync through the server-rendered theme
// class and POST form.
func (h *Handler) renderUI(r *http.Request) string {
	prefix := h.assetPrefix(r)
	theme := h.theme(r)
	lang := i18n.LangFromRequest(r)
	direction := i18n.Direction(lang)
	t := func(key string) string { return i18n.Translate(lang, key) }
	return `<!DOCTYPE html>
<html lang="` + lang + `" dir="` + direction + `" class="theme-` + theme + `">
  <head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0">
    <title>` + escapeHTML(h.title) + ` — GraphQL</title>
    <link rel="stylesheet" href="` + buildinfo.AssetURL(prefix, "/static/css/common.css") + `">
    <link rel="stylesheet" href="` + html.EscapeString(h.runtimeCSSURL(prefix, "/static/css/runtime.css")) + `">
    <link rel="stylesheet" href="` + buildinfo.AssetURL(prefix, "/static/css/components.css") + `">
    <link rel="stylesheet" href="` + buildinfo.AssetURL(prefix, "/static/css/graphql-theme.css") + `">
  </head>
  <body class="graphql-page">
    <a href="#graphiql" class="skip-link">` + t("nav.skip_to_content") + `</a>
    <header class="header">
      <nav class="nav" aria-label="` + t("nav.main_navigation") + `">
        <a href="` + prefix + `/" class="nav-brand">
          <div class="nav-brand-icon">📋</div>
          <span>` + escapeHTML(h.title) + ` ` + t("nav.graphql") + ` API</span>
        </a>
        <div class="nav-links">
          <a href="` + prefix + `/" class="nav-link">` + t("nav.home") + `</a>
          <a href="` + prefix + `/create" class="nav-link">` + t("nav.create") + `</a>
          <a href="` + prefix + `/recent" class="nav-link">` + t("nav.recent") + `</a>
          <a href="` + prefix + `/server/docs/swagger" class="nav-link">` + t("nav.swagger") + `</a>
          <form class="theme-toggle-form" method="post" action="` + prefix + `/server/preferences"><input type="hidden" name="csrf_token" value="` + h.csrfToken(r) + `"><input type="hidden" name="theme" value="` + nextTheme(theme) + `"><button type="submit" class="theme-button" data-theme-toggle aria-label="` + t("theme.toggle") + `">🌙</button></form>
        </div>
      </nav>
    </header>
    <div class="graphiql-container" id="graphiql" data-api-url="` + prefix + `/api/graphql">
      <div class="pane">
        <div class="pane-header">
          <span>` + t("graphql.query") + `</span>
          <button class="execute-button" type="button" data-action="run-graphql-query">&#9654; ` + t("graphql.run") + `</button>
        </div>
        <textarea id="query" spellcheck="false" autocomplete="off" placeholder="` + t("graphql.query_placeholder") + `">{ pastes(page: 1, limit: 5) { id title language contentType views burnAfter createdAt } }</textarea>
        <div class="vars-pane">
          <div class="pane-header"><span>` + t("graphql.variables_json") + `</span></div>
          <textarea id="vars" spellcheck="false" placeholder='{"id": "abc123"}'></textarea>
        </div>
      </div>
      <div class="pane">
        <div class="pane-header"><span>` + t("graphql.response") + `</span></div>
        <div class="result-window" id="result">` + t("graphql.result_placeholder") + `</div>
      </div>
      <div class="schema-panel">
        <h3>` + t("graphql.schema") + `</h3>
        <pre>` + escapeHTML(localizedSchemaSDL(lang)) + `</pre>
      </div>
    </div>
    <footer class="footer">
      <div class="footer-content">
        <nav class="footer-links" aria-label="` + t("footer.navigation") + `">
          <a href="` + prefix + `/server/about" class="footer-link">` + t("footer.about") + `</a>
          <span class="footer-sep" aria-hidden="true">·</span>
          <a href="` + prefix + `/server/privacy" class="footer-link">` + t("footer.privacy") + `</a>
          <span class="footer-sep" aria-hidden="true">·</span>
          <a href="` + prefix + `/server/contact" class="footer-link">` + t("footer.contact") + `</a>
          <span class="footer-sep" aria-hidden="true">·</span>
          <a href="` + prefix + `/server/help" class="footer-link">` + t("footer.help") + `</a>
        </nav>
        <div class="footer-made">
          <a href="https://github.com/apimgr/cairnbin" target="_blank" rel="noopener noreferrer" class="footer-repo">` + t("footer.made_with") + ` Go</a> ❤️
        </div>
      </div>
    </footer>
    <script src="` + buildinfo.AssetURL(prefix, "/static/js/app.js") + `"></script>
  </body>
</html>
`
}

// escapeHTML escapes HTML special characters in s.
func escapeHTML(s string) string {
	var out []byte
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '&':
			out = append(out, []byte("&amp;")...)
		case '<':
			out = append(out, []byte("&lt;")...)
		case '>':
			out = append(out, []byte("&gt;")...)
		default:
			out = append(out, s[i])
		}
	}
	return string(out)
}
