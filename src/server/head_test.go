package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apimgr/cairnbin/src/config"

	"github.com/apimgr/cairnbin/src/common/httputil"
)

func TestHeadRequestMiddlewarePreservesMetadataWithoutSideEffects(t *testing.T) {
	var method string
	handler := headRequestMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		if !httputil.IsHeadRequest(r) {
			t.Error("HEAD marker missing from downstream request")
		}
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Set-Cookie", "owner_token=secret; Path=/")
		w.Header().Set("Clear-Site-Data", `"cache", "storage"`)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("hello"))
	}))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/resource", nil))
	if method != http.MethodGet {
		t.Fatalf("downstream method = %q, want GET", method)
	}
	if rec.Code != http.StatusCreated || rec.Body.Len() != 0 {
		t.Fatalf("response = %d %q, want 201 with no body", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Length"); got != "5" {
		t.Fatalf("Content-Length = %q, want 5", got)
	}
	if rec.Header().Get("Content-Type") != "text/plain" {
		t.Fatalf("Content-Type = %q", rec.Header().Get("Content-Type"))
	}
	if rec.Header().Get("Set-Cookie") != "" || rec.Header().Get("Clear-Site-Data") != "" {
		t.Fatalf("HEAD leaked state headers: %s", strings.Join(rec.Header().Values("Set-Cookie"), ", "))
	}
}

func TestOfflineCacheEligibilityRequiresPublicNavigation(t *testing.T) {
	s := &Server{}
	req := httptest.NewRequest(http.MethodGet, "/server/about", nil)
	req.Header.Set("Sec-Fetch-Dest", "document")
	if !s.offlineCacheEligible(req, "about.html") {
		t.Fatal("public about navigation should be eligible for offline caching")
	}
	req.AddCookie(&http.Cookie{Name: ownerCookieName, Value: "owner"})
	if s.offlineCacheEligible(req, "about.html") {
		t.Fatal("owner-specific navigation must not be eligible for offline caching")
	}
	req = httptest.NewRequest(http.MethodGet, "/server/privacy", nil)
	req.Header.Set("Sec-Fetch-Dest", "document")
	if s.offlineCacheEligible(req, "privacy.html") {
		t.Fatal("a page with its own form must not be eligible for offline caching")
	}
}

func requestWithValidCSRF(t *testing.T, s *Server, r *http.Request) *http.Request {
	t.Helper()
	token, err := s.generateCSRFToken("")
	if err != nil {
		t.Fatalf("generate CSRF token: %v", err)
	}
	cfg := s.liveCfg().Server.CSRF
	r.AddCookie(&http.Cookie{Name: cfg.CookieName, Value: token})
	r.Header.Set(cfg.HeaderName, token)
	return r
}

func TestAllowHeaderIncludesImplicitHead(t *testing.T) {
	s := New(&stubDB{}, config.DefaultConfig(), nil, "1.0.0", "abc", "now", t.TempDir(), t.TempDir())
	s.csrfSecret = []byte("test-csrf-secret-key-for-unit-tests")
	rec := httptest.NewRecorder()
	request := requestWithValidCSRF(t, s, httptest.NewRequest(http.MethodPut, "/feed.xml", nil))
	s.router.ServeHTTP(rec, request)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("unsupported method status = %d, want 405", rec.Code)
	}
	if !containsMethod(strings.Split(rec.Header().Get("Allow"), ", "), http.MethodHead) {
		t.Fatalf("Allow = %q, want HEAD", rec.Header().Get("Allow"))
	}
}

func TestPublicPageOfflineCacheHeadersAreVariantSafe(t *testing.T) {
	s := New(&stubDB{}, config.DefaultConfig(), nil, "1.0.0", "abc", "now", t.TempDir(), t.TempDir())
	s.csrfSecret = []byte("test-csrf-secret-key-for-unit-tests")
	request := httptest.NewRequest(http.MethodGet, "/server/about", nil)
	request.Header.Set("Sec-Fetch-Dest", "document")
	request.Header.Set("Accept", "text/html")
	public := httptest.NewRecorder()
	s.router.ServeHTTP(public, request)
	if public.Code != http.StatusOK || public.Header().Get("X-Offline-Cache") != "public" {
		t.Fatalf("public page response status=%d offline=%q", public.Code, public.Header().Get("X-Offline-Cache"))
	}
	if got := public.Header().Get("X-Offline-Variant"); got != "dark.en.none" {
		t.Fatalf("public page offline variant = %q, want dark.en.none", got)
	}
	if !strings.Contains(public.Body.String(), `<meta name="offline-variant" content="dark.en.none">`) {
		t.Fatal("public page omitted its offline variant meta tag")
	}
	for _, expected := range []string{"Cookie", "Accept-Language"} {
		if !strings.Contains(public.Header().Get("Vary"), expected) {
			t.Errorf("public page Vary = %q, missing %q", public.Header().Get("Vary"), expected)
		}
	}
	if got := public.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("public HTML Cache-Control = %q, want no-store", got)
	}

	privateRequest := httptest.NewRequest(http.MethodGet, "/server/about", nil)
	privateRequest.Header.Set("Sec-Fetch-Dest", "document")
	privateRequest.Header.Set("Accept", "text/html")
	privateRequest.AddCookie(&http.Cookie{Name: ownerCookieName, Value: "owner"})
	private := httptest.NewRecorder()
	s.router.ServeHTTP(private, privateRequest)
	if private.Header().Get("X-Offline-Cache") != "" {
		t.Errorf("owner-specific page carries X-Offline-Cache=%q", private.Header().Get("X-Offline-Cache"))
	}
}

func TestServiceWorkerCachesOnlyPublicNavigations(t *testing.T) {
	s := &Server{cfg: config.DefaultConfig()}
	rec := httptest.NewRecorder()
	s.handleServiceWorker(rec, httptest.NewRequest(http.MethodGet, "/sw.js", nil))
	script := rec.Body.String()
	for _, required := range []string{
		"response.headers.get('X-Offline-Cache') === 'public'",
		"offlineKey(variant, url)",
		"OFFLINE_VARIANT",
		"storeOfflineVariant(offlineVariant)",
		"readOfflineVariant()",
		"cache.keys()",
		"cache.delete(key)",
		"X-Offline-Variant",
		"else {\n      await deleteCachedURL(request);\n    }",
		"return response;",
	} {
		if !strings.Contains(script, required) {
			t.Errorf("service worker omitted public navigation rule %q", required)
		}
	}
	if strings.Contains(script, "ignoreVary") {
		t.Fatal("service worker bypasses response Vary headers")
	}
}
