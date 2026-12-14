package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/apimgr/cairnbin/src/config"
	"github.com/apimgr/cairnbin/src/database"
	"github.com/apimgr/cairnbin/src/model"
	"github.com/go-chi/chi/v5"
)

type contractOperation struct {
	method string
	path   string
}

type contractPattern struct {
	method string
	path   string
}

func TestAPIRouteContract(t *testing.T) {
	projectRoot := routeContractProjectRoot(t)
	aiDocument := readRouteContractFile(t, filepath.Join(projectRoot, "AI.md"))
	ideaDocument := readRouteContractFile(t, filepath.Join(projectRoot, "IDEA.md"))
	apiVersion := config.DefaultConfig().Server.APIVersion

	templatePatterns, err := parseTemplateAPIContract(aiDocument, apiVersion)
	if err != nil {
		t.Fatal(err)
	}
	projectOperations, err := parseProjectAPIContract(ideaDocument, apiVersion)
	if err != nil {
		t.Fatal(err)
	}
	compatibilityOperations, err := parseCompatibilityAPIContract(ideaDocument, apiVersion)
	if err != nil {
		t.Fatal(err)
	}
	if len(projectOperations) == 0 {
		t.Fatal("IDEA.md ### API routes contains no HTTP operations")
	}

	cfg := config.DefaultConfig()
	server := New(&stubDB{}, cfg, nil, "test", "test", "test", t.TempDir(), t.TempDir())
	registeredOperations := collectRegisteredAPIContract(t, server.router, templatePatterns, projectOperations, apiVersion)
	specOperations := collectOpenAPIContract(t, server, templatePatterns, projectOperations, apiVersion)

	for _, operation := range projectOperations {
		if !containsOperation(registeredOperations, operation) {
			t.Errorf("IDEA.md documents %s %s, but the router does not register it", operation.method, operation.path)
		}
		if requiresOpenAPIDocumentation(operation, compatibilityOperations) && !containsOperation(specOperations, operation) {
			t.Errorf("IDEA.md documents %s %s, but OpenAPI does not document it", operation.method, operation.path)
		}
	}

	for _, pattern := range templatePatterns {
		if pattern.method == "*" || strings.Contains(pattern.path, "*") || strings.Contains(pattern.path, "[") {
			if !containsPattern(registeredOperations, pattern) {
				t.Errorf("AI.md template route %s %s has no registered router route", pattern.method, pattern.path)
			}
			if requiresOpenAPIDocumentation(contractOperation(pattern), compatibilityOperations) && !containsPattern(specOperations, pattern) {
				t.Errorf("AI.md template route %s %s is missing from OpenAPI", pattern.method, pattern.path)
			}
			continue
		}
		operation := contractOperation(pattern)
		if !containsOperation(registeredOperations, operation) {
			t.Errorf("AI.md template route %s %s has no registered router operation", operation.method, operation.path)
		}
		if requiresOpenAPIDocumentation(operation, compatibilityOperations) && !containsOperation(specOperations, operation) {
			t.Errorf("AI.md template route %s %s is missing from OpenAPI", operation.method, operation.path)
		}
	}

	for _, operation := range registeredOperations {
		if !coveredByContract(operation, templatePatterns, projectOperations) {
			t.Errorf("router registers undocumented API/compat operation %s %s", operation.method, operation.path)
		}
		if !requiresOpenAPIDocumentation(operation, compatibilityOperations) {
			continue
		}
		if operation.method == "*" {
			if !containsPath(specOperations, operation.path) {
				t.Errorf("router registers %s for all methods, but OpenAPI does not document the path", operation.path)
			}
			continue
		}
		if !containsOperation(specOperations, operation) {
			t.Errorf("router registers %s %s, but OpenAPI does not document it", operation.method, operation.path)
		}
	}
	for _, operation := range specOperations {
		if containsOperation(compatibilityOperations, operation) {
			t.Errorf("OpenAPI documents third-party compatibility operation %s %s", operation.method, operation.path)
		}
		if !coveredByContract(operation, templatePatterns, projectOperations) {
			t.Errorf("OpenAPI documents operation absent from the AI.md/IDEA.md route contract: %s %s", operation.method, operation.path)
		}
		if !containsOperation(registeredOperations, operation) {
			t.Errorf("OpenAPI documents %s %s, but the router does not register it", operation.method, operation.path)
		}
	}
}

func TestPageRouteContract(t *testing.T) {
	projectRoot := routeContractProjectRoot(t)
	aiDocument := readRouteContractFile(t, filepath.Join(projectRoot, "AI.md"))
	ideaDocument := readRouteContractFile(t, filepath.Join(projectRoot, "IDEA.md"))
	apiVersion := config.DefaultConfig().Server.APIVersion

	templateOperations, err := parseTemplatePageContract(aiDocument, apiVersion)
	if err != nil {
		t.Fatal(err)
	}
	projectOperations, err := parseProjectPageContract(ideaDocument, apiVersion)
	if err != nil {
		t.Fatal(err)
	}
	if len(projectOperations) == 0 {
		t.Fatal("IDEA.md ### Page routes contains no HTTP operations")
	}
	projectAPIOperations, err := parseProjectAPIContract(ideaDocument, apiVersion)
	if err != nil {
		t.Fatal(err)
	}
	for _, operation := range projectOperations {
		if containsExactOperation(projectAPIOperations, operation) {
			t.Errorf("IDEA.md lists page/action %s %s in both the API routes and Page routes inventories", operation.method, operation.path)
		}
	}

	server := New(&stubDB{}, config.DefaultConfig(), nil, "test", "test", "test", t.TempDir(), t.TempDir())
	registered := collectRegisteredPageContract(t, server.router, apiVersion)
	if containsExactOperation(registered, contractOperation{method: http.MethodGet, path: "/offline.html"}) {
		t.Error("router registers GET /offline.html, but AI.md PART 16 requires the worker to synthesize the offline fallback")
	}

	for _, operation := range projectOperations {
		if !containsOperation(registered, operation) {
			t.Errorf("IDEA.md documents page/action %s %s, but the router does not register it", operation.method, operation.path)
		}
	}
	for _, operation := range templateOperations {
		registeredOperation := contractOperation{method: operation.method, path: operation.path}
		if operation.optional && !containsOperation(registered, registeredOperation) {
			continue
		}
		if !containsOperation(registered, registeredOperation) {
			t.Errorf("AI.md template page/action %s %s has no registered router operation", operation.method, operation.path)
		}
	}

	for _, operation := range registered {
		if compatibilityOwnedRoute(server, operation) {
			continue
		}
		if operation.method == http.MethodHead && containsOperation(registered, contractOperation{method: http.MethodGet, path: operation.path}) {
			continue
		}
		if containsOperation(projectOperations, operation) || containsPagePattern(templateOperations, operation) {
			continue
		}
		if containsOperation(projectAPIOperations, operation) {
			continue
		}
		t.Errorf("router registers undocumented page/action %s %s; add it to IDEA.md ### Page routes or AI.md", operation.method, operation.path)
	}
}

func compatibilityOwnedRoute(server *Server, operation contractOperation) bool {
	for _, rules := range server.compatOwnership() {
		for _, rule := range rules {
			if compatRuleMatches(rule, operation.method, operation.path) {
				return true
			}
		}
	}
	return false
}

func TestMicrobinUnsupportedRoutesUseNormalNotFound(t *testing.T) {
	server := New(&stubDB{}, config.DefaultConfig(), nil, "test", "test", "test", t.TempDir(), t.TempDir())
	cases := []contractOperation{
		{method: http.MethodGet, path: "/guide"},
		{method: http.MethodPost, path: "/secure_file/abc12345"},
		{method: http.MethodPost, path: "/upload/abc12345"},
		{method: http.MethodPost, path: "/raw/abc12345"},
	}
	for _, operation := range cases {
		operation := operation
		t.Run(operation.method+" "+operation.path, func(t *testing.T) {
			response := httptest.NewRecorder()
			request := httptest.NewRequest(operation.method, operation.path, nil)
			request.Host = "mb.example.com"
			server.router.ServeHTTP(response, request)
			if response.Code != http.StatusNotFound {
				t.Fatalf("%s %s status = %d, want normal not-found status 404", operation.method, operation.path, response.Code)
			}
			if got := response.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
				t.Errorf("%s %s Content-Type = %q, want text/html; charset=utf-8", operation.method, operation.path, got)
			}
		})
	}
}

func TestMicrobinSharedRootAndRawUseTargetFixtures(t *testing.T) {
	projectRoot := routeContractProjectRoot(t)
	rawFixture, err := os.ReadFile(filepath.Join(projectRoot, "src", "handler", "compat", "testdata", "microbin_raw_not_found.txt"))
	if err != nil {
		t.Fatalf("read MicroBin raw not-found fixture: %v", err)
	}
	rawFixture = bytes.TrimSuffix(rawFixture, []byte("\n"))
	db := &stubDB{getPasteByIDFn: func(id string) (*model.Paste, error) {
		if id == "known-existing-id" {
			return &model.Paste{ID: id, Content: "existing paste", Visibility: model.VisibilityPublic}, nil
		}
		return nil, nil
	}}
	server := New(db, config.DefaultConfig(), nil, "test", "test", "test", t.TempDir(), t.TempDir())
	for _, status := range []string{"known-existing-id", "unknown-compat-root-id"} {
		rootRequest := httptest.NewRequest(http.MethodGet, "/"+status, nil)
		rootRequest.Host = "mb.example.com"
		rootResponse := httptest.NewRecorder()
		server.router.ServeHTTP(rootResponse, rootRequest)
		rootBody := rootResponse.Body.String()
		if rootResponse.Header().Get("Content-Type") != "text/html; charset=utf-8" {
			t.Errorf("MicroBin GET /%s Content-Type = %q, want normal frontend HTML", status, rootResponse.Header().Get("Content-Type"))
		}
		if status == "known-existing-id" {
			if rootResponse.Code != http.StatusOK || !strings.Contains(rootBody, "existing paste") {
				t.Errorf("MicroBin GET /%s response = (%d, %q), want Cairnbin paste page", status, rootResponse.Code, rootBody)
			}
		} else if rootResponse.Code != http.StatusNotFound {
			t.Errorf("MicroBin GET /%s status = %d, want normal frontend 404", status, rootResponse.Code)
		}
	}

	rawRequest := httptest.NewRequest(http.MethodGet, "/raw/missing", nil)
	rawRequest.Host = "mb.example.com"
	rawResponse := httptest.NewRecorder()
	server.router.ServeHTTP(rawResponse, rawRequest)
	if rawResponse.Code != http.StatusNotFound || rawResponse.Header().Get("Content-Type") != "text/html; charset=utf-8" || !bytes.Equal(rawResponse.Body.Bytes(), rawFixture) {
		t.Errorf("MicroBin raw missing response = (%d, %q, %q), want target raw fixture", rawResponse.Code, rawResponse.Header().Get("Content-Type"), rawResponse.Body.String())
	}
}

func TestHasteRawUsesTargetHostResponseFixture(t *testing.T) {
	projectRoot := routeContractProjectRoot(t)
	fixture, err := os.ReadFile(filepath.Join(projectRoot, "src", "handler", "compat", "testdata", "haste_raw_not_found.json"))
	if err != nil {
		t.Fatalf("read Haste raw not-found fixture: %v", err)
	}
	fixture = bytes.TrimSuffix(fixture, []byte("\n"))
	server := New(&stubDB{}, config.DefaultConfig(), nil, "test", "test", "test", t.TempDir(), t.TempDir())
	request := httptest.NewRequest(http.MethodGet, "/raw/missing", nil)
	request.Host = "hb.example.com"
	response := httptest.NewRecorder()
	server.router.ServeHTTP(response, request)
	if response.Code != http.StatusNotFound {
		t.Fatalf("Haste raw status = %d, want 404", response.Code)
	}
	if got := response.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Haste raw Content-Type = %q, want application/json", got)
	}
	if !bytes.Equal(response.Body.Bytes(), fixture) {
		t.Errorf("Haste raw body = %q, want pinned target fixture %q", response.Body.Bytes(), fixture)
	}
}

func TestPastebinSharedRawUsesNativeNotFoundFixture(t *testing.T) {
	projectRoot := routeContractProjectRoot(t)
	fixture, err := os.ReadFile(filepath.Join(projectRoot, "src", "handler", "compat", "testdata", "pastebin_shared_raw_not_found.json"))
	if err != nil {
		t.Fatalf("read Pastebin shared raw not-found fixture: %v", err)
	}
	server := New(&stubDB{}, config.DefaultConfig(), nil, "test", "test", "test", t.TempDir(), t.TempDir())
	request := httptest.NewRequest(http.MethodGet, "/raw/missing", nil)
	request.Host = "pb.example.com"
	request.Header.Set("Accept", "application/json")
	response := httptest.NewRecorder()
	server.router.ServeHTTP(response, request)
	if response.Code != http.StatusNotFound || response.Header().Get("Content-Type") != "application/json" || !bytes.Equal(response.Body.Bytes(), fixture) {
		t.Fatalf("Pastebin shared raw missing response = (%d, %q, %q), want native error fixture", response.Code, response.Header().Get("Content-Type"), response.Body.String())
	}
}

func TestSharedRawRouteUsesHostSelectedSuccessFixtures(t *testing.T) {
	projectRoot := routeContractProjectRoot(t)
	fixtureDir := filepath.Join(projectRoot, "src", "handler", "compat", "testdata")
	fixtures := []struct {
		name        string
		host        string
		fixture     string
		contentType string
		content     string
	}{
		{name: "pastebin", host: "pb.example.com", fixture: "pastebin_raw.txt", contentType: "text/plain; charset=utf-8", content: "raw compat content"},
		{name: "lenpaste", host: "lp.example.com", fixture: "pastebin_raw.txt", contentType: "text/plain; charset=utf-8", content: "raw compat content"},
		{name: "curl upload ix.io", host: "ix.example.com", fixture: "pastebin_raw.txt", contentType: "text/plain; charset=utf-8", content: "raw compat content"},
		{name: "curl upload sprunge", host: "sprunge.example.com", fixture: "pastebin_raw.txt", contentType: "text/plain; charset=utf-8", content: "raw compat content"},
		{name: "curl upload 0x0", host: "0x0.example.com", fixture: "pastebin_raw.txt", contentType: "text/plain; charset=utf-8", content: "raw compat content"},
		{name: "curl upload termbin", host: "tb.example.com", fixture: "pastebin_raw.txt", contentType: "text/plain; charset=utf-8", content: "raw compat content"},
		{name: "microbin", host: "mb.example.com", fixture: "microbin_raw_found.txt", contentType: "text/plain; charset=utf-8", content: "microbin raw fixture"},
		{name: "haste", host: "hb.example.com", fixture: "haste_raw_found.txt", contentType: "text/plain", content: "raw haste fixture"},
	}
	for _, testCase := range fixtures {
		t.Run(testCase.name, func(t *testing.T) {
			fixture, err := os.ReadFile(filepath.Join(fixtureDir, testCase.fixture))
			if err != nil {
				t.Fatalf("read raw response fixture: %v", err)
			}
			fixture = bytes.TrimSuffix(fixture, []byte("\n"))
			db := &stubDB{getPasteByIDFn: func(id string) (*model.Paste, error) {
				if id != "rawfixture" {
					return nil, nil
				}
				return &model.Paste{ID: id, Content: testCase.content, Language: "text"}, nil
			}}
			server := New(db, config.DefaultConfig(), nil, "test", "test", "test", t.TempDir(), t.TempDir())
			request := httptest.NewRequest(http.MethodGet, "/raw/rawfixture", nil)
			request.Host = testCase.host
			response := httptest.NewRecorder()
			server.router.ServeHTTP(response, request)
			if response.Code != http.StatusOK || response.Header().Get("Content-Type") != testCase.contentType || !bytes.Equal(response.Body.Bytes(), fixture) {
				t.Errorf("shared raw response = (%d, %q, %q), want 200 %q with fixture body", response.Code, response.Header().Get("Content-Type"), response.Body.String(), testCase.contentType)
			}
		})
	}
}

func TestDpasteMountedRoutesUseDocumentedFixtures(t *testing.T) {
	projectRoot := routeContractProjectRoot(t)
	fixtureDir := filepath.Join(projectRoot, "src", "handler", "compat", "testdata")
	db := &stubDB{getPasteByIDFn: func(id string) (*model.Paste, error) {
		if id != "dpastefixture" {
			return nil, nil
		}
		return &model.Paste{ID: id, Title: "Fixture title", Language: "go", Content: "data", Visibility: model.VisibilityPublic}, nil
	}}
	server := New(db, config.DefaultConfig(), nil, "test", "test", "test", t.TempDir(), t.TempDir())

	t.Run("create", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodPost, "/api/v2/", strings.NewReader("content=hello+dpaste&title=Fixture+title&syntax=go"))
		request.Host = "example.com"
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		response := httptest.NewRecorder()
		server.router.ServeHTTP(response, request)
		id := strings.TrimPrefix(response.Body.String(), "http://example.com/")
		fixture, err := os.ReadFile(filepath.Join(fixtureDir, "dpaste_create_url.txt"))
		if err != nil {
			t.Fatalf("read create fixture: %v", err)
		}
		fixture = bytes.ReplaceAll(fixture, []byte("{id}"), []byte(id))
		if response.Code != http.StatusCreated || response.Header().Get("Location") != response.Body.String() || response.Header().Get("Content-Type") != "text/plain; charset=utf-8" || !bytes.Equal(response.Body.Bytes(), bytes.TrimSuffix(fixture, []byte("\n"))) {
			t.Fatalf("create route = (%d, %q, %q), want target fixture", response.Code, response.Header().Get("Content-Type"), response.Body.String())
		}
	})
	t.Run("item detail", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodGet, "/api/item_detail/dpastefixture", nil)
		request.Host = "example.com"
		response := httptest.NewRecorder()
		server.router.ServeHTTP(response, request)
		fixture, err := os.ReadFile(filepath.Join(fixtureDir, "dpaste_item_detail.json"))
		if err != nil {
			t.Fatalf("read item detail fixture: %v", err)
		}
		fixture = bytes.ReplaceAll(fixture, []byte("{id}"), []byte("dpastefixture"))
		if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/json" || !bytes.Equal(response.Body.Bytes(), fixture) {
			t.Fatalf("item detail route = (%d, %q, %q), want target fixture", response.Code, response.Header().Get("Content-Type"), response.Body.String())
		}
	})
	t.Run("unsupported account routes", func(t *testing.T) {
		for _, operation := range []contractOperation{
			{method: http.MethodDelete, path: "/api/delete/dpastefixture"},
			{method: http.MethodGet, path: "/api/user_items/1"},
			{method: http.MethodGet, path: "/api/user_items_detail/1"},
		} {
			request := httptest.NewRequest(operation.method, operation.path, nil)
			request.Host = "dp.example.com"
			response := httptest.NewRecorder()
			server.router.ServeHTTP(response, request)
			var envelope map[string]any
			if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
				t.Errorf("decode %s %s not-found response: %v", operation.method, operation.path, err)
				continue
			}
			if response.Code != http.StatusNotFound || response.Header().Get("Content-Type") != "application/json" || envelope["error"] != "NOT_FOUND" {
				t.Errorf("%s %s = (%d, %q, %q), want normal API not-found response", operation.method, operation.path, response.Code, response.Header().Get("Content-Type"), response.Body.String())
			}
		}
	})
}

func TestMountedCurlUploadRoutesUseTargetFixtures(t *testing.T) {
	projectRoot := routeContractProjectRoot(t)
	fixtureDir := filepath.Join(projectRoot, "src", "handler", "compat", "testdata")
	cases := []struct {
		name       string
		field      string
		content    string
		fixture    string
		fileUpload bool
	}{
		{name: "sprunge", field: "sprunge", content: "sprunge route fixture", fixture: "sprunge_upload.txt"},
		{name: "ix.io", field: "f:1", content: "ix route fixture", fixture: "ixio_upload.txt"},
		{name: "0x0.st", field: "file", content: "0x0 route fixture", fixture: "zerox_upload.txt", fileUpload: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			var body bytes.Buffer
			contentType := "application/x-www-form-urlencoded"
			if testCase.fileUpload {
				writer := multipart.NewWriter(&body)
				file, err := writer.CreateFormFile(testCase.field, "route-fixture.txt")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := file.Write([]byte(testCase.content)); err != nil {
					t.Fatal(err)
				}
				if err := writer.Close(); err != nil {
					t.Fatal(err)
				}
				contentType = writer.FormDataContentType()
			} else {
				body.WriteString(url.Values{testCase.field: {testCase.content}}.Encode())
			}
			request := httptest.NewRequest(http.MethodPost, "/", &body)
			request.Host = "example.com"
			request.Header.Set("Content-Type", contentType)
			response := httptest.NewRecorder()
			server := New(&stubDB{}, config.DefaultConfig(), nil, "test", "test", "test", t.TempDir(), t.TempDir())
			server.router.ServeHTTP(response, request)

			id := strings.TrimPrefix(strings.TrimSpace(response.Body.String()), "http://example.com/raw/")
			fixture, err := os.ReadFile(filepath.Join(fixtureDir, testCase.fixture))
			if err != nil {
				t.Fatalf("read curl-upload target fixture: %v", err)
			}
			fixture = bytes.ReplaceAll(fixture, []byte("{id}"), []byte(id))
			if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "text/plain; charset=utf-8" || id == "" || id == response.Body.String() || !bytes.Equal(response.Body.Bytes(), fixture) {
				t.Errorf("mounted %s response = (%d, %q, %q), want target fixture", testCase.name, response.Code, response.Header().Get("Content-Type"), response.Body.String())
			}
			if testCase.fileUpload && response.Header().Get("X-Token") == "" {
				t.Errorf("mounted %s response is missing target X-Token header", testCase.name)
			}
		})
	}
	t.Run("termbin HTTP alias", func(t *testing.T) {
		server := New(&stubDB{}, config.DefaultConfig(), nil, "test", "test", "test", t.TempDir(), t.TempDir())
		request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("termbin route fixture"))
		request.Host = "tb.example.com"
		request.Header.Set("Content-Type", "text/plain")
		response := httptest.NewRecorder()
		server.router.ServeHTTP(response, request)
		fixture := readFixtureWithReplacement(t, fixtureDir, "termbin_http.txt", "{id}", strings.TrimSpace(strings.TrimPrefix(response.Body.String(), "http://tb.example.com/")))
		fixture = bytes.ReplaceAll(fixture, []byte("http://example.com/"), []byte("http://tb.example.com/"))
		if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "text/plain; charset=utf-8" || !bytes.Equal(response.Body.Bytes(), fixture) {
			t.Errorf("mounted Termbin HTTP response = (%d, %q, %q), want target fixture", response.Code, response.Header().Get("Content-Type"), response.Body.String())
		}
	})
}

func TestMountedLenpasteRootFormUsesTargetRouteAndMetadata(t *testing.T) {
	projectRoot := routeContractProjectRoot(t)
	fixturePath := filepath.Join(projectRoot, "src", "handler", "compat", "testdata", "lenpaste_root_redirect.json")
	fixtureBytes, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read Lenpaste root fixture: %v", err)
	}
	var expected struct {
		Status   int    `json:"status"`
		Location string `json:"location"`
		Body     string `json:"body"`
	}
	if err := json.Unmarshal(fixtureBytes, &expected); err != nil {
		t.Fatalf("decode Lenpaste root fixture: %v", err)
	}
	var created *model.Paste
	db := &stubDB{createPasteFn: func(paste *model.Paste) error {
		copy := *paste
		created = &copy
		return nil
	}}
	server := New(db, config.DefaultConfig(), nil, "test", "test", "test", t.TempDir(), t.TempDir())
	request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("title=Root+form&body=first%0D%0Asecond&syntax=go&oneUse=true&author=Jane&authorEmail=jane%40example.com&authorURL=https%3A%2F%2Fexample.com"))
	request.Host = "lp.example.com"
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := httptest.NewRecorder()
	server.router.ServeHTTP(response, request)
	if created == nil {
		t.Fatal("Lenpaste root form did not create through the shared paste service")
	}
	expected.Location = strings.ReplaceAll(expected.Location, "{id}", created.ID)
	if response.Code != expected.Status || response.Header().Get("Location") != expected.Location || response.Header().Get("Content-Type") != "" || response.Body.String() != expected.Body {
		t.Errorf("Lenpaste root response = (%d, %q, %q, %q), want target fixture", response.Code, response.Header().Get("Location"), response.Header().Get("Content-Type"), response.Body.String())
	}
	if created.Title != "Root form" || created.Content != "first\nsecond" || created.Language != "go" || created.BurnAfter != 1 || created.Author != "Jane" || created.AuthorEmail != "jane@example.com" || created.AuthorURL != "https://example.com" {
		t.Errorf("Lenpaste root fields were not mapped to the shared paste: %+v", created)
	}
}

func TestMountedMicrobinRemoveRouteUsesNativePage(t *testing.T) {
	server := New(&stubDB{}, config.DefaultConfig(), nil, "test", "test", "test", t.TempDir(), t.TempDir())
	request := httptest.NewRequest(http.MethodGet, "/remove/microbinfixture", nil)
	request.Host = "mb.example.com"
	response := httptest.NewRecorder()
	server.router.ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("MicroBin GET /remove response = (%d, %q), want native page", response.Code, response.Header().Get("Content-Type"))
	}
	for _, want := range []string{`action="/server/preferences/token/restore"`, `name="return_to" value="/pastes/microbinfixture/delete"`} {
		if !strings.Contains(response.Body.String(), want) {
			t.Errorf("native remove page is missing %q", want)
		}
	}
}

func TestMountedMicrobinAPIRoutesUseTargetFixtures(t *testing.T) {
	projectRoot := routeContractProjectRoot(t)
	fixtureDir := filepath.Join(projectRoot, "src", "handler", "compat", "testdata")
	db, err := database.NewDatabase("sqlite", filepath.Join(t.TempDir(), "microbin-route-contract.db"))
	if err != nil {
		t.Fatalf("open compatibility test database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	server := New(db, config.DefaultConfig(), nil, "test", "test", "test", t.TempDir(), t.TempDir())
	createRequest := httptest.NewRequest(http.MethodPost, "/api/v1/pasta", strings.NewReader(`{"content":"microbin get test","title":"fixture","visibility":"unlisted"}`))
	createRequest.Host = "mb.example.com"
	createRequest.Header.Set("Content-Type", "application/json")
	createRequest.Header.Set("Accept", "application/json")
	createResponse := httptest.NewRecorder()
	server.router.ServeHTTP(createResponse, createRequest)
	var created map[string]string
	if err := json.Unmarshal(createResponse.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode MicroBin create response: %v", err)
	}
	createFixture := readFixtureWithReplacement(t, fixtureDir, "microbin_create.json", "{id}", created["id"])
	createFixture = bytes.ReplaceAll(createFixture, []byte("{token}"), []byte(created["deleteToken"]))
	createFixture = bytes.ReplaceAll(createFixture, []byte("http://example.com/"), []byte("http://mb.example.com/"))
	if createResponse.Code != http.StatusCreated || createResponse.Header().Get("Content-Type") != "application/json" || created["id"] == "" || created["deleteToken"] == "" || !bytes.Equal(createResponse.Body.Bytes(), createFixture) {
		t.Fatalf("MicroBin create route = (%d, %q, %q), want target fixture", createResponse.Code, createResponse.Header().Get("Content-Type"), createResponse.Body.String())
	}

	listRequest := httptest.NewRequest(http.MethodGet, "/api/v1/pasta", nil)
	listRequest.Host = "mb.example.com"
	listRequest.Header.Set("Accept", "application/json")
	listResponse := httptest.NewRecorder()
	server.router.ServeHTTP(listResponse, listRequest)
	listFixture, err := os.ReadFile(filepath.Join(fixtureDir, "microbin_list_empty.json"))
	if err != nil {
		t.Fatalf("read MicroBin list fixture: %v", err)
	}
	if listResponse.Code != http.StatusOK || listResponse.Header().Get("Content-Type") != "application/json" || !bytes.Equal(listResponse.Body.Bytes(), listFixture) {
		t.Fatalf("MicroBin list route = (%d, %q, %q), want target fixture", listResponse.Code, listResponse.Header().Get("Content-Type"), listResponse.Body.String())
	}

	getRequest := httptest.NewRequest(http.MethodGet, "/api/v1/pasta/"+created["id"], nil)
	getRequest.Host = "mb.example.com"
	getRequest.Header.Set("Accept", "text/plain")
	getResponse := httptest.NewRecorder()
	server.router.ServeHTTP(getResponse, getRequest)
	getFixture, err := os.ReadFile(filepath.Join(fixtureDir, "microbin_get.txt"))
	if err != nil {
		t.Fatalf("read MicroBin get fixture: %v", err)
	}
	getFixture = bytes.TrimSuffix(getFixture, []byte("\n"))
	if getResponse.Code != http.StatusOK || getResponse.Header().Get("Content-Type") != "text/plain; charset=utf-8" || !bytes.Equal(getResponse.Body.Bytes(), getFixture) {
		t.Fatalf("MicroBin get route = (%d, %q, %q), want target text fixture", getResponse.Code, getResponse.Header().Get("Content-Type"), getResponse.Body.String())
	}

	deleteRequest := httptest.NewRequest(http.MethodDelete, "/api/v1/pasta/"+created["id"]+"?deleteToken="+url.QueryEscape(created["deleteToken"]), nil)
	deleteRequest.Host = "mb.example.com"
	deleteRequest.Header.Set("Accept", "application/json")
	deleteResponse := httptest.NewRecorder()
	server.router.ServeHTTP(deleteResponse, deleteRequest)
	deleteFixture, err := os.ReadFile(filepath.Join(fixtureDir, "microbin_delete_success.json"))
	if err != nil {
		t.Fatalf("read MicroBin delete fixture: %v", err)
	}
	if deleteResponse.Code != http.StatusOK || deleteResponse.Header().Get("Content-Type") != "application/json" || !bytes.Equal(deleteResponse.Body.Bytes(), deleteFixture) {
		t.Fatalf("MicroBin delete route = (%d, %q, %q), want target fixture", deleteResponse.Code, deleteResponse.Header().Get("Content-Type"), deleteResponse.Body.String())
	}

	uploadBody := &bytes.Buffer{}
	uploadWriter := multipart.NewWriter(uploadBody)
	contentField, err := uploadWriter.CreateFormField("content")
	if err != nil {
		t.Fatalf("create MicroBin upload form field: %v", err)
	}
	if _, err := contentField.Write([]byte("mounted MicroBin upload")); err != nil {
		t.Fatalf("write MicroBin upload content: %v", err)
	}
	if err := uploadWriter.Close(); err != nil {
		t.Fatalf("close MicroBin upload form: %v", err)
	}
	uploadRequest := httptest.NewRequest(http.MethodPost, "/upload", uploadBody)
	uploadRequest.Host = "mb.example.com"
	uploadRequest.Header.Set("Content-Type", uploadWriter.FormDataContentType())
	uploadRequest.Header.Set("Accept", "text/html")
	uploadResponse := httptest.NewRecorder()
	server.router.ServeHTTP(uploadResponse, uploadRequest)
	redirectFixtureBytes, err := os.ReadFile(filepath.Join(fixtureDir, "microbin_upload_redirect.json"))
	if err != nil {
		t.Fatalf("read MicroBin upload redirect fixture: %v", err)
	}
	var redirectFixture struct {
		Status      int    `json:"status"`
		Location    string `json:"location"`
		ContentType string `json:"contentType"`
		Body        string `json:"body"`
	}
	if err := json.Unmarshal(redirectFixtureBytes, &redirectFixture); err != nil {
		t.Fatalf("decode MicroBin upload redirect fixture: %v", err)
	}
	redirectFixture.Location = strings.ReplaceAll(redirectFixture.Location, "{id}", strings.TrimPrefix(uploadResponse.Header().Get("Location"), "/upload/"))
	if uploadResponse.Code != redirectFixture.Status || uploadResponse.Header().Get("Location") != redirectFixture.Location || uploadResponse.Header().Get("Content-Type") != redirectFixture.ContentType || uploadResponse.Body.String() != redirectFixture.Body {
		t.Fatalf("MicroBin upload route = (%d, %q, %q, %q), want target redirect fixture", uploadResponse.Code, uploadResponse.Header().Get("Location"), uploadResponse.Header().Get("Content-Type"), uploadResponse.Body.String())
	}
}

func TestMountedPastebinUtilityRoutesUseTargetFixtures(t *testing.T) {
	projectRoot := routeContractProjectRoot(t)
	fixtureDir := filepath.Join(projectRoot, "src", "handler", "compat", "testdata")
	server := New(&stubDB{}, config.DefaultConfig(), nil, "test", "test", "test", t.TempDir(), t.TempDir())
	cases := []struct {
		name        string
		path        string
		body        string
		fixture     string
		contentType string
	}{
		{name: "list", path: "/api/api_post.php", body: "api_option=list", fixture: "pastebin_list_empty.xml", contentType: "text/xml; charset=utf-8"},
		{name: "userdetails", path: "/api/api_post.php", body: "api_option=userdetails", fixture: "pastebin_userdetails.xml", contentType: "text/xml; charset=utf-8"},
		{name: "delete", path: "/api/api_post.php", body: "api_option=delete&api_paste_key=fixturepaste&api_user_key=fixturetoken", fixture: "pastebin_delete_success.txt", contentType: "text/plain; charset=utf-8"},
		{name: "login", path: "/api/api_login.php", body: "", fixture: "pastebin_login.txt", contentType: "text/plain; charset=utf-8"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, testCase.path, strings.NewReader(testCase.body))
			request.Host = "pb.example.com"
			if testCase.path == "/api/api_post.php" {
				request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			}
			response := httptest.NewRecorder()
			server.router.ServeHTTP(response, request)
			fixture, err := os.ReadFile(filepath.Join(fixtureDir, testCase.fixture))
			if err != nil {
				t.Fatalf("read Pastebin fixture: %v", err)
			}
			fixture = bytes.TrimSuffix(fixture, []byte("\n"))
			if response.Code != http.StatusOK || response.Header().Get("Content-Type") != testCase.contentType || !bytes.Equal(response.Body.Bytes(), fixture) {
				t.Errorf("mounted Pastebin %s route = (%d, %q, %q), want target fixture", testCase.name, response.Code, response.Header().Get("Content-Type"), response.Body.String())
			}
		})
	}
}

func TestLenpasteCompatibilityRoutesRemainFixedWhenNativeVersionChanges(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.APIVersion = "v2"
	server := New(&stubDB{}, cfg, nil, "test", "test", "test", t.TempDir(), t.TempDir())
	for _, route := range []struct {
		method string
		path   string
	}{
		{method: http.MethodPost, path: "/api/v2/new"},
		{method: http.MethodGet, path: "/api/v2/get"},
		{method: http.MethodGet, path: "/api/v2/getServerInfo"},
	} {
		t.Run(route.method+" "+route.path, func(t *testing.T) {
			request := httptest.NewRequest(route.method, route.path, nil)
			response := httptest.NewRecorder()
			server.router.ServeHTTP(response, request)
			if response.Code != http.StatusNotFound {
				t.Fatalf("undocumented Lenpaste alias %s %s returned %d, want 404", route.method, route.path, response.Code)
			}
		})
	}
}

func TestMountedCompatibilityCreateRoutesMatchTargetFixtures(t *testing.T) {
	projectRoot := routeContractProjectRoot(t)
	fixtureDir := filepath.Join(projectRoot, "src", "handler", "compat", "testdata")
	createdPastes := make(map[string]*model.Paste)
	db := &stubDB{getPasteByIDFn: func(id string) (*model.Paste, error) {
		if paste := createdPastes[id]; paste != nil {
			return paste, nil
		}
		switch id {
		case "hastefixture":
			return &model.Paste{ID: id, Content: "raw haste content", Visibility: model.VisibilityPublic}, nil
		case "stikkedfixture":
			return &model.Paste{ID: id, Content: "stikked raw content", Visibility: model.VisibilityPublic}, nil
		case "pastebinfixture":
			return &model.Paste{ID: id, Content: "raw compat content", Visibility: model.VisibilityPublic}, nil
		case "lenpastefixture":
			return &model.Paste{ID: id, Title: "test", Content: "lenpaste body", Language: "text", Visibility: model.VisibilityPublic, CreatedAt: time.Unix(1700000000, 0).UTC()}, nil
		default:
			return nil, nil
		}
	}, createPasteFn: func(paste *model.Paste) error {
		copy := *paste
		createdPastes[paste.ID] = &copy
		return nil
	}}
	server := New(db, config.DefaultConfig(), nil, "test", "test", "test", t.TempDir(), t.TempDir())

	t.Run("pastebin", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodPost, "/api/api_post.php", strings.NewReader("api_option=paste&api_paste_code=route+fixture"))
		request.Host = "example.com"
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		response := httptest.NewRecorder()
		server.router.ServeHTTP(response, request)
		id := strings.TrimPrefix(response.Body.String(), "http://example.com/")
		fixture := readFixtureWithReplacement(t, fixtureDir, "pastebin_create_success.txt", "{id}", id)
		fixture = bytes.TrimSuffix(fixture, []byte("\n"))
		if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "text/plain; charset=utf-8" || id == response.Body.String() || !bytes.Equal(response.Body.Bytes(), fixture) {
			t.Fatalf("Pastebin route response = (%d, %q, %q), want target fixture", response.Code, response.Header().Get("Content-Type"), response.Body.String())
		}
		rawRequest := httptest.NewRequest(http.MethodGet, "/api/api_raw.php?i=pastebinfixture", nil)
		rawRequest.Host = "pb.example.com"
		rawResponse := httptest.NewRecorder()
		server.router.ServeHTTP(rawResponse, rawRequest)
		rawFixture, err := os.ReadFile(filepath.Join(fixtureDir, "pastebin_raw.txt"))
		if err != nil {
			t.Fatalf("read Pastebin raw fixture: %v", err)
		}
		rawFixture = bytes.TrimSuffix(rawFixture, []byte("\n"))
		if rawResponse.Code != http.StatusOK || rawResponse.Header().Get("Content-Type") != "text/plain; charset=utf-8" || !bytes.Equal(rawResponse.Body.Bytes(), rawFixture) {
			t.Fatalf("Pastebin raw route = (%d, %q, %q), want target fixture", rawResponse.Code, rawResponse.Header().Get("Content-Type"), rawResponse.Body.String())
		}
		missingRawRequest := httptest.NewRequest(http.MethodGet, "/api/api_raw.php?i=missing-pastebinfixture", nil)
		missingRawRequest.Host = "pb.example.com"
		missingRawResponse := httptest.NewRecorder()
		server.router.ServeHTTP(missingRawResponse, missingRawRequest)
		var missingRawFixture struct {
			Status      int    `json:"status"`
			ContentType string `json:"contentType"`
			Body        string `json:"body"`
		}
		missingRawFixtureBytes, err := os.ReadFile(filepath.Join(fixtureDir, "pastebin_raw_not_found.json"))
		if err != nil {
			t.Fatalf("read Pastebin raw not-found fixture: %v", err)
		}
		if err := json.Unmarshal(missingRawFixtureBytes, &missingRawFixture); err != nil {
			t.Fatalf("decode Pastebin raw not-found fixture: %v", err)
		}
		if missingRawResponse.Code != missingRawFixture.Status || missingRawResponse.Header().Get("Content-Type") != missingRawFixture.ContentType || missingRawResponse.Body.String() != missingRawFixture.Body {
			t.Fatalf("Pastebin raw missing route = (%d, %q, %q), want target fixture", missingRawResponse.Code, missingRawResponse.Header().Get("Content-Type"), missingRawResponse.Body.String())
		}
	})
	t.Run("lenpaste", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/new", strings.NewReader("body=route+fixture"))
		request.Host = "example.com"
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		response := httptest.NewRecorder()
		server.router.ServeHTTP(response, request)
		var got struct {
			ID         string `json:"id"`
			CreateTime int64  `json:"createTime"`
			DeleteTime int64  `json:"deleteTime"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode Lenpaste response: %v", err)
		}
		fixture := readFixtureWithReplacement(t, fixtureDir, "lenpaste_create_success.json", "{id}", got.ID)
		fixture = bytes.ReplaceAll(fixture, []byte("{createTime}"), []byte(fmt.Sprint(got.CreateTime)))
		fixture = bytes.ReplaceAll(fixture, []byte("{deleteTime}"), []byte(fmt.Sprint(got.DeleteTime)))
		if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/json" || got.ID == "" || !bytes.Equal(response.Body.Bytes(), fixture) {
			t.Fatalf("Lenpaste route response = (%d, %q, %q), want target fixture", response.Code, response.Header().Get("Content-Type"), response.Body.String())
		}
		getRequest := httptest.NewRequest(http.MethodGet, "/api/v1/get?id=lenpastefixture", nil)
		getResponse := httptest.NewRecorder()
		server.router.ServeHTTP(getResponse, getRequest)
		getFixture := readFixtureWithReplacement(t, fixtureDir, "lenpaste_paste.json", "{id}", "lenpastefixture")
		getFixture = bytes.ReplaceAll(getFixture, []byte("{createTime}"), []byte("1700000000"))
		if getResponse.Code != http.StatusOK || getResponse.Header().Get("Content-Type") != "application/json" || !bytes.Equal(getResponse.Body.Bytes(), getFixture) {
			t.Fatalf("Lenpaste get route = (%d, %q, %q), want target fixture", getResponse.Code, getResponse.Header().Get("Content-Type"), getResponse.Body.String())
		}
		serverInfoRequest := httptest.NewRequest(http.MethodGet, "/api/v1/getServerInfo", nil)
		serverInfoRequest.Host = "lp.example.com"
		serverInfoResponse := httptest.NewRecorder()
		server.router.ServeHTTP(serverInfoResponse, serverInfoRequest)
		serverInfoFixtureBytes, err := os.ReadFile(filepath.Join(fixtureDir, "lenpaste_server_info.json"))
		if err != nil {
			t.Fatalf("read Lenpaste server-info fixture: %v", err)
		}
		var serverInfoFixture map[string]json.RawMessage
		if err := json.Unmarshal(serverInfoFixtureBytes, &serverInfoFixture); err != nil {
			t.Fatalf("decode Lenpaste server-info fixture: %v", err)
		}
		var serverInfo map[string]json.RawMessage
		if err := json.Unmarshal(serverInfoResponse.Body.Bytes(), &serverInfo); err != nil {
			t.Fatalf("decode Lenpaste server-info response: %v", err)
		}
		syntaxes, ok := serverInfo["syntaxes"]
		var syntaxList []string
		if !ok || json.Unmarshal(syntaxes, &syntaxList) != nil || len(syntaxList) == 0 {
			t.Fatalf("Lenpaste server-info syntaxes = %s, want a non-empty syntax list", syntaxes)
		}
		delete(serverInfo, "syntaxes")
		actualServerInfo, err := json.MarshalIndent(serverInfo, "", "  ")
		if err != nil {
			t.Fatalf("encode Lenpaste server-info response: %v", err)
		}
		expectedServerInfo, err := json.MarshalIndent(serverInfoFixture, "", "  ")
		if err != nil {
			t.Fatalf("encode Lenpaste server-info fixture: %v", err)
		}
		if serverInfoResponse.Code != http.StatusOK || serverInfoResponse.Header().Get("Content-Type") != "application/json" || !bytes.Equal(actualServerInfo, expectedServerInfo) {
			t.Fatalf("Lenpaste server-info response = (%d, %q, %s), want target fixture", serverInfoResponse.Code, serverInfoResponse.Header().Get("Content-Type"), serverInfoResponse.Body.Bytes())
		}
		downloadRequest := httptest.NewRequest(http.MethodGet, "/dl/lenpastefixture", nil)
		downloadRequest.Host = "lp.example.com"
		downloadResponse := httptest.NewRecorder()
		server.router.ServeHTTP(downloadResponse, downloadRequest)
		var downloadFixture struct {
			Status             int    `json:"status"`
			ContentType        string `json:"contentType"`
			ContentDisposition string `json:"contentDisposition"`
			Nosniff            string `json:"nosniff"`
			Body               string `json:"body"`
		}
		downloadFixtureBytes, err := os.ReadFile(filepath.Join(fixtureDir, "lenpaste_download.json"))
		if err != nil {
			t.Fatalf("read Lenpaste download fixture: %v", err)
		}
		if err := json.Unmarshal(downloadFixtureBytes, &downloadFixture); err != nil {
			t.Fatalf("decode Lenpaste download fixture: %v", err)
		}
		if downloadResponse.Code != downloadFixture.Status || downloadResponse.Header().Get("Content-Type") != downloadFixture.ContentType || downloadResponse.Header().Get("Content-Disposition") != downloadFixture.ContentDisposition || downloadResponse.Header().Get("X-Content-Type-Options") != downloadFixture.Nosniff || downloadResponse.Body.String() != downloadFixture.Body {
			t.Fatalf("Lenpaste download response = (%d, %q, %q, %q), want target fixture", downloadResponse.Code, downloadResponse.Header().Get("Content-Type"), downloadResponse.Header().Get("Content-Disposition"), downloadResponse.Body.String())
		}
	})
	t.Run("stikked", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodPost, "/api/create", strings.NewReader("text=route+fixture"))
		request.Host = "compat.example"
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		response := httptest.NewRecorder()
		server.router.ServeHTTP(response, request)
		id := strings.TrimSuffix(strings.TrimPrefix(response.Body.String(), "http://compat.example/view/"), "\n")
		fixture := readFixtureWithReplacement(t, fixtureDir, "stikked_create_success.txt", "{id}", id)
		if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/json; charset=utf-8" || id == response.Body.String() || !bytes.Equal(response.Body.Bytes(), fixture) {
			t.Fatalf("Stikked route response = (%d, %q, %q), want target fixture", response.Code, response.Header().Get("Content-Type"), response.Body.String())
		}
		rawRequest := httptest.NewRequest(http.MethodGet, "/view/raw/stikkedfixture", nil)
		rawResponse := httptest.NewRecorder()
		server.router.ServeHTTP(rawResponse, rawRequest)
		rawFixture, err := os.ReadFile(filepath.Join(fixtureDir, "stikked_raw.txt"))
		if err != nil {
			t.Fatalf("read Stikked raw fixture: %v", err)
		}
		rawFixture = bytes.TrimSuffix(rawFixture, []byte("\n"))
		if rawResponse.Code != http.StatusOK || rawResponse.Header().Get("Content-Type") != "text/plain; charset=utf-8" || !bytes.Equal(rawResponse.Body.Bytes(), rawFixture) {
			t.Fatalf("Stikked raw route = (%d, %q, %q), want target fixture", rawResponse.Code, rawResponse.Header().Get("Content-Type"), rawResponse.Body.String())
		}
		unsupportedRequest := httptest.NewRequest(http.MethodGet, "/api/paste/stikkedfixture", nil)
		unsupportedRequest.Host = "sk.example.com"
		unsupportedResponse := httptest.NewRecorder()
		server.router.ServeHTTP(unsupportedResponse, unsupportedRequest)
		var unsupportedEnvelope map[string]any
		if err := json.Unmarshal(unsupportedResponse.Body.Bytes(), &unsupportedEnvelope); err != nil {
			t.Fatalf("decode unsupported Stikked route response: %v", err)
		}
		if unsupportedResponse.Code != http.StatusNotFound || unsupportedResponse.Header().Get("Content-Type") != "application/json" || unsupportedEnvelope["error"] != "NOT_FOUND" {
			t.Fatalf("Stikked unsupported API route = (%d, %q, %q), want normal API not-found response", unsupportedResponse.Code, unsupportedResponse.Header().Get("Content-Type"), unsupportedResponse.Body.String())
		}
	})
	t.Run("haste", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodPost, "/documents", strings.NewReader("route fixture"))
		request.Host = "example.com"
		request.Header.Set("Content-Type", "text/plain")
		response := httptest.NewRecorder()
		server.router.ServeHTTP(response, request)
		var created map[string]string
		if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
			t.Fatalf("decode Haste response: %v", err)
		}
		fixture := readFixtureWithReplacement(t, fixtureDir, "haste_document_created.json", "{key}", created["key"])
		fixture = bytes.TrimSuffix(fixture, []byte("\n"))
		if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/json" || created["key"] == "" || !bytes.Equal(response.Body.Bytes(), fixture) {
			t.Fatalf("Haste route response = (%d, %q, %q), want target fixture", response.Code, response.Header().Get("Content-Type"), response.Body.String())
		}
		getRequest := httptest.NewRequest(http.MethodGet, "/documents/hastefixture", nil)
		getRequest.Host = "hb.example.com"
		getResponse := httptest.NewRecorder()
		server.router.ServeHTTP(getResponse, getRequest)
		getFixture := readFixtureWithReplacement(t, fixtureDir, "haste_document_found.json", "{key}", "hastefixture")
		getFixture = bytes.TrimSuffix(getFixture, []byte("\n"))
		if getResponse.Code != http.StatusOK || getResponse.Header().Get("Content-Type") != "application/json" || !bytes.Equal(getResponse.Body.Bytes(), getFixture) {
			t.Fatalf("Haste get route = (%d, %q, %q), want target fixture", getResponse.Code, getResponse.Header().Get("Content-Type"), getResponse.Body.String())
		}
		headRequest := httptest.NewRequest(http.MethodHead, "/documents/hastefixture", nil)
		headRequest.Host = "hb.example.com"
		headResponse := httptest.NewRecorder()
		server.router.ServeHTTP(headResponse, headRequest)
		headFixture, err := os.ReadFile(filepath.Join(fixtureDir, "haste_document_head.json"))
		if err != nil {
			t.Fatalf("read Haste HEAD fixture: %v", err)
		}
		var headContract struct {
			Status      int    `json:"status"`
			ContentType string `json:"contentType"`
			Body        string `json:"body"`
		}
		if err := json.Unmarshal(headFixture, &headContract); err != nil {
			t.Fatalf("decode Haste HEAD fixture: %v", err)
		}
		if headResponse.Code != headContract.Status || headResponse.Header().Get("Content-Type") != headContract.ContentType || headResponse.Body.String() != headContract.Body {
			t.Fatalf("Haste HEAD route = (%d, %q, %q), want target fixture", headResponse.Code, headResponse.Header().Get("Content-Type"), headResponse.Body.String())
		}
		missingRequest := httptest.NewRequest(http.MethodGet, "/documents/missing", nil)
		missingRequest.Host = "hb.example.com"
		missingResponse := httptest.NewRecorder()
		server.router.ServeHTTP(missingResponse, missingRequest)
		missingFixture, err := os.ReadFile(filepath.Join(fixtureDir, "haste_document_not_found.json"))
		if err != nil {
			t.Fatalf("read Haste missing fixture: %v", err)
		}
		missingFixture = bytes.TrimSuffix(missingFixture, []byte("\n"))
		if missingResponse.Code != http.StatusNotFound || missingResponse.Header().Get("Content-Type") != "application/json" || !bytes.Equal(missingResponse.Body.Bytes(), missingFixture) {
			t.Fatalf("Haste missing route = (%d, %q, %q), want target fixture", missingResponse.Code, missingResponse.Header().Get("Content-Type"), missingResponse.Body.String())
		}
		headMissingRequest := httptest.NewRequest(http.MethodHead, "/documents/missing", nil)
		headMissingRequest.Host = "hb.example.com"
		headMissingResponse := httptest.NewRecorder()
		server.router.ServeHTTP(headMissingResponse, headMissingRequest)
		if headMissingResponse.Code != http.StatusNotFound || headMissingResponse.Header().Get("Content-Type") != "application/json" || headMissingResponse.Body.Len() != 0 {
			t.Fatalf("Haste missing HEAD route = (%d, %q, %q), want 404 application/json with no body", headMissingResponse.Code, headMissingResponse.Header().Get("Content-Type"), headMissingResponse.Body.String())
		}
	})
}

func readFixtureWithReplacement(t *testing.T, fixtureDir, name, placeholder, value string) []byte {
	t.Helper()
	fixture, err := os.ReadFile(filepath.Join(fixtureDir, name))
	if err != nil {
		t.Fatalf("read %s fixture: %v", name, err)
	}
	return bytes.ReplaceAll(fixture, []byte(placeholder), []byte(value))
}

type pageContractPattern struct {
	contractPattern
	optional bool
}

func parseProjectPageContract(document, apiVersion string) ([]contractOperation, error) {
	const heading = "### Page routes"
	start := strings.Index(document, heading)
	if start < 0 {
		return nil, fmt.Errorf("IDEA.md is missing required %q inventory", heading)
	}
	section := document[start+len(heading):]
	if end := strings.Index(section, "\n### "); end >= 0 {
		section = section[:end]
	}
	operations := make(map[contractOperation]struct{})
	columns := map[string]int{}
	for _, line := range strings.Split(section, "\n") {
		if !strings.HasPrefix(line, "|") {
			continue
		}
		cells := markdownTableCells(line)
		if len(cells) == 0 || isMarkdownTableSeparator(cells) {
			continue
		}
		if pathIndex, methodIndex := routeTableColumns(cells); pathIndex >= 0 && methodIndex >= 0 {
			columns["path"], columns["method"] = pathIndex, methodIndex
			for index, cell := range cells {
				name := strings.ToLower(strings.TrimSpace(cell))
				switch {
				case name == "page or action":
					columns["page or action"] = index
				case name == "authentication":
					columns["authentication"] = index
				case strings.HasPrefix(name, "purpose"):
					columns["purpose"] = index
				}
			}
			continue
		}
		if len(columns) != 5 {
			return nil, fmt.Errorf("IDEA.md page route inventory must include method, path, page or action, authentication, and purpose columns")
		}
		if len(cells) <= columns["purpose"] {
			return nil, fmt.Errorf("IDEA.md page route row has missing required columns: %s", line)
		}
		pathCell := strings.TrimSpace(cells[columns["path"]])
		if len(pathCell) < 2 || pathCell[0] != '`' || pathCell[len(pathCell)-1] != '`' {
			return nil, fmt.Errorf("IDEA.md page route path must be one backticked path: %s", line)
		}
		path := trimMarkdownCode(pathCell)
		if !strings.HasPrefix(path, "/") || strings.TrimSpace(cells[columns["page or action"]]) == "" || strings.TrimSpace(cells[columns["authentication"]]) == "" {
			return nil, fmt.Errorf("IDEA.md page route row must include path, page or action, and authentication: %s", line)
		}
		method := strings.ToUpper(strings.TrimSpace(cells[columns["method"]]))
		if !isHTTPMethod(method) {
			return nil, fmt.Errorf("IDEA.md has invalid page route method %q in %s", method, line)
		}
		purpose := strings.ToLower(strings.TrimSpace(cells[columns["purpose"]]))
		if purpose == "" {
			return nil, fmt.Errorf("IDEA.md page route row must include its purpose: %s", line)
		}
		if method == http.MethodPost && (!strings.Contains(purpose, "fields:") || !strings.Contains(purpose, "paired api route:")) {
			return nil, fmt.Errorf("IDEA.md POST page action must list form fields and its paired API route or N/A: %s", line)
		}
		operations[contractOperation{method: method, path: normalizeContractPath(path, apiVersion)}] = struct{}{}
	}
	if len(columns) != 5 {
		return nil, fmt.Errorf("IDEA.md page route inventory must include method, path, page or action, authentication, and purpose columns")
	}
	return sortedContractOperations(operations), nil
}

func parseTemplatePageContract(document, apiVersion string) ([]pageContractPattern, error) {
	lines := strings.Split(document, "\n")
	fenced := false
	optionalHeading := false
	var header []string
	var headerIndexes = struct{ path, method int }{path: -1, method: -1}
	tableExample := false
	var patterns []pageContractPattern
	seen := make(map[contractOperation]bool)
	for index, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
			header = nil
			continue
		}
		if fenced {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			optionalHeading = strings.Contains(strings.ToUpper(trimmed), "OPTIONAL")
			header = nil
			tableExample = false
		}
		if !strings.HasPrefix(trimmed, "|") {
			if trimmed == "" || strings.HasPrefix(trimmed, "**") {
				header = nil
				tableExample = false
			}
			continue
		}
		cells := markdownTableCells(trimmed)
		if len(cells) == 0 {
			continue
		}
		if isMarkdownTableSeparator(cells) {
			continue
		}
		pathIndex, methodIndex := routeTableColumns(cells)
		if pathIndex >= 0 && methodIndex >= 0 {
			header = cells
			headerIndexes.path, headerIndexes.method = pathIndex, methodIndex
			introduction := strings.ToLower(previousNonEmptyLine(lines, index-1))
			tableExample = strings.Contains(introduction, "example") || strings.Contains(introduction, "illustrative")
			continue
		}
		if header == nil || headerIndexes.path >= len(cells) || headerIndexes.method >= len(cells) {
			header = nil
			continue
		}
		pathCell, methodCell := strings.TrimSpace(cells[headerIndexes.path]), strings.TrimSpace(cells[headerIndexes.method])
		if len(pathCell) < 2 || pathCell[0] != '`' || pathCell[len(pathCell)-1] != '`' {
			continue
		}
		path := trimMarkdownCode(pathCell)
		basePath := strings.SplitN(path, "[", 2)[0]
		if !strings.HasPrefix(path, "/") || isTemplateAPIPath(basePath) || isInternalPagePath(basePath) {
			continue
		}
		if tableExample {
			continue
		}
		methods, ok := parseContractMethods(methodCell, path)
		if !ok {
			continue
		}
		path = normalizeContractPath(path, apiVersion)
		for _, method := range methods {
			for _, expandedPath := range expandOptionalContractPath(path) {
				operation := contractOperation{method: method, path: expandedPath}
				if seen[operation] {
					continue
				}
				seen[operation] = true
				patterns = append(patterns, pageContractPattern{contractPattern: contractPattern(operation), optional: optionalHeading})
			}
		}
	}
	if len(patterns) == 0 {
		return nil, fmt.Errorf("AI.md contains no methoded template page routes")
	}
	return patterns, nil
}

func parseContractMethods(cell, path string) ([]string, bool) {
	value := strings.ToUpper(strings.TrimSpace(cell))
	if value == "ALL" {
		if !strings.HasSuffix(path, "/*") {
			return nil, false
		}
		return []string{"*"}, true
	}
	value = strings.ReplaceAll(value, " ", "")
	value = strings.ReplaceAll(value, "\t", "")
	methods := strings.FieldsFunc(value, func(r rune) bool { return r == '/' || r == ',' })
	if len(methods) == 0 {
		return nil, false
	}
	for _, method := range methods {
		if !isHTTPMethod(method) {
			return nil, false
		}
	}
	return methods, true
}

func expandOptionalContractPath(path string) []string {
	start := strings.Index(path, "[")
	if start < 0 || !strings.HasSuffix(path, "]") {
		return []string{path}
	}
	without := path[:start] + path[len(path)-1:]
	without = strings.TrimSuffix(without, "]")
	with := path[:start] + path[start+1:len(path)-1]
	return []string{without, with}
}

func routeTableColumns(cells []string) (int, int) {
	pathIndex, methodIndex := -1, -1
	for index, cell := range cells {
		cell = strings.Trim(strings.TrimSpace(cell), "*`")
		switch strings.ToLower(cell) {
		case "endpoint", "path", "route", "api route":
			pathIndex = index
		case "method", "methods":
			methodIndex = index
		}
	}
	return pathIndex, methodIndex
}

func isMarkdownTableSeparator(cells []string) bool {
	for _, cell := range cells {
		if strings.Trim(cell, ":- ") != "" {
			return false
		}
	}
	return true
}

func previousNonEmptyLine(lines []string, index int) string {
	for ; index >= 0; index-- {
		if line := strings.TrimSpace(lines[index]); line != "" {
			return line
		}
	}
	return ""
}

func isInternalPagePath(path string) bool {
	if strings.HasPrefix(path, "/debug/") || strings.HasPrefix(path, "/server/tor/") || strings.HasPrefix(path, "/server/metrics") || path == "/metrics" || strings.HasPrefix(path, "/metrics/") {
		return true
	}
	if path == "/api/metrics" || strings.HasPrefix(path, "/api/metrics/") {
		return true
	}
	if strings.HasPrefix(path, "/api/") {
		segments := strings.Split(strings.TrimPrefix(path, "/api/"), "/")
		return len(segments) >= 2 && (segments[1] == "metrics" || len(segments) >= 3 && segments[1] == "server" && segments[2] == "metrics")
	}
	return false
}

func collectRegisteredPageContract(t *testing.T, router chi.Router, apiVersion string) []contractOperation {
	t.Helper()
	operations := make(map[contractOperation]struct{})
	if err := chi.Walk(router, func(method, path string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		method = strings.ToUpper(method)
		path = normalizeContractPath(path, apiVersion)
		if path == "/.well-known" || path == "/.well-known/*" {
			return nil
		}
		if isStaticAssetPath(path) {
			return nil
		}
		if isTemplateAPIPath(path) || isInternalPagePath(path) {
			return nil
		}
		operations[contractOperation{method: method, path: path}] = struct{}{}
		return nil
	}); err != nil {
		t.Fatalf("walk registered page routes: %v", err)
	}
	return sortedContractOperations(operations)
}

func isStaticAssetPath(path string) bool {
	return strings.HasPrefix(path, "/static/") || path == "/static/*" || path == "/favicon.ico" || path == "/robots.txt" || path == "/manifest.json" || path == "/sw.js"
}

func containsPagePattern(patterns []pageContractPattern, operation contractOperation) bool {
	for _, pattern := range patterns {
		if pattern.method != "*" && pattern.method != operation.method {
			continue
		}
		if contractPathMatches(pattern.path, operation.path) {
			return true
		}
	}
	return false
}

func sortedContractOperations(operations map[contractOperation]struct{}) []contractOperation {
	result := make([]contractOperation, 0, len(operations))
	for operation := range operations {
		result = append(result, operation)
	}
	sortContractOperations(result)
	return result
}

func requiresOpenAPIDocumentation(operation contractOperation, compatibilityOperations []contractOperation) bool {
	return isTemplateAPIPath(operation.path) && !isInternalPagePath(operation.path) && !containsOperation(compatibilityOperations, operation)
}

func parseCompatibilityAPIContract(document, apiVersion string) ([]contractOperation, error) {
	const headings = "### MicroBin route compatibility inventory\n### Other compatibility route inventories"
	var operations []contractOperation
	for _, heading := range strings.Split(headings, "\n") {
		start := strings.Index(document, heading)
		if start < 0 {
			return nil, fmt.Errorf("IDEA.md is missing compatibility inventory %q", heading)
		}
		section := document[start+len(heading):]
		if end := strings.Index(section, "\n### "); end >= 0 {
			section = section[:end]
		}
		for _, line := range strings.Split(section, "\n") {
			if !strings.HasPrefix(line, "|") {
				continue
			}
			cells := markdownTableCells(line)
			if len(cells) < 4 || cells[0] == "Method" || strings.HasPrefix(cells[0], "-") {
				continue
			}
			status := strings.ToLower(strings.TrimSpace(cells[2]))
			if status != "implemented" && status != "not supported" {
				continue
			}
			if status == "not supported" && strings.Contains(strings.ToLower(cells[3]), "shadowed") {
				continue
			}
			path := trimMarkdownCode(cells[1])
			if !isTemplateAPIPath(path) {
				continue
			}
			for _, method := range strings.Split(cells[0], ",") {
				method = strings.ToUpper(strings.TrimSpace(method))
				if !isHTTPMethod(method) {
					return nil, fmt.Errorf("IDEA.md has invalid compatibility method %q in %s", method, line)
				}
				operations = append(operations, contractOperation{method: method, path: normalizeContractPath(path, apiVersion)})
			}
		}
	}
	return operations, nil
}

func routeContractProjectRoot(t *testing.T) string {
	t.Helper()
	_, sourceFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve route contract test source path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(sourceFile), "..", ".."))
}

func readRouteContractFile(t *testing.T, path string) string {
	t.Helper()
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read route contract source %s: %v", path, err)
	}
	return string(contents)
}

func parseTemplateAPIContract(document, apiVersion string) ([]contractPattern, error) {
	const heading = "## Root-Level Endpoints"
	start := strings.Index(document, heading)
	if start < 0 {
		return nil, fmt.Errorf("AI.md is missing %q", heading)
	}
	section := document[start+len(heading):]
	if end := strings.Index(section, "\n**NOTE:**"); end >= 0 {
		section = section[:end]
	}
	var patterns []contractPattern
	headerIndexes := struct{ path, method int }{path: -1, method: -1}
	for _, line := range strings.Split(section, "\n") {
		if !strings.HasPrefix(line, "|") {
			continue
		}
		cells := markdownTableCells(line)
		if len(cells) == 0 || isMarkdownTableSeparator(cells) {
			continue
		}
		pathIndex, methodIndex := routeTableColumns(cells)
		if pathIndex >= 0 && methodIndex >= 0 {
			headerIndexes.path, headerIndexes.method = pathIndex, methodIndex
			continue
		}
		if headerIndexes.path < 0 || headerIndexes.path >= len(cells) || headerIndexes.method >= len(cells) {
			continue
		}
		pathCell := strings.TrimSpace(cells[headerIndexes.path])
		if len(pathCell) < 2 || pathCell[0] != '`' || pathCell[len(pathCell)-1] != '`' {
			continue
		}
		path := trimMarkdownCode(pathCell)
		if !strings.HasPrefix(path, "/") || (!isTemplateAPIPath(path) && !isInternalPagePath(path)) {
			continue
		}
		methods, ok := parseContractMethods(cells[headerIndexes.method], path)
		if !ok {
			continue
		}
		for _, method := range methods {
			for _, expandedPath := range expandOptionalContractPath(path) {
				patterns = append(patterns, contractPattern{method: method, path: normalizeContractPath(expandedPath, apiVersion)})
			}
		}
	}
	if len(patterns) == 0 {
		return nil, fmt.Errorf("AI.md %s contains no API routes", heading)
	}
	return patterns, nil
}

func parseProjectAPIContract(document, apiVersion string) ([]contractOperation, error) {
	const heading = "### API routes"
	start := strings.Index(document, heading)
	if start < 0 {
		return nil, fmt.Errorf("IDEA.md is missing required %q inventory", heading)
	}
	section := document[start+len(heading):]
	if end := strings.Index(section, "\n### "); end >= 0 {
		section = section[:end]
	}
	operations := make(map[contractOperation]struct{})
	for _, line := range strings.Split(section, "\n") {
		if !strings.HasPrefix(line, "|") {
			continue
		}
		cells := markdownTableCells(line)
		if len(cells) < 4 || cells[0] == "Method" || strings.HasPrefix(cells[0], "-") {
			continue
		}
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(cells[len(cells)-1])), "unsupported") {
			continue
		}
		path := trimMarkdownCode(cells[1])
		if strings.TrimSpace(cells[2]) == "" || strings.TrimSpace(cells[3]) == "" {
			return nil, fmt.Errorf("IDEA.md route row must include auth and purpose/request/response details: %s", line)
		}
		if strings.EqualFold(cells[0], "TCP") {
			continue
		}
		for _, method := range strings.Split(cells[0], ",") {
			method = strings.ToUpper(strings.TrimSpace(method))
			if !isHTTPMethod(method) {
				return nil, fmt.Errorf("IDEA.md has invalid API route method %q in %s", method, line)
			}
			operations[contractOperation{method: method, path: normalizeContractPath(path, apiVersion)}] = struct{}{}
		}
	}
	result := make([]contractOperation, 0, len(operations))
	for operation := range operations {
		result = append(result, operation)
	}
	sortContractOperations(result)
	return result, nil
}

func markdownTableCells(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	cells := strings.Split(line, "|")
	for i := range cells {
		cells[i] = strings.TrimSpace(cells[i])
	}
	return cells
}

func trimMarkdownCode(value string) string {
	return strings.Trim(strings.TrimSpace(value), "`")
}

func isHTTPMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

func isTemplateAPIPath(path string) bool {
	return strings.HasPrefix(path, "/api/") || path == "/mcp"
}

func normalizeContractPath(path, apiVersion string) string {
	path = strings.TrimSpace(path)
	path = strings.Trim(path, "`")
	path = strings.ReplaceAll(path, "/api/"+apiVersion, "/api/{api_version}")
	path = regexp.MustCompile(`\{[^}]+\}`).ReplaceAllStringFunc(path, func(parameter string) string {
		if parameter == "{api_version}" {
			return parameter
		}
		return "{param}"
	})
	path = regexp.MustCompile(`/+$`).ReplaceAllString(path, "")
	if path == "" {
		return "/"
	}
	return path
}

func collectRegisteredAPIContract(t *testing.T, router chi.Router, templates []contractPattern, projectOperations []contractOperation, apiVersion string) []contractOperation {
	t.Helper()
	operations := make(map[contractOperation]struct{})
	if err := chi.Walk(router, func(method, path string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		method = strings.ToUpper(method)
		operation := contractOperation{method: method, path: normalizeContractPath(path, apiVersion)}
		if !coveredByContract(operation, templates, projectOperations) {
			return nil
		}
		operations[operation] = struct{}{}
		return nil
	}); err != nil {
		t.Fatalf("walk registered routes: %v", err)
	}
	result := make([]contractOperation, 0, len(operations))
	for operation := range operations {
		result = append(result, operation)
	}
	sortContractOperations(result)
	return result
}

func collectOpenAPIContract(t *testing.T, server *Server, templates []contractPattern, projectOperations []contractOperation, apiVersion string) []contractOperation {
	t.Helper()
	response := httptest.NewRecorder()
	server.swaggerHandler.ServeSpec(response, httptest.NewRequest(http.MethodGet, "/api/"+apiVersion+"/server/swagger", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("OpenAPI response status = %d, want %d", response.Code, http.StatusOK)
	}
	var document struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &document); err != nil {
		t.Fatalf("decode OpenAPI: %v", err)
	}
	operations := make(map[contractOperation]struct{})
	for path, methods := range document.Paths {
		path = normalizeContractPath(path, apiVersion)
		for method := range methods {
			method = strings.ToUpper(method)
			if !isHTTPMethod(method) {
				continue
			}
			operation := contractOperation{method: method, path: path}
			if coveredByContract(operation, templates, projectOperations) {
				operations[operation] = struct{}{}
			}
		}
	}
	result := make([]contractOperation, 0, len(operations))
	for operation := range operations {
		result = append(result, operation)
	}
	sortContractOperations(result)
	return result
}

func containsOperation(operations []contractOperation, want contractOperation) bool {
	for _, operation := range operations {
		if contractPathMatches(operation.path, want.path) && (operation.method == want.method || operation.method == "*") {
			return true
		}
	}
	return false
}

func containsExactOperation(operations []contractOperation, want contractOperation) bool {
	for _, operation := range operations {
		if operation.path == want.path && (operation.method == want.method || operation.method == "*") {
			return true
		}
	}
	return false
}

func containsPath(operations []contractOperation, path string) bool {
	for _, operation := range operations {
		if operation.path == path {
			return true
		}
	}
	return false
}

func containsPattern(operations []contractOperation, pattern contractPattern) bool {
	for _, operation := range operations {
		if pattern.method != "*" && operation.method != pattern.method {
			continue
		}
		if contractPathMatches(pattern.path, operation.path) {
			return true
		}
	}
	return false
}

func coveredByContract(operation contractOperation, templates []contractPattern, project []contractOperation) bool {
	if containsOperation(project, operation) {
		return true
	}
	for _, pattern := range templates {
		if pattern.method != "*" && pattern.method != operation.method {
			continue
		}
		if contractPathMatches(pattern.path, operation.path) {
			return true
		}
	}
	return false
}

func contractPathMatches(pattern, path string) bool {
	if pattern == path {
		return true
	}
	if strings.HasSuffix(pattern, "/*") {
		return strings.HasPrefix(path, strings.TrimSuffix(pattern, "*"))
	}
	if open := strings.Index(pattern, "["); open >= 0 {
		close := strings.Index(pattern[open:], "]")
		if close >= 0 {
			optional := pattern[open+1 : open+close]
			base := pattern[:open] + pattern[open+close+1:]
			if path == base || path == strings.TrimSuffix(base, "/")+optional {
				return true
			}
		}
	}
	patternParts := strings.Split(strings.Trim(pattern, "/"), "/")
	pathParts := strings.Split(strings.Trim(path, "/"), "/")
	if len(patternParts) != len(pathParts) {
		return false
	}
	for index, part := range patternParts {
		if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") {
			if pathParts[index] == "" {
				return false
			}
			continue
		}
		if part != pathParts[index] {
			return false
		}
	}
	return true
}

func sortContractOperations(operations []contractOperation) {
	sort.Slice(operations, func(i, j int) bool {
		if operations[i].path == operations[j].path {
			return operations[i].method < operations[j].method
		}
		return operations[i].path < operations[j].path
	})
}
