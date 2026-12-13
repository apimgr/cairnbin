package swagger

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apimgr/cairnbin/src/common/i18n"
)

func TestLocalizedSpecUsesRequestLanguageAndKeepsOperationIDs(t *testing.T) {
	h := New("Cairnbin", "1.0.0", "https://example.test", "v1")
	routes := Routes("v1")
	translated := localizeRoutes(routes, "es")
	var pasteRoute, homepageRoute, translatedPasteRoute, translatedHomepageRoute *Route
	for idx := range routes {
		switch {
		case routes[idx].Method == http.MethodGet && routes[idx].Path == "/api/v1/pastes":
			pasteRoute = &routes[idx]
			translatedPasteRoute = &translated[idx]
		case routes[idx].Method == http.MethodGet && routes[idx].Path == "/api/v1/homepage":
			homepageRoute = &routes[idx]
			translatedHomepageRoute = &translated[idx]
		}
	}
	if pasteRoute == nil || homepageRoute == nil || translatedPasteRoute == nil || translatedHomepageRoute == nil {
		t.Fatal("expected paste and homepage operations in the route annotations")
	}
	if translatedPasteRoute.Summary != i18n.Translate("es", annotationKey(pasteRoute.Summary)) {
		t.Fatalf("localized paste summary = %q", translatedPasteRoute.Summary)
	}
	if translatedPasteRoute.Summary == pasteRoute.Summary {
		t.Fatal("Spanish OpenAPI summary remained in English")
	}
	if translatedHomepageRoute.Summary == homepageRoute.Summary {
		t.Fatal("Spanish homepage summary remained in English")
	}
	if operationID(translatedPasteRoute.Method, translatedPasteRoute.Path) != operationID(pasteRoute.Method, pasteRoute.Path) {
		t.Fatal("localized annotations changed the stable operation ID")
	}

	spec := h.buildSpec("https://example.test", "es")
	paths := spec["paths"].(map[string]interface{})
	get := paths["/api/v1/pastes"].(map[string]interface{})["get"].(map[string]interface{})
	if get["summary"] != translatedPasteRoute.Summary {
		t.Errorf("spec summary = %v, want %q", get["summary"], translatedPasteRoute.Summary)
	}
}

func TestSwaggerUIUsesRequestedLocaleAndDirection(t *testing.T) {
	h := New("Cairnbin", "1.0.0", "", "v1")
	r := httptest.NewRequest("GET", "/server/docs/swagger?lang=ar", nil)
	body := h.renderUI(r, "/api/swagger")
	if !strings.Contains(body, `lang="ar" dir="rtl"`) {
		t.Error("Arabic Swagger UI did not render the RTL language direction")
	}
	if !strings.Contains(body, i18n.Translate("ar", "swagger.loading")) {
		t.Error("Swagger UI loading text was not translated")
	}
}

func TestSwaggerViewerHasLocalizedServerRenderedOperationFallback(t *testing.T) {
	h := New("Cairnbin", "1.0.0", "", "v2")
	var content string
	h.SetPageRenderer(func(_ http.ResponseWriter, _ *http.Request, _, _, _, body string) {
		content = body
	})
	h.ServeUI(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/server/docs/swagger?lang=es", nil))
	if !strings.Contains(content, `<noscript>`) || !strings.Contains(content, `<li><strong>GET</strong> <code>/api/v2/pastes</code>`) || !strings.Contains(content, i18n.Translate("es", annotationKey("List public pastes"))) {
		t.Fatalf("Swagger viewer omitted the localized server-rendered operation fallback: %s", content)
	}
}

func TestServeSpecResolvesRequestLanguage(t *testing.T) {
	h := New("Cairnbin", "1.0.0", "https://example.test", "v1")
	h.SetLanguageResolver(i18n.LangFromRequest)
	r := httptest.NewRequest(http.MethodGet, "/api/swagger?lang=es", nil)
	w := httptest.NewRecorder()
	h.ServeSpec(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("spec status = %d", w.Code)
	}
	var spec map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &spec); err != nil {
		t.Fatalf("decode spec: %v", err)
	}
	paths := spec["paths"].(map[string]interface{})
	operation := paths["/api/v1/pastes"].(map[string]interface{})["get"].(map[string]interface{})
	if operation["summary"] != i18n.Translate("es", annotationKey("List public pastes")) {
		t.Errorf("summary = %v, want Spanish translation", operation["summary"])
	}
}
