package graphql

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSnapshotSDLIsDeterministicAndLocalizedInEnglish(t *testing.T) {
	first := SnapshotSDL()
	second := SnapshotSDL()
	if string(first) != string(second) {
		t.Fatal("GraphQL schema snapshot generation is not deterministic")
	}
	if !strings.Contains(string(first), "type Query {") || !strings.HasSuffix(string(first), "\n") {
		t.Fatalf("GraphQL snapshot is incomplete: %q", first)
	}
}

func TestLocalizedSchemaSDLUsesRequestedLanguage(t *testing.T) {
	got := localizedSchemaSDL("es")
	if !strings.Contains(got, "Una entrada de texto.") || !strings.Contains(got, "Identificador único del texto.") {
		t.Fatalf("Spanish schema descriptions are missing: %q", got)
	}
	if strings.Contains(got, "A single paste entry.") {
		t.Fatalf("English schema description remained in Spanish schema: %q", got)
	}
}

func TestGraphQLUIUsesRequestedLanguage(t *testing.T) {
	h := New(nil, "Cairnbin")
	r := httptest.NewRequest("GET", "/server/docs/graphql?lang=es", nil)
	got := h.renderUI(r)
	for _, want := range []string{"Ejecutar", "Variables (JSON)", "Respuesta", "Una entrada de texto."} {
		if !strings.Contains(got, want) {
			t.Errorf("Spanish GraphQL UI is missing %q", want)
		}
	}
}

func TestGraphQLThemeToggleUsesCanonicalCSRFForm(t *testing.T) {
	h := New(nil, "Cairnbin")
	h.SetAssetPrefixResolver(func(*http.Request) string { return "/mount" })
	h.SetCSRFTokenResolver(func(*http.Request) string { return "csrf-test-value" })
	got := h.renderUI(httptest.NewRequest(http.MethodGet, "/mount/server/docs/graphql", nil))
	for _, want := range []string{
		`class="theme-toggle-form"`,
		`action="/mount/server/preferences"`,
		`name="csrf_token" value="csrf-test-value"`,
		`name="theme"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("GraphiQL theme form is missing %q", want)
		}
	}
	if strings.Contains(got, `action="/mount/theme"`) {
		t.Fatal("GraphiQL theme form uses the retired /theme route")
	}
}

func TestGraphQLUIUsesRuntimeAndGeneratedThemeStylesheets(t *testing.T) {
	h := New(nil, "Cairnbin")
	h.SetRuntimeCSSURLResolver(func(prefix, path string) string {
		return prefix + path + "?v=build-config"
	})
	got := h.renderUI(httptest.NewRequest("GET", "/server/docs/graphql", nil))
	common := strings.Index(got, `/static/css/common.css`)
	runtime := strings.Index(got, `/static/css/runtime.css?v=build-config`)
	components := strings.Index(got, `/static/css/components.css`)
	theme := strings.Index(got, `/static/css/graphql-theme.css`)
	if common < 0 || runtime <= common || components <= runtime || theme <= components {
		t.Fatalf("GraphiQL stylesheet links are missing or out of order: %s", got)
	}
}

func TestGraphQLThemeCSSHandlerUsesPaletteAndRevalidates(t *testing.T) {
	h := New(nil, "Cairnbin")
	serve := h.ThemeCSSHandler()
	rec := httptest.NewRecorder()
	serve.ServeHTTP(rec, httptest.NewRequest("GET", "/static/css/graphql-theme.css", nil))
	if got := rec.Header().Get("Content-Type"); got != "text/css; charset=utf-8" {
		t.Fatalf("Content-Type = %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("Cache-Control = %q", got)
	}
	if got := rec.Body.String(); !strings.Contains(got, "#282a36") || !strings.Contains(got, "#ffffff") {
		t.Fatalf("generated theme CSS omitted unified dark/light palette colors: %s", got)
	}
	conditional := httptest.NewRequest("GET", "/static/css/graphql-theme.css", nil)
	conditional.Header.Set("If-None-Match", rec.Header().Get("ETag"))
	second := httptest.NewRecorder()
	serve.ServeHTTP(second, conditional)
	if second.Code != http.StatusNotModified {
		t.Fatalf("conditional theme CSS status = %d, want 304", second.Code)
	}
}

func TestGraphQLUIEscapesBrandAndSetsRTLDirection(t *testing.T) {
	h := New(nil, `<script>alert(1)</script>`)
	r := httptest.NewRequest("GET", "/server/docs/graphql?lang=ar", nil)
	got := h.renderUI(r)
	if !strings.Contains(got, `dir="rtl"`) || strings.Contains(got, `<script>alert(1)</script>`) {
		t.Fatalf("Arabic GraphQL UI direction/escaping incorrect: %q", got)
	}
}

func TestGraphQLViewerHasVersionedNoScriptQueryForm(t *testing.T) {
	h := New(nil, "Cairnbin")
	h.SetAPIVersion("v3")
	h.SetAssetPrefixResolver(func(*http.Request) string { return "/mount" })
	got := h.renderViewerContent(httptest.NewRequest(http.MethodGet, "/server/docs/graphql", nil))
	if !strings.Contains(got, `<noscript>`) || !strings.Contains(got, `method="get" action="/mount/api/v3/server/graphql"`) || !strings.Contains(got, `name="query"`) {
		t.Fatalf("GraphQL viewer omitted its versioned no-script query form: %s", got)
	}
}

func TestGraphQLTextBrowserGetsVisibleQueryForm(t *testing.T) {
	h := New(nil, "Cairnbin")
	h.SetAPIVersion("v3")
	h.SetAssetPrefixResolver(func(*http.Request) string { return "/mount" })
	r := httptest.NewRequest(http.MethodGet, "/server/docs/graphql", nil)
	r.Header.Set("User-Agent", "Lynx/2.9.0")
	got := h.renderViewerContent(r)
	if strings.Contains(got, "<noscript>") || strings.Contains(got, "graphiql-mount") || !strings.Contains(got, `method="get" action="/mount/api/v3/server/graphql"`) || !strings.Contains(got, `name="query"`) {
		t.Fatalf("text browser did not receive a visible versioned query form: %s", got)
	}
}

func TestIntrospectionDescriptionsUseRequestedLanguage(t *testing.T) {
	data, errs := NewResolver(nil).ResolveLocalized("{ __schema { types { name description } } }", nil, "es")
	if len(errs) != 0 {
		t.Fatalf("introspection returned errors: %v", errs)
	}
	schema := data.(map[string]interface{})["__schema"].(map[string]interface{})
	types := schema["types"].([]map[string]interface{})
	for _, typ := range types {
		if typ["name"] == "Paste" && typ["description"] != "Una entrada de texto." {
			t.Fatalf("localized Paste description = %v", typ["description"])
		}
	}
}
