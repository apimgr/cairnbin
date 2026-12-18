package graphql

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	graphqlgo "github.com/graphql-go/graphql"
)

func TestRouteDerivedGraphQLFieldsExecutePublicGETs(t *testing.T) {
	var nestedRequest *http.Request
	h := New(nil, "Test")
	h.SetPublicGETHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nestedRequest = r
		if r.URL.Path != "/api/v1/pastes/abc/raw" { t.Errorf("nested path = %q", r.URL.Path) }
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" { t.Error("GraphQL forwarded caller credentials to a public read") }
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("literal\n"))
	}))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/server/graphql", strings.NewReader(`{"query":"{ pasteRaw(id: \"abc\") }"}`))
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("Cookie", "owner_token=secret")
	response := httptest.NewRecorder()
	h.ServeHTTP(response, req)
	var body map[string]interface{}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil { t.Fatal(err) }
	data := body["data"].(map[string]interface{})
	if data["pasteRaw"] != "literal\n" { t.Fatalf("pasteRaw = %#v", data["pasteRaw"]) }
	if nestedRequest == nil { t.Fatal("public GET handler was not invoked") }
}

func TestTemplateServerReadGraphQLFieldsUseTypedRESTPayloads(t *testing.T) {
	h := New(nil, "Test")
	h.SetPublicGETHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/server/about":
			_, _ = w.Write([]byte(`{"ok":true,"data":{"title":"About","content":"Public text","format":"markdown"}}`))
		case "/api/v1/server/security/policy":
			_, _ = w.Write([]byte(`{"ok":true,"data":{"policy":"Report issues responsibly."}}`))
		default:
			t.Errorf("unexpected public route %q", r.URL.Path)
		}
	}))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/server/graphql", strings.NewReader(`{"query":"{ apiV1ServerAbout { title content format } apiV1ServerSecurityPolicy { policy } }"}`))
	response := httptest.NewRecorder()
	h.ServeHTTP(response, req)
	var body map[string]interface{}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	data := body["data"].(map[string]interface{})
	about := data["apiV1ServerAbout"].(map[string]interface{})
	if about["content"] != "Public text" {
		t.Fatalf("about content = %#v", about["content"])
	}
	policy := data["apiV1ServerSecurityPolicy"].(map[string]interface{})
	if policy["policy"] != "Report issues responsibly." {
		t.Fatalf("security policy = %#v", policy["policy"])
	}
}

func TestHealthGraphQLMapEntriesHaveStableNames(t *testing.T) {
	h := New(nil, "Test")
	h.SetPublicGETHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","checks":{"zeta":"error","alpha":"ok"},"stats":{"requests_total":7}}`))
	}))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/server/graphql", strings.NewReader(`{"query":"{ health { status checks { name status message } stats { name value } } }"}`))
	response := httptest.NewRecorder()
	h.ServeHTTP(response, req)
	var body map[string]interface{}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil { t.Fatal(err) }
	data := body["data"].(map[string]interface{})["health"].(map[string]interface{})
	checks := data["checks"].([]interface{})
	if checks[0].(map[string]interface{})["name"] != "alpha" || checks[1].(map[string]interface{})["name"] != "zeta" { t.Fatalf("checks are not sorted: %#v", checks) }
	stats := data["stats"].([]interface{})
	if stats[0].(map[string]interface{})["value"] != float64(7) { t.Fatalf("stats = %#v", stats) }
}

func TestGraphQLRedirectDoesNotFollowRESTResponse(t *testing.T) {
	h := New(nil, "Test")
	h.SetPublicGETHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://example.invalid/target", http.StatusFound)
	}))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/server/graphql", strings.NewReader(`{"query":"{ paste(id: \"abc\") { id } }"}`))
	response := httptest.NewRecorder()
	h.ServeHTTP(response, req)
	var body map[string]interface{}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil { t.Fatal(err) }
	errors := body["errors"].([]interface{})
	first := errors[0].(map[string]interface{})
	extensions := first["extensions"].(map[string]interface{})
	if extensions["code"] != "REDIRECT" || extensions["status"] != float64(http.StatusFound) { t.Fatalf("extensions = %#v", extensions) }
}

func TestGraphQLQueryFieldsMatchEligibleRouteDerivation(t *testing.T) {
	schema, _, err := buildExecutableSchema(nil, "en", "v1", nil, nil, nil)
	if err != nil { t.Fatal(err) }
	result := graphqlgo.Do(graphqlgo.Params{Schema: schema, RequestString: `{ __schema { queryType { fields { name } } } }`})
	if len(result.Errors) > 0 { t.Fatalf("introspection errors: %v", result.Errors) }
	data := result.Data.(map[string]interface{})
	introspection := data["__schema"].(map[string]interface{})
	queryType := introspection["queryType"].(map[string]interface{})
	fields := queryType["fields"].([]interface{})
	got := make(map[string]bool, len(fields))
	for _, item := range fields { got[item.(map[string]interface{})["name"].(string)] = true }
	want := []string{
		"api", "apiV1", "autodiscover", "homepage", "pastes", "paste", "pasteRaw", "health", "serverVersion",
		"apiV1ServerAbout", "apiV1ServerDpo", "apiV1ServerHelp", "apiV1ServerHelpMcp", "apiV1ServerPrivacy",
		"apiV1ServerSecurity", "apiV1ServerSecurityPolicy", "apiV1ServerSecurityThanks", "apiV1ServerTerms",
	}
	for _, name := range want { if !got[name] { t.Errorf("query field %q is missing; fields=%v", name, got) } }
	if got["serverSwagger"] || got["healthzText"] { t.Errorf("excluded document/duplicate health field published: %v", got) }
}
