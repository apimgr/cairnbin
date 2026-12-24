package server

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestCSRFMiddlewareSkipsBackendAndCompat verifies out-of-scope routes neither
// reject tokenless requests nor issue CSRF cookies.
func TestCSRFMiddlewareSkipsBackendAndCompat(t *testing.T) {
	s := newCSRFServer()
	for _, path := range []string{"/api/v1/pastes", "/api/new", "/documents", "/upload", "/view/abc"} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "http://example.com"+path, nil)
			rec := httptest.NewRecorder()
			called := false
			s.csrfMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })).ServeHTTP(rec, req)
			if !called {
				t.Fatal("out-of-scope request did not reach handler")
			}
			if cookies := rec.Result().Cookies(); len(cookies) != 0 {
				t.Fatalf("out-of-scope route received CSRF cookie: %#v", cookies)
			}
		})
	}
	req := httptest.NewRequest(http.MethodPost, "http://example.com/", strings.NewReader("sprunge=compat+body"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	called := false
	s.csrfMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })).ServeHTTP(rec, req)
	if !called || len(rec.Result().Cookies()) != 0 {
		t.Fatalf("compat root request reached handler=%v cookies=%v, want pass-through without token", called, rec.Result().Cookies())
	}
}

func TestCSRFMiddlewareProtectsFrontendAliases(t *testing.T) {
	s := newCSRFServer()
	for _, path := range []string{"/", "/pastes", "/create", "/remove/abc", "/server/preferences"} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "http://example.com"+path, nil)
			rec := httptest.NewRecorder()
			called := false
			s.csrfMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })).ServeHTTP(rec, req)
			if called || rec.Code != http.StatusForbidden {
				t.Fatalf("request reached handler=%v status=%d, want rejection", called, rec.Code)
			}
		})
	}
}

func TestCSRFMiddlewareFailsClosedWithoutSigningSecret(t *testing.T) {
	s := newCSRFServer()
	s.csrfSecret = nil
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		t.Run(method, func(t *testing.T) {
			req := httptest.NewRequest(method, "http://example.com/", nil)
			if method == http.MethodGet {
				req.Header.Set("Accept", "text/html")
			}
			rec := httptest.NewRecorder()
			called := false
			s.csrfMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })).ServeHTTP(rec, req)
			if called || rec.Code != http.StatusInternalServerError {
				t.Fatalf("handler reached=%v status=%d, want false/500", called, rec.Code)
			}
		})
	}
}

func TestCSRFMiddlewareOnlyIssuesCookiesForHTMLNavigation(t *testing.T) {
	s := newCSRFServer()
	for _, tc := range []struct {
		name       string
		path       string
		accept     string
		wantCookie bool
	}{
		{"HTML page", "/", "text/html", true},
		{"static asset", "/static/app.js", "*/*", false},
		{"raw response", "/raw/abc", "text/plain", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://example.com"+tc.path, nil)
			req.Header.Set("Accept", tc.accept)
			rec := httptest.NewRecorder()
			s.csrfMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).ServeHTTP(rec, req)
			found := false
			for _, cookie := range rec.Result().Cookies() {
				found = found || cookie.Name == "csrf_token"
			}
			if found != tc.wantCookie {
				t.Fatalf("CSRF cookie present = %v, want %v", found, tc.wantCookie)
			}
		})
	}
}

func TestCSRFMiddlewareRootCompatibilityUsesActualDispatcherHosts(t *testing.T) {
	s := newCSRFServer()
	for _, tc := range []struct {
		host   string
		wantOK bool
	}{
		{"termbin.pste.us", true},
		{"sprunge.pste.us", true},
		{"microbin.pste.us", false},
		{"example.com", false},
	} {
		t.Run(tc.host, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "http://"+tc.host+"/", nil)
			rec := httptest.NewRecorder()
			called := false
			s.csrfMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })).ServeHTTP(rec, req)
			if called != tc.wantOK {
				t.Fatalf("handler reached = %v, want %v (status %d)", called, tc.wantOK, rec.Code)
			}
		})
	}
}

func TestCSRFMiddlewarePreservesMultipartCompatibilityBodyForInFlightGuard(t *testing.T) {
	s := newCSRFServer()
	calls := 0
	handler := s.csrfMiddleware(s.inFlightGuardMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read forwarded multipart body: %v", err)
		}
		_, _ = w.Write(body)
	})))
	for _, tc := range []struct {
		field, content string
	}{
		{field: "sprunge", content: "first multipart payload"},
		{field: "f:1", content: "second multipart payload"},
	} {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		if err := writer.WriteField(tc.field, tc.content); err != nil {
			t.Fatalf("write %s field: %v", tc.field, err)
		}
		if err := writer.Close(); err != nil {
			t.Fatalf("close %s form: %v", tc.field, err)
		}
		want := append([]byte(nil), body.Bytes()...)
		req := httptest.NewRequest(http.MethodPost, "http://example.com/", &body)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), want) {
			t.Fatalf("%s response = (%d, %d bytes), want original multipart body (%d bytes)", tc.field, rec.Code, rec.Body.Len(), len(want))
		}
	}
	if calls != 2 {
		t.Fatalf("compatibility requests reached the handler %d times, want 2 distinct payloads", calls)
	}
}

func TestSecFetchMiddlewareSkipsBackendAndCompat(t *testing.T) {
	s := newCSRFServer()
	s.cfg.Web.Headers.SecFetchValidation = true
	for _, path := range []string{"/api/v1/pastes", "/documents"} {
		req := httptest.NewRequest(http.MethodPost, "http://example.com"+path, nil)
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		req.Header.Set("Sec-Fetch-Mode", "navigate")
		rec := httptest.NewRecorder()
		called := false
		s.secFetchMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })).ServeHTTP(rec, req)
		if !called || rec.Code != http.StatusOK {
			t.Errorf("%s reached handler=%v status=%d, want pass-through", path, called, rec.Code)
		}
	}
}
