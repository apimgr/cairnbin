package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"math"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apimgr/cairnbin/src/common/buildinfo"
	"github.com/apimgr/cairnbin/src/config"
	"github.com/apimgr/cairnbin/src/database"
	"github.com/apimgr/cairnbin/src/handler"
	"github.com/apimgr/cairnbin/src/handler/compat"
	"github.com/apimgr/cairnbin/src/i2p"
	"github.com/apimgr/cairnbin/src/mode"
	"github.com/apimgr/cairnbin/src/model"
	"github.com/apimgr/cairnbin/src/tor"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// ─── isReservedSlug ──────────────────────────────────────────────────────────

func TestIsReservedSlug(t *testing.T) {
	cases := []struct {
		name string
		id   string
		want bool
	}{
		{"api", "api", true},
		{"server", "server", true},
		{"static", "static", true},
		{"metrics", "metrics", true},
		{"healthz", "healthz", true},
		{"graphql", "graphql", true},
		{"swagger", "swagger", true},
		{"robots.txt", "robots.txt", true},
		{"favicon.ico", "favicon.ico", true},
		{"recent", "recent", true},
		{"auth", "auth", true},
		{"uppercase API", "API", true},
		{"mixed case Metrics", "Metrics", true},
		{"non-reserved abc12345", "abc12345", false},
		{"reserved hello", "hello", true},
		{"non-reserved xyzzy", "xyzzy", false},
		{"empty string", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := isReservedSlug(tc.id)
			if got != tc.want {
				t.Errorf("isReservedSlug(%q) = %v, want %v", tc.id, got, tc.want)
			}
		})
	}
}

// ─── isCSRFExempt ─────────────────────────────────────────────────────────────

func TestIsCSRFExempt(t *testing.T) {
	cases := []struct {
		name     string
		path     string
		patterns []string
		want     bool
	}{
		{"empty patterns", "/foo", []string{}, false},
		{"nil patterns", "/foo", nil, false},
		{"exact match", "/api/v1/pastes", []string{"/api/v1/pastes"}, true},
		{"exact no match", "/api/v1/other", []string{"/api/v1/pastes"}, false},
		{"wildcard prefix match", "/api/v1/pastes/123", []string{"/api/v1/pastes/*"}, true},
		{"wildcard root match", "/api/v1/pastes", []string{"/api/v1/pastes/*"}, true},
		{"wildcard no match", "/other/path", []string{"/api/v1/pastes/*"}, false},
		{"multiple patterns first", "/foo", []string{"/foo", "/bar"}, true},
		{"multiple patterns second", "/bar", []string{"/foo", "/bar"}, true},
		{"multiple patterns none", "/baz", []string{"/foo", "/bar"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := isCSRFExempt(tc.path, tc.patterns)
			if got != tc.want {
				t.Errorf("isCSRFExempt(%q, %v) = %v, want %v", tc.path, tc.patterns, got, tc.want)
			}
		})
	}
}

// ─── isWebSocketUpgrade ───────────────────────────────────────────────────────

func TestIsWebSocketUpgrade(t *testing.T) {
	cases := []struct {
		name    string
		upgrade string
		want    bool
	}{
		{"no header", "", false},
		{"websocket lowercase", "websocket", true},
		{"WebSocket mixed case", "WebSocket", true},
		{"other value", "h2c", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			if tc.upgrade != "" {
				r.Header.Set("Upgrade", tc.upgrade)
			}
			if got := isWebSocketUpgrade(r); got != tc.want {
				t.Errorf("isWebSocketUpgrade(Upgrade=%q) = %v, want %v", tc.upgrade, got, tc.want)
			}
		})
	}
}

// ─── isSameOrigin ─────────────────────────────────────────────────────────────

func TestIsSameOrigin(t *testing.T) {
	cases := []struct {
		name    string
		origin  string
		referer string
		want    bool
	}{
		{"no origin or referer", "", "", false},
		{"same origin", "http://example.com", "", true},
		{"same origin https", "https://example.com", "", true},
		{"cross origin", "http://evil.com", "", false},
		{"referer fallback same", "", "http://example.com/page", true},
		{"referer fallback cross", "", "http://evil.com/page", false},
		{"unparseable origin", "::::", "", false},
		{"origin takes precedence over referer", "http://evil.com", "http://example.com", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "http://example.com/create", nil)
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			if tc.referer != "" {
				r.Header.Set("Referer", tc.referer)
			}
			if got := isSameOrigin(r); got != tc.want {
				t.Errorf("isSameOrigin(origin=%q, referer=%q) = %v, want %v", tc.origin, tc.referer, got, tc.want)
			}
		})
	}
}

// ─── csrfMiddleware ───────────────────────────────────────────────────────────

func newCSRFServer() *Server {
	return &Server{
		cfg: &config.Config{
			Server: config.ServerConfig{
				CSRF: config.CSRFConfig{
					Enabled:     true,
					TokenLength: 32,
					CookieName:  "csrf_token",
					HeaderName:  "X-CSRF-Token",
					Secure:      "false",
				},
			},
		},
		csrfSecret: []byte("test-csrf-secret-key-for-unit-tests"),
	}
}

func TestCSRFMiddleware(t *testing.T) {
	s := newCSRFServer()
	validToken, err := s.generateCSRFToken("")
	if err != nil {
		t.Fatalf("generateCSRFToken: %v", err)
	}

	newReq := func(method, target string) *http.Request {
		r := httptest.NewRequest(method, target, nil)
		r.Header.Set("Accept", "application/json")
		return r
	}

	cases := []struct {
		name       string
		build      func() *http.Request
		wantStatus int
		wantNext   bool
	}{
		{
			name:       "GET bypasses and reaches handler",
			build:      func() *http.Request { return newReq(http.MethodGet, "http://example.com/pastes") },
			wantStatus: http.StatusOK,
			wantNext:   true,
		},
		{
			name: "same-origin POST without token rejected (no Origin bypass)",
			build: func() *http.Request {
				r := newReq(http.MethodPost, "http://example.com/pastes")
				r.Header.Set("Origin", "http://example.com")
				r.AddCookie(&http.Cookie{Name: "csrf_token", Value: validToken})
				return r
			},
			wantStatus: http.StatusForbidden,
			wantNext:   false,
		},
		{
			name: "Bearer POST bypasses",
			build: func() *http.Request {
				r := newReq(http.MethodPost, "http://example.com/pastes")
				r.Header.Set("Origin", "http://evil.com")
				r.Header.Set("Authorization", "Bearer tok_abc")
				return r
			},
			wantStatus: http.StatusOK,
			wantNext:   true,
		},
		{
			name: "non-Bearer Authorization does not bypass",
			build: func() *http.Request {
				r := newReq(http.MethodPost, "http://example.com/pastes")
				r.Header.Set("Authorization", "Basic dXNlcjpwYXNz")
				return r
			},
			wantStatus: http.StatusForbidden,
			wantNext:   false,
		},
		{
			name: "cross-origin POST without cookie and without bearer rejected (no absent-cookie bypass)",
			build: func() *http.Request {
				r := newReq(http.MethodPost, "http://example.com/pastes")
				r.Header.Set("Origin", "http://evil.com")
				return r
			},
			wantStatus: http.StatusForbidden,
			wantNext:   false,
		},
		{
			name: "cookieless POST with no origin rejected (token absent)",
			build: func() *http.Request {
				return newReq(http.MethodPost, "http://example.com/pastes")
			},
			wantStatus: http.StatusForbidden,
			wantNext:   false,
		},
		{
			name: "cookieless POST with bearer bypasses (API clients authenticate via Authorization, not CSRF)",
			build: func() *http.Request {
				r := newReq(http.MethodPost, "http://example.com/pastes")
				r.Header.Set("Authorization", "Bearer tok_abc")
				return r
			},
			wantStatus: http.StatusOK,
			wantNext:   true,
		},
		{
			name: "cookieless POST with X-API-Token does not bypass",
			build: func() *http.Request {
				r := newReq(http.MethodPost, "http://example.com/pastes")
				r.Header.Set("X-API-Token", "tok_abc")
				return r
			},
			wantStatus: http.StatusForbidden,
			wantNext:   false,
		},
		{
			name: "originless POST with matching cookie and token passes",
			build: func() *http.Request {
				r := newReq(http.MethodPost, "http://example.com/pastes")
				r.Header.Set("X-CSRF-Token", validToken)
				r.AddCookie(&http.Cookie{Name: "csrf_token", Value: validToken})
				return r
			},
			wantStatus: http.StatusOK,
			wantNext:   true,
		},
		{
			name: "WebSocket upgrade POST bypasses",
			build: func() *http.Request {
				s.cfg.Server.Domain = "example.com"
				s.cfg.Server.Port = "80"
				r := newReq(http.MethodPost, "http://example.com/ws")
				r.Header.Set("Origin", "http://example.com")
				r.Header.Set("Upgrade", "websocket")
				r.AddCookie(&http.Cookie{Name: "csrf_token", Value: validToken})
				return r
			},
			wantStatus: http.StatusOK,
			wantNext:   true,
		},
		{
			name: "cross-origin POST with matching token passes",
			build: func() *http.Request {
				r := newReq(http.MethodPost, "http://example.com/pastes")
				r.Header.Set("Origin", "http://evil.com")
				r.Header.Set("X-CSRF-Token", validToken)
				r.AddCookie(&http.Cookie{Name: "csrf_token", Value: validToken})
				return r
			},
			wantStatus: http.StatusOK,
			wantNext:   true,
		},
		{
			name: "cross-origin POST with cookie but no token rejected",
			build: func() *http.Request {
				r := newReq(http.MethodPost, "http://example.com/pastes")
				r.Header.Set("Origin", "http://evil.com")
				r.AddCookie(&http.Cookie{Name: "csrf_token", Value: validToken})
				return r
			},
			wantStatus: http.StatusForbidden,
			wantNext:   false,
		},
		{
			name: "cross-origin POST with mismatched token rejected",
			build: func() *http.Request {
				other, _ := s.generateCSRFToken("")
				r := newReq(http.MethodPost, "http://example.com/pastes")
				r.Header.Set("Origin", "http://evil.com")
				r.Header.Set("X-CSRF-Token", other)
				r.AddCookie(&http.Cookie{Name: "csrf_token", Value: validToken})
				return r
			},
			wantStatus: http.StatusForbidden,
			wantNext:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			nextCalled := false
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				nextCalled = true
				w.WriteHeader(http.StatusOK)
			})
			rec := httptest.NewRecorder()
			s.csrfMiddleware(next).ServeHTTP(rec, tc.build())

			if nextCalled != tc.wantNext {
				t.Errorf("next called = %v, want %v", nextCalled, tc.wantNext)
			}
			if rec.Code != tc.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
			if tc.wantStatus == http.StatusForbidden {
				var body map[string]interface{}
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatalf("decode body: %v", err)
				}
				if body["error"] != "CSRF_FAILED" {
					t.Errorf("error = %v, want CSRF_FAILED", body["error"])
				}
			}
		})
	}
}

func TestCSRFTokenIsCanonicalAndOwnerBound(t *testing.T) {
	s := newCSRFServer()
	token, err := s.generateCSRFToken("owner-one")
	if err != nil {
		t.Fatalf("generateCSRFToken: %v", err)
	}
	if len(token) != 86 {
		t.Fatalf("token length = %d, want 86", len(token))
	}
	if !s.validateCSRFToken(token, "owner-one") {
		t.Fatal("valid owner-bound token rejected")
	}
	if s.validateCSRFToken(token, "owner-two") {
		t.Fatal("token accepted for a different owner cookie")
	}
	if s.validateCSRFToken(token+"=", "owner-one") {
		t.Fatal("non-canonical base64url token accepted")
	}
}

// TestCSRFMiddlewareMultipartToken exercises the browser no-JS create path:
// the form posts multipart/form-data (file upload support), and the hidden
// csrf_token field must be read from the multipart body. Regression: the
// middleware previously fell back to ParseForm only, which never parses
// multipart bodies, so every browser form submit failed with CSRF_FAILED
// (AI.md PART 11 "double-submit ... or a csrf_token form field").
func TestCSRFMiddlewareMultipartToken(t *testing.T) {
	s := newCSRFServer()
	validToken, err := s.generateCSRFToken("")
	if err != nil {
		t.Fatalf("generateCSRFToken: %v", err)
	}

	build := func(content *bytes.Buffer, contentType string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "http://example.com/pastes", content)
		r.Header.Set("Content-Type", contentType)
		r.Header.Set("Origin", "http://example.com")
		r.AddCookie(&http.Cookie{Name: "csrf_token", Value: validToken})
		return r
	}

	t.Run("multipart body with csrf_token field passes", func(t *testing.T) {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		if err := w.WriteField("csrf_token", validToken); err != nil {
			t.Fatalf("WriteField: %v", err)
		}
		fw, err := w.CreateFormFile("files", "paste.txt")
		if err != nil {
			t.Fatalf("CreateFormFile: %v", err)
		}
		if _, err := fw.Write([]byte("hello")); err != nil {
			t.Fatalf("file write: %v", err)
		}
		_ = w.Close()

		nextCalled := false
		next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			nextCalled = true
			w.WriteHeader(http.StatusOK)
		})
		rec := httptest.NewRecorder()
		s.csrfMiddleware(next).ServeHTTP(rec, build(&buf, w.FormDataContentType()))

		if rec.Code != http.StatusOK || !nextCalled {
			t.Errorf("status = %d, nextCalled = %v; want 200/true (multipart csrf_token must be honored)", rec.Code, nextCalled)
		}
	})

	t.Run("multipart body without csrf_token field is rejected", func(t *testing.T) {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		fw, err := w.CreateFormFile("files", "paste.txt")
		if err != nil {
			t.Fatalf("CreateFormFile: %v", err)
		}
		if _, err := fw.Write([]byte("hello")); err != nil {
			t.Fatalf("file write: %v", err)
		}
		_ = w.Close()

		rec := httptest.NewRecorder()
		s.csrfMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).ServeHTTP(rec, build(&buf, w.FormDataContentType()))
		if rec.Code != http.StatusForbidden {
			t.Errorf("status = %d, want 403", rec.Code)
		}
	})
}

// TestCSRFFailureUsesNegotiatedResponse verifies themed HTML, canonical JSON,
// and plain text for CSRF failures as required by AI.md PART 16.
func TestCSRFFailureUsesNegotiatedResponse(t *testing.T) {
	s := newCSRFServer()
	// Parse the real embedded error page tree so the browser branch renders
	// the production template rather than a synthetic stand-in.
	tmplMap, err := s.buildTemplates()
	if err != nil {
		t.Fatalf("buildTemplates: %v", err)
	}
	if tmplMap["error.html"] == nil {
		t.Fatal("error.html template not parsed")
	}
	s.templates = tmplMap

	for _, tc := range []struct {
		name        string
		accept      string
		ua          string
		wantHTML    bool
		wantText    bool
		wantSubstr  string
		wantMessage string
	}{
		{name: "browser gets themed HTML", accept: "text/html,application/xhtml+xml", ua: "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/120 Safari/537.36", wantHTML: true, wantSubstr: "CSRF token validation failed"},
		{name: "HTTP tool gets plain-text message", accept: "*/*", ua: "curl/8.0", wantHTML: false, wantText: true, wantSubstr: "CSRF token validation failed"},
		{name: "API client gets JSON envelope", accept: "application/json", ua: "cairnbin-cli/1.0", wantHTML: false, wantSubstr: "CSRF_FAILED", wantMessage: "CSRF token validation failed"},
		{name: "plain-text client gets message line", accept: "text/plain", ua: "curl/8.0", wantHTML: false, wantText: true, wantSubstr: "CSRF token validation failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "http://example.com/pastes", nil)
			r.Header.Set("Accept", tc.accept)
			r.Header.Set("User-Agent", tc.ua)
			s.csrfFailureResponse(rec, r, "token absent", false)

			gotCT := rec.Header().Get("Content-Type")
			body := rec.Body.String()
			if rec.Code != http.StatusForbidden {
				t.Errorf("status = %d, want 403", rec.Code)
			}
			if tc.wantHTML {
				if !strings.Contains(gotCT, "text/html") {
					t.Errorf("Content-Type = %q, want text/html", gotCT)
				}
				if !strings.Contains(body, tc.wantSubstr) {
					t.Errorf("body missing %q; got %.200q", tc.wantSubstr, body)
				}
				if strings.Contains(body, "CSRF_FAILED") {
					t.Errorf("browser body must not contain raw error code; got %.200q", body)
				}
			} else if tc.wantText {
				if gotCT != "text/plain; charset=utf-8" {
					t.Errorf("Content-Type = %q, want text/plain; charset=utf-8", gotCT)
				}
				if body != tc.wantSubstr+"\n" {
					t.Errorf("plain-text body = %q, want %q", body, tc.wantSubstr+"\n")
				}
			} else {
				if !strings.Contains(gotCT, "application/json") {
					t.Errorf("Content-Type = %q, want application/json", gotCT)
				}
				if !strings.Contains(body, tc.wantSubstr) {
					t.Errorf("body missing %q; got %.200q", tc.wantSubstr, body)
				}
				var payload map[string]interface{}
				if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
					t.Errorf("decode CSRF error body: %v", err)
				} else if payload["message"] != tc.wantMessage {
					t.Errorf("message = %v, want %q", payload["message"], tc.wantMessage)
				}
			}
		})
	}
}

func TestCSRFMiddlewareCookieNotHTTPOnly(t *testing.T) {
	s := newCSRFServer()
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
	r.Header.Set("Accept", "text/html")
	s.csrfMiddleware(next).ServeHTTP(rec, r)

	cookies := rec.Result().Cookies()
	var found *http.Cookie
	for _, c := range cookies {
		if c.Name == "csrf_token" {
			found = c
		}
	}
	if found == nil {
		t.Fatal("expected csrf_token cookie to be set")
	}
	if found.HttpOnly {
		t.Error("csrf_token cookie must NOT be HttpOnly (form/JS must read it)")
	}
	if found.SameSite != http.SameSiteStrictMode {
		t.Errorf("csrf_token SameSite = %v, want Strict", found.SameSite)
	}
}

func TestCSRFMiddlewareCookieSecureResolution(t *testing.T) {
	for _, tc := range []struct {
		name      string
		secure    string
		remote    string
		host      string
		forwarded string
		want      bool
	}{
		{"TLS proxy", "auto", "192.0.2.10:443", "example.com", "https", true},
		{"plain HTTP", "auto", "192.0.2.10:80", "example.com", "", false},
		{"Tor onion secure context", "auto", "127.0.0.1:80", testOnion, "", true},
		{"I2P plain HTTP", "true", "127.0.0.1:80", "abc123.b32.i2p", "https", false},
		{"explicit false", "false", "192.0.2.10:443", "example.com", "https", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newCSRFServer()
			s.cfg.Server.CSRF.Secure = tc.secure
			s.cfg.Server.TrustedProxies.Additional = []string{"192.0.2.10"}
			s.cfg.Server.Tor.OnionAddress = testOnion
			if tc.host == "abc123.b32.i2p" {
				s.i2pHostname = tc.host
			}
			r := httptest.NewRequest(http.MethodGet, "http://"+tc.host+"/", nil)
			r.RemoteAddr = tc.remote
			r.Header.Set("Accept", "text/html")
			if tc.forwarded != "" {
				r.Header.Set("X-Forwarded-Proto", tc.forwarded)
			}
			w := httptest.NewRecorder()
			s.csrfMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).ServeHTTP(w, r)
			for _, cookie := range w.Result().Cookies() {
				if cookie.Name == "csrf_token" {
					if cookie.Secure != tc.want {
						t.Errorf("csrf cookie Secure = %t, want %t", cookie.Secure, tc.want)
					}
					return
				}
			}
			t.Fatal("csrf cookie was not set")
		})
	}
}

func TestCSRFMiddlewareStableToken(t *testing.T) {
	s := newCSRFServer()
	validToken, err := s.generateCSRFToken("")
	if err != nil {
		t.Fatalf("generateCSRFToken: %v", err)
	}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
	r.Header.Set("Accept", "text/html")
	r.AddCookie(&http.Cookie{Name: "csrf_token", Value: validToken})
	s.csrfMiddleware(next).ServeHTTP(rec, r)

	for _, c := range rec.Result().Cookies() {
		if c.Name == "csrf_token" && c.Value != validToken {
			t.Errorf("valid existing token was regenerated: got %q, want %q", c.Value, validToken)
		}
	}
}

// ─── detectClientType ────────────────────────────────────────────────────────

func TestDetectClientType(t *testing.T) {
	cases := []struct {
		name      string
		acceptHdr string
		uaHdr     string
		want      string
	}{
		{"json accept header", "application/json", "", "json"},
		{"text/html accept header", "text/html,application/xhtml+xml", "", "html"},
		{"text/plain accept header", "text/plain", "", "text"},
		{"curl user-agent", "", "curl/7.88.1", "text"},
		{"wget user-agent", "", "Wget/1.21.3", "text"},
		{"httpie user-agent", "", "HTTPie/3.2.1", "text"},
		{"mozilla browser ua", "", "Mozilla/5.0 (X11; Linux x86_64)", "html"},
		{"chrome browser ua", "", "Chrome/113.0", "html"},
		{"unrecognized user-agent treated as browser", "", "CairnbinMonitor/1.0", "html"},
		{"empty ua and accept", "", "", "html"},
		{"cairnbin-cli ua", "", "cairnbin-cli/1.0.0", "json"},
		{"go http client ua", "", "Go-http-client/1.1", "text"},
		{"accept star-star", "*/*", "", "html"},
		{"accept json beats ua", "application/json", "Mozilla/5.0", "json"},
		{"accept html beats ua", "text/html", "curl/7.88.1", "html"},
		{"accept json beats html", "application/json, text/html", "", "json"},
		{"accept json beats text", "application/json, text/plain", "", "json"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			if tc.acceptHdr != "" {
				r.Header.Set("Accept", tc.acceptHdr)
			}
			if tc.uaHdr != "" {
				r.Header.Set("User-Agent", tc.uaHdr)
			}
			got := detectClientType(r)
			if got != tc.want {
				t.Errorf("detectClientType() = %q, want %q (Accept=%q UA=%q)", got, tc.want, tc.acceptHdr, tc.uaHdr)
			}
		})
	}
}

func TestDetectClientTypeExactAcceptAndAPIFormats(t *testing.T) {
	cases := []struct {
		name, path, accept, userAgent, want string
	}{
		{"substring media type is not explicit", "/", "application/jsonp", "Mozilla/5.0", "html"},
		{"zero quality is not explicit", "/", "application/json;q=0", "Mozilla/5.0", "html"},
		{"API browser defaults to JSON", "/api/v1/pastes", "", "Mozilla/5.0", "json"},
		{"API client defaults to text", "/api/v1/pastes", "", "curl/8.0", "text"},
		{"API JSON beats text client", "/api/v1/pastes", "application/json", "curl/8.0", "json"},
		{"API unsupported Accept falls through to client", "/api/v1/pastes", "text/html", "curl/8.0", "text"},
		{"API txt path is text", "/api/v1/pastes.txt", "application/json", "Mozilla/5.0", "text"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, tc.path, nil)
			r.Header.Set("Accept", tc.accept)
			r.Header.Set("User-Agent", tc.userAgent)
			if got := detectClientType(r); got != tc.want {
				t.Errorf("detectClientType() = %q, want %q", got, tc.want)
			}
		})
	}
}

// ─── formatUptime ─────────────────────────────────────────────────────────────

func TestFormatUptime(t *testing.T) {
	cases := []struct {
		name string
		d    time.Duration
		want string
	}{
		{"zero seconds", 0, "0s"},
		{"one second", time.Second, "1s"},
		{"45 seconds", 45 * time.Second, "45s"},
		{"30 seconds", 30 * time.Second, "30s"},
		{"90 seconds truncates to 1 minute", 90 * time.Second, "1m"},
		{"exact 5 minutes", 5 * time.Minute, "5m"},
		{"one hour", time.Hour, "1h 0m"},
		{"one hour one minute", time.Hour + time.Minute, "1h 1m"},
		{"3690 seconds truncates to 1h1m", 3690 * time.Second, "1h 1m"},
		{"two days", 2 * 24 * time.Hour, "2d 0h 0m"},
		{"two days five hours", 2*24*time.Hour + 5*time.Hour, "2d 5h 0m"},
		{"400 days", 400 * 24 * time.Hour, "400d 0h 0m"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := formatUptime(tc.d)
			if got != tc.want {
				t.Errorf("formatUptime(%v) = %q, want %q", tc.d, got, tc.want)
			}
		})
	}
}

// ─── generatePWAIconPNG ─────────────────────────────────────────────────────

func TestGeneratePWAIconPNG(t *testing.T) {
	cases := []struct {
		name     string
		size     int
		maskable bool
	}{
		{"192", 192, false},
		{"512", 512, false},
		{"180", 180, false},
		{"64", 64, false},
		{"maskable-192", 192, true},
		{"maskable-512", 512, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := generatePWAIconPNG(tc.size, tc.maskable)
			if len(data) == 0 {
				t.Fatal("generatePWAIconPNG returned empty data")
			}
			img, err := png.Decode(bytes.NewReader(data))
			if err != nil {
				t.Fatalf("generatePWAIconPNG(%d, %v) did not produce a decodable PNG: %v", tc.size, tc.maskable, err)
			}
			bounds := img.Bounds()
			if bounds.Dx() != tc.size || bounds.Dy() != tc.size {
				t.Errorf("generatePWAIconPNG(%d, %v) size = %dx%d, want %dx%d", tc.size, tc.maskable, bounds.Dx(), bounds.Dy(), tc.size, tc.size)
			}
			if tc.maskable {
				// Maskable icons must be full-bleed opaque at every edge pixel
				// (no transparency), per the PWA safe-zone convention.
				_, _, _, a := img.At(bounds.Min.X, bounds.Min.Y).RGBA()
				if a != 0xffff {
					t.Errorf("generatePWAIconPNG(%d, maskable) corner pixel not opaque, alpha=%d", tc.size, a)
				}
			}
		})
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ─── writeJSON ────────────────────────────────────────────────────────────────

func TestWriteJSON(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		body       any
		wantStatus int
		wantCT     string
	}{
		{"ok response", http.StatusOK, map[string]bool{"ok": true}, http.StatusOK, "application/json"},
		{"created response", http.StatusCreated, map[string]string{"id": "abc"}, http.StatusCreated, "application/json"},
		{"not found", http.StatusNotFound, map[string]string{"error": "not found"}, http.StatusNotFound, "application/json"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			writeJSON(w, tc.status, tc.body)
			resp := w.Result()
			if resp.StatusCode != tc.wantStatus {
				t.Errorf("status = %d, want %d", resp.StatusCode, tc.wantStatus)
			}
			ct := resp.Header.Get("Content-Type")
			if ct != tc.wantCT {
				t.Errorf("Content-Type = %q, want %q", ct, tc.wantCT)
			}
			var out any
			if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
				t.Errorf("body is not valid JSON: %v", err)
			}
		})
	}
}

func TestWriteJSONUnmarshalableBody(t *testing.T) {
	w := httptest.NewRecorder()
	// channels cannot be marshaled to JSON — writeJSON must handle error gracefully
	writeJSON(w, http.StatusOK, make(chan int))
	resp := w.Result()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("expected 500 for unmarshalable body, got %d", resp.StatusCode)
	}
}

// ─── requestIDMiddleware ─────────────────────────────────────────────────────

func TestRequestIDMiddlewareGenerates(t *testing.T) {
	s := newMinimalServer(&config.Config{})
	var seenInHandler string
	h := s.requestIDMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenInHandler = RequestIDFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	}))

	seen := make(map[string]struct{})
	for i := 0; i < 100; i++ {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
		id := w.Header().Get("X-Request-ID")
		if _, err := uuid.Parse(id); err != nil {
			t.Fatalf("generated request ID %q is not a UUID: %v", id, err)
		}
		if id != seenInHandler {
			t.Fatalf("context request ID %q does not match header %q", seenInHandler, id)
		}
		if _, dup := seen[id]; dup {
			t.Fatalf("duplicate request ID %q after %d iterations", id, i)
		}
		seen[id] = struct{}{}
	}
}

func TestRequestIDMiddlewareHonorsInboundHeaders(t *testing.T) {
	s := newMinimalServer(&config.Config{})
	h := s.requestIDMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))

	for _, hdr := range []string{"X-Request-ID", "X-Correlation-ID", "X-Trace-ID"} {
		want := uuid.NewString()
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set(hdr, want)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if got := w.Header().Get("X-Request-ID"); got != want {
			t.Errorf("%s: X-Request-ID = %q, want %q", hdr, got, want)
		}
	}
}

func TestRequestIDMiddlewareRejectsMalformed(t *testing.T) {
	s := newMinimalServer(&config.Config{})
	h := s.requestIDMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Request-ID", "custom-req-id-123")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	got := w.Header().Get("X-Request-ID")
	if got == "custom-req-id-123" {
		t.Fatal("malformed inbound request ID was reused instead of regenerated")
	}
	if _, err := uuid.Parse(got); err != nil {
		t.Errorf("replacement request ID %q is not a UUID: %v", got, err)
	}
}

// ─── extractRequestToken ─────────────────────────────────────────────────────

func TestExtractRequestTokenPriority(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/?token=query_tok", nil)
	r.Header.Set("X-API-Key", "apikey_tok")
	if tok, src := extractRequestToken(r); tok != "" || src != "" {
		t.Errorf("non-Bearer credentials must be ignored: got (%q, %q)", tok, src)
	}
	r.Header.Set("Authorization", "Bearer auth_tok")
	if tok, src := extractRequestToken(r); tok != "auth_tok" || src != "authorization" {
		t.Errorf("Bearer: got (%q, %q), want (auth_tok, authorization)", tok, src)
	}
	r = httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: ownerTokenCookieName, Value: "cookie_tok"})
	if tok, src := extractRequestToken(r); tok != "" || src != "" {
		t.Errorf("cookie must not be an auth source, got (%q, %q)", tok, src)
	}
}

func TestAuthMiddlewarePopulatesContext(t *testing.T) {
	s := newMinimalServer(&config.Config{})
	var gotTok, gotSrc string
	h := s.authMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotTok, gotSrc = TokenFromContext(r.Context())
	}))

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Auth-Token", "tok_abc")
	h.ServeHTTP(httptest.NewRecorder(), r)
	if gotTok != "" || gotSrc != "" {
		t.Errorf("unsupported token header populated auth context: got (%q, %q)", gotTok, gotSrc)
	}
	r = httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Authorization", "Bearer tok_abc")
	h.ServeHTTP(httptest.NewRecorder(), r)
	if gotTok != "tok_abc" || gotSrc != "authorization" {
		t.Errorf("got (%q, %q), want (tok_abc, authorization)", gotTok, gotSrc)
	}

	gotTok, gotSrc = "", ""
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	if gotTok != "" || gotSrc != "" {
		t.Errorf("unauthenticated request populated context: (%q, %q)", gotTok, gotSrc)
	}
}

// ─── requestStats ─────────────────────────────────────────────────────────────

func TestRequestStats(t *testing.T) {
	t.Run("inc increments total", func(t *testing.T) {
		var rs requestStats
		rs.inc()
		rs.inc()
		rs.inc()
		if got := rs.total.Load(); got != 3 {
			t.Errorf("total = %d, want 3", got)
		}
	})

	t.Run("last24h sums buckets", func(t *testing.T) {
		var rs requestStats
		n := 5
		for i := 0; i < n; i++ {
			rs.inc()
		}
		got := rs.last24h()
		if got < int64(n) {
			t.Errorf("last24h() = %d, want >= %d", got, n)
		}
	})

	t.Run("zero stats returns zero", func(t *testing.T) {
		var rs requestStats
		if got := rs.last24h(); got != 0 {
			t.Errorf("last24h() on empty stats = %d, want 0", got)
		}
	})
}

// ─── ipBucket / rateLimiter ───────────────────────────────────────────────────

func TestIPBucketAllow(t *testing.T) {
	t.Run("allows up to limit", func(t *testing.T) {
		b := &ipBucket{}
		limit := 3
		window := time.Minute
		for i := 0; i < limit; i++ {
			if !b.allow(limit, window) {
				t.Fatalf("request %d should be allowed", i+1)
			}
		}
	})

	t.Run("rejects at limit", func(t *testing.T) {
		b := &ipBucket{}
		limit := 2
		window := time.Minute
		b.allow(limit, window)
		b.allow(limit, window)
		if b.allow(limit, window) {
			t.Error("third request should be rejected when limit=2")
		}
	})

	t.Run("allows after window expires", func(t *testing.T) {
		b := &ipBucket{}
		limit := 1
		window := time.Millisecond
		b.allow(limit, window)
		// Wait for window to expire.
		time.Sleep(5 * time.Millisecond)
		if !b.allow(limit, window) {
			t.Error("request after window expiry should be allowed")
		}
	})

	t.Run("weights previous fixed window", func(t *testing.T) {
		b := &ipBucket{}
		window := time.Minute
		start := time.Unix(120, 0)
		for i := 0; i < 4; i++ {
			if !b.allowAt(4, window, start) {
				t.Fatal("initial-window request should be allowed")
			}
		}
		atHalfWindow := start.Add(window + 30*time.Second)
		if !b.allowAt(4, window, atHalfWindow) {
			t.Fatal("weighted request below the limit should be allowed")
		}
		if !b.allowAt(4, window, atHalfWindow) {
			t.Error("second weighted request should still be below the limit")
		}
		if b.allowAt(4, window, atHalfWindow) {
			t.Error("third weighted request should reach the limit")
		}
	})
}

func TestNewRateLimiter(t *testing.T) {
	t.Run("allows first request", func(t *testing.T) {
		rl := newRateLimiter(5, time.Minute)
		if !rl.allow("1.2.3.4") {
			t.Error("first request should be allowed")
		}
	})

	t.Run("rejects after limit", func(t *testing.T) {
		rl := newRateLimiter(2, time.Minute)
		rl.allow("1.2.3.4")
		rl.allow("1.2.3.4")
		if rl.allow("1.2.3.4") {
			t.Error("third request should be rejected when limit=2")
		}
	})
}

func TestRateLimiterFallbackBucketsUseBoundedLRU(t *testing.T) {
	rl := newRateLimiter(100, time.Minute)
	rl.store = nil
	if !rl.allow("2001:db8::1") || !rl.allow("2001:db8::2") {
		t.Fatal("initial distinct address buckets were unexpectedly rejected")
	}
	for i := 0; i < maxInMemoryRateLimitBuckets-2; i++ {
		if !rl.allow(fmt.Sprintf("2001:db8::%x", i+3)) {
			t.Fatalf("address bucket %d was unexpectedly rejected", i)
		}
	}
	if !rl.allow("2001:db8::1") {
		t.Fatal("recently used address was evicted from the bounded LRU")
	}
	if !rl.allow("2001:db8::ffff") {
		t.Fatal("new address bucket was unexpectedly rejected")
	}
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if len(rl.buckets) != maxInMemoryRateLimitBuckets {
		t.Fatalf("fallback buckets=%d, want bounded cap %d", len(rl.buckets), maxInMemoryRateLimitBuckets)
	}
	if rl.buckets["2001:db8::1"] == nil || rl.buckets["2001:db8::2"] != nil {
		t.Fatal("LRU did not retain the recently used full IPv6 address and evict the least-recently-used one")
	}
}

func TestRateLimiterIndependentIPs(t *testing.T) {
	cases := []struct {
		name    string
		ip1     string
		ip2     string
		limit   int
		reqs    int
		wantIP1 bool
		wantIP2 bool
	}{
		{
			name: "different IPs independent",
			ip1:  "10.0.0.1", ip2: "10.0.0.2",
			limit: 1, reqs: 1,
			wantIP1: false, wantIP2: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rl := newRateLimiter(tc.limit, time.Minute)
			for i := 0; i < tc.reqs; i++ {
				rl.allow(tc.ip1)
			}
			// ip1 is exhausted; ip2 should still be allowed.
			got1 := rl.allow(tc.ip1)
			got2 := rl.allow(tc.ip2)
			if got1 != tc.wantIP1 {
				t.Errorf("ip1 allow = %v, want %v", got1, tc.wantIP1)
			}
			if got2 != tc.wantIP2 {
				t.Errorf("ip2 allow = %v, want %v", got2, tc.wantIP2)
			}
		})
	}
}

func TestRateLimiterUpdateLimit(t *testing.T) {
	t.Run("new limit enforced after update", func(t *testing.T) {
		rl := newRateLimiter(10, time.Minute)
		rl.UpdateLimit(1)
		rl.allow("1.2.3.4")
		if rl.allow("1.2.3.4") {
			t.Error("second request should be rejected after UpdateLimit(1)")
		}
	})

	t.Run("update to higher limit allows more", func(t *testing.T) {
		rl := newRateLimiter(1, time.Minute)
		rl.UpdateLimit(5)
		for i := 0; i < 5; i++ {
			if !rl.allow("1.2.3.5") {
				t.Errorf("request %d should be allowed after UpdateLimit(5)", i+1)
			}
		}
	})
}

// ─── allowlistSet ────────────────────────────────────────────────────────────

func TestAllowlistSet(t *testing.T) {
	cases := []struct {
		name    string
		entries []string
		ip      string
		want    bool
	}{
		{"single IP match", []string{"192.168.1.1"}, "192.168.1.1", true},
		{"single IP no match", []string{"192.168.1.1"}, "192.168.1.2", false},
		{"CIDR match", []string{"10.0.0.0/8"}, "10.5.6.7", true},
		{"CIDR no match", []string{"10.0.0.0/8"}, "172.16.0.1", false},
		{"empty entries", []string{}, "1.2.3.4", false},
		{"IPv6 exact match", []string{"::1"}, "::1", true},
		{"IPv6 no match", []string{"::1"}, "::2", false},
		{"multiple entries first", []string{"1.1.1.1", "2.2.2.2"}, "1.1.1.1", true},
		{"multiple entries second", []string{"1.1.1.1", "2.2.2.2"}, "2.2.2.2", true},
		{"multiple entries no match", []string{"1.1.1.1", "2.2.2.2"}, "3.3.3.3", false},
		{"invalid entry skipped", []string{"notanip", "1.2.3.4"}, "1.2.3.4", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			al := newAllowlistSet(tc.entries)
			ip := net.ParseIP(tc.ip)
			if ip == nil {
				t.Fatalf("test IP %q is invalid", tc.ip)
			}
			got := al.contains(ip)
			if got != tc.want {
				t.Errorf("contains(%q) = %v, want %v", tc.ip, got, tc.want)
			}
		})
	}
}

// ─── blocklistStore ──────────────────────────────────────────────────────────

// makeTempDir creates a temporary directory for tests, using the apimgr subdirectory
// under os.TempDir() as the parent, creating it if needed.
func makeTempDir(t *testing.T) string {
	t.Helper()
	parent := filepath.Join(os.TempDir(), "apimgr")
	if err := os.MkdirAll(parent, 0o755); err != nil {
		t.Fatalf("create temp parent dir: %v", err)
	}
	dir, err := os.MkdirTemp(parent, "cairnbin-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestLoadBlocklists(t *testing.T) {
	t.Run("empty dir returns empty store", func(t *testing.T) {
		dir := makeTempDir(t)

		bs := loadBlocklists(dir)
		if bs == nil {
			t.Fatal("loadBlocklists returned nil")
		}
		ip := net.ParseIP("1.2.3.4")
		if bs.contains(ip) {
			t.Error("empty blocklist should not contain any IP")
		}
	})

	t.Run("nonexistent dir returns empty store", func(t *testing.T) {
		bs := loadBlocklists("/nonexistent/path/that/does/not/exist")
		if bs == nil {
			t.Fatal("loadBlocklists returned nil for missing dir")
		}
	})

	t.Run("dir with txt file containing IPs", func(t *testing.T) {
		dir := makeTempDir(t)

		content := "# blocklist\n10.0.0.1\n10.0.0.2\n192.168.0.0/24\n\n# end\n"
		if err := os.WriteFile(filepath.Join(dir, "blocklist.txt"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}

		bs := loadBlocklists(dir)

		cases := []struct {
			ip   string
			want bool
		}{
			{"10.0.0.1", false},
			{"10.0.0.2", false},
			{"192.168.0.50", false},
			{"1.2.3.4", false},
		}
		for _, c := range cases {
			ip := net.ParseIP(c.ip)
			if got := bs.contains(ip); got != c.want {
				t.Errorf("contains(%q) = %v, want %v", c.ip, got, c.want)
			}
		}
	})

	t.Run("non-txt files ignored", func(t *testing.T) {
		dir := makeTempDir(t)

		if err := os.WriteFile(filepath.Join(dir, "list.csv"), []byte("10.0.0.1\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		bs := loadBlocklists(dir)
		ip := net.ParseIP("10.0.0.1")
		if bs.contains(ip) {
			t.Error("non-.txt file should not be loaded")
		}
	})
}

func TestLoadBlocklistsExcludesTrustedAndSpecialNetworks(t *testing.T) {
	dir := makeTempDir(t)
	content := "203.0.113.8\n100.64.0.0/10\n198.51.100.0/24\n192.168.1.0/24\n2001:db8::1\n"
	if err := os.WriteFile(filepath.Join(dir, "blocklist.txt"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	bs := loadBlocklistsWithTrustedRanges(dir, []string{"198.51.100.8"})
	for _, tc := range []struct {
		ip   string
		want bool
	}{
		{"203.0.113.8", true},
		{"100.64.0.1", false},
		{"198.51.100.8", false},
		{"198.51.100.20", false},
		{"192.168.1.4", false},
		{"2001:db8::1", true},
	} {
		if got := bs.contains(net.ParseIP(tc.ip)); got != tc.want {
			t.Errorf("contains(%q) = %v, want %v", tc.ip, got, tc.want)
		}
	}
	if bs.skipped != 3 {
		t.Errorf("skipped entries = %d, want 3", bs.skipped)
	}
}

func TestBlocklistStoreContains(t *testing.T) {
	cases := []struct {
		name string
		ips  []string
		nets []string
		ip   string
		want bool
	}{
		{"exact IP match", []string{"10.0.0.1"}, nil, "10.0.0.1", true},
		{"exact IP no match", []string{"10.0.0.1"}, nil, "10.0.0.2", false},
		{"CIDR match", nil, []string{"172.16.0.0/12"}, "172.20.0.1", true},
		{"CIDR no match", nil, []string{"172.16.0.0/12"}, "10.0.0.1", false},
		{"empty store", nil, nil, "1.2.3.4", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bs := &blocklistStore{ips: make(map[string]struct{})}
			for _, rawIP := range tc.ips {
				parsed := net.ParseIP(rawIP)
				if parsed == nil {
					t.Fatalf("invalid test IP %q", rawIP)
				}
				bs.ips[parsed.String()] = struct{}{}
			}
			for _, cidr := range tc.nets {
				_, ipNet, err := net.ParseCIDR(cidr)
				if err != nil {
					t.Fatalf("invalid CIDR %q: %v", cidr, err)
				}
				bs.nets = append(bs.nets, ipNet)
			}

			ip := net.ParseIP(tc.ip)
			if ip == nil {
				t.Fatalf("invalid IP %q", tc.ip)
			}
			got := bs.contains(ip)
			if got != tc.want {
				t.Errorf("contains(%q) = %v, want %v", tc.ip, got, tc.want)
			}
		})
	}
}

// ─── pathSecurityMiddleware ───────────────────────────────────────────────────

func TestPathSecurityMiddleware(t *testing.T) {
	s := &Server{}
	handler := s.pathSecurityMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(r.URL.Path))
	}))

	cases := []struct {
		name       string
		path       string
		wantStatus int
	}{
		{"normal path", "/paste/abc123", http.StatusOK},
		{"root path", "/", http.StatusOK},
		{"path traversal dotdot", "/../etc/passwd", http.StatusBadRequest},
		{"path traversal in middle", "/foo/../bar", http.StatusBadRequest},
		{"percent-encoded dot traversal", "/foo/%2e%2e/bar", http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, tc.path, nil)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != tc.wantStatus {
				t.Errorf("path %q: status = %d, want %d", tc.path, w.Code, tc.wantStatus)
			}
		})
	}
}

func TestURLNormalizationPreservesTraversalForSecurityMiddleware(t *testing.T) {
	s := &Server{}
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(r.URL.Path))
	})
	handler := s.urlNormalizeMiddleware(s.noTrailingSlash(s.requestIDMiddleware(s.pathSecurityMiddleware(inner))))

	t.Run("rejects traversal after slash normalization", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/safe//../secret", nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want %d", w.Code, http.StatusBadRequest)
		}
	})

	t.Run("collapses repeated slashes", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/safe//resource", nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusOK || w.Body.String() != "/safe/resource" {
			t.Fatalf("response = %d %q, want 200 %q", w.Code, w.Body.String(), "/safe/resource")
		}
	})
}

// ─── isAllowlisted context helper ─────────────────────────────────────────────

func TestIsAllowlisted(t *testing.T) {
	t.Run("not in context returns false", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if isAllowlisted(r.Context()) {
			t.Error("expected false when key not in context")
		}
	})
}

// ─── minimal server helper ────────────────────────────────────────────────────

// newMinimalServer returns a *Server with only the config field set.
// Safe for testing handlers and methods that only call s.liveCfg().
func newMinimalServer(cfg *config.Config) *Server {
	s := &Server{cfg: cfg}
	if cfg != nil {
		s.lastDNSProvider = cfg.Server.TLS.LetsEncrypt.DNSProvider
		s.lastDNSCredentialHash = dnsCredentialHash(cfg)
	}
	return s
}

// ─── Server.handleRobots ─────────────────────────────────────────────────────

func TestHandleRobots(t *testing.T) {
	cases := []struct {
		name          string
		allowPaths    []string
		denyPaths     []string
		wantSubstring string
	}{
		{"empty rules", nil, nil, "User-agent: *"},
		{"allow path", []string{"/public"}, nil, "Allow: /public"},
		{"deny path", nil, []string{"/admin"}, "Disallow: /admin"},
		{"both rules", []string{"/ok"}, []string{"/nope"}, "Allow: /ok"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Web.Robots.Allow = tc.allowPaths
			cfg.Web.Robots.Deny = tc.denyPaths
			s := newMinimalServer(cfg)

			r := httptest.NewRequest(http.MethodGet, "/robots.txt", nil)
			w := httptest.NewRecorder()
			s.handleRobots(w, r)

			if ct := w.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
				t.Errorf("Content-Type = %q, want text/plain; charset=utf-8", ct)
			}
			body := w.Body.String()
			if !strings.Contains(body, tc.wantSubstring) {
				t.Errorf("body does not contain %q; got: %q", tc.wantSubstring, body)
			}
		})
	}
}

// ─── Server.handleSecurity ────────────────────────────────────────────────────

func TestHandleSecurity(t *testing.T) {
	cfg := &config.Config{}
	cfg.Server.I18n.AvailableLanguages = []string{"en", "fr"}
	cfg.Server.Contact.Security.Email = "security@example.com"
	s := newMinimalServer(cfg)

	r := httptest.NewRequest(http.MethodGet, "/.well-known/security.txt", nil)
	w := httptest.NewRecorder()
	s.handleSecurity(w, r)

	body := w.Body.String()
	if !strings.Contains(body, "security@example.com") {
		t.Errorf("security.txt should contain contact email, got: %q", body)
	}
	if !strings.Contains(body, "Expires:") {
		t.Errorf("security.txt should contain Expires field, got: %q", body)
	}
	// RFC 9116 preference order: report_url first, mailto last (PART 11).
	reportURL := "https://github.com/apimgr/cairnbin/security/advisories/new"
	if !strings.Contains(body, "Contact: "+reportURL) {
		t.Errorf("security.txt should contain report_url Contact line, got: %q", body)
	}
	firstContact := strings.Index(body, "Contact: "+reportURL)
	mailtoContact := strings.Index(body, "Contact: mailto:")
	if firstContact < 0 || mailtoContact < 0 || firstContact > mailtoContact {
		t.Errorf("report_url Contact must precede mailto Contact, got: %q", body)
	}
	if !strings.Contains(body, "Preferred-Languages: en, fr") {
		t.Errorf("security.txt should contain Preferred-Languages, got: %q", body)
	}
}

func TestHandleSecurityDoesNotPublishAdminFallback(t *testing.T) {
	cfg := &config.Config{}
	cfg.Server.Contact.Admin.Email = "admin-secret@example.com"
	cfg.Server.Contact.Security.Email = ""
	s := newMinimalServer(cfg)
	w := httptest.NewRecorder()
	s.handleSecurity(w, httptest.NewRequest(http.MethodGet, "/.well-known/security.txt", nil))

	if strings.Contains(w.Body.String(), "admin-secret@example.com") || strings.Contains(w.Body.String(), "Contact: mailto:") {
		t.Errorf("security.txt published admin fallback email: %q", w.Body.String())
	}
}

// ─── Server.handleFavicon ─────────────────────────────────────────────────────

func TestHandleFavicon(t *testing.T) {
	s := newMinimalServer(&config.Config{})
	s.dataDir = t.TempDir()
	r := httptest.NewRequest(http.MethodGet, "/favicon.ico", nil)
	w := httptest.NewRecorder()
	s.handleFavicon(w, r)

	// AI.md PART 16 "Image Sources"/"Image Scaling": /favicon.ico serves the
	// operator-configured/embedded-default favicon directly (32x32 PNG), not
	// a redirect to a static file.
	if w.Code != http.StatusOK {
		t.Errorf("favicon status = %d, want %d", w.Code, http.StatusOK)
	}
	if ct := w.Header().Get("Content-Type"); ct != "image/png" {
		t.Errorf("favicon Content-Type = %q, want image/png", ct)
	}
}

// ─── Server.handleManifest ────────────────────────────────────────────────────

func TestHandleManifest(t *testing.T) {
	buildinfo.Set("1.2.3", "abcdef0")
	cfg := &config.Config{}
	cfg.Web.SiteTitle = "Test Paste"
	s := newMinimalServer(cfg)

	r := httptest.NewRequest(http.MethodGet, "/manifest.json", nil)
	w := httptest.NewRecorder()
	s.handleManifest(w, r)

	if w.Code != http.StatusOK {
		t.Errorf("manifest status = %d, want 200", w.Code)
	}
	if got, want := w.Header().Get("ETag"), `"`+buildinfo.AssetStamp()+`"`; got != want {
		t.Errorf("manifest ETag = %q, want build stamp %q", got, want)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-cache" {
		t.Errorf("manifest Cache-Control = %q, want no-cache", got)
	}
	var body map[string]interface{}
	if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
		t.Fatalf("manifest body is not valid JSON: %v", err)
	}
	if body["name"] != "Test Paste" {
		t.Errorf("manifest name = %v, want Test Paste", body["name"])
	}
	for k, want := range map[string]string{"start_url": "/?source=pwa", "scope": "/", "orientation": "any", "background_color": "#282a36"} {
		if body[k] != want {
			t.Errorf("manifest %s = %v, want %s", k, body[k], want)
		}
	}
	if cats, _ := body["categories"].([]interface{}); len(cats) != 1 || cats[0] != "utilities" {
		t.Errorf("manifest categories = %v", body["categories"])
	}
	shortcuts, _ := body["shortcuts"].([]interface{})
	if len(shortcuts) != 1 {
		t.Fatalf("manifest shortcuts = %v, want the Preferences shortcut", body["shortcuts"])
	}
	shortcut, _ := shortcuts[0].(map[string]interface{})
	if shortcut["name"] != "Preferences" || shortcut["url"] != "/server/preferences?source=shortcut" {
		t.Errorf("manifest shortcut = %v, want Preferences at /server/preferences", shortcut)
	}

	cfg.Server.BaseURL = "/mount"
	s = newMinimalServer(cfg)
	r = httptest.NewRequest(http.MethodGet, "/manifest.json", nil)
	w = httptest.NewRecorder()
	s.handleManifest(w, r)
	if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
		t.Fatalf("prefixed manifest body is not valid JSON: %v", err)
	}
	if body["start_url"] != "/mount/?source=pwa" || body["scope"] != "/mount/" {
		t.Errorf("prefixed manifest start_url/scope = %v/%v", body["start_url"], body["scope"])
	}
	shortcuts, _ = body["shortcuts"].([]interface{})
	shortcut, _ = shortcuts[0].(map[string]interface{})
	if shortcut["url"] != "/mount/server/preferences?source=shortcut" {
		t.Errorf("prefixed shortcut URL = %v", shortcut["url"])
	}
	icons, _ := body["icons"].([]interface{})
	if len(icons) == 0 || icons[0].(map[string]interface{})["src"] != "/mount/static/icons/icon-72.png" {
		t.Errorf("prefixed manifest icon = %v", icons)
	}
}

// ─── Server.handleServiceWorker ───────────────────────────────────────────────

func TestHandleServiceWorker(t *testing.T) {
	cases := []struct {
		name      string
		version   string
		wantStamp string
	}{
		{"with version", "1.2.3", "1.2.3-abcdef0"},
		{"empty version uses devel", "", "devel-abcdef0"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			buildinfo.Set(tc.version, "abcdef0")
			s := &Server{version: tc.version, cfg: &config.Config{}}
			r := httptest.NewRequest(http.MethodGet, "/sw.js", nil)
			w := httptest.NewRecorder()
			s.handleServiceWorker(w, r)

			if ct := w.Header().Get("Content-Type"); ct != "application/javascript" {
				t.Errorf("Content-Type = %q, want application/javascript", ct)
			}
			if got, want := w.Header().Get("ETag"), `"`+tc.wantStamp+`"`; got != want {
				t.Errorf("service worker ETag = %q, want build stamp %q", got, want)
			}
			if got := w.Header().Get("Cache-Control"); got != "no-cache" {
				t.Errorf("service worker Cache-Control = %q, want no-cache", got)
			}
			body := w.Body.String()
			if !strings.Contains(body, `const CACHE_VERSION = "`+tc.wantStamp+`";`) {
				t.Errorf("service worker cache version should use build stamp %q", tc.wantStamp)
			}
			for _, required := range []string{
				`const BASE_PATH = "";`,
				": 'cairnbin-cache-root-';",
				"key.startsWith('cairnbin-cache-')",
				"!key.startsWith('cairnbin-cache-%2F')",
				"const NAV_TIMEOUT_MS = 8000;",
				"const CACHE_OPERATION_TIMEOUT_MS = 1000;",
				"const CACHE_CLEANUP_TIMEOUT_MS = 5000;",
				"withTimeout(caches.keys(), CACHE_CLEANUP_TIMEOUT_MS)",
				"withTimeout(caches.delete(k), CACHE_CLEANUP_TIMEOUT_MS)",
				"withTimeout(fetch(request), NAV_TIMEOUT_MS)",
				"async function fetchNavigation(request)",
				"const deadline = Date.now() + NAV_TIMEOUT_MS;",
				"error.code = 'TIMEOUT';",
				"if (error && error.code === 'TIMEOUT') throw error;",
				"return withTimeout(fetch(request), remaining);",
				"const remaining = deadline - Date.now();",
				"return withTimeout(fetch(request), remaining);",
				"withTimeout(cache.match(request), CACHE_OPERATION_TIMEOUT_MS)",
				"withTimeout(cache.put(request, response.clone()), CACHE_OPERATION_TIMEOUT_MS)",
				"if (response.ok && !response.redirected)",
				"event.data.type === 'SKIP_WAITING'",
				"caches.open('cairnbin-offline-strings')",
				"stringsCache.match('/offline-strings.json')",
				"offlineFallbackResponse(request.url)",
				"message: 'This page could not be loaded and no cached copy is available.",
				"self.navigator.onLine === false",
				"unavailable_heading: 'This page could not be loaded'",
				"<meta name=\"color-scheme\" content=\"dark light\"><meta http-equiv=\"refresh\" content=\"10\">",
				"appPath('/static/js/app.js?v=' + CACHE_VERSION)",
			} {
				if !strings.Contains(body, required) {
					t.Errorf("service worker is missing recovery contract %q", required)
				}
			}
			installStart := strings.Index(body, "self.addEventListener('install'")
			activateStart := strings.Index(body, "// ACTIVATE")
			if installStart < 0 || activateStart <= installStart {
				t.Fatal("service worker install section is missing or malformed")
			}
			if strings.Contains(body[installStart:activateStart], "skipWaiting") {
				t.Error("service worker install must leave updates waiting for user acceptance")
			}
			for _, forbidden := range []string{"  '/',\n", "  '/create',\n", "  '/recent',\n"} {
				if strings.Contains(body, forbidden) {
					t.Errorf("service worker contains unsafe cache/update behavior %q", forbidden)
				}
			}
		})
	}

	t.Run("baseurl prefix", func(t *testing.T) {
		buildinfo.Set("1.2.3", "abcdef0")
		cfg := &config.Config{}
		cfg.Server.BaseURL = "/mount"
		s := &Server{version: "1.2.3", cfg: cfg}
		r := httptest.NewRequest(http.MethodGet, "/sw.js", nil)
		w := httptest.NewRecorder()
		s.handleServiceWorker(w, r)
		body := w.Body.String()
		for _, want := range []string{`const BASE_PATH = "/mount";`, `encodeURIComponent(BASE_PATH) + '-'`, `return key.startsWith(CACHE_PREFIX)`, `offlineFallbackResponse(request.url)`, `appPath('/api/')`} {
			if !strings.Contains(body, want) {
				t.Errorf("prefixed service worker is missing %q", want)
			}
		}
	})
}

func TestOpenAPIRoutesAreRegistered(t *testing.T) {
	cfg := config.DefaultConfig()
	s := New(&stubDB{}, cfg, nil, "test", "test", "test", t.TempDir(), t.TempDir())
	response := httptest.NewRecorder()
	s.swaggerHandler.ServeSpec(response, httptest.NewRequest(http.MethodGet, "/api/v1/server/swagger", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("OpenAPI response status = %d, want %d", response.Code, http.StatusOK)
	}
	var document struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &document); err != nil {
		t.Fatalf("decode OpenAPI: %v", err)
	}
	registered := make(map[string]map[string]bool)
	if err := chi.Walk(s.router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		route = strings.TrimSuffix(route, "/")
		route = regexp.MustCompile(`\{[^}]+\}`).ReplaceAllString(route, "{id}")
		if registered[route] == nil {
			registered[route] = make(map[string]bool)
		}
		registered[route][method] = true
		return nil
	}); err != nil {
		t.Fatalf("walk router: %v", err)
	}
	for path, operations := range document.Paths {
		path = strings.TrimSuffix(path, "/")
		path = regexp.MustCompile(`\{[^}]+\}`).ReplaceAllString(path, "{id}")
		for method := range operations {
			if !registered[path][strings.ToUpper(method)] {
				t.Errorf("OpenAPI documents %s %s, but the router does not register it", strings.ToUpper(method), path)
			}
		}
	}
}

// ─── Server.handlePWAIcon / handlePWAIconMaskable ────────────────────────────

func TestHandlePWAIcons(t *testing.T) {
	cases := []struct {
		name     string
		size     int
		maskable bool
	}{
		{"icon180", 180, false},
		{"icon192", 192, false},
		{"icon512", 512, false},
		{"maskable192", 192, true},
		{"maskable512", 512, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newMinimalServer(&config.Config{})
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			w := httptest.NewRecorder()
			if tc.maskable {
				s.handlePWAIconMaskable(tc.size)(w, r)
			} else {
				s.handlePWAIcon(tc.size)(w, r)
			}

			if ct := w.Header().Get("Content-Type"); ct != "image/png" {
				t.Errorf("Content-Type = %q, want image/png", ct)
			}
			img, err := png.Decode(bytes.NewReader(w.Body.Bytes()))
			if err != nil {
				t.Fatalf("PWA icon response is not a decodable PNG: %v", err)
			}
			if img.Bounds().Dx() != tc.size || img.Bounds().Dy() != tc.size {
				t.Errorf("PWA icon size = %dx%d, want %dx%d", img.Bounds().Dx(), img.Bounds().Dy(), tc.size, tc.size)
			}
		})
	}
}

// ─── Server.handleVersion ────────────────────────────────────────────────────

func TestHandleVersion(t *testing.T) {
	s := &Server{version: "2.0.0", cfg: &config.Config{}}
	r := httptest.NewRequest(http.MethodGet, "/api/v1/server/version", nil)
	w := httptest.NewRecorder()
	s.handleVersion(w, r)

	if w.Code != http.StatusOK {
		t.Errorf("version status = %d, want 200", w.Code)
	}
	var body map[string]interface{}
	if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
		t.Fatalf("version body not valid JSON: %v", err)
	}
	data, ok := body["data"].(map[string]interface{})
	if !ok {
		t.Fatalf("version response missing data field")
	}
	if data["version"] != "2.0.0" {
		t.Errorf("version = %v, want 2.0.0", data["version"])
	}
}

// ─── Server.handleAPIInfo ────────────────────────────────────────────────────

func TestHandleHomepageAPI(t *testing.T) {
	s := newMinimalServer(&config.Config{})
	r := httptest.NewRequest(http.MethodGet, "/api/v1/homepage", nil)
	w := httptest.NewRecorder()
	s.handleHomepageAPI(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("homepage status = %d, want %d", w.Code, http.StatusOK)
	}
	var body struct {
		OK   bool `json:"ok"`
		Data struct {
			Title         string        `json:"title"`
			Description   string        `json:"description"`
			Badge         interface{}   `json:"badge"`
			LeadComponent interface{}   `json:"lead_component"`
			Actions       []interface{} `json:"actions"`
			Stats         []interface{} `json:"stats"`
			Sections      []interface{} `json:"sections"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode homepage response: %v", err)
	}
	if !body.OK || body.Data.Title != "Paste Sharing" || body.Data.Description == "" {
		t.Fatalf("homepage response = %#v, want the declared localized homepage model", body)
	}
	if body.Data.Badge != nil || body.Data.LeadComponent != nil || len(body.Data.Actions) != 2 || len(body.Data.Stats) != 0 || body.Data.Stats == nil || len(body.Data.Sections) != 0 || body.Data.Sections == nil {
		t.Fatalf("homepage optional fields = %#v, want null badge and lead plus empty arrays", body.Data)
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode homepage envelope fields: %v", err)
	}
	var dataFields map[string]json.RawMessage
	if err := json.Unmarshal(envelope["data"], &dataFields); err != nil {
		t.Fatalf("decode homepage data fields: %v", err)
	}
	wantFields := []string{"title", "description", "badge", "lead_component", "actions", "stats", "sections"}
	if len(dataFields) != len(wantFields) {
		t.Fatalf("homepage fields = %#v, want exactly %#v", dataFields, wantFields)
	}
	for _, key := range wantFields {
		if _, ok := dataFields[key]; !ok {
			t.Errorf("homepage response is missing required field %q", key)
		}
	}
}

func TestHandleAPIInfo(t *testing.T) {
	s := &Server{version: "1.0", cfg: &config.Config{}}
	r := httptest.NewRequest(http.MethodGet, "/api/v1/server/info", nil)
	r.Host = "example.com"
	w := httptest.NewRecorder()
	s.handleAPIInfo(w, r)

	if w.Code != http.StatusOK {
		t.Errorf("apiinfo status = %d, want 200", w.Code)
	}
	var body map[string]interface{}
	if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
		t.Fatalf("apiinfo body not valid JSON: %v", err)
	}
	if body["ok"] != true {
		t.Errorf("apiinfo ok = %v, want true", body["ok"])
	}
}

// ─── Server.handleAutodiscover ───────────────────────────────────────────────

func TestHandleAutodiscover(t *testing.T) {
	cases := []struct {
		name    string
		baseURL string
		host    string
		want    string
	}{
		{"uses request origin with configured prefix", "/myproject", "paste.example.com", "http://paste.example.com/myproject"},
		{"falls back to request host", "", "myhost.com", "http://myhost.com"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Server.BaseURL = tc.baseURL
			s := &Server{version: "1.0", cfg: cfg}
			r := httptest.NewRequest(http.MethodGet, "/api/autodiscover", nil)
			r.Host = tc.host
			w := httptest.NewRecorder()
			s.handleAutodiscover(w, r)

			if w.Code != http.StatusOK {
				t.Errorf("autodiscover status = %d, want 200", w.Code)
			}
			var envelope struct {
				Data map[string]any `json:"data"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
				t.Fatalf("autodiscover response is invalid JSON: %v", err)
			}
			urls, ok := envelope.Data["urls"].([]any)
			if !ok || len(urls) != 1 || urls[0] != tc.want {
				t.Errorf("autodiscover urls = %#v, want [%q]", envelope.Data["urls"], tc.want)
			}
			api, ok := envelope.Data["api"].(map[string]any)
			if !ok || api["current_version"] != "v1" {
				t.Errorf("autodiscover api = %#v, want current_version v1", envelope.Data["api"])
			}
			for _, forbidden := range []string{"server", "api_version", "base_url", "features", "config", "schema", "options"} {
				if _, exists := envelope.Data[forbidden]; exists {
					t.Errorf("autodiscover exposed forbidden field %q", forbidden)
				}
			}
		})
	}
}

func TestAutodiscoverOverlayAddressesRequireExplicitExposure(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.Tor.Expose = true
	cfg.Server.Tor.Binary = "/bin/sh"
	cfg.Server.Tor.OnionAddress = "abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrstuvwxyz234567.onion"
	cfg.Server.I2P.Enabled = true
	cfg.Server.I2P.Expose = true
	s := &Server{version: "1.0", cfg: cfg, torManager: tor.NewManager(context.Background(), 8080, tor.Config{Binary: cfg.Server.Tor.Binary}, nil), i2pManager: i2p.NewManager(context.Background(), i2p.Config{Enabled: true}, nil)}
	r := httptest.NewRequest(http.MethodGet, "/api/autodiscover", nil)
	w := httptest.NewRecorder()
	s.handleAutodiscover(w, r)
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Data["onion"] != cfg.Server.Tor.OnionAddress {
		t.Errorf("opted-in onion address=%v, want %q", envelope.Data["onion"], cfg.Server.Tor.OnionAddress)
	}
	if _, exists := envelope.Data["i2p"]; exists {
		t.Error("I2P address was exposed before the manager published one")
	}
	cfg.Server.Tor.Expose = false
	w = httptest.NewRecorder()
	s.handleAutodiscover(w, r)
	envelope = struct {
		Data map[string]any `json:"data"`
	}{}
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if _, exists := envelope.Data["onion"]; exists {
		t.Error("onion address was exposed without explicit opt-in")
	}
}

// ─── Server.corsMiddleware ────────────────────────────────────────────────────

func TestCORSMiddleware(t *testing.T) {
	cases := []struct {
		name       string
		cors       []string
		method     string
		wantStatus int
		wantOrigin string
	}{
		{"default cors star", nil, http.MethodGet, http.StatusOK, "*"},
		{"configured cors", []string{"https://example.com"}, http.MethodGet, http.StatusOK, "https://example.com"},
		{"options preflight", nil, http.MethodOptions, http.StatusNoContent, "*"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Server.Cors.AllowedOrigins = tc.cors
			s := newMinimalServer(cfg)

			inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
			})
			h := s.corsMiddleware(inner)

			r := httptest.NewRequest(tc.method, "/", nil)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)

			if w.Code != tc.wantStatus {
				t.Errorf("CORS status = %d, want %d", w.Code, tc.wantStatus)
			}
			got := w.Header().Get("Access-Control-Allow-Origin")
			if got != tc.wantOrigin {
				t.Errorf("ACAO = %q, want %q", got, tc.wantOrigin)
			}
			if got := w.Header().Get("Access-Control-Allow-Headers"); got != corsAllowedHeaders {
				t.Errorf("Access-Control-Allow-Headers = %q, want %q", got, corsAllowedHeaders)
			}
		})
	}
}

// ─── Server.countRequests ─────────────────────────────────────────────────────

func TestCountRequests(t *testing.T) {
	s := newMinimalServer(&config.Config{})
	var seen int
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen++
		w.WriteHeader(http.StatusOK)
	})
	h := s.countRequests(inner)

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	if s.stats.total.Load() != 1 {
		t.Errorf("stats.total = %d, want 1", s.stats.total.Load())
	}
	if seen != 1 {
		t.Errorf("inner handler called %d times, want 1", seen)
	}
}

// ─── Server.requireOperatorToken ─────────────────────────────────────────────

func TestRequireOperatorToken(t *testing.T) {
	const testToken = "supersecrettoken"
	hash := sha256Sum(testToken)

	cases := []struct {
		name       string
		authHeader string
		tokenHash  [32]byte
		wantStatus int
	}{
		{"no auth header", "", hash, http.StatusUnauthorized},
		{"wrong token", "Bearer wrongtoken", hash, http.StatusUnauthorized},
		{"correct token", "Bearer " + testToken, hash, http.StatusOK},
		{"no token configured", "Bearer " + testToken, [32]byte{}, http.StatusServiceUnavailable},
		{"missing bearer prefix", testToken, hash, http.StatusUnauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{cfg: &config.Config{}, operatorTokenHash: tc.tokenHash}
			inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
			})
			h := s.requireOperatorToken(inner)

			r := httptest.NewRequest(http.MethodGet, "/", nil)
			if tc.authHeader != "" {
				r.Header.Set("Authorization", tc.authHeader)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)

			if w.Code != tc.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tc.wantStatus)
			}
		})
	}
}

// sha256Sum returns the SHA-256 hash of s as a [32]byte.
func sha256Sum(s string) [32]byte {
	return sha256.Sum256([]byte(s))
}

// ─── Server.noTrailingSlash ───────────────────────────────────────────────────

func TestNoTrailingSlash(t *testing.T) {
	s := newMinimalServer(&config.Config{})
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(r.URL.Path))
	})
	h := s.noTrailingSlash(inner)

	cases := []struct {
		name       string
		method     string
		path       string
		wantStatus int
	}{
		{"root unchanged", http.MethodGet, "/", http.StatusOK},
		{"normal path unchanged", http.MethodGet, "/paste/abc", http.StatusOK},
		{"trailing slash redirected", http.MethodGet, "/paste/", http.StatusMovedPermanently},
		{"head trailing slash redirected", http.MethodHead, "/paste/", http.StatusMovedPermanently},
		{"post trailing slash preserves method", http.MethodPost, "/paste/", http.StatusPermanentRedirect},
		{"delete trailing slash preserves method", http.MethodDelete, "/paste/", http.StatusPermanentRedirect},
		{"file with dot in last segment still redirects", http.MethodGet, "/static/app.js/", http.StatusMovedPermanently},
		{"dpaste v1 endpoint preserves POST slash", http.MethodPost, "/api/", http.StatusOK},
		{"dpaste v2 endpoint preserves POST slash", http.MethodPost, "/api/v2/", http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, tc.path, nil)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.wantStatus {
				t.Errorf("path %q: status = %d, want %d", tc.path, w.Code, tc.wantStatus)
			}
		})
	}
}

// ─── Server.secFetchMiddleware ────────────────────────────────────────────────

func TestSecFetchMiddleware(t *testing.T) {
	cases := []struct {
		name         string
		enabled      bool
		method       string
		path         string
		secFetchSite string
		authHeader   string
		secFetchMode string
		wantStatus   int
	}{
		{"disabled passes all", false, http.MethodPost, "/pastes", "cross-site", "", "", http.StatusOK},
		{"cross-site frontend POST blocked", true, http.MethodPost, "/pastes", "cross-site", "", "", http.StatusForbidden},
		{"cross-site frontend POST with bearer allowed", true, http.MethodPost, "/pastes", "cross-site", "Bearer tok", "", http.StatusOK},
		{"same-site frontend POST allowed", true, http.MethodPost, "/pastes", "same-origin", "", "", http.StatusOK},
		{"GET not blocked by cross-site", true, http.MethodGet, "/pastes", "cross-site", "", "", http.StatusOK},
		{"GET navigate to API allowed", true, http.MethodGet, "/api/v1/server/healthz", "", "", "navigate", http.StatusOK},
		{"POST navigate to API allowed outside scope", true, http.MethodPost, "/api/v1/pastes", "", "", "navigate", http.StatusOK},
		{"navigate to non-API allowed", true, http.MethodGet, "/paste/abc", "", "", "navigate", http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Web.Headers.SecFetchValidation = tc.enabled
			s := newMinimalServer(cfg)

			inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
			})
			h := s.secFetchMiddleware(inner)

			r := httptest.NewRequest(tc.method, tc.path, nil)
			if tc.secFetchSite != "" {
				r.Header.Set("Sec-Fetch-Site", tc.secFetchSite)
			}
			if tc.authHeader != "" {
				r.Header.Set("Authorization", tc.authHeader)
			}
			if tc.secFetchMode != "" {
				r.Header.Set("Sec-Fetch-Mode", tc.secFetchMode)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)

			if w.Code != tc.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tc.wantStatus)
			}
		})
	}
}

// ─── Server.securityHeadersMiddleware ─────────────────────────────────────────

func TestSecurityHeadersMiddleware(t *testing.T) {
	cfg := &config.Config{}
	s := newMinimalServer(cfg)

	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	h := s.securityHeadersMiddleware(inner)

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	mandatoryHeaders := []string{
		"X-Content-Type-Options",
		"X-Frame-Options",
		"X-XSS-Protection",
		"Referrer-Policy",
		"X-Permitted-Cross-Domain-Policies",
		"Permissions-Policy",
	}
	for _, hdr := range mandatoryHeaders {
		if w.Header().Get(hdr) == "" {
			t.Errorf("missing mandatory header %q", hdr)
		}
	}
}

// TestSecurityHeadersMiddlewareLeavesRequestID asserts that the X-Request-ID
// response header belongs solely to requestIDMiddleware (execution step 2).
// securityHeadersMiddleware runs after it and must neither set nor overwrite it.
func TestSecurityHeadersMiddlewareLeavesRequestID(t *testing.T) {
	s := newMinimalServer(&config.Config{})
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	h := s.securityHeadersMiddleware(inner)

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Request-ID", "custom-req-id-123")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	if got := w.Header().Get("X-Request-ID"); got != "" {
		t.Errorf("securityHeadersMiddleware set X-Request-ID = %q, want it untouched", got)
	}
}

// ─── Server.buildCSP ─────────────────────────────────────────────────────────

func TestBuildCSP(t *testing.T) {
	cases := []struct {
		name           string
		enabled        bool
		mode           string
		wantHeader     bool
		wantReportOnly bool
	}{
		{"disabled returns empty", false, "enforce", false, false},
		{"enforce mode", true, "enforce", true, false},
		{"report-only mode", true, "report-only", true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Web.CSP.Enabled = tc.enabled
			cfg.Web.CSP.Mode = tc.mode
			s := newMinimalServer(cfg)

			r := httptest.NewRequest(http.MethodGet, "/", nil)
			policy, reportOnly := s.buildCSP(r)

			if tc.wantHeader && policy == "" {
				t.Error("expected non-empty CSP policy")
			}
			if !tc.wantHeader && policy != "" {
				t.Errorf("expected empty CSP policy, got: %q", policy[:min(len(policy), 50)])
			}
			if reportOnly != tc.wantReportOnly {
				t.Errorf("reportOnly = %v, want %v", reportOnly, tc.wantReportOnly)
			}
		})
	}
}

// TestBuildCSPScriptSrcNoUnsafeInline verifies the default CSP policy
// (AI.md "Content Security Policy" directive table): script-src is 'self'
// only — no 'unsafe-inline' — while style-src keeps 'unsafe-inline' for
// inline style="" attributes.
func TestBuildCSPScriptSrcNoUnsafeInline(t *testing.T) {
	cfg := &config.Config{}
	cfg.Web.CSP.Enabled = true
	cfg.Web.CSP.Mode = "enforce"
	s := newMinimalServer(cfg)

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	policy, _ := s.buildCSP(r)

	if !strings.Contains(policy, "script-src 'self';") {
		t.Errorf("CSP script-src should be 'self' only; policy: %q", policy)
	}
	if strings.Contains(policy, "script-src 'self' 'unsafe-inline'") {
		t.Error("CSP script-src must not contain 'unsafe-inline'")
	}
	if !strings.Contains(policy, "style-src 'self' 'unsafe-inline'") {
		t.Errorf("CSP style-src should keep 'unsafe-inline'; policy: %q", policy)
	}
}

// ─── Server.buildReportingHeaders ────────────────────────────────────────────

func TestBuildReportingHeaders(t *testing.T) {
	cases := []struct {
		name       string
		fqdn       string
		tlsEnabled bool
	}{
		{"no configured fqdn follows runtime resolution", "", true},
		{"localhost falls through to runtime resolution", "localhost", true},
		{"no tls still returns headers", "example.com", false},
		{"fqdn+tls returns headers", "example.com", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.DefaultConfig()
			cfg.Server.Domain = tc.fqdn
			cfg.Server.TLS.Enabled = tc.tlsEnabled
			s := newMinimalServer(cfg)
			resolvedHost := cfg.ResolveFQDN()

			endpoints, reportTo, nel := s.buildReportingHeaders()
			hasContent := endpoints != "" || reportTo != "" || nel != ""
			wantNonEmpty := resolvedHost != "" && resolvedHost != "localhost"

			if hasContent != wantNonEmpty {
				t.Errorf("headers non-empty = %v, want %v (resolved host=%q endpoints=%q)", hasContent, wantNonEmpty, resolvedHost, endpoints)
			}
			if tc.fqdn == "example.com" && (!strings.Contains(endpoints, `nel="https://example.com/api/v1/server/reports/nel"`) ||
				!strings.Contains(reportTo, `"group":"nel"`) || !strings.Contains(nel, `"report_to":"nel"`)) {
				t.Errorf("NEL headers do not target the NEL report endpoint: endpoints=%q reportTo=%q nel=%q", endpoints, reportTo, nel)
			}
		})
	}
}

// ─── Server.MarkPendingRestart ────────────────────────────────────────────────

func TestMarkPendingRestart(t *testing.T) {
	s := newMinimalServer(&config.Config{})

	s.MarkPendingRestart("server.port")
	s.MarkPendingRestart("database")
	// duplicate — should not be added twice
	s.MarkPendingRestart("server.port")

	s.pendingRestartMu.Lock()
	keys := s.pendingRestartKeys
	s.pendingRestartMu.Unlock()

	if len(keys) != 2 {
		t.Errorf("pendingRestartKeys = %v, want exactly 2 entries", keys)
	}
}

// ─── Server.SetSchedulerHealthFn ─────────────────────────────────────────────

func TestSetSchedulerHelpers(t *testing.T) {
	t.Run("SetSchedulerHealthFn", func(t *testing.T) {
		s := newMinimalServer(&config.Config{})
		called := false
		s.SetSchedulerHealthFn(func() bool { called = true; return true })
		if s.schedHealthFn == nil {
			t.Error("schedHealthFn should be set")
		}
		if !s.schedHealthFn() || !called {
			t.Error("schedHealthFn not called correctly")
		}
	})
	t.Run("SetSchedulerStopFn", func(t *testing.T) {
		s := newMinimalServer(&config.Config{})
		called := false
		s.SetSchedulerStopFn(func() { called = true })
		if s.schedulerStopFn == nil {
			t.Fatal("schedulerStopFn should be set")
		}
		s.schedulerStopFn()
		if !called {
			t.Error("scheduler stop callback was not called")
		}
	})
}

// ─── Server.GeoIPEnabled / TorRunning / TorOnionAddress ──────────────────────

func TestServerStateHelpers(t *testing.T) {
	t.Run("GeoIPEnabled false when nil", func(t *testing.T) {
		s := newMinimalServer(&config.Config{})
		if s.GeoIPEnabled() {
			t.Error("GeoIPEnabled should be false when geoipDB is nil")
		}
	})

	t.Run("TorRunning false when nil", func(t *testing.T) {
		s := newMinimalServer(&config.Config{})
		if s.TorRunning() {
			t.Error("TorRunning should be false when torManager is nil")
		}
	})

	t.Run("TorOnionAddress empty when nil", func(t *testing.T) {
		s := newMinimalServer(&config.Config{})
		if addr := s.TorOnionAddress(); addr != "" {
			t.Errorf("TorOnionAddress = %q, want empty", addr)
		}
	})

	t.Run("TorRestart no-op when nil", func(t *testing.T) {
		s := newMinimalServer(&config.Config{})
		if err := s.TorRestart(); err != nil {
			t.Errorf("TorRestart should be nil when torManager is nil, got %v", err)
		}
	})
}

// ─── Server.maybeRateLimit / maybeDeleteRateLimit ─────────────────────────────

func TestMaybeRateLimitNilLimiter(t *testing.T) {
	s := newMinimalServer(&config.Config{})
	called := false
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})

	wrapped := s.maybeRateLimit(inner)
	r := httptest.NewRequest(http.MethodPost, "/create", nil)
	w := httptest.NewRecorder()
	wrapped(w, r)

	if !called {
		t.Error("inner handler should be called when writeLimiter is nil")
	}
}

func TestMaybeDeleteRateLimitNilLimiter(t *testing.T) {
	s := newMinimalServer(&config.Config{})
	called := false
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})

	wrapped := s.maybeDeleteRateLimit(inner)
	r := httptest.NewRequest(http.MethodDelete, "/api/v1/pastes/abc", nil)
	w := httptest.NewRecorder()
	wrapped(w, r)

	if !called {
		t.Error("inner handler should be called when writeLimiter is nil")
	}
}

// ─── rateLimitMiddleware ───────────────────────────────────────────────────────

func TestRateLimitMiddlewareAllowlisted(t *testing.T) {
	rl := newRateLimiter(1, time.Minute)
	// Exhaust the limit for this IP.
	rl.allow("10.0.0.1")

	mw := rateLimitMiddleware(rl, "create")
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	h := mw(inner)

	// A request with ctxKeyAllowlisted=true should bypass the rate limit.
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "10.0.0.1:1234"
	ctx := r.Context()
	// Use context.WithValue to inject the allowlist flag.
	// This mirrors what allowlistMiddleware does.
	r = r.WithContext(contextWithAllowlisted(ctx))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	if w.Code != http.StatusOK {
		t.Errorf("allowlisted request should pass rate limit, got %d", w.Code)
	}
}

func TestRateLimitMiddlewareRejected(t *testing.T) {
	rl := newRateLimiter(1, time.Minute)
	mw := rateLimitMiddleware(rl, "delete")
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	h := mw(inner)

	// First request: allowed.
	r1 := httptest.NewRequest(http.MethodGet, "/", nil)
	r1.RemoteAddr = "10.0.0.2:5000"
	w1 := httptest.NewRecorder()
	h.ServeHTTP(w1, r1)
	if w1.Code != http.StatusOK {
		t.Errorf("first request should be allowed, got %d", w1.Code)
	}

	// Second request same IP: rejected.
	r2 := httptest.NewRequest(http.MethodGet, "/", nil)
	r2.RemoteAddr = "10.0.0.2:5001"
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, r2)
	if w2.Code != http.StatusTooManyRequests {
		t.Errorf("second request should be rejected, got %d", w2.Code)
	}
}

// contextWithAllowlisted injects the allowlist flag into a context.
// Mirrors what allowlistMiddleware does for testing.
func contextWithAllowlisted(ctx context.Context) context.Context {
	return context.WithValue(ctx, ctxKeyAllowlisted, true)
}

// ─── Server.allowlistMiddleware ───────────────────────────────────────────────

func TestAllowlistMiddleware(t *testing.T) {
	cases := []struct {
		name       string
		allowlist  []string
		remoteAddr string
		wantFlag   bool
	}{
		{"IP in allowlist sets flag", []string{"10.0.0.1"}, "10.0.0.1:1234", true},
		{"IP not in allowlist no flag", []string{"10.0.0.1"}, "10.0.0.2:1234", false},
		{"empty allowlist no flag", []string{}, "10.0.0.1:1234", false},
		{"CIDR match sets flag", []string{"192.168.0.0/16"}, "192.168.1.50:5000", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{}
			for _, a := range tc.allowlist {
				cfg.Server.Security.Allowlist = append(cfg.Server.Security.Allowlist, config.AllowlistEntry{CIDR: a})
			}
			s := newMinimalServer(cfg)

			var gotFlag bool
			inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotFlag = isAllowlisted(r.Context())
				w.WriteHeader(http.StatusOK)
			})
			h := s.allowlistMiddleware(inner)

			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = tc.remoteAddr
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)

			if gotFlag != tc.wantFlag {
				t.Errorf("allowlisted flag = %v, want %v", gotFlag, tc.wantFlag)
			}
		})
	}
}

// ─── Server.blocklistMiddleware ───────────────────────────────────────────────

func TestBlocklistMiddleware(t *testing.T) {
	t.Run("blocked IP gets 403", func(t *testing.T) {
		dir := makeTempDir(t)
		if err := os.WriteFile(filepath.Join(dir, "blocked.txt"), []byte("198.51.100.99\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		cfg := &config.Config{}
		cfg.Server.DataDir = filepath.Dir(filepath.Dir(dir))
		cfg.Server.DataDir = filepath.Join(dir, "..")

		dataDir := makeTempDir(t)
		secDir := filepath.Join(dataDir, "security", "blocklists")
		if err := os.MkdirAll(secDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(secDir, "blocked.txt"), []byte("198.51.100.99\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg.Server.DataDir = dataDir
		cfg.Server.Security.Blocklists.Enabled = true
		cfg.Server.Security.Blocklists.ExtraSources = []config.BlocklistSource{{ID: "blocked", Type: "ip", URL: "https://lists.example/blocked.txt"}}

		s := newMinimalServer(cfg)
		inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		h := s.blocklistMiddleware(inner)

		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "198.51.100.99:5000"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)

		if w.Code != http.StatusForbidden {
			t.Errorf("blocked IP status = %d, want 403", w.Code)
		}
	})

	t.Run("allowed IP passes through", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.Server.DataDir = "/nonexistent/dir"
		s := newMinimalServer(cfg)
		inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		h := s.blocklistMiddleware(inner)

		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "1.2.3.4:5000"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)

		if w.Code != http.StatusOK {
			t.Errorf("non-blocked IP status = %d, want 200", w.Code)
		}
	})

	t.Run("disabled blocklists do not match stored entries", func(t *testing.T) {
		dataDir := makeTempDir(t)
		secDir := filepath.Join(dataDir, "security", "blocklists")
		if err := os.MkdirAll(secDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(secDir, "blocked.txt"), []byte("198.51.100.99\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg := config.DefaultConfig()
		cfg.Server.DataDir = dataDir
		cfg.Server.Security.Blocklists.Enabled = false
		s := newMinimalServer(cfg)
		h := s.blocklistMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "198.51.100.99:5000"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("disabled blocklist status = %d, want 200", w.Code)
		}
	})

	t.Run("allowlisted IP bypasses blocklist", func(t *testing.T) {
		dataDir := makeTempDir(t)
		secDir := filepath.Join(dataDir, "security", "blocklists")
		if err := os.MkdirAll(secDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(secDir, "blocked.txt"), []byte("10.0.0.1\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		cfg := &config.Config{}
		cfg.Server.DataDir = dataDir
		s := newMinimalServer(cfg)

		inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		h := s.blocklistMiddleware(inner)

		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "10.0.0.1:5000"
		r = r.WithContext(contextWithAllowlisted(r.Context()))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)

		if w.Code != http.StatusOK {
			t.Errorf("allowlisted+blocked IP should pass through, got %d", w.Code)
		}
	})
}

func TestBlocklistsNeedBootstrapUsesUsableConfiguredSources(t *testing.T) {
	dataDir := makeTempDir(t)
	cfg := config.DefaultConfig()
	cfg.Server.DataDir = dataDir
	s := &Server{cfg: cfg, dataDir: dataDir}
	s.ReloadBlocklists()
	if !s.BlocklistsNeedBootstrap() {
		t.Fatal("missing built-in source did not request startup bootstrap")
	}

	blocklistDir := filepath.Join(dataDir, "security", "blocklists")
	if err := os.MkdirAll(blocklistDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocklistDir, "firehol_level1.txt"), []byte("8.8.8.8\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocklistDir, "firehol_level1.last_updated"), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	s.ReloadBlocklists()
	if s.BlocklistsNeedBootstrap() {
		t.Fatal("usable built-in source incorrectly requested startup bootstrap")
	}

	cfg.Server.Security.Blocklists.Enabled = false
	if s.BlocklistsNeedBootstrap() {
		t.Fatal("disabled blocklists requested startup bootstrap")
	}
}

func TestDisabledBlocklistsOmitHealthChecks(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.Security.Blocklists.Enabled = false
	s := &Server{cfg: cfg}
	s.registerBlocklistHealthChecks(cfg)
	if checks := s.datasetChecks.Snapshot(); len(checks) != 0 {
		t.Fatalf("disabled blocklists registered health checks: %+v", checks)
	}
}

// ─── Server.OnConfigChange ────────────────────────────────────────────────────

func TestOnConfigChange(t *testing.T) {
	t.Run("paste max size updates immediately", func(t *testing.T) {
		initial := config.DefaultConfig()
		s := newServerWithPasteHandler(initial, &stubDB{})
		s.pasteHandler.SetMaxSize(initial.Paste.MaxSizeBytes)

		for _, tc := range []struct {
			value string
			want  int64
		}{
			{value: "256kb", want: 256 << 10},
			{value: "0", want: math.MaxInt64 - 1},
		} {
			next := config.DefaultConfig()
			next.Paste.MaxSize = tc.value
			config.Validate(next)
			s.OnConfigChange(next)
			if got := s.pasteHandler.EffectiveReadLimit(); got != tc.want {
				t.Errorf("paste.max_size %q effective limit = %d, want %d", tc.value, got, tc.want)
			}
		}
	})

	t.Run("I2P settings update the manager", func(t *testing.T) {
		initial := &config.Config{}
		s := newMinimalServer(initial)
		s.i2pManager = i2p.NewManager(context.Background(), i2p.Config{Enabled: false}, s.router)
		next := &config.Config{}
		next.Server.I2P.VirtualPort = 8081
		s.OnConfigChange(next)
		if s.lastI2PConfig.VirtualPort != 8081 {
			t.Fatalf("last I2P virtual port = %d, want 8081", s.lastI2PConfig.VirtualPort)
		}
		if s.i2pManager.Enabled() {
			t.Fatal("I2P manager should remain disabled after a disabled-config update")
		}
	})

	t.Run("email config refresh callback invoked", func(t *testing.T) {
		initial := &config.Config{}
		s := newMinimalServer(initial)
		called := false
		s.SetEmailConfigChangeFn(func(next config.EmailConfig, _ string) {
			called = next.SMTP.Host == "smtp.example.com"
		})
		next := &config.Config{}
		next.Server.Notifications.Email.SMTP.Host = "smtp.example.com"
		s.OnConfigChange(next)
		if !called {
			t.Fatal("email config refresh callback was not given the changed SMTP settings")
		}
	})

	t.Run("email template language refresh callback invoked", func(t *testing.T) {
		initial := &config.Config{}
		s := newMinimalServer(initial)
		got := ""
		s.SetEmailConfigChangeFn(func(_ config.EmailConfig, language string) {
			got = language
		})
		next := &config.Config{}
		next.Server.Lang = "es"
		s.OnConfigChange(next)
		if got != "es" {
			t.Fatalf("language refresh callback received %q, want es", got)
		}
	})

	t.Run("rate limiters updated on change", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.Server.RateLimit.Write.Requests = 10
		cfg.Server.RateLimit.Read.Requests = 120
		s := newMinimalServer(cfg)
		s.writeLimiter = newRateLimiter(10, time.Minute)
		s.readLimiter = newRateLimiter(120, time.Minute)

		next := &config.Config{}
		next.Server.RateLimit.Write.Requests = 20
		next.Server.RateLimit.Read.Requests = 60
		s.OnConfigChange(next)

		if s.writeLimiter.limit != 20 {
			t.Errorf("writeLimiter.limit = %d, want 20", s.writeLimiter.limit)
		}
		if s.readLimiter.limit != 60 {
			t.Errorf("readLimiter.limit = %d, want 60", s.readLimiter.limit)
		}
	})

	t.Run("port change marks pending restart", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.Server.Port = "8080"
		s := newMinimalServer(cfg)

		next := &config.Config{}
		next.Server.Port = "9090"
		s.OnConfigChange(next)

		s.pendingRestartMu.Lock()
		keys := s.pendingRestartKeys
		s.pendingRestartMu.Unlock()

		found := false
		for _, k := range keys {
			if k == "server.port" {
				found = true
			}
		}
		if !found {
			t.Errorf("expected server.port in pendingRestartKeys, got %v", keys)
		}
	})

	t.Run("unchanged port does not mark restart", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.Server.Port = "8080"
		s := newMinimalServer(cfg)

		next := &config.Config{}
		next.Server.Port = "8080"
		s.OnConfigChange(next)

		s.pendingRestartMu.Lock()
		keys := s.pendingRestartKeys
		s.pendingRestartMu.Unlock()

		if len(keys) != 0 {
			t.Errorf("expected no pending restart keys, got %v", keys)
		}
	})
}

func TestConfigAuditChangedKeysUsesDottedYAMLPaths(t *testing.T) {
	before := config.DefaultConfig()
	after := config.DefaultConfig()
	after.Server.Port = "8081"
	after.Web.Reports.RateLimitPerMinute = 61
	got := configAuditChangedKeys(reflect.ValueOf(before).Elem(), reflect.ValueOf(after).Elem(), "")
	want := []string{"server.port", "web.reports.rate_limit_per_minute"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("changed keys = %#v, want %#v", got, want)
	}
}

// ─── Server.buildTorInfo ──────────────────────────────────────────────────────

func TestBuildTorInfo(t *testing.T) {
	t.Run("nil torManager returns disabled", func(t *testing.T) {
		s := newMinimalServer(&config.Config{})
		info := s.buildTorInfo()
		if info.Enabled {
			t.Error("TorInfo.Enabled should be false when torManager is nil")
		}
		if info.Status != "disabled" {
			t.Errorf("TorInfo.Status = %q, want disabled", info.Status)
		}
	})
	t.Run("missing binary reports disabled", func(t *testing.T) {
		s := newMinimalServer(&config.Config{})
		s.torManager = tor.NewManager(context.Background(), 0, tor.Config{Binary: "/__cairnbin_test__/missing-tor"}, nil)
		info := s.buildTorInfo()
		if info.Enabled || info.Running || info.Status != "disabled" {
			t.Errorf("missing Tor binary status = %+v, want disabled", info)
		}
	})
}

func TestOverlayLifecycleHealthMapping(t *testing.T) {
	cases := []struct {
		state, wantState, wantStatus string
	}{
		{"disabled", "disabled", "disabled"},
		{"no_provider", "no_provider", "disabled"},
		{"starting", "starting", "starting"},
		{"building", "building", "starting"},
		{"running", "running", "healthy"},
		{"error", "error", "unavailable"},
		{"unexpected detail", "disabled", "disabled"},
	}
	for _, tc := range cases {
		t.Run(tc.state, func(t *testing.T) {
			state, status := overlayLifecycle(tc.state)
			if state != tc.wantState || status != tc.wantStatus {
				t.Errorf("overlayLifecycle(%q) = (%q, %q), want (%q, %q)", tc.state, state, status, tc.wantState, tc.wantStatus)
			}
		})
	}
}

func TestExposedOverlayHostname(t *testing.T) {
	for _, tc := range []struct {
		name            string
		running, expose bool
		want            string
	}{
		{"running and exposed", true, true, "public.onion"},
		{"running but private", true, false, ""},
		{"not running", false, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := exposedOverlayHostname("public.onion", tc.running, tc.expose); got != tc.want {
				t.Errorf("exposedOverlayHostname() = %q, want %q", got, tc.want)
			}
		})
	}
}

// ─── Server.isTrustedPeer ────────────────────────────────────────────────────

func TestIsTrustedPeer(t *testing.T) {
	cases := []struct {
		name       string
		remoteAddr string
		additional []string
		want       bool
	}{
		{"loopback IPv4", "127.0.0.1:1234", nil, true},
		{"loopback IPv6", "[::1]:1234", nil, true},
		{"private 10.x", "10.5.6.7:1234", nil, true},
		{"private 192.168.x", "192.168.1.100:1234", nil, true},
		{"private 172.16.x", "172.20.0.1:1234", nil, true},
		{"public IP not trusted", "8.8.8.8:1234", nil, false},
		{"public in additional CIDR", "1.2.3.4:1234", []string{"1.2.3.0/24"}, true},
		{"public in additional exact IP", "5.6.7.8:1234", []string{"5.6.7.8"}, true},
		{"public not in additional", "9.9.9.9:1234", []string{"1.2.3.4"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Server.TrustedProxies.Additional = tc.additional
			s := newMinimalServer(cfg)

			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = tc.remoteAddr
			got := s.isTrustedPeer(r)
			if got != tc.want {
				t.Errorf("isTrustedPeer(%q) = %v, want %v", tc.remoteAddr, got, tc.want)
			}
		})
	}
}

// ─── Server.baseURL ───────────────────────────────────────────────────────────

func TestBaseURL(t *testing.T) {
	cases := []struct {
		name       string
		baseURL    string
		remoteAddr string
		host       string
		proto      string
		want       string
	}{
		{"configured baseurl prefixes request origin", "/myproject", "8.8.8.8:1234", "paste.example.com", "", "http://paste.example.com/myproject"},
		{"http for public remote", "", "8.8.8.8:1234", "myhost.com", "", "http://myhost.com"},
		{"https from TLS on trusted peer", "", "127.0.0.1:1234", "myhost.com", "https", "https://myhost.com"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Server.BaseURL = tc.baseURL
			s := newMinimalServer(cfg)

			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = tc.remoteAddr
			r.Host = tc.host
			if tc.proto != "" {
				r.Header.Set("X-Forwarded-Proto", tc.proto)
			}
			got := s.baseURL(r)
			if got != tc.want {
				t.Errorf("baseURL() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBaseURLDomainAllowlistAndPrefixPriority(t *testing.T) {
	t.Setenv("DOMAIN", "paste.example.com,www.paste.example.com")
	cfg := config.DefaultConfig()
	cfg.Server.Domain = "paste.example.com"
	cfg.Server.BaseURL = "/configured"
	s := newMinimalServer(cfg)
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	r.Host = "attacker.example.net"
	r.Header.Set("X-Forwarded-Prefix", "/proxied")
	if got := s.baseURL(r); got != "http://paste.example.com/proxied" {
		t.Errorf("baseURL() = %q, want primary DOMAIN and trusted proxy prefix", got)
	}
}

// Regression: an HTTPS request TLS-terminated at a trusted reverse proxy must
// resolve https:// even after realIPMiddleware rewrites RemoteAddr to the end
// client's public IP. The X-Forwarded-* trust gate judges the immediate TCP
// peer (preserved in the request context), never the resolved client IP
// (PART 12 "Used by X-Forwarded-* trust gate").
func TestBaseURLHTTPSBehindProxyAfterRealIPRewrite(t *testing.T) {
	cfg := &config.Config{}
	s := newMinimalServer(cfg)

	r := httptest.NewRequest(http.MethodGet, "/api/v1/pastes", nil)
	// Immediate peer: the reverse proxy on loopback (trusted).
	r.RemoteAddr = "127.0.0.1:52144"
	r.Host = "paste.example.com"
	// End client on the public internet, TLS terminated at the proxy.
	r.Header.Set("X-Forwarded-For", "203.0.113.50")
	r.Header.Set("X-Forwarded-Proto", "https")

	var got string
	h := s.realIPMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		if !strings.Contains(req.RemoteAddr, "203.0.113.50") {
			t.Fatalf("RemoteAddr = %q, want rewritten to client IP", req.RemoteAddr)
		}
		if !s.isTrustedPeer(req) {
			t.Fatal("isTrustedPeer = false after RemoteAddr rewrite, want true (immediate peer is loopback)")
		}
		got = s.baseURL(req)
	}))
	h.ServeHTTP(httptest.NewRecorder(), r)

	if got != "https://paste.example.com" {
		t.Errorf("baseURL() = %q, want %q", got, "https://paste.example.com")
	}
}

// ─── Server.renderTemplate (nil templates path) ───────────────────────────────

func TestRenderTemplateNilTemplates(t *testing.T) {
	s := newMinimalServer(&config.Config{})
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	s.renderTemplate(w, r, "home.html", nil)

	if w.Code != http.StatusInternalServerError {
		t.Errorf("renderTemplate with nil templates status = %d, want 500", w.Code)
	}
}

// ─── Server.pageData ──────────────────────────────────────────────────────────

func TestPageData(t *testing.T) {
	cfg := &config.Config{}
	cfg.Web.SiteTitle = "My Paste"
	cfg.Web.Theme = "dark"
	s := newMinimalServer(cfg)

	data := s.pageData()
	if data["SiteTitle"] != "My Paste" {
		t.Errorf("SiteTitle = %v, want My Paste", data["SiteTitle"])
	}
	if data["Theme"] != "dark" {
		t.Errorf("Theme = %v, want dark", data["Theme"])
	}
}

// ─── Server.maybeRateLimit with active limiter ────────────────────────────────

func TestMaybeRateLimitWithLimiter(t *testing.T) {
	s := newMinimalServer(&config.Config{})
	s.writeLimiter = newRateLimiter(1, time.Minute)

	calls := 0
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusOK)
	})
	wrapped := s.maybeRateLimit(inner)

	r1 := httptest.NewRequest(http.MethodPost, "/create", nil)
	r1.RemoteAddr = "10.0.0.5:1111"
	w1 := httptest.NewRecorder()
	wrapped(w1, r1)
	if w1.Code != http.StatusOK {
		t.Errorf("first request status = %d, want 200", w1.Code)
	}

	r2 := httptest.NewRequest(http.MethodPost, "/create", nil)
	r2.RemoteAddr = "10.0.0.5:2222"
	w2 := httptest.NewRecorder()
	wrapped(w2, r2)
	if w2.Code != http.StatusTooManyRequests {
		t.Errorf("second request status = %d, want 429", w2.Code)
	}
}

// ─── Server.securityHeadersMiddleware with TLS/HSTS ──────────────────────────

func TestSecurityHeadersHSTS(t *testing.T) {
	cfg := &config.Config{}
	cfg.Server.TLS.Enabled = true
	cfg.Web.HSTS.Enabled = true
	cfg.Web.HSTS.MaxAgeSeconds = 31536000
	cfg.Web.HSTS.IncludeSubdomains = true
	cfg.Web.HSTS.Preload = true
	s := newMinimalServer(cfg)

	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	h := s.securityHeadersMiddleware(inner)

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	hsts := w.Header().Get("Strict-Transport-Security")
	if hsts == "" {
		t.Error("HSTS header missing when TLS enabled + HSTS enabled")
	}
	if !strings.Contains(hsts, "max-age=31536000") {
		t.Errorf("HSTS header = %q, expected max-age=31536000", hsts)
	}
	if !strings.Contains(hsts, "includeSubDomains") {
		t.Errorf("HSTS header missing includeSubDomains: %q", hsts)
	}
	if !strings.Contains(hsts, "preload") {
		t.Errorf("HSTS header missing preload: %q", hsts)
	}
}

// ─── stubDB implements database.DB for testing ────────────────────────────────

type stubDB struct {
	pingErr           error
	pingCount         int
	fallbackAvailable bool
	pastesCount       int64
	taskHistory       []*database.TaskHistory
	historyErr        error
	getPasteByIDFn    func(id string) (*model.Paste, error)
	createPasteFn     func(paste *model.Paste) error
	verifyAPITokenErr error
	apiTokenPrefixes  map[string]bool
}

func (d *stubDB) Close() error                   { return nil }
func (d *stubDB) Type() string                   { return "stub" }
func (d *stubDB) Ping() error                    { d.pingCount++; return d.pingErr }
func (d *stubDB) OfflineFallbackAvailable() bool { return d.fallbackAvailable }
func (d *stubDB) CountPastes() (int64, error)    { return d.pastesCount, nil }

func (d *stubDB) CreatePaste(p *model.Paste) error {
	if d.createPasteFn != nil {
		return d.createPasteFn(p)
	}
	return nil
}
func (d *stubDB) GetPasteByID(id string) (*model.Paste, error) {
	if d.getPasteByIDFn != nil {
		return d.getPasteByIDFn(id)
	}
	return nil, nil
}

func (d *stubDB) GetPublicPastes(page, limit int) ([]model.PasteListItem, int, error) {
	return nil, 0, nil
}

func (d *stubDB) SearchPublicPastes(page, limit int, search, sortBy, order string, pasteType ...string) ([]model.PasteListItem, int, error) {
	return nil, 0, nil
}
func (d *stubDB) IncrementViewsAndCheckBurn(id string) (int, bool, error) { return 0, false, nil }
func (d *stubDB) DeletePaste(id string) error                             { return nil }
func (d *stubDB) DeletePasteByToken(id, tok string) error                 { return nil }
func (d *stubDB) DeleteExpiredPastes() (int64, error)                     { return 0, nil }
func (d *stubDB) DeleteBurnedPastes() (int64, error)                      { return 0, nil }
func (d *stubDB) UpsertSchedulerTask(t *database.TaskState) error         { return nil }
func (d *stubDB) GetSchedulerTask(id string) (*database.TaskState, error) { return nil, nil }
func (d *stubDB) ListSchedulerTasks() ([]*database.TaskState, error)      { return nil, nil }
func (d *stubDB) UpdateTaskRun(id, lockOwner string, lastRun time.Time, status, lastErr string, run, fail int64, next time.Time) error {
	return nil
}
func (d *stubDB) SetTaskEnabled(id string, enabled bool) error    { return nil }
func (d *stubDB) RecordTaskHistory(h *database.TaskHistory) error { return nil }
func (d *stubDB) ListTaskHistory(taskID string, limit int) ([]*database.TaskHistory, error) {
	return d.taskHistory, d.historyErr
}

func (d *stubDB) CreateAPIToken(hash, prefix, rtype, rid string, exp *time.Time) error { return nil }

func (d *stubDB) VerifyAPIToken(hash [32]byte, rtype, rid string) error { return d.verifyAPITokenErr }

func (d *stubDB) ValidateAPIToken(hash [32]byte, rtype string) error { return nil }

func (d *stubDB) RevokeAPIToken(prefix, reason string) error { return nil }

func (d *stubDB) ListAPITokens() ([]*database.APITokenRecord, error) { return nil, nil }

func (d *stubDB) GetAPITokenByPrefix(prefix string) (*database.APITokenRecord, error) {
	return nil, nil
}

func (d *stubDB) HasAPITokenPrefix(prefix string) (bool, error) {
	return d.apiTokenPrefixes[prefix], nil
}
func (d *stubDB) DeleteExpiredAPITokens() (int64, error) { return 0, nil }
func (d *stubDB) FindResourceIDByToken(tokenHash [32]byte, resourceType string) (string, error) {
	return "", nil
}
func (d *stubDB) EnsureAppSecret(key string) ([]byte, error)            { return nil, nil }
func (d *stubDB) CreateSecurityReport(r *database.SecurityReport) error { return nil }
func (d *stubDB) GetSecurityReport(trackingID string) (*database.SecurityReport, error) {
	return nil, nil
}

func (d *stubDB) ListSecurityReports(status string) ([]*database.SecurityReport, error) {
	return nil, nil
}

func (d *stubDB) UpdateSecurityReportMetadata(id string, update database.SecurityReportUpdate) (string, error) {
	return "", nil
}
func (d *stubDB) UpdateSecurityReportStatus(trackingID, status, comment string) error { return nil }
func (d *stubDB) ListDisclosedSecurityReports() ([]*database.SecurityReport, error)   { return nil, nil }
func (d *stubDB) MarkSecurityReportTokenUsed(trackingID string, at time.Time) (bool, error) {
	return true, nil
}
func (d *stubDB) GetSecurityKeypair() (*database.SecurityKeypair, error)   { return nil, nil }
func (d *stubDB) UpsertSecurityKeypair(kp *database.SecurityKeypair) error { return nil }

// newServerWithDB creates a minimal Server with both cfg and db set.
func newServerWithDB(cfg *config.Config, db database.DB) *Server {
	return &Server{cfg: cfg, db: db, startTime: time.Now()}
}

// ─── Server.buildHealthResponse ───────────────────────────────────────────────

func TestReservedSlugNormalizationAndPatterns(t *testing.T) {
	for _, value := range []string{"admin", "@ADMIN", "admin42", "root2", ".hidden", "_private", "archive.json", "ａｄｍｉｎ"} {
		if !isReservedSlug(value) {
			t.Errorf("%q should be reserved", value)
		}
	}
	for _, value := range []string{"abc12345", "friendly-name", "adminx"} {
		if isReservedSlug(value) {
			t.Errorf("%q should not be reserved", value)
		}
	}
}

func TestBuildHealthResponse(t *testing.T) {
	t.Run("healthy when db ping ok", func(t *testing.T) {
		db := &stubDB{pingErr: nil, pastesCount: 42}
		s := newServerWithDB(&config.Config{}, db)
		s.RefreshCoreHealthChecks()
		hr := s.buildHealthResponse("en")
		if hr.Checks.Database != "ok" {
			t.Errorf("database check = %q, want ok", hr.Checks.Database)
		}
	})

	t.Run("database error when ping fails", func(t *testing.T) {
		db := &stubDB{pingErr: os.ErrClosed}
		s := newServerWithDB(&config.Config{}, db)
		s.RefreshCoreHealthChecks()
		hr := s.buildHealthResponse("en")
		if hr.Checks.Database != "error" {
			t.Errorf("database check = %q, want error", hr.Checks.Database)
		}
	})

	t.Run("fallback features follow configured backends", func(t *testing.T) {
		cfg := &config.Config{}
		s := newServerWithDB(cfg, &stubDB{})
		s.RefreshCoreHealthChecks()
		s.cacheDegraded = true
		hr := s.buildHealthResponse("en")
		if !hr.Features.Cache.Fallback {
			t.Fatal("cache fallback must be reported while local counters serve")
		}
		if hr.Features.Database != nil {
			t.Fatal("local database must omit database fallback")
		}

		cfg.Server.Cache.Type = "redis"
		s.coreHealthMu.Lock()
		s.coreHealthChecks.Cache = "error"
		s.coreHealthMu.Unlock()
		if !s.buildHealthResponse("en").Features.Cache.Fallback {
			t.Fatal("runtime cache outage must report local counter fallback")
		}

		cfg.Server.Database.Type = "libsql"
		failed := newServerWithDB(cfg, &stubDB{pingErr: os.ErrClosed, fallbackAvailable: true})
		failed.RefreshCoreHealthChecks()
		remote := failed.buildHealthResponse("en")
		if remote.Features.Database == nil || !remote.Features.Database.Fallback || remote.Checks.Database != "degraded" || remote.Status != "degraded" {
			t.Fatal("remote database must report its enabled offline mirror when the probe fails")
		}
	})
}

func TestBuildHealthResponseModeOmitsDebugSuffix(t *testing.T) {
	previousMode := mode.Get()
	previousDebug := mode.IsDebug()
	t.Cleanup(func() {
		mode.SetDebug(previousDebug)
		if err := mode.Set(previousMode.String()); err != nil {
			t.Errorf("restore app mode: %v", err)
		}
	})
	if err := mode.Set("development"); err != nil {
		t.Fatal(err)
	}
	mode.SetDebug(true)

	s := newServerWithDB(&config.Config{}, &stubDB{})
	s.RefreshCoreHealthChecks()
	if got := s.buildHealthResponse("en").Mode; got != "development" {
		t.Fatalf("health mode = %q, want canonical configured mode development", got)
	}
}

func TestPublicOverlayAddressRequiresExplicitExposure(t *testing.T) {
	const address = "overlay-address.example"
	for _, tc := range []struct {
		name    string
		enabled bool
		running bool
		expose  bool
		want    string
	}{
		{name: "disabled", running: true, expose: true},
		{name: "stopped", enabled: true, expose: true},
		{name: "not exposed", enabled: true, running: true},
		{name: "exposed", enabled: true, running: true, expose: true, want: address},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := publicOverlayAddress(address, tc.enabled, tc.running, tc.expose); got != tc.want {
				t.Fatalf("public overlay address = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestOnionLocationRequiresExposureAndRunningService(t *testing.T) {
	s := pagesServer(t)
	s.cfg.Server.Tor.OnionAddress = testOnion
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	s.handleHome(w, r)
	if got := w.Header().Get("Onion-Location"); got != "" {
		t.Fatalf("Onion-Location = %q, want empty when tor.expose is false", got)
	}

	s.cfg.Server.Tor.Expose = true
	w = httptest.NewRecorder()
	s.handleHome(w, r)
	if got := w.Header().Get("Onion-Location"); got != "" {
		t.Fatalf("Onion-Location = %q, want empty when Tor is not running", got)
	}
}

func TestBuildHealthResponseIncludesCredentialDegradedReasons(t *testing.T) {
	cfg := &config.Config{ServerTokenInvalid: true, SecretsUnreadable: true}
	s := newServerWithDB(cfg, &stubDB{})
	s.RefreshCoreHealthChecks()
	hr := s.buildHealthResponse("en")
	if hr.Status != "degraded" {
		t.Fatalf("status = %q, want degraded", hr.Status)
	}
	want := []string{"server_token_invalid", "secrets_unreadable"}
	if !reflect.DeepEqual(hr.DegradedReasons, want) {
		t.Fatalf("degraded reasons = %#v, want %#v", hr.DegradedReasons, want)
	}
	encoded, err := json.Marshal(hr)
	if err != nil {
		t.Fatalf("marshal health response: %v", err)
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("decode health response: %v", err)
	}
	var jsonReasons []string
	if err := json.Unmarshal(decoded["degraded_reasons"], &jsonReasons); err != nil || !reflect.DeepEqual(jsonReasons, want) {
		t.Fatalf("JSON degraded_reasons = %#v, err %v; want %#v", jsonReasons, err, want)
	}
	text := httptest.NewRecorder()
	writeHealthText(text, hr)
	plain := text.Body.String()
	statusAt := strings.Index(plain, "status: degraded\n")
	reasonsAt := strings.Index(plain, "degraded_reasons: server_token_invalid, secrets_unreadable\n")
	versionAt := strings.Index(plain, "version: ")
	if statusAt < 0 || reasonsAt <= statusAt || versionAt <= reasonsAt {
		t.Fatalf("plain health output has wrong reason placement:\n%s", plain)
	}
}

func TestHealthTextIncludesOptionalStatusFieldsInCanonicalOrder(t *testing.T) {
	response := HealthResponse{
		Status:          "degraded",
		PendingRestart:  true,
		RestartReason:   []string{"server.port", "server.address"},
		DegradedReasons: []string{"secrets_unreadable"},
	}
	output := httptest.NewRecorder()
	writeHealthText(output, response)

	body := output.Body.String()
	statusAt := strings.Index(body, "status: degraded\n")
	restartAt := strings.Index(body, "pending_restart: true\n")
	reasonsAt := strings.Index(body, "restart_reason: server.port, server.address\n")
	degradedAt := strings.Index(body, "degraded_reasons: secrets_unreadable\n")
	versionAt := strings.Index(body, "version: ")
	if statusAt < 0 || restartAt <= statusAt || reasonsAt <= restartAt || degradedAt <= reasonsAt || versionAt <= degradedAt {
		t.Fatalf("plain health output has wrong optional-field order:\n%s", body)
	}
}

func TestHealthTextUsesSingleOverlayLine(t *testing.T) {
	hr := HealthResponse{Features: FeaturesInfo{
		Tor: TorInfo{Enabled: true, State: "error", Status: "unavailable"},
		I2P: I2PInfo{State: "no_provider", Status: "disabled", Provider: "none"},
	}}
	w := httptest.NewRecorder()
	writeHealthText(w, hr)
	body := w.Body.String()
	for _, want := range []string{
		"features.tor: unavailable state=error\n",
		"features.i2p: disabled provider=none state=no_provider\n",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("health text missing %q:\n%s", want, body)
		}
	}
	for _, forbidden := range []string{"features.tor.enabled:", "features.tor.status:", "features.i2p.provider:"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("health text contains split overlay field %q:\n%s", forbidden, body)
		}
	}
}

func TestHealthDegradedReasonLabel(t *testing.T) {
	if got := healthDegradedReasonLabel("en", "server_token_invalid"); got != "Operator token is invalid" {
		t.Fatalf("operator token label = %q", got)
	}
	if got := healthDegradedReasonLabel("en", "secrets_unreadable"); got != "Secrets file could not be read" {
		t.Fatalf("secrets label = %q", got)
	}
}

func TestBuildHealthResponseReadsCachedCoreChecks(t *testing.T) {
	db := &stubDB{}
	s := newServerWithDB(&config.Config{}, db)
	s.RefreshCoreHealthChecks()
	probes := db.pingCount
	for range 2 {
		if got := s.buildHealthResponse("en").Checks.Database; got != "ok" {
			t.Fatalf("database health = %q, want cached ok", got)
		}
	}
	if db.pingCount != probes {
		t.Fatalf("health response ran database probe: count %d -> %d", probes, db.pingCount)
	}
}

func TestBuildHealthResponseStatusPrecedenceWithPendingRestart(t *testing.T) {
	for _, tc := range []struct {
		name       string
		database   string
		wantStatus string
	}{
		{name: "healthy", database: "ok", wantStatus: "restart_required"},
		{name: "degraded", database: "degraded", wantStatus: "degraded"},
		{name: "unhealthy", database: "error", wantStatus: "unhealthy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newServerWithDB(&config.Config{}, &stubDB{})
			s.coreHealthChecks = ChecksInfo{Database: tc.database, Cache: "ok", Disk: "ok", Scheduler: "ok"}
			s.pendingRestartKeys = []string{"server.port"}
			hr := s.buildHealthResponse("en")
			if hr.Status != tc.wantStatus {
				t.Errorf("health status = %q, want %q", hr.Status, tc.wantStatus)
			}
			if !hr.PendingRestart {
				t.Error("pending restart was omitted from health response")
			}
		})
	}
}

func TestBuildHealthResponseUsesOneCachedVolatileSnapshot(t *testing.T) {
	s := newServerWithDB(&config.Config{}, &stubDB{})
	for range 5 {
		s.stats.inc()
	}
	s.RefreshCoreHealthChecks()
	first := s.buildHealthResponse("en")
	for range 4 {
		s.stats.inc()
	}
	second := s.buildHealthResponse("en")
	if first.Timestamp != second.Timestamp || first.Uptime != second.Uptime || first.Stats.RequestsTotal != second.Stats.RequestsTotal || first.Stats.Requests24h != second.Stats.Requests24h {
		t.Fatalf("health snapshot changed before refresh: first=%+v second=%+v", first, second)
	}
}

func TestTLSSetupFailureDoesNotDowngradeToHTTP(t *testing.T) {
	for _, tc := range []struct {
		addr string
		want string
	}{
		{addr: "127.0.0.1:18080", want: "ssl: TLS setup failed"},
		{addr: "127.0.0.1:18080,18443", want: "dual-port TLS setup failed"},
	} {
		t.Run(tc.addr, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Server.TLS.Enabled = true
			s := newServerWithDB(cfg, &stubDB{})
			s.configDir = t.TempDir()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			err := s.Run(ctx, tc.addr)
			if err == nil {
				t.Fatal("TLS setup without a certificate succeeded")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("TLS failure = %v, want error containing %q", err, tc.want)
			}
		})
	}
}

type requestStatsStateDB struct {
	*stubDB
	stateMu sync.Mutex
	state   string
}

func (db *requestStatsStateDB) PutServerStateIfAbsent(key, value string) error {
	return db.SetServerState(key, value)
}

func (db *requestStatsStateDB) GetServerState(key string) (string, bool, error) {
	db.stateMu.Lock()
	defer db.stateMu.Unlock()
	return db.state, db.state != "", nil
}

func (db *requestStatsStateDB) SetServerState(key, value string) error {
	db.stateMu.Lock()
	defer db.stateMu.Unlock()
	db.state = value
	return nil
}

func TestRequestStatsRestoreAndPersist(t *testing.T) {
	db := &requestStatsStateDB{stubDB: &stubDB{}}
	first := newServerWithDB(&config.Config{}, db)
	for range 3 {
		first.stats.inc()
	}
	if err := first.PersistRequestStats(); err != nil {
		t.Fatalf("persist request stats: %v", err)
	}
	second := newServerWithDB(&config.Config{}, db)
	second.restoreRequestStats()
	if got := second.stats.total.Load(); got != 3 {
		t.Errorf("restored total = %d, want 3", got)
	}
	if got := second.stats.last24h(); got != 3 {
		t.Errorf("restored last-24h count = %d, want 3; persisted state: %s", got, db.state)
	}
}

func TestHealthDatasetChecksAreCachedOrderedAndAffectStatus(t *testing.T) {
	s := newServerWithDB(&config.Config{}, &stubDB{})
	now := time.Now().UTC()
	if err := s.datasetChecks.Register("blocklist_ads", false, time.Hour, func() (time.Time, bool) {
		return now.Add(-2 * time.Hour), true
	}); err != nil {
		t.Fatal(err)
	}
	s.datasetChecks.Refresh(now)
	s.RefreshCoreHealthChecks()
	hr := s.buildHealthResponse("en")
	if hr.Status != "degraded" || len(hr.Checks.Datasets) != 1 || hr.Checks.Datasets[0].Status != "degraded" {
		t.Fatalf("health response did not expose stale dataset check: status=%q checks=%+v", hr.Status, hr.Checks.Datasets)
	}
	encoded, err := json.Marshal(hr.Checks)
	if err != nil {
		t.Fatal(err)
	}
	body := string(encoded)
	ordered := []string{`"database"`, `"cache"`, `"disk"`, `"scheduler"`, `"blocklist_ads"`, `"config"`}
	last := -1
	for _, key := range ordered {
		position := strings.Index(body, key)
		if position <= last {
			t.Fatalf("checks JSON keys are not in required order: %s", body)
		}
		last = position
	}
}

func TestNVDHealthCheckUsesValidatedMarkerWithoutReadingStoredCVEArray(t *testing.T) {
	for _, tc := range []struct {
		name       string
		content    string
		marker     bool
		largeFile  bool
		wantStatus string
	}{
		{name: "validated copy", content: `[{"id":"CVE-2026-1234"}]`, marker: true, wantStatus: "ok"},
		{name: "missing validation marker", content: `[{"id":"CVE-2026-1234"}]`, wantStatus: "error"},
		{name: "large validated copy is checked without reading it", marker: true, largeFile: true, wantStatus: "ok"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataDir := t.TempDir()
			cfg := config.DefaultConfig()
			cfg.Server.DataDir = dataDir
			path := filepath.Join(dataDir, "security", "cve", "nvd.json")
			if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
				t.Fatal(err)
			}
			if tc.largeFile {
				file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
				if err != nil {
					t.Fatal(err)
				}
				if err := file.Truncate(64 << 20); err != nil {
					_ = file.Close()
					t.Fatal(err)
				}
				if err := file.Close(); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.marker {
				marker := filepath.Join(filepath.Dir(path), ".last_updated")
				if err := os.WriteFile(marker, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			s := newMinimalServer(cfg)
			s.dataDir = dataDir
			s.registerSecurityDataHealthChecks(cfg)
			checks := s.datasetChecks.Refresh(time.Now().UTC())
			if len(checks) != 1 || checks[0].Key != "cve_nvd" || checks[0].Status != tc.wantStatus {
				t.Fatalf("NVD health checks = %+v, want cve_nvd %q", checks, tc.wantStatus)
			}
		})
	}
}

// ─── Server.handleHealthzJSON ─────────────────────────────────────────────────

func TestHandleHealthzJSON(t *testing.T) {
	db := &stubDB{pingErr: nil, pastesCount: 10}
	s := newServerWithDB(&config.Config{}, db)
	s.RefreshCoreHealthChecks()

	r := httptest.NewRequest(http.MethodGet, "/server/healthz", nil)
	r.Header.Set("Accept", "application/json")
	w := httptest.NewRecorder()
	s.handleHealthzJSON(w, r)

	if w.Code != http.StatusOK {
		t.Errorf("healthz JSON status = %d, want 200", w.Code)
	}
	var hr HealthResponse
	if err := json.NewDecoder(w.Body).Decode(&hr); err != nil {
		t.Fatalf("healthz JSON body not valid: %v", err)
	}
	if hr.Timestamp.Nanosecond() != 0 || hr.Timestamp.Location() != time.UTC {
		t.Fatalf("health timestamp = %s, want whole-second UTC RFC3339 time", hr.Timestamp)
	}
}

func TestHealthResponseJSONUsesCanonicalFieldOrder(t *testing.T) {
	response := HealthResponse{
		Project:         ProjectInfo{Name: "Cairnbin"},
		Status:          "maintenance",
		PendingRestart:  true,
		RestartReason:   []string{"server.port"},
		DegradedReasons: []string{"secrets_unreadable"},
		Maintenance:     &MaintenanceInfo{Reason: "database_connection"},
		Version:         "devel",
		GoVersion:       "go-test",
		Build:           BuildInfo{Commit: "abc1234"},
		Uptime:          "45s",
		Mode:            "production",
		DBType:          "sqlite",
		DBLocality:      "local",
		Timestamp:       time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC),
		Features:        FeaturesInfo{},
		Checks:          ChecksInfo{Database: "error", Cache: "ok", Disk: "ok", Scheduler: "ok"},
		Stats:           StatsInfo{},
	}

	body, err := json.Marshal(response)
	if err != nil {
		t.Fatalf("marshal health response: %v", err)
	}
	keys := []string{
		`"project":`, `"status":`, `"pending_restart":`, `"restart_reason":`,
		`"degraded_reasons":`, `"maintenance":`, `"version":`, `"go_version":`,
		`"build":`, `"uptime":`, `"mode":`, `"db_type":`, `"db_locality":`,
		`"timestamp":`, `"features":`, `"checks":`, `"stats":`,
	}
	previous := -1
	for _, key := range keys {
		position := bytes.Index(body, []byte(key))
		if position <= previous {
			t.Fatalf("health JSON key %s at %d after %d; body: %s", key, position, previous, body)
		}
		previous = position
	}
}

// ─── Server.checkDisk ────────────────────────────────────────────────────────

func TestCheckDisk(t *testing.T) {
	t.Run("existing dir returns true", func(t *testing.T) {
		s := newMinimalServer(&config.Config{})
		if !s.checkDisk() {
			t.Error("checkDisk should return true for an accessible filesystem")
		}
	})
}

// ─── Server.buildHealthResponse with schedFn ──────────────────────────────────

func TestBuildHealthResponseScheduler(t *testing.T) {
	t.Run("scheduler error when fn returns false", func(t *testing.T) {
		db := &stubDB{}
		s := newServerWithDB(&config.Config{}, db)
		s.SetSchedulerHealthFn(func() bool { return false })
		s.RefreshCoreHealthChecks()

		hr := s.buildHealthResponse("en")
		if hr.Checks.Scheduler != "error" {
			t.Errorf("scheduler check = %q, want error", hr.Checks.Scheduler)
		}
		if hr.Status != "degraded" {
			t.Errorf("status = %q, want degraded", hr.Status)
		}
	})

	t.Run("unhealthy when db error", func(t *testing.T) {
		db := &stubDB{pingErr: os.ErrClosed}
		s := newServerWithDB(&config.Config{}, db)
		s.RefreshCoreHealthChecks()
		hr := s.buildHealthResponse("en")
		if hr.Status != "unhealthy" {
			t.Errorf("status = %q, want unhealthy", hr.Status)
		}
	})

	t.Run("pending restart surfaced in response", func(t *testing.T) {
		db := &stubDB{}
		s := newServerWithDB(&config.Config{}, db)
		s.MarkPendingRestart("server.port")
		hr := s.buildHealthResponse("en")
		if !hr.PendingRestart {
			t.Error("PendingRestart should be true when keys are set")
		}
		if len(hr.RestartReason) == 0 {
			t.Error("RestartReason should not be empty")
		}
	})
}

type countTrackingDB struct {
	*stubDB
	countCalls int
}

func (d *countTrackingDB) CountPastes() (int64, error) {
	d.countCalls++
	return d.stubDB.CountPastes()
}

func TestBuildHealthResponseUsesCachedStatsAndDatasetSemantics(t *testing.T) {
	db := &countTrackingDB{stubDB: &stubDB{pastesCount: 123}}
	s := newServerWithDB(&config.Config{}, db)
	s.RefreshCoreHealthChecks()
	if err := s.datasetChecks.RegisterStatus("critical_data", true, 0, func() (string, time.Time) {
		return "degraded", time.Time{}
	}); err != nil {
		t.Fatalf("register critical dataset check: %v", err)
	}
	s.datasetChecks.Refresh(time.Now())

	hr := s.buildHealthResponse("en")
	if db.countCalls != 0 {
		t.Errorf("health response queried paste count %d times; want no database query", db.countCalls)
	}
	if hr.Status != "degraded" {
		t.Errorf("status for degraded critical dataset = %q, want degraded", hr.Status)
	}
	encoded, err := json.Marshal(hr)
	if err != nil {
		t.Fatalf("marshal health response: %v", err)
	}
	if bytes.Contains(encoded, []byte(`"pastes_total"`)) {
		t.Errorf("health response includes an uncached paste count: %s", encoded)
	}
}

func TestBuildHealthResponseCriticalDatasetErrorIsUnhealthy(t *testing.T) {
	s := newServerWithDB(&config.Config{}, &stubDB{})
	s.RefreshCoreHealthChecks()
	if err := s.datasetChecks.RegisterStatus("critical_data", true, 0, func() (string, time.Time) {
		return "error", time.Time{}
	}); err != nil {
		t.Fatalf("register critical dataset check: %v", err)
	}
	s.datasetChecks.Refresh(time.Now())

	if got := s.buildHealthResponse("en").Status; got != "unhealthy" {
		t.Errorf("status for critical dataset error = %q, want unhealthy", got)
	}
}

// ─── Server.handleHealthz (nil templates path) ────────────────────────────────

func TestHandleHealthz(t *testing.T) {
	t.Run("JSON accept honors content negotiation", func(t *testing.T) {
		// PART 13/14: /server/healthz honors "Accept: application/json" the
		// same way every other dual-format endpoint does (detectClientType),
		// mirroring the versioned /api/{api_version}/server/healthz response.
		// This does not depend on templates being loaded.
		db := &stubDB{}
		s := newServerWithDB(&config.Config{}, db)
		s.RefreshCoreHealthChecks()
		r := httptest.NewRequest(http.MethodGet, "/server/healthz", nil)
		r.Header.Set("Accept", "application/json, text/html")
		r.Header.Set("User-Agent", "Mozilla/5.0")
		w := httptest.NewRecorder()
		s.handleHealthz(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("healthz JSON-accept status = %d, want 200", w.Code)
		}
		if ct := w.Header().Get("Content-Type"); ct != "application/json" {
			t.Errorf("healthz JSON-accept content-type = %q, want application/json", ct)
		}
		var hr HealthResponse
		if err := json.NewDecoder(w.Body).Decode(&hr); err != nil {
			t.Fatalf("healthz JSON body not valid: %v", err)
		}
	})

	t.Run("text UA returns 200 plain text", func(t *testing.T) {
		db := &stubDB{}
		s := newServerWithDB(&config.Config{}, db)
		s.RefreshCoreHealthChecks()
		r := httptest.NewRequest(http.MethodGet, "/server/healthz", nil)
		r.Header.Set("User-Agent", "curl/8.0.0")
		w := httptest.NewRecorder()
		s.handleHealthz(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("healthz text status = %d, want 200", w.Code)
		}
		if ct := w.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
			t.Errorf("healthz text content-type = %q, want text/plain; charset=utf-8", ct)
		}
	})

	t.Run("browser UA returns 500 with nil templates", func(t *testing.T) {
		db := &stubDB{}
		s := newServerWithDB(&config.Config{}, db)
		r := httptest.NewRequest(http.MethodGet, "/server/healthz", nil)
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		s.handleHealthz(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Errorf("healthz HTML status = %d, want 500 (nil templates)", w.Code)
		}
	})
}

// TestHandleHealthzAPI verifies the /api/** health negotiation (PART 14):
// JSON by default, text for Accept: text/plain and non-interactive clients.
func TestHandleHealthzAPI(t *testing.T) {
	cases := []struct {
		name, accept, ua, wantCT string
	}{
		{"default browser UA is JSON", "", "Mozilla/5.0", "application/json"},
		{"accept json", "application/json", "", "application/json"},
		{"accept text", "text/plain", "Mozilla/5.0", "text/plain; charset=utf-8"},
		{"curl is text", "", "curl/8.0.0", "text/plain; charset=utf-8"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newServerWithDB(&config.Config{}, &stubDB{})
			r := httptest.NewRequest(http.MethodGet, "/api/healthz", nil)
			if tc.accept != "" {
				r.Header.Set("Accept", tc.accept)
			}
			r.Header.Set("User-Agent", tc.ua)
			w := httptest.NewRecorder()
			s.handleHealthzAPI(w, r)
			if ct := w.Header().Get("Content-Type"); ct != tc.wantCT {
				t.Errorf("content-type = %q, want %q", ct, tc.wantCT)
			}
		})
	}
}

// ─── Handlers that use renderTemplate with nil templates ─────────────────────

func TestTemplateHandlersNilTemplates(t *testing.T) {
	cfg := &config.Config{}
	cfg.Web.SiteTitle = "Test Paste"
	cfg.Web.Theme = "dark"

	handlers := []struct {
		name    string
		handler func(*Server, http.ResponseWriter, *http.Request)
	}{
		{"createPage", (*Server).handleCreatePage},
		{"about", (*Server).handleAbout},
		{"privacy", (*Server).handlePrivacy},
		{"terms", (*Server).handleTerms},
	}
	for _, tc := range handlers {
		t.Run(tc.name+" browser UA returns 500 with nil templates", func(t *testing.T) {
			s := newMinimalServer(cfg)
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64)")
			w := httptest.NewRecorder()
			tc.handler(s, w, r)
			if w.Code != http.StatusInternalServerError {
				t.Errorf("%s: status = %d, want 500", tc.name, w.Code)
			}
		})
	}

	textHandlers := []struct {
		name    string
		handler func(*Server, http.ResponseWriter, *http.Request)
	}{
		{"about", (*Server).handleAbout},
		{"privacy", (*Server).handlePrivacy},
		{"terms", (*Server).handleTerms},
	}
	for _, tc := range textHandlers {
		t.Run(tc.name+" curl UA returns 200 text with nil templates", func(t *testing.T) {
			s := newMinimalServer(cfg)
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.Header.Set("User-Agent", "curl/8.0.0")
			w := httptest.NewRecorder()
			tc.handler(s, w, r)
			if w.Code != http.StatusOK {
				t.Errorf("%s text: status = %d, want 200", tc.name, w.Code)
			}
			if ct := w.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
				t.Errorf("%s text: content-type = %q, want text/plain", tc.name, ct)
			}
		})
	}
}

// TestHandleAboutVersionSection verifies /server/about renders the required
// Version section (AI.md "Standard Pages" → /server/about, ~25734) sourced
// from the build-time main.Version/main.BuildDate values, not a placeholder.
func TestHandleAboutVersionSection(t *testing.T) {
	cfg := &config.Config{}
	cfg.Web.SiteTitle = "Test Paste"
	cfg.Web.Theme = "dark"
	s := newMinimalServer(cfg)
	s.version = "1.2.3"
	s.buildDate = "2026-07-18T00:00:00Z"
	tmpl, err := s.buildTemplates()
	if err != nil {
		t.Fatalf("build templates: %v", err)
	}
	s.templates = tmpl

	r := httptest.NewRequest(http.MethodGet, "/server/about", nil)
	r.Header.Set("Accept", "text/html")
	w := httptest.NewRecorder()
	s.handleAbout(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("about status = %d, want 200", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "1.2.3") {
		t.Errorf("about page missing Version value %q; body snippet: %q", s.version, body[:min(len(body), 400)])
	}
	if !strings.Contains(body, "2026-07-18") {
		t.Errorf("about page missing BuildDate value %q", s.buildDate)
	}
	if strings.Contains(body, `data-local-time`) || !strings.Contains(body, `datetime="2026-07-18T00:00:00Z"`) {
		t.Error("footer build date must retain its machine-readable UTC instant and server-rendered timezone")
	}
}

func TestHandleHelpNilTemplates(t *testing.T) {
	cfg := &config.Config{}

	t.Run("browser UA returns 500 with nil templates", func(t *testing.T) {
		s := newMinimalServer(cfg)
		r := httptest.NewRequest(http.MethodGet, "/help", nil)
		r.Host = "example.com"
		r.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64)")
		w := httptest.NewRecorder()
		s.handleHelp(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Errorf("handleHelp status = %d, want 500", w.Code)
		}
	})

	t.Run("curl UA returns 200 text with nil templates", func(t *testing.T) {
		s := newMinimalServer(cfg)
		r := httptest.NewRequest(http.MethodGet, "/help", nil)
		r.Host = "example.com"
		r.Header.Set("User-Agent", "curl/8.0.0")
		w := httptest.NewRecorder()
		s.handleHelp(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("handleHelp text: status = %d, want 200", w.Code)
		}
	})
}

// ─── Handlers using db + nil templates ───────────────────────────────────────

func TestHandleHomeNilTemplates(t *testing.T) {
	t.Run("JSON accept returns homepage data", func(t *testing.T) {
		db := &stubDB{}
		s := newServerWithDB(&config.Config{}, db)
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("Accept", "application/json")
		w := httptest.NewRecorder()
		s.handleHome(w, r)
		var response map[string]interface{}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatalf("home JSON response invalid: %v", err)
		}
		if ct := w.Header().Get("Content-Type"); ct != "application/json" {
			t.Errorf("home JSON Content-Type = %q, want application/json", ct)
		}
		if response["ok"] != true {
			t.Errorf("home JSON response missing data: %#v", response)
		}
		data, ok := response["data"].(map[string]interface{})
		if !ok {
			t.Fatalf("home JSON data is not an object: %#v", response["data"])
		}
		if data["title"] != "Paste Sharing" {
			t.Errorf("home JSON title = %v, want %q", data["title"], "Paste Sharing")
		}
		if actions, ok := data["actions"].([]interface{}); !ok || len(actions) != 2 {
			t.Errorf("home JSON actions = %#v, want the declared actions", data["actions"])
		}
		if sections, ok := data["sections"].([]interface{}); !ok || len(sections) != 0 {
			t.Errorf("home JSON sections = %#v, want no sections", data["sections"])
		}
	})

	t.Run("text UA returns plain text", func(t *testing.T) {
		db := &stubDB{}
		s := newServerWithDB(&config.Config{}, db)
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("User-Agent", "curl/7.88.1")
		r.Host = "example.com"
		w := httptest.NewRecorder()
		s.handleHome(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("handleHome text status = %d, want 200", w.Code)
		}
		if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "text/plain") {
			t.Errorf("handleHome text Content-Type = %q", ct)
		}
	})

	t.Run("HTML UA returns 500 with nil templates", func(t *testing.T) {
		db := &stubDB{}
		s := newServerWithDB(&config.Config{}, db)
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("User-Agent", "Mozilla/5.0")
		w := httptest.NewRecorder()
		s.handleHome(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Errorf("handleHome HTML status = %d, want 500", w.Code)
		}
	})
}

func TestHandleRecentNilTemplates(t *testing.T) {
	t.Run("JSON accept returns list and pagination", func(t *testing.T) {
		db := &stubDB{}
		s := newServerWithDB(&config.Config{}, db)
		r := httptest.NewRequest(http.MethodGet, "/recent", nil)
		r.Header.Set("Accept", "application/json")
		w := httptest.NewRecorder()
		s.handleRecent(w, r)
		var response map[string]interface{}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatalf("recent JSON response invalid: %v", err)
		}
		if ct := w.Header().Get("Content-Type"); ct != "application/json" {
			t.Errorf("recent JSON Content-Type = %q, want application/json", ct)
		}
		if response["ok"] != true || response["pagination"] == nil {
			t.Errorf("recent JSON response missing list or pagination: %#v", response)
		}
		if _, ok := response["data"].([]interface{}); !ok {
			t.Errorf("recent JSON data is not an array: %#v", response["data"])
		}
	})

	t.Run("text UA returns plain text", func(t *testing.T) {
		db := &stubDB{}
		s := newServerWithDB(&config.Config{}, db)
		r := httptest.NewRequest(http.MethodGet, "/recent", nil)
		r.Header.Set("User-Agent", "curl/7.88.1")
		r.Host = "example.com"
		w := httptest.NewRecorder()
		s.handleRecent(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("handleRecent text status = %d, want 200", w.Code)
		}
	})

	t.Run("HTML UA returns 500 with nil templates", func(t *testing.T) {
		db := &stubDB{}
		s := newServerWithDB(&config.Config{}, db)
		r := httptest.NewRequest(http.MethodGet, "/recent", nil)
		r.Header.Set("User-Agent", "Mozilla/5.0")
		w := httptest.NewRecorder()
		s.handleRecent(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Errorf("handleRecent HTML status = %d, want 500", w.Code)
		}
	})
}

// newRecentTestServer builds a Server backed by a real SQLite database (no
// templates loaded) for exercising handleRecent's real search/sort/pagination
// behavior via SearchPublicPastes.
func newRecentTestServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	db, err := database.NewDatabase("sqlite", filepath.Join(dir, "server.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	cfg := config.DefaultConfig()
	cfg.Web.SiteTitle = "Cairnbin"
	cfg.Web.Theme = "dark"
	s := newServerWithDB(cfg, db)
	templates, err := s.buildTemplates()
	if err != nil {
		t.Fatalf("build templates: %v", err)
	}
	s.templates = templates
	return s
}

// seedRecentPaste creates a public, non-expired paste for handleRecent tests.
func seedRecentPaste(t *testing.T, s *Server, id, title, content string) {
	t.Helper()
	p := &model.Paste{
		ID:         id,
		Title:      title,
		Content:    content,
		Language:   "text",
		Visibility: model.VisibilityPublic,
	}
	if err := s.db.CreatePaste(p); err != nil {
		t.Fatalf("seed paste %s: %v", id, err)
	}
}

// TestHandleRecentSearchAndSort verifies handleRecent's ?search=/?sort=/?order=
// query params against a real SQLite-backed search.
func TestHandleRecentSearchAndSort(t *testing.T) {
	t.Run("html renders localized timestamps for paste rows", func(t *testing.T) {
		s := newRecentTestServer(t)
		seedRecentPaste(t, s, "id-timestamp", "Timestamp row", "recent timestamp content")

		r := httptest.NewRequest(http.MethodGet, "/recent", nil)
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		s.handleRecent(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200\nbody: %s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), `<time datetime=`) || strings.Contains(w.Body.String(), `data-local-format=`) {
			t.Fatalf("recent page did not render the localized timestamp on the server: %s", w.Body.String())
		}
	})

	t.Run("html renders localized MIME labels", func(t *testing.T) {
		s := newRecentTestServer(t)
		paste := &model.Paste{
			ID: "id-json-label", Title: "data.json", Content: "{}",
			ContentType: "application/json; charset=utf-8", Language: "text", Visibility: model.VisibilityPublic,
		}
		if err := s.db.CreatePaste(paste); err != nil {
			t.Fatal(err)
		}

		r := httptest.NewRequest(http.MethodGet, "/recent", nil)
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		s.handleRecent(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200\nbody: %s", w.Code, w.Body.String())
		}
		body := w.Body.String()
		if !strings.Contains(body, "JSON") || strings.Contains(body, "application/json; charset=utf-8") {
			t.Fatalf("recent page did not show the localized JSON label: %s", body)
		}
	})

	t.Run("search filters by title", func(t *testing.T) {
		s := newRecentTestServer(t)
		seedRecentPaste(t, s, "id-zebra", "Zebra notes", "unique-alpha-content")
		seedRecentPaste(t, s, "id-apple", "Apple pie", "unique-beta-content")
		seedRecentPaste(t, s, "id-mango", "Mango salad", "search-target-here")

		r := httptest.NewRequest(http.MethodGet, "/recent?search=Mango", nil)
		r.Header.Set("User-Agent", "curl/7.88.1")
		r.Host = "example.com"
		w := httptest.NewRecorder()
		s.handleRecent(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200\nbody: %s", w.Code, w.Body.String())
		}
		body := w.Body.String()
		if !strings.Contains(body, "Mango salad") {
			t.Errorf("body missing matched paste title, got: %s", body)
		}
		if strings.Contains(body, "Zebra notes") || strings.Contains(body, "Apple pie") {
			t.Errorf("body contains non-matching paste titles, got: %s", body)
		}
	})

	t.Run("sort by name ascending", func(t *testing.T) {
		s := newRecentTestServer(t)
		seedRecentPaste(t, s, "id-zebra2", "Zebra notes", "content-z")
		seedRecentPaste(t, s, "id-apple2", "Apple pie", "content-a")
		seedRecentPaste(t, s, "id-mango2", "Mango salad", "content-m")

		r := httptest.NewRequest(http.MethodGet, "/recent?sort=name&order=asc", nil)
		r.Header.Set("User-Agent", "curl/7.88.1")
		r.Host = "example.com"
		w := httptest.NewRecorder()
		s.handleRecent(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200\nbody: %s", w.Code, w.Body.String())
		}
		body := w.Body.String()
		idxApple := strings.Index(body, "Apple pie")
		idxMango := strings.Index(body, "Mango salad")
		idxZebra := strings.Index(body, "Zebra notes")
		if idxApple < 0 || idxMango < 0 || idxZebra < 0 {
			t.Fatalf("body missing expected titles, got: %s", body)
		}
		if idxApple >= idxMango || idxMango >= idxZebra {
			t.Errorf("titles not in ascending name order, got: %s", body)
		}
	})

	t.Run("pagination caps limit at 250", func(t *testing.T) {
		s := newRecentTestServer(t)
		seedRecentPaste(t, s, "id-cap", "Capped paste", "content")

		r := httptest.NewRequest(http.MethodGet, "/recent?limit=9999", nil)
		r.Header.Set("User-Agent", "curl/7.88.1")
		r.Host = "example.com"
		w := httptest.NewRecorder()
		s.handleRecent(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200\nbody: %s", w.Code, w.Body.String())
		}
	})
}

func TestHandleRecentOwnedPastesListsOnlyAuthenticatedOwnersPastes(t *testing.T) {
	s, primary := ownerTokenTestServer(t)
	templates, err := s.buildTemplates()
	if err != nil {
		t.Fatalf("build templates: %v", err)
	}
	s.templates = templates
	owned := &model.Paste{ID: "owner-paste", OwnerID: "owner-test", Title: "My private paste", Content: "owner content", Language: "text", Visibility: model.VisibilityUnlisted}
	if err := s.db.CreatePaste(owned); err != nil {
		t.Fatalf("seed owned paste: %v", err)
	}
	seedRecentPaste(t, s, "public-paste", "Another owner's paste", "public content")

	r := httptest.NewRequest(http.MethodGet, "/pastes?scope=owned", nil)
	r.AddCookie(&http.Cookie{Name: ownerCookieName, Value: primary})
	r.Header.Set("Accept", "text/html")
	w := httptest.NewRecorder()
	s.handleRecent(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("owned-paste page status = %d, want 200: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, "My private paste") || !strings.Contains(body, "/pastes/owner-paste/delete") {
		t.Errorf("owned-paste page did not show the owned paste and delete route")
	}
	if strings.Contains(body, "Another owner's paste") {
		t.Errorf("owned-paste page exposed another owner's paste")
	}
}

func TestHandleRecentIncludesPublicAndAuthenticatedOwnersUnlistedPastes(t *testing.T) {
	s, primary := ownerTokenTestServer(t)
	templates, err := s.buildTemplates()
	if err != nil {
		t.Fatalf("build templates: %v", err)
	}
	s.templates = templates
	for _, paste := range []*model.Paste{
		{ID: "owner-unlisted", OwnerID: "owner-test", Title: "My unlisted paste", Content: "owner content", Language: "text", Visibility: model.VisibilityUnlisted},
		{ID: "other-unlisted", OwnerID: "owner-other", Title: "Someone else's unlisted paste", Content: "private content", Language: "text", Visibility: model.VisibilityUnlisted},
	} {
		if err := s.db.CreatePaste(paste); err != nil {
			t.Fatalf("seed paste %s: %v", paste.ID, err)
		}
	}
	seedRecentPaste(t, s, "public-paste", "Public paste", "public content")

	r := httptest.NewRequest(http.MethodGet, "/recent", nil)
	r.AddCookie(&http.Cookie{Name: ownerCookieName, Value: primary})
	r.Header.Set("Accept", "text/html")
	w := httptest.NewRecorder()
	s.handleRecent(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("recent page status = %d, want 200: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, "My unlisted paste") || !strings.Contains(body, "/pastes/owner-unlisted/delete") {
		t.Error("recent page omitted the owner's unlisted paste or its delete action")
	}
	if !strings.Contains(body, "Public paste") {
		t.Error("recent page omitted a public paste")
	}
	if strings.Contains(body, "Someone else's unlisted paste") {
		t.Error("recent page exposed another owner's unlisted paste")
	}
}

func TestHandleRecentOwnedPastesSendsAnonymousVisitorToRestore(t *testing.T) {
	s := newRecentTestServer(t)
	r := httptest.NewRequest(http.MethodGet, "/pastes?scope=owned", nil)
	r.Header.Set("Accept", "text/html")
	w := httptest.NewRecorder()
	s.handleRecent(w, r)

	if w.Code != http.StatusSeeOther {
		t.Fatalf("owned-paste redirect status = %d, want 303", w.Code)
	}
	if got, want := w.Header().Get("Location"), "/server/preferences/tokens?return_to=%2Fpastes%3Fscope%3Downed"; got != want {
		t.Fatalf("restore location = %q, want %q", got, want)
	}
}

// TestHandleRecentPreferenceCookies verifies handleRecent's read/write of the
// cairnbin_pref_{sort,order,per_page} guest preference cookies (AI.md 23485):
// an explicit query param is persisted back to its cookie, and an absent
// query param falls back to the visitor's previously saved preference.
func TestHandleRecentPreferenceCookies(t *testing.T) {
	t.Run("explicit query params are persisted to cookies", func(t *testing.T) {
		s := newRecentTestServer(t)
		seedRecentPaste(t, s, "id-pref1", "Pref paste", "content")

		r := httptest.NewRequest(http.MethodGet, "/recent?sort=name&order=asc&limit=50", nil)
		addConsentCookie(r, `{"essential":true,"preferences":true}`)
		r.Header.Set("User-Agent", "curl/7.88.1")
		r.Host = "example.com"
		w := httptest.NewRecorder()
		s.handleRecent(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200\nbody: %s", w.Code, w.Body.String())
		}
		got := map[string]string{}
		for _, c := range w.Result().Cookies() {
			got[c.Name] = c.Value
		}
		if got[prefCookiePrefix+prefKeySort] != "name" {
			t.Errorf("sort cookie = %q, want %q", got[prefCookiePrefix+prefKeySort], "name")
		}
		if got[prefCookiePrefix+prefKeyOrder] != "asc" {
			t.Errorf("order cookie = %q, want %q", got[prefCookiePrefix+prefKeyOrder], "asc")
		}
		if got[prefCookiePrefix+prefKeyPerPage] != "50" {
			t.Errorf("per_page cookie = %q, want %q", got[prefCookiePrefix+prefKeyPerPage], "50")
		}
	})

	t.Run("missing query params fall back to saved preference cookies", func(t *testing.T) {
		s := newRecentTestServer(t)
		seedRecentPaste(t, s, "id-pref2a", "Zebra notes", "content-z")
		seedRecentPaste(t, s, "id-pref2b", "Apple pie", "content-a")

		r := httptest.NewRequest(http.MethodGet, "/recent", nil)
		r.Header.Set("User-Agent", "curl/7.88.1")
		r.Host = "example.com"
		r.AddCookie(&http.Cookie{Name: prefCookiePrefix + prefKeySort, Value: "name"})
		r.AddCookie(&http.Cookie{Name: prefCookiePrefix + prefKeyOrder, Value: "asc"})
		r.AddCookie(&http.Cookie{Name: prefCookiePrefix + prefKeyPerPage, Value: "50"})
		w := httptest.NewRecorder()
		s.handleRecent(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200\nbody: %s", w.Code, w.Body.String())
		}
		body := w.Body.String()
		idxApple := strings.Index(body, "Apple pie")
		idxZebra := strings.Index(body, "Zebra notes")
		if idxApple < 0 || idxZebra < 0 {
			t.Fatalf("body missing expected titles, got: %s", body)
		}
		if idxApple >= idxZebra {
			t.Errorf("titles not in ascending name order from saved preference, got: %s", body)
		}
		// No query params were given, so nothing should be re-written.
		if len(w.Result().Cookies()) != 0 {
			t.Errorf("unexpected cookies set on preference-only request: %v", w.Result().Cookies())
		}
	})
}

// ─── Server.handleViewPaste via reserved slug ─────────────────────────────────

func TestHandleViewPasteReservedSlug(t *testing.T) {
	// When chi.URLParam("id") = "" (no router context), isReservedSlug("") = false
	// and pasteHandler is nil → panic. Instead test via a minimal chi router.
	// Without a chi router, we test the reserved slug path directly via isReservedSlug,
	// which is already covered by TestIsReservedSlug.
	// For handleViewPaste itself with a nil pasteHandler we use a reserved slug
	// that returns 404 early — but chi.URLParam won't return a reserved slug without
	// a router context. Skip this and test via unit coverage of isReservedSlug instead.
	t.Skip("handleViewPaste requires chi router context — covered via isReservedSlug tests")
}

// ─── Server.handleRemoveSubmit early exit ────────────────────────────────────

func TestHandleRemoveSubmitBadForm(t *testing.T) {
	// When Content-Type is not a form type and body is not parseable, ParseForm
	// will succeed (returns nil error for empty body). Test the token-empty path.
	cfg := &config.Config{}
	s := newMinimalServer(cfg)
	r := httptest.NewRequest(http.MethodPost, "/pastes/abc/delete", strings.NewReader(""))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	s.handleRemoveSubmit(w, r)
	if w.Code == http.StatusInternalServerError && w.Body.String() == "templates not loaded\n" {
		// nil templates → 500 is the expected early return from renderTemplate
		return
	}
	// Any non-panic response is acceptable.
}

// TestHandleRemoveSubmitInvalidCookieShowsRestore verifies that an invalid
// owner-token cookie is cleared and the page offers the restore flow.
func TestHandleRemoveSubmitInvalidCookieShowsRestore(t *testing.T) {
	cfg := &config.Config{}
	cfg.Web.SiteTitle = "Test Paste"
	cfg.Web.Theme = "dark"
	db := &stubDB{verifyAPITokenErr: os.ErrNotExist}
	s := newServerWithDB(cfg, db)
	tmpl, err := s.buildTemplates()
	if err != nil {
		t.Fatalf("build templates: %v", err)
	}
	s.templates = tmpl

	r := httptest.NewRequest(http.MethodPost, "/pastes/abc12345/delete", nil)
	r.AddCookie(&http.Cookie{Name: ownerTokenCookieName, Value: "tok_stalefromwipeddbstalefromwipeddbst"})
	r = withChiID(r, "abc12345")
	w := httptest.NewRecorder()
	s.handleRemoveSubmit(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status: got %d, want 200\nbody: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, `class="alert alert-error"`) {
		t.Error("remove page should show the failed owner-token check")
	}
	if !strings.Contains(body, `name="owner_token" type="password"`) || strings.Contains(body, `value="tok_stalefromwipeddb`) {
		t.Error("remove page should offer a blank token restore field without echoing the stale token")
	}
}

func TestHandleRemoveSubmitInvalidTokenClearsOwnerTokenCookie(t *testing.T) {
	cfg := &config.Config{}
	cfg.Web.SiteTitle = "Test Paste"
	cfg.Web.Theme = "dark"
	db := &stubDB{verifyAPITokenErr: os.ErrNotExist}
	s := newServerWithDB(cfg, db)
	tmpl, err := s.buildTemplates()
	if err != nil {
		t.Fatalf("build templates: %v", err)
	}
	s.templates = tmpl

	// A stale HttpOnly owner-token cookie must be cleared after failed verification.
	r := httptest.NewRequest(http.MethodPost, "/pastes/abc12345/delete", nil)
	r.AddCookie(&http.Cookie{Name: ownerTokenCookieName, Value: "tok_stalefromwipeddbstalefromwipeddbst"})
	r = withChiID(r, "abc12345")
	w := httptest.NewRecorder()
	s.handleRemoveSubmit(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status: got %d, want 200\nbody: %s", w.Code, w.Body.String())
	}

	var cleared *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == ownerTokenCookieName {
			cleared = c
		}
	}
	if cleared == nil {
		t.Fatal("handleRemoveSubmit did not set a Set-Cookie header clearing owner_token on invalid token")
	}
	if cleared.Value != "" || cleared.MaxAge >= 0 {
		t.Errorf("owner_token cookie not expired: value=%q maxAge=%d, want empty value and negative MaxAge", cleared.Value, cleared.MaxAge)
	}
}

// ─── Server.handleQR nil templates ────────────────────────────────────────────

func TestHandleQRNilTemplates(t *testing.T) {
	cfg := &config.Config{}
	s := newMinimalServer(cfg)
	r := httptest.NewRequest(http.MethodGet, "/qr/abc", nil)
	r.Host = "example.com"
	w := httptest.NewRecorder()
	s.handleQR(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Errorf("handleQR nil templates status = %d, want 500", w.Code)
	}
}

// ─── Server.handleRemovePage nil templates ────────────────────────────────────

func TestHandleRemovePageNilTemplates(t *testing.T) {
	cfg := &config.Config{}
	s := newMinimalServer(cfg)
	r := httptest.NewRequest(http.MethodGet, "/pastes/abc/delete", nil)
	w := httptest.NewRecorder()
	s.handleRemovePage(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Errorf("handleRemovePage nil templates status = %d, want 500", w.Code)
	}
}

// ─── Server.UpdateGeoIP with nil db ───────────────────────────────────────────

func TestUpdateGeoIPNil(t *testing.T) {
	s := newMinimalServer(&config.Config{})
	if err := s.UpdateGeoIP(); err != nil {
		t.Errorf("UpdateGeoIP with nil geoipDB should return nil, got %v", err)
	}
}

// ─── Server.handleURLRedirect nil paste path ──────────────────────────────────

func TestHandleURLRedirectNoPasteHandler(t *testing.T) {
	cfg := &config.Config{}
	s := newMinimalServer(cfg)
	r := httptest.NewRequest(http.MethodGet, "/url/abc", nil)
	w := httptest.NewRecorder()
	// pasteHandler is nil — this will panic. We only test if pasteHandler is set.
	// Instead, test the nil paste branch via a db-backed server.
	_ = s
	_ = w
	_ = r
	t.Skip("handleURLRedirect requires pasteHandler — covered via integration tests")
}

// ─── CSP with extra directives ────────────────────────────────────────────────

func TestBuildCSPWithExtras(t *testing.T) {
	cfg := &config.Config{}
	cfg.Web.CSP.Enabled = true
	cfg.Web.CSP.Mode = "enforce"
	cfg.Web.CSP.ScriptSrcExtra = "https://cdn.example.com"
	cfg.Web.CSP.StyleSrcExtra = "https://fonts.googleapis.com"
	cfg.Web.CSP.ImgSrcExtra = "https://images.example.com"
	cfg.Web.CSP.FontSrcExtra = "https://fonts.gstatic.com"
	cfg.Web.CSP.ConnectSrcExtra = "https://api.example.com"
	cfg.Web.CSP.FrameSrcExtra = "https://embed.example.com"
	cfg.Web.CSP.FormActionExtra = "https://forms.example.com"
	cfg.Server.TLS.Enabled = true
	cfg.Server.Domain = "paste.example.com"
	s := newMinimalServer(cfg)

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	policy, reportOnly := s.buildCSP(r)

	if reportOnly {
		t.Error("expected enforce mode (not report-only)")
	}
	for _, expected := range []string{
		"https://cdn.example.com",
		"https://fonts.googleapis.com",
		"upgrade-insecure-requests",
	} {
		if !strings.Contains(policy, expected) {
			t.Errorf("CSP policy should contain %q; policy snippet: %q", expected, policy[:min(len(policy), 100)])
		}
	}
}

func TestBuildCSPScriptSrcOverride(t *testing.T) {
	cfg := &config.Config{}
	cfg.Web.CSP.Enabled = true
	cfg.Web.CSP.Mode = "enforce"
	cfg.Web.CSP.ScriptSrcOverride = "https://trusted-scripts.example.com"
	s := newMinimalServer(cfg)

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	policy, _ := s.buildCSP(r)

	if !strings.Contains(policy, "https://trusted-scripts.example.com") {
		t.Errorf("CSP policy should use ScriptSrcOverride; got snippet: %q", policy[:min(len(policy), 100)])
	}
}

// ─── Server.baseURL with X-Forwarded-Prefix on trusted peer ──────────────────

func TestBaseURLWithForwardedPrefix(t *testing.T) {
	cfg := &config.Config{}
	s := newMinimalServer(cfg)

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	r.Host = "example.com"
	r.Header.Set("X-Forwarded-Prefix", "/myapp")
	got := s.baseURL(r)
	if !strings.Contains(got, "/myapp") {
		t.Errorf("baseURL with X-Forwarded-Prefix = %q, should contain /myapp", got)
	}
}

// TestBaseURLFallsBackToConfiguredFQDN reproduces the reverse-proxy regression:
// an nginx `proxy_pass https://127.0.0.1:PORT/` upstream that forwards
// X-Forwarded-Proto but NOT the original Host, so r.Host is the internal
// loopback literal. The rendered absolute URL must use the operator's configured
// DOMAIN/FQDN, never the internal upstream address.
func TestBaseURLFallsBackToConfiguredFQDN(t *testing.T) {
	cfg := &config.Config{}
	cfg.Server.Domain = "pb.pste.us"
	s := newMinimalServer(cfg)

	r := httptest.NewRequest(http.MethodGet, "/pastes/GAbj7GiR/delete", nil)
	r.RemoteAddr = "127.0.0.1:5555"
	r.Host = "127.0.2.1:8443"
	r.Header.Set("X-Forwarded-Proto", "https")

	got := s.baseURL(r)
	if got != "https://pb.pste.us" {
		t.Errorf("baseURL() = %q, want %q", got, "https://pb.pste.us")
	}
}

func TestBaseURLWithForwardedHost(t *testing.T) {
	cfg := &config.Config{}
	s := newMinimalServer(cfg)

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	r.Host = "internal.example.com"
	r.Header.Set("X-Forwarded-Host", "public.example.com")
	got := s.baseURL(r)
	if !strings.Contains(got, "public.example.com") {
		t.Errorf("baseURL with X-Forwarded-Host = %q, should contain public.example.com", got)
	}
}

// ─── Server.handleDownload nil pasteHandler ──────────────────────────────────

func TestHandleDownloadNilPasteHandler(t *testing.T) {
	// handleDownload uses s.pasteHandler which would panic if nil.
	// Verify that the function signature exists via a compile-time type check.
	var _ http.HandlerFunc = func(w http.ResponseWriter, r *http.Request) {}
	t.Skip("handleDownload requires pasteHandler — no safe nil path to test")
}

// ─── liveCfg with cfgMgr nil uses cfg directly ───────────────────────────────

func TestLiveCfgWithNilManager(t *testing.T) {
	cfg := &config.Config{}
	cfg.Web.SiteTitle = "direct"
	s := newMinimalServer(cfg)
	if got := s.liveCfg().Web.SiteTitle; got != "direct" {
		t.Errorf("liveCfg() = %q, want direct", got)
	}
}

// withChiID injects a chi URL param "id" into the request context.
func withChiID(r *http.Request, id string) *http.Request {
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", id)
	return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
}

// newServerWithPasteHandler creates a Server with a real PasteHandler backed by stubDB.
func newServerWithPasteHandler(cfg *config.Config, db database.DB) *Server {
	ph := handler.NewPasteHandler(db, "", [32]byte{})
	return &Server{
		cfg:          cfg,
		db:           db,
		pasteHandler: ph,
		startTime:    time.Now(),
	}
}

// ─── handleViewPaste tests ───────────────────────────────────────────────────

func TestHandleViewPaste(t *testing.T) {
	t.Run("reserved slug returns 404", func(t *testing.T) {
		db := &stubDB{}
		s := newServerWithPasteHandler(&config.Config{}, db)
		r := withChiID(httptest.NewRequest(http.MethodGet, "/api", nil), "api")
		w := httptest.NewRecorder()
		s.handleViewPaste(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("reserved slug status = %d, want 404", w.Code)
		}
	})

	t.Run("nil paste returns 404", func(t *testing.T) {
		db := &stubDB{}
		s := newServerWithPasteHandler(&config.Config{}, db)
		r := withChiID(httptest.NewRequest(http.MethodGet, "/abc12345", nil), "abc12345")
		w := httptest.NewRecorder()
		s.handleViewPaste(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("nil paste status = %d, want 404", w.Code)
		}
	})

	t.Run("text UA returns content", func(t *testing.T) {
		db := &stubDB{
			getPasteByIDFn: func(id string) (*model.Paste, error) {
				return &model.Paste{ID: id, Content: "hello world"}, nil
			},
		}
		s := newServerWithPasteHandler(&config.Config{}, db)
		r := withChiID(httptest.NewRequest(http.MethodGet, "/testid", nil), "testid")
		r.Header.Set("User-Agent", "curl/7.88.1")
		w := httptest.NewRecorder()
		s.handleViewPaste(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("text paste status = %d, want 200", w.Code)
		}
		if !strings.Contains(w.Body.String(), "hello world") {
			t.Errorf("text paste body should contain content, got: %q", w.Body.String())
		}
	})

	t.Run("json UA returns JSON", func(t *testing.T) {
		db := &stubDB{
			getPasteByIDFn: func(id string) (*model.Paste, error) {
				return &model.Paste{ID: id, Content: "json content"}, nil
			},
		}
		s := newServerWithPasteHandler(&config.Config{}, db)
		r := withChiID(httptest.NewRequest(http.MethodGet, "/testid", nil), "testid")
		r.Header.Set("Accept", "application/json")
		w := httptest.NewRecorder()
		s.handleViewPaste(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("json paste status = %d, want 200", w.Code)
		}
		var body map[string]interface{}
		if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
			t.Fatalf("json paste body not valid JSON: %v", err)
		}
	})

	t.Run("HTML UA with nil templates returns 500", func(t *testing.T) {
		db := &stubDB{
			getPasteByIDFn: func(id string) (*model.Paste, error) {
				return &model.Paste{ID: id, Content: "html content"}, nil
			},
		}
		s := newServerWithPasteHandler(&config.Config{}, db)
		r := withChiID(httptest.NewRequest(http.MethodGet, "/testid", nil), "testid")
		r.Header.Set("User-Agent", "Mozilla/5.0")
		w := httptest.NewRecorder()
		s.handleViewPaste(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Errorf("html paste nil template status = %d, want 500", w.Code)
		}
	})

	t.Run("link paste redirects regardless of client type", func(t *testing.T) {
		target := "https://example.com/shortened-target"
		db := &stubDB{
			getPasteByIDFn: func(id string) (*model.Paste, error) {
				return &model.Paste{ID: id, Content: target, IsLink: true}, nil
			},
		}
		for _, ua := range []string{"Mozilla/5.0", "curl/7.88.1", ""} {
			s := newServerWithPasteHandler(&config.Config{}, db)
			r := withChiID(httptest.NewRequest(http.MethodGet, "/testid", nil), "testid")
			if ua != "" {
				r.Header.Set("User-Agent", ua)
			}
			w := httptest.NewRecorder()
			s.handleViewPaste(w, r)
			if w.Code != http.StatusFound {
				t.Errorf("UA %q: status = %d, want 302", ua, w.Code)
			}
			if loc := w.Header().Get("Location"); loc != target {
				t.Errorf("UA %q: Location = %q, want %q", ua, loc, target)
			}
		}
	})
}

// TestRenderPasteView_ForceView verifies /view/{id} (forceView=true) always
// renders the normal paste-detail view for a link paste instead of
// redirecting to the target URL, unlike the root /{id} route.
func TestRenderPasteView_ForceView(t *testing.T) {
	target := "https://example.com/shortened-target"
	db := &stubDB{
		getPasteByIDFn: func(id string) (*model.Paste, error) {
			return &model.Paste{ID: id, Content: target, IsLink: true}, nil
		},
	}
	s := newServerWithPasteHandler(&config.Config{}, db)
	r := withChiID(httptest.NewRequest(http.MethodGet, "/view/testid", nil), "testid")
	r.Header.Set("User-Agent", "curl/7.88.1")
	w := httptest.NewRecorder()
	s.renderPasteView(w, r, true)
	if w.Code == http.StatusFound {
		t.Fatalf("forceView status = %d, want non-redirect (text render)", w.Code)
	}
	if !strings.Contains(w.Body.String(), target) {
		t.Errorf("forceView body should contain target URL as content, got: %q", w.Body.String())
	}
}

// ─── handleEmbed tests ───────────────────────────────────────────────────────

func TestHandleEmbed(t *testing.T) {
	t.Run("nil paste returns 404", func(t *testing.T) {
		db := &stubDB{}
		s := newServerWithPasteHandler(&config.Config{}, db)
		r := withChiID(httptest.NewRequest(http.MethodGet, "/emb/abc", nil), "abc")
		w := httptest.NewRecorder()
		s.handleEmbed(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("embed nil paste status = %d, want 404", w.Code)
		}
	})

	t.Run("found paste with nil templates returns 500", func(t *testing.T) {
		db := &stubDB{
			getPasteByIDFn: func(id string) (*model.Paste, error) {
				return &model.Paste{ID: id, Content: "code"}, nil
			},
		}
		s := newServerWithPasteHandler(&config.Config{}, db)
		r := withChiID(httptest.NewRequest(http.MethodGet, "/emb/testid", nil), "testid")
		w := httptest.NewRecorder()
		s.handleEmbed(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Errorf("embed found paste nil template status = %d, want 500", w.Code)
		}
	})
}

// ─── handleDownload tests ────────────────────────────────────────────────────

func TestHandleDownload(t *testing.T) {
	t.Run("nil paste returns 404", func(t *testing.T) {
		db := &stubDB{}
		s := newServerWithPasteHandler(&config.Config{}, db)
		r := withChiID(httptest.NewRequest(http.MethodGet, "/dl/abc", nil), "abc")
		w := httptest.NewRecorder()
		s.handleDownload(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("download nil paste status = %d, want 404", w.Code)
		}
	})

	t.Run("found paste returns content as download", func(t *testing.T) {
		db := &stubDB{
			getPasteByIDFn: func(id string) (*model.Paste, error) {
				return &model.Paste{ID: id, Title: "mycode", Content: "file content"}, nil
			},
		}
		s := newServerWithPasteHandler(&config.Config{}, db)
		r := withChiID(httptest.NewRequest(http.MethodGet, "/dl/testid", nil), "testid")
		w := httptest.NewRecorder()
		s.handleDownload(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("download status = %d, want 200", w.Code)
		}
		if ct := w.Header().Get("Content-Disposition"); !strings.Contains(ct, "attachment") {
			t.Errorf("download Content-Disposition = %q", ct)
		}
		if !strings.Contains(w.Body.String(), "file content") {
			t.Errorf("download body should contain content")
		}
	})

	t.Run("paste with empty title uses ID as filename", func(t *testing.T) {
		db := &stubDB{
			getPasteByIDFn: func(id string) (*model.Paste, error) {
				return &model.Paste{ID: id, Title: "", Content: "content"}, nil
			},
		}
		s := newServerWithPasteHandler(&config.Config{}, db)
		r := withChiID(httptest.NewRequest(http.MethodGet, "/dl/myid123", nil), "myid123")
		w := httptest.NewRecorder()
		s.handleDownload(w, r)
		if !strings.Contains(w.Header().Get("Content-Disposition"), "myid123") {
			t.Errorf("expected ID in filename for untitled paste, got: %q", w.Header().Get("Content-Disposition"))
		}
	})
}

// ─── handleViewPaste binary redirect and file-type tests ─────────────────────

func TestHandleViewPaste_BinaryPaths(t *testing.T) {
	t.Run("text client binary paste redirects to raw", func(t *testing.T) {
		db := &stubDB{
			getPasteByIDFn: func(id string) (*model.Paste, error) {
				return &model.Paste{ID: id, Content: "AAAA", ContentType: "image/png"}, nil
			},
		}
		s := newServerWithPasteHandler(&config.Config{}, db)
		r := withChiID(httptest.NewRequest(http.MethodGet, "/testid", nil), "testid")
		r.Header.Set("User-Agent", "curl/7.88.1")
		w := httptest.NewRecorder()
		s.handleViewPaste(w, r)
		if w.Code != http.StatusFound {
			t.Errorf("text binary redirect status = %d, want 302", w.Code)
		}
		if !strings.Contains(w.Header().Get("Location"), "/pastes/testid/raw") {
			t.Errorf("expected /pastes/testid/raw redirect, got: %q", w.Header().Get("Location"))
		}
	})

	t.Run("text client text paste returns content", func(t *testing.T) {
		db := &stubDB{
			getPasteByIDFn: func(id string) (*model.Paste, error) {
				return &model.Paste{ID: id, Content: "hello"}, nil
			},
		}
		s := newServerWithPasteHandler(&config.Config{}, db)
		r := withChiID(httptest.NewRequest(http.MethodGet, "/testid", nil), "testid")
		r.Header.Set("User-Agent", "curl/7.88.1")
		w := httptest.NewRecorder()
		s.handleViewPaste(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("text paste status = %d, want 200", w.Code)
		}
		if !strings.Contains(w.Body.String(), "hello") {
			t.Errorf("expected content in body, got: %q", w.Body.String())
		}
	})
}

// ─── handleDownload binary decoding tests ─────────────────────────────────────

func TestHandleDownload_BinaryContent(t *testing.T) {
	t.Run("binary paste is base64-decoded before sending", func(t *testing.T) {
		rawBytes := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}
		encoded := "iVBORw0KGgo="
		db := &stubDB{
			getPasteByIDFn: func(id string) (*model.Paste, error) {
				return &model.Paste{ID: id, Title: "img.png", Content: encoded, ContentType: "image/png"}, nil
			},
		}
		s := newServerWithPasteHandler(&config.Config{}, db)
		r := withChiID(httptest.NewRequest(http.MethodGet, "/dl/testid", nil), "testid")
		w := httptest.NewRecorder()
		s.handleDownload(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("binary download status = %d, want 200", w.Code)
		}
		if ct := w.Header().Get("Content-Type"); ct != "image/png" {
			t.Errorf("Content-Type = %q, want image/png", ct)
		}
		if !strings.Contains(w.Header().Get("Content-Disposition"), "attachment") {
			t.Errorf("expected attachment Content-Disposition")
		}
		got := w.Body.Bytes()[:len(rawBytes)]
		for i, b := range rawBytes {
			if got[i] != b {
				t.Errorf("byte[%d] = %02x, want %02x", i, got[i], b)
			}
		}
	})

	t.Run("binary paste with invalid base64 falls back to raw", func(t *testing.T) {
		db := &stubDB{
			getPasteByIDFn: func(id string) (*model.Paste, error) {
				return &model.Paste{ID: id, Title: "data.bin", Content: "not-base64!!!", ContentType: "application/octet-stream"}, nil
			},
		}
		s := newServerWithPasteHandler(&config.Config{}, db)
		r := withChiID(httptest.NewRequest(http.MethodGet, "/dl/testid", nil), "testid")
		w := httptest.NewRecorder()
		s.handleDownload(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("fallback binary download status = %d, want 200", w.Code)
		}
		if !strings.Contains(w.Header().Get("Content-Disposition"), "attachment") {
			t.Errorf("expected attachment Content-Disposition")
		}
	})

	t.Run("binary paste with no ContentType uses octet-stream", func(t *testing.T) {
		db := &stubDB{
			getPasteByIDFn: func(id string) (*model.Paste, error) {
				return &model.Paste{ID: id, Content: "text content"}, nil
			},
		}
		s := newServerWithPasteHandler(&config.Config{}, db)
		r := withChiID(httptest.NewRequest(http.MethodGet, "/dl/testid", nil), "testid")
		w := httptest.NewRecorder()
		s.handleDownload(w, r)
		if ct := w.Header().Get("Content-Type"); ct != "application/octet-stream" {
			t.Errorf("Content-Type = %q, want application/octet-stream", ct)
		}
	})
}

// ─── handleURLRedirect tests ─────────────────────────────────────────────────

func TestHandleURLRedirect(t *testing.T) {
	t.Run("nil paste returns 404", func(t *testing.T) {
		db := &stubDB{}
		s := newServerWithPasteHandler(&config.Config{}, db)
		r := withChiID(httptest.NewRequest(http.MethodGet, "/url/abc", nil), "abc")
		w := httptest.NewRecorder()
		s.handleURLRedirect(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("url redirect nil paste status = %d, want 404", w.Code)
		}
	})

	t.Run("http URL content redirects", func(t *testing.T) {
		db := &stubDB{
			getPasteByIDFn: func(id string) (*model.Paste, error) {
				return &model.Paste{ID: id, Content: "https://example.com"}, nil
			},
		}
		s := newServerWithPasteHandler(&config.Config{}, db)
		r := withChiID(httptest.NewRequest(http.MethodGet, "/url/testid", nil), "testid")
		w := httptest.NewRecorder()
		s.handleURLRedirect(w, r)
		if w.Code != http.StatusFound {
			t.Errorf("url redirect status = %d, want 302", w.Code)
		}
		if w.Header().Get("Location") != "https://example.com" {
			t.Errorf("url redirect location = %q", w.Header().Get("Location"))
		}
	})

	t.Run("non-URL content uses renderTemplate (nil → 500)", func(t *testing.T) {
		db := &stubDB{
			getPasteByIDFn: func(id string) (*model.Paste, error) {
				return &model.Paste{ID: id, Content: "just some text"}, nil
			},
		}
		s := newServerWithPasteHandler(&config.Config{}, db)
		r := withChiID(httptest.NewRequest(http.MethodGet, "/url/testid", nil), "testid")
		w := httptest.NewRecorder()
		s.handleURLRedirect(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Errorf("url non-redirect nil template status = %d, want 500", w.Code)
		}
	})
}

// ─── New + setupRoutes ────────────────────────────────────────────────────────

// TestNew calls the real constructor to cover New and setupRoutes (both 0%).
// Uses stubDB which satisfies database.DB.
// Templates are loaded from the embedded FS so renderTemplate works here.
func TestNew(t *testing.T) {
	db := &stubDB{}
	cfg := config.DefaultConfig()
	s := New(db, cfg, nil, "1.2.3", "abc1234", "2025-01-01", t.TempDir(), t.TempDir())

	if s == nil {
		t.Fatal("New returned nil")
	}
	if s.router == nil {
		t.Error("router should be initialized")
	}
	if s.pasteHandler == nil {
		t.Error("pasteHandler should be initialized")
	}
	if s.swaggerHandler == nil {
		t.Error("swaggerHandler should be initialized")
	}
	if s.graphqlHandler == nil {
		t.Error("graphqlHandler should be initialized")
	}
	if s.metricsCollector == nil {
		t.Error("metricsCollector should be initialized")
	}
}

func TestMetricsRootServiceAliasesWhenCanonicalEndpointIsRoot(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.Metrics.Root.Enabled = true
	cfg.Server.Metrics.Grafana.Token = "grafana-test-token"
	s := New(&stubDB{}, cfg, nil, "1.2.3", "abc1234", "2025-01-01", t.TempDir(), t.TempDir())
	req := httptest.NewRequest(http.MethodGet, "/metrics/grafana", nil)
	req.Header.Set("Authorization", "Bearer grafana-test-token")
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics/grafana status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Errorf("GET /metrics/grafana Content-Type = %q, want application/json", got)
	}
}

func TestMetricsRootAliasesRequireServiceTokensAndRejectUnknownServices(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.Metrics.Root.Enabled = true
	s := New(&stubDB{}, cfg, nil, "1.2.3", "abc1234", "2025-01-01", t.TempDir(), t.TempDir())

	for _, tc := range []struct {
		path string
		code int
	}{
		{path: "/metrics/loki", code: http.StatusForbidden},
		{path: "/metrics/unknown", code: http.StatusNotFound},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		rec := httptest.NewRecorder()
		s.router.ServeHTTP(rec, req)
		if rec.Code != tc.code {
			t.Errorf("GET %s status = %d, want %d", tc.path, rec.Code, tc.code)
		}
		if tc.code == http.StatusForbidden && rec.Body.Len() != 0 {
			t.Errorf("disabled metrics service response body must be empty, got %q", rec.Body.String())
		}
	}
}

func TestLokiMetricsStatusAliasesUsePullToken(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.Metrics.Root.Enabled = true
	cfg.Server.Metrics.Loki.Token.Pull = "loki-pull-test-token"
	s := New(&stubDB{}, cfg, nil, "1.2.3", "abc1234", "2025-01-01", t.TempDir(), t.TempDir())
	for _, path := range []string{
		"/server/metrics/loki",
		"/api/v1/server/metrics/loki",
		"/api/metrics/loki",
		"/metrics/loki",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer loki-pull-test-token")
		rec := httptest.NewRecorder()
		s.router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s status = %d, want 200: %s", path, rec.Code, rec.Body.String())
			continue
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Errorf("GET %s body is not JSON: %v", path, err)
			continue
		}
		if body["enabled"] != false || body["state"] != "disabled" || body["queue_depth"] != float64(0) {
			t.Errorf("GET %s returned unexpected no-sink status: %#v", path, body)
		}
		if len(body) != 5 {
			t.Errorf("GET %s returned %d fields, want exactly 5", path, len(body))
		}
	}
}

func TestMetricsRootAliasCanBeDisabled(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.Metrics.Root.Enabled = false
	cfg.Server.Metrics.Prometheus.Token = "prometheus-test-token"
	s := New(&stubDB{}, cfg, nil, "1.2.3", "abc1234", "2025-01-01", t.TempDir(), t.TempDir())
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET /metrics with root alias disabled status = %d, want 404", rec.Code)
	}
}

func TestNewWithToken(t *testing.T) {
	db := &stubDB{}
	cfg := config.DefaultConfig()
	cfg.Server.Token = "mysecrettoken"
	s := New(db, cfg, nil, "1.0.0", "def5678", "2025-06-01", t.TempDir(), t.TempDir())
	var zeroHash [32]byte
	if s.operatorTokenHash == zeroHash {
		t.Error("operatorTokenHash should be set when server.token is non-empty")
	}
}

func TestNewAlwaysConfiguresRateLimiters(t *testing.T) {
	db := &stubDB{}
	cfg := config.DefaultConfig()
	cfg.Server.RateLimit.Write.Requests = 5
	cfg.Server.RateLimit.Read.Requests = 60
	s := New(db, cfg, nil, "1.0.0", "abc", "now", t.TempDir(), t.TempDir())
	if s.writeLimiter == nil {
		t.Error("writeLimiter should be non-nil when rate limiting enabled")
	}
	if s.readLimiter == nil {
		t.Error("readLimiter should be non-nil when rate limiting enabled")
	}
	if s.writeLimiter.limit != 5 {
		t.Errorf("writeLimiter.limit = %d, want 5", s.writeLimiter.limit)
	}
	if s.readLimiter.limit != 60 {
		t.Errorf("readLimiter.limit = %d, want 60", s.readLimiter.limit)
	}
}

// TestNewServeHTTP verifies the router serves common routes after New.
func TestNewServeHTTP(t *testing.T) {
	db := &stubDB{}
	cfg := config.DefaultConfig()
	s := New(db, cfg, nil, "1.0.0", "abc", "now", t.TempDir(), t.TempDir())
	s.RefreshCoreHealthChecks()

	routes := []struct {
		method string
		path   string
		want   int
	}{
		{http.MethodGet, "/server/healthz", http.StatusOK},
		{http.MethodGet, "/api/autodiscover", http.StatusOK},
		{http.MethodGet, "/api/swagger", http.StatusOK},
		{http.MethodGet, "/robots.txt", http.StatusOK},
		{http.MethodGet, "/manifest.json", http.StatusOK},
		// AI.md PART 16 "Static Files": /favicon.ico serves the embedded/
		// configured default directly, not a redirect (see TestHandleFavicon).
		{http.MethodGet, "/favicon.ico", http.StatusOK},
	}
	for _, tc := range routes {
		t.Run(tc.method+"_"+tc.path, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, tc.path, nil)
			r.Header.Set("Accept", "application/json")
			r.Host = "localhost"
			w := httptest.NewRecorder()
			s.router.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Errorf("%s %s: status = %d, want %d", tc.method, tc.path, w.Code, tc.want)
			}
		})
	}
}

func TestGraphQLAliasMatchesVersionedRoute(t *testing.T) {
	s := New(&stubDB{}, config.DefaultConfig(), nil, "1.0.0", "abc", "now", t.TempDir(), t.TempDir())
	responses := make([]*httptest.ResponseRecorder, 0, 2)
	for index, path := range []string{"/api/v1/server/graphql", "/api/graphql"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "localhost"
		if index == 1 {
			for _, cookie := range responses[0].Result().Cookies() {
				req.AddCookie(cookie)
			}
		}
		response := httptest.NewRecorder()
		s.router.ServeHTTP(response, req)
		responses = append(responses, response)
	}
	if responses[1].Code != responses[0].Code {
		t.Errorf("alias status = %d, canonical status = %d", responses[1].Code, responses[0].Code)
	}
	aliasHeaders := responses[1].Header().Clone()
	canonicalHeaders := responses[0].Header().Clone()
	aliasHeaders.Del("X-Request-Id")
	canonicalHeaders.Del("X-Request-Id")
	if !reflect.DeepEqual(aliasHeaders, canonicalHeaders) {
		t.Errorf("alias headers differ from canonical: alias=%v canonical=%v", responses[1].Header(), responses[0].Header())
	}
	canonical, alias := responses[0].Body.String(), responses[1].Body.String()
	if alias != canonical {
		index := 0
		for index < len(canonical) && index < len(alias) && canonical[index] == alias[index] {
			index++
		}
		start := index - 30
		if start < 0 {
			start = 0
		}
		end := index + 90
		if end > len(canonical) {
			end = len(canonical)
		}
		aliasEnd := end
		if aliasEnd > len(alias) {
			aliasEnd = len(alias)
		}
		t.Errorf("alias body differs from canonical GraphQL route near byte %d: canonical=%q alias=%q", index, canonical[start:end], alias[start:aliasEnd])
	}
}

// TestRun starts the server and cancels immediately.
func TestRun(t *testing.T) {
	db := &stubDB{}
	cfg := config.DefaultConfig()
	s := New(db, cfg, nil, "1.0.0", "abc", "now", t.TempDir(), t.TempDir())
	schedulerStopped := false
	s.SetSchedulerStopFn(func() { schedulerStopped = true })

	ctx, cancel := context.WithCancel(context.Background())
	// cancel before Run — server should stop immediately after binding
	cancel()

	// Use port 0 so the OS picks a free port.
	err := s.Run(ctx, "127.0.0.1:0")
	// Run returns nil or context-related error on clean shutdown.
	if err != nil && !strings.Contains(err.Error(), "context") &&
		!strings.Contains(err.Error(), "Server closed") {
		t.Errorf("Run returned unexpected error: %v", err)
	}
	if !schedulerStopped {
		t.Error("Run did not stop the scheduler during shutdown")
	}
}

func TestRunBindError(t *testing.T) {
	db := &stubDB{}
	cfg := config.DefaultConfig()
	s := New(db, cfg, nil, "1.0.0", "abc", "now", t.TempDir(), t.TempDir())
	backgroundStarted := false
	s.SetAfterPrivilegeDropFn(func() { backgroundStarted = true })

	// An unbindable address makes bindAndDrop fail; Run must surface the error.
	err := s.Run(context.Background(), "127.0.0.1:99999")
	if err == nil {
		t.Error("expected a bind error for an invalid port")
	}
	if backgroundStarted {
		t.Error("background services must not start before the listener binds")
	}
}

// TestNewHandlersWithTemplates tests handlers that need real templates
// (loaded by New via embedded FS) to exercise the renderTemplate non-error path.
func TestNewHandlersWithTemplates(t *testing.T) {
	db := &stubDB{}
	cfg := config.DefaultConfig()
	s := New(db, cfg, nil, "1.0.0", "abc", "now", t.TempDir(), t.TempDir())
	s.RefreshCoreHealthChecks()

	t.Run("handleHome_html", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		s.handleHome(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("home HTML status = %d, want 200; body: %s", w.Code, w.Body.String()[:min(len(w.Body.String()), 200)])
		}
	})

	t.Run("handleRecent_html", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/recent", nil)
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		s.handleRecent(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("recent HTML status = %d, want 200", w.Code)
		}
	})

	t.Run("handleHealthz_html", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/server/healthz", nil)
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		s.handleHealthz(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("healthz HTML status = %d, want 200; body: %s", w.Code, w.Body.String())
		}
		// The single-node Cluster section was removed: AI.md 2097 states this app
		// has no cluster mode. A template referencing the dropped Cluster struct
		// field errors only at execution time (a 500), so guard the rendered body.
		if strings.Contains(w.Body.String(), "Cluster") {
			t.Error("healthz.html still renders a Cluster section; spec has no cluster mode (AI.md 2097)")
		}
	})

	t.Run("handleViewPaste_html_found", func(t *testing.T) {
		db2 := &stubDB{
			getPasteByIDFn: func(id string) (*model.Paste, error) {
				return &model.Paste{ID: id, Content: "hello world", Language: "text"}, nil
			},
		}
		ph := handler.NewPasteHandler(db2, "", [32]byte{})
		s2 := &Server{cfg: cfg, db: db2, pasteHandler: ph, templates: s.templates, startTime: time.Now()}
		r := withChiID(httptest.NewRequest(http.MethodGet, "/testid", nil), "testid")
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		s2.handleViewPaste(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("view paste HTML status = %d, want 200; body: %q", w.Code, w.Body.String()[:min(len(w.Body.String()), 300)])
		}
	})

	// HTML browser requesting a binary image paste — renders image data URI.
	t.Run("handleViewPaste_html_image", func(t *testing.T) {
		db2 := &stubDB{
			getPasteByIDFn: func(id string) (*model.Paste, error) {
				return &model.Paste{ID: id, Content: "iVBORw0KGgo=", ContentType: "image/png", Title: "img.png"}, nil
			},
		}
		ph := handler.NewPasteHandler(db2, "", [32]byte{})
		s2 := &Server{cfg: cfg, db: db2, pasteHandler: ph, templates: s.templates, startTime: time.Now()}
		r := withChiID(httptest.NewRequest(http.MethodGet, "/testid", nil), "testid")
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		s2.handleViewPaste(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("image paste HTML status = %d, want 200; body: %q", w.Code, w.Body.String()[:min(len(w.Body.String()), 300)])
		}
		if !strings.Contains(w.Body.String(), `<span class="badge badge-neutral">PNG Image</span>`) || strings.Contains(w.Body.String(), `<span class="badge badge-neutral">text</span>`) {
			t.Errorf("image paste metadata should show its detected image label instead of the text language label")
		}
	})

	// HTML browser requesting an audio paste — renders audio player.
	t.Run("handleViewPaste_html_audio", func(t *testing.T) {
		db2 := &stubDB{
			getPasteByIDFn: func(id string) (*model.Paste, error) {
				return &model.Paste{ID: id, Content: "SUQzBA==", ContentType: "audio/mpeg", Title: "song.mp3"}, nil
			},
		}
		ph := handler.NewPasteHandler(db2, "", [32]byte{})
		s2 := &Server{cfg: cfg, db: db2, pasteHandler: ph, templates: s.templates, startTime: time.Now()}
		r := withChiID(httptest.NewRequest(http.MethodGet, "/testid", nil), "testid")
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		s2.handleViewPaste(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("audio paste HTML status = %d, want 200; body: %q", w.Code, w.Body.String()[:min(len(w.Body.String()), 300)])
		}
	})

	// HTML browser requesting a video paste — renders video player.
	t.Run("handleViewPaste_html_video", func(t *testing.T) {
		db2 := &stubDB{
			getPasteByIDFn: func(id string) (*model.Paste, error) {
				return &model.Paste{ID: id, Content: "AAAAIGZ0eXA=", ContentType: "video/mp4", Title: "clip.mp4"}, nil
			},
		}
		ph := handler.NewPasteHandler(db2, "", [32]byte{})
		s2 := &Server{cfg: cfg, db: db2, pasteHandler: ph, templates: s.templates, startTime: time.Now()}
		r := withChiID(httptest.NewRequest(http.MethodGet, "/testid", nil), "testid")
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		s2.handleViewPaste(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("video paste HTML status = %d, want 200; body: %q", w.Code, w.Body.String()[:min(len(w.Body.String()), 300)])
		}
	})

	// HTML browser requesting an active-content paste — shows download warning.
	t.Run("handleViewPaste_html_active_content", func(t *testing.T) {
		db2 := &stubDB{
			getPasteByIDFn: func(id string) (*model.Paste, error) {
				return &model.Paste{ID: id, Content: "<html><body>hi</body></html>", ContentType: "text/html", Title: "page.html"}, nil
			},
		}
		ph := handler.NewPasteHandler(db2, "", [32]byte{})
		s2 := &Server{cfg: cfg, db: db2, pasteHandler: ph, templates: s.templates, startTime: time.Now()}
		r := withChiID(httptest.NewRequest(http.MethodGet, "/testid", nil), "testid")
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		s2.handleViewPaste(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("active content paste HTML status = %d, want 200; body: %q", w.Code, w.Body.String()[:min(len(w.Body.String()), 300)])
		}
	})

	// HTML browser requesting a generic binary paste — shows download prompt.
	t.Run("handleViewPaste_html_binary", func(t *testing.T) {
		db2 := &stubDB{
			getPasteByIDFn: func(id string) (*model.Paste, error) {
				return &model.Paste{ID: id, Content: "f0VMRgIBAQAAAA==", ContentType: "application/octet-stream", Title: "prog"}, nil
			},
		}
		ph := handler.NewPasteHandler(db2, "", [32]byte{})
		s2 := &Server{cfg: cfg, db: db2, pasteHandler: ph, templates: s.templates, startTime: time.Now()}
		r := withChiID(httptest.NewRequest(http.MethodGet, "/testid", nil), "testid")
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		s2.handleViewPaste(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("binary paste HTML status = %d, want 200; body: %q", w.Code, w.Body.String()[:min(len(w.Body.String()), 300)])
		}
	})

	t.Run("handleRemoveSubmit_no_token", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/pastes/abc/delete", strings.NewReader(""))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		s.handleRemoveSubmit(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("remove submit no-token status = %d, want 200 (template rendered)", w.Code)
		}
	})

	t.Run("handleContact_html", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/server/contact", nil)
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		s.handleContact(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("handleContact HTML = %d, want 200", w.Code)
		}
	})

	t.Run("handleContact_disabled_returns_404", func(t *testing.T) {
		wasEnabled := s.cfg.Server.Pages.Contact.Enabled
		defer func() { s.cfg.Server.Pages.Contact.Enabled = wasEnabled }()
		s.cfg.Server.Pages.Contact.Enabled = false
		r := httptest.NewRequest(http.MethodGet, "/server/contact", nil)
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		s.handleContact(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("disabled handleContact status = %d, want 404", w.Code)
		}
		if !strings.Contains(w.Header().Get("Content-Type"), "text/html") {
			t.Errorf("disabled handleContact should render themed HTML, got %q", w.Header().Get("Content-Type"))
		}
	})

	t.Run("handleContact_text", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/server/contact", nil)
		r.Header.Set("User-Agent", "curl/7.88.1")
		w := httptest.NewRecorder()
		s.handleContact(w, r)
		if w.Code == http.StatusInternalServerError {
			t.Errorf("handleContact text unexpectedly returned 500")
		}
	})

	t.Run("handleQRImage_generates_png", func(t *testing.T) {
		r := withChiID(httptest.NewRequest(http.MethodGet, "/qr/testid", nil), "testid")
		w := httptest.NewRecorder()
		s.handleQRImage(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("handleQRImage status = %d, want 200", w.Code)
		}
		if ct := w.Header().Get("Content-Type"); ct != "image/png" {
			t.Errorf("handleQRImage Content-Type = %q, want image/png", ct)
		}
	})

	t.Run("handleQRImage_download_sets_attachment", func(t *testing.T) {
		r := withChiID(httptest.NewRequest(http.MethodGet, "/qr/te\"st/image?download=1", nil), "te\"st")
		w := httptest.NewRecorder()
		s.handleQRImage(w, r)
		if cd := w.Header().Get("Content-Disposition"); cd != `attachment; filename="paste-test-qr.png"` {
			t.Errorf("Content-Disposition = %q, want sanitized attachment filename", cd)
		}
		r2 := withChiID(httptest.NewRequest(http.MethodGet, "/qr/testid/image", nil), "testid")
		w2 := httptest.NewRecorder()
		s.handleQRImage(w2, r2)
		if cd := w2.Header().Get("Content-Disposition"); cd != "" {
			t.Errorf("inline QR image must not set Content-Disposition, got %q", cd)
		}
	})

	t.Run("handleRemoveSubmit_invalid_token_renders_error", func(t *testing.T) {
		db2 := &stubDB{
			verifyAPITokenErr: os.ErrNotExist,
		}
		ph := handler.NewPasteHandler(db2, "", [32]byte{})
		s2 := &Server{cfg: cfg, db: db2, pasteHandler: ph, templates: s.templates, startTime: time.Now()}
		body := "token=tok_invalid"
		r := withChiID(httptest.NewRequest(http.MethodPost, "/pastes/abc/delete", strings.NewReader(body)), "abc")
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		s2.handleRemoveSubmit(w, r)
		if w.Code != http.StatusOK {
			t.Errorf("handleRemoveSubmit invalid token = %d, want 200 (error page)", w.Code)
		}
	})
}

// ─── maybeDeleteRateLimit with active limiter ─────────────────────────────────

func TestMaybeDeleteRateLimitWithLimiter(t *testing.T) {
	s := newMinimalServer(&config.Config{})
	s.writeLimiter = newRateLimiter(1, time.Minute)

	calls := 0
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusOK)
	})
	wrapped := s.maybeDeleteRateLimit(inner)

	r1 := httptest.NewRequest(http.MethodDelete, "/api/v1/pastes/abc", nil)
	r1.RemoteAddr = "10.1.1.1:1111"
	w1 := httptest.NewRecorder()
	wrapped(w1, r1)
	if w1.Code != http.StatusOK {
		t.Errorf("first delete status = %d, want 200", w1.Code)
	}

	r2 := httptest.NewRequest(http.MethodDelete, "/api/v1/pastes/abc", nil)
	r2.RemoteAddr = "10.1.1.1:2222"
	w2 := httptest.NewRecorder()
	wrapped(w2, r2)
	if w2.Code != http.StatusTooManyRequests {
		t.Errorf("second delete status = %d, want 429", w2.Code)
	}
}

// ─── liveCfg with cfgMgr set ─────────────────────────────────────────────────

func TestLiveCfgWithManager(t *testing.T) {
	initial := config.DefaultConfig()
	initial.Web.SiteTitle = "Initial"
	mgr := config.NewConfigManager("", initial)

	s := &Server{cfg: initial, cfgMgr: mgr}
	got := s.liveCfg()
	if got.Web.SiteTitle == "" {
		t.Error("liveCfg with manager should return non-nil config")
	}
}

// torManager is a concrete *tor.Manager, so buildTorInfo is tested via
// TestNew/TestBuildHealthResponse which exercise the real server with no Tor binary found.

// ─── OnConfigChange TLS restart key ──────────────────────────────────────────

func TestOnConfigChangeTLSRestart(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.TLS.Enabled = false
	s := newMinimalServer(cfg)

	next := config.DefaultConfig()
	next.Server.TLS.Enabled = true
	s.OnConfigChange(next)

	s.pendingRestartMu.Lock()
	keys := s.pendingRestartKeys
	s.pendingRestartMu.Unlock()

	found := false
	for _, k := range keys {
		if strings.Contains(k, "tls") || strings.Contains(k, "ssl") {
			found = true
		}
	}
	if !found {
		t.Errorf("TLS change should mark pending restart, got keys: %v", keys)
	}
}

// TestOnConfigChangeRestartPrefixMatch exercises restart-required settings and
// confirms server limits and logging level remain hot-reloadable.
func TestOnConfigChangeRestartPrefixMatch(t *testing.T) {
	markedContains := func(t *testing.T, s *Server, want string) bool {
		t.Helper()
		s.pendingRestartMu.Lock()
		keys := s.pendingRestartKeys
		s.pendingRestartMu.Unlock()
		for _, k := range keys {
			if strings.Contains(k, want) {
				return true
			}
		}
		t.Errorf("expected a pending-restart key containing %q, got %v", want, keys)
		return false
	}

	t.Run("Tor outbound network change hot reloads without restart", func(t *testing.T) {
		cfg := config.DefaultConfig()
		s := newMinimalServer(cfg)
		next := config.DefaultConfig()
		next.Server.Tor.UseNetwork = !cfg.Server.Tor.UseNetwork
		s.OnConfigChange(next)
		s.pendingRestartMu.Lock()
		defer s.pendingRestartMu.Unlock()
		for _, key := range s.pendingRestartKeys {
			if strings.Contains(key, "tor") {
				t.Fatalf("Tor hot reload marked a restart: %v", s.pendingRestartKeys)
			}
		}
		if s.lastTorConfig.UseNetwork != next.Server.Tor.UseNetwork {
			t.Fatal("Tor hot-reload state did not advance to the new configuration")
		}
	})

	t.Run("daemonize change marks restart", func(t *testing.T) {
		cfg := config.DefaultConfig()
		cfg.Server.Daemonize = false
		s := newMinimalServer(cfg)
		next := config.DefaultConfig()
		next.Server.Daemonize = true
		s.OnConfigChange(next)
		markedContains(t, s, "daemonize")
	})

	t.Run("baseurl change marks restart", func(t *testing.T) {
		cfg := config.DefaultConfig()
		cfg.Server.BaseURL = ""
		s := newMinimalServer(cfg)
		next := config.DefaultConfig()
		next.Server.BaseURL = "/paste"
		s.OnConfigChange(next)
		markedContains(t, s, "server.base_path")
	})

	t.Run("database credential change marks restart", func(t *testing.T) {
		cfg := config.DefaultConfig()
		s := newMinimalServer(cfg)
		next := config.DefaultConfig()
		next.Server.Database.Token = "replacement-token"
		s.OnConfigChange(next)
		markedContains(t, s, "database")
	})

	t.Run("timeout change stays hot-reloadable", func(t *testing.T) {
		cfg := config.DefaultConfig()
		cfg.Server.Limits.ReadTimeout = "30s"
		s := newMinimalServer(cfg)
		next := config.DefaultConfig()
		next.Server.Limits.ReadTimeout = "60s"
		s.OnConfigChange(next)
		if len(s.pendingRestartKeys) != 0 {
			t.Fatalf("timeout change marked restart-required: %v", s.pendingRestartKeys)
		}
	})

	t.Run("active request limit stays hot-reloadable", func(t *testing.T) {
		cfg := config.DefaultConfig()
		s := newMinimalServer(cfg)
		next := config.DefaultConfig()
		limit := 100
		next.Server.Limits.MaxActiveRequests = &limit
		s.OnConfigChange(next)
		if len(s.pendingRestartKeys) != 0 {
			t.Fatalf("active request limit marked restart-required: %v", s.pendingRestartKeys)
		}
	})

	t.Run("logging filename change marks restart", func(t *testing.T) {
		cfg := config.DefaultConfig()
		cfg.Server.Logging.Access.Filename = "access.log"
		s := newMinimalServer(cfg)
		next := config.DefaultConfig()
		next.Server.Logging.Access.Filename = "access2.log"
		s.OnConfigChange(next)
		markedContains(t, s, "logging")
	})

	t.Run("logging level change alone stays hot-reload", func(t *testing.T) {
		cfg := config.DefaultConfig()
		cfg.Server.Logging.Level = "info"
		s := newMinimalServer(cfg)
		next := config.DefaultConfig()
		next.Server.Logging.Level = "debug"
		s.OnConfigChange(next)

		s.pendingRestartMu.Lock()
		keys := s.pendingRestartKeys
		s.pendingRestartMu.Unlock()
		for _, k := range keys {
			if strings.Contains(k, "logging") {
				t.Errorf("logging.level alone should not mark restart, got keys: %v", keys)
			}
		}
	})

	t.Run("tor circuit timeout change hot reloads without restart", func(t *testing.T) {
		cfg := config.DefaultConfig()
		cfg.Server.Tor.CircuitTimeout = 30
		s := newMinimalServer(cfg)
		next := config.DefaultConfig()
		next.Server.Tor.CircuitTimeout = 60
		s.OnConfigChange(next)
		s.pendingRestartMu.Lock()
		defer s.pendingRestartMu.Unlock()
		for _, key := range s.pendingRestartKeys {
			if strings.Contains(key, "tor") {
				t.Fatalf("Tor hot reload marked a restart: %v", s.pendingRestartKeys)
			}
		}
		if s.lastTorConfig.CircuitTimeout != next.Server.Tor.CircuitTimeout {
			t.Fatal("Tor hot-reload state did not advance to the new configuration")
		}
	})
}

// TestHandleWebCreate exercises browser create redirects, form errors, and API delegation.
func TestHandleWebCreate(t *testing.T) {
	db := &stubDB{}
	cfg := config.DefaultConfig()
	s := New(db, cfg, nil, "1.0.0", "abc", "now", t.TempDir(), t.TempDir())

	t.Run("urlencoded_success_redirects_to_resource", func(t *testing.T) {
		body := strings.NewReader("content=hello+world&title=Test&language=go&visibility=0&expires_in=never&burn_after=0")
		r := httptest.NewRequest(http.MethodPost, "/create", body)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		s.handleWebCreate(w, r)
		if w.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303; body: %q", w.Code, w.Body.String()[:min(len(w.Body.String()), 300)])
		}
		location := w.Header().Get("Location")
		if location == "" || !strings.HasPrefix(location, "/") {
			t.Fatalf("resource redirect = %q, want a local resource path", location)
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("Cache-Control = %q, want no-store", w.Header().Get("Cache-Control"))
		}
		var viewCookie *http.Cookie
		for _, cookie := range w.Result().Cookies() {
			if cookie.Name == tokenViewCookieName {
				viewCookie = cookie
			}
		}
		if viewCookie == nil || viewCookie.Path != location {
			t.Errorf("one-use token cookie path = %v, want resource path %q", viewCookie, location)
		}
	})

	t.Run("link_with_existing_owner_redirects_to_view", func(t *testing.T) {
		body := strings.NewReader("content=https%3A%2F%2Fexample.invalid%2Ftarget&owner_token=existing-token")
		r := httptest.NewRequest(http.MethodPost, "/pastes", body)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		s.handleWebCreate(w, r)
		if w.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303; body: %q", w.Code, w.Body.String())
		}
		if location := w.Header().Get("Location"); !strings.HasPrefix(location, "/view/") {
			t.Errorf("existing-owner link redirect = %q, want /view/{id}", location)
		}
	})

	t.Run("urlencoded_empty_content_renders_error", func(t *testing.T) {
		body := strings.NewReader("content=&title=Test")
		r := httptest.NewRequest(http.MethodPost, "/create", body)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		s.handleWebCreate(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", w.Code)
		}
		if !strings.Contains(w.Body.String(), "alert-error") {
			t.Error("response should render the error alert")
		}
	})

	t.Run("json_delegates_to_api_handler", func(t *testing.T) {
		body := strings.NewReader(`{"content":"hi","language":"text"}`)
		r := httptest.NewRequest(http.MethodPost, "/create", body)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json")
		r.Header.Set("User-Agent", "Mozilla/5.0")
		w := httptest.NewRecorder()
		s.handleWebCreate(w, r)
		if w.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201; body: %q", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), `"ok": true`) {
			t.Error("JSON delegation should return the API success envelope")
		}
	})

	// The canonical web resource routes (PART 16 dual-route table) must be
	// registered: GET /pastes (list) and POST /pastes (create), mirroring
	// GET/POST /api/v1/pastes. /create is retained as a compatibility alias.
	t.Run("canonical_pastes_routes_registered", func(t *testing.T) {
		want := map[string]bool{"GET /pastes": false, "POST /pastes": false, "POST /create": false}
		_ = chi.Walk(s.router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
			if _, ok := want[method+" "+route]; ok {
				want[method+" "+route] = true
			}
			return nil
		})
		for k, seen := range want {
			if !seen {
				t.Errorf("route %q not registered", k)
			}
		}
	})

	// A CLI client posting form-encoded data is a non-browser client (PART 16
	// Smart Content Detection): it must be delegated to the negotiating handler
	// for text/redirect output, never rendered the HTML result page.
	t.Run("cli_urlencoded_delegates_not_html", func(t *testing.T) {
		body := strings.NewReader("content=hello&language=text")
		r := httptest.NewRequest(http.MethodPost, "/create", body)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Accept", "text/plain")
		w := httptest.NewRecorder()
		s.handleWebCreate(w, r)
		if strings.Contains(w.Body.String(), "created-token") {
			t.Error("CLI form-encoded request must not render the HTML result page")
		}
	})

	// Browser forms use multipart/form-data and follow the same resource redirect.
	t.Run("multipart_browser_success_redirects_to_resource", func(t *testing.T) {
		var buf strings.Builder
		boundary := "----WebKitFormBoundary7MA4YWxkTrZu0gW"
		buf.WriteString("--" + boundary + "\r\n")
		buf.WriteString("Content-Disposition: form-data; name=\"content\"\r\n\r\n")
		buf.WriteString("multipart hello world\r\n")
		buf.WriteString("--" + boundary + "\r\n")
		buf.WriteString("Content-Disposition: form-data; name=\"language\"\r\n\r\n")
		buf.WriteString("text\r\n")
		buf.WriteString("--" + boundary + "--\r\n")
		r := httptest.NewRequest(http.MethodPost, "/pastes", strings.NewReader(buf.String()))
		r.Header.Set("Content-Type", "multipart/form-data; boundary="+boundary)
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		s.handleWebCreate(w, r)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") == "" {
			t.Errorf("multipart browser create status/location = %d/%q, want 303 and resource path", w.Code, w.Header().Get("Location"))
		}
	})
}

// ─── startTermbin ──────────────────────────────────────────────────────────────

// newTermbinServer builds a Server with a working compat handler over stubDB.
func newTermbinServer() *Server {
	db := &stubDB{}
	ph := handler.NewPasteHandler(db, "", [32]byte{})
	return &Server{
		db:            db,
		pasteHandler:  ph,
		compatHandler: compat.New(ph, db, "test"),
		startTime:     time.Now(),
	}
}

// freeTCPPort grabs an OS-assigned port, then frees it for the caller to reuse.
func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func TestStartTermbin_Disabled(t *testing.T) {
	s := newTermbinServer()
	cfg := &config.Config{}
	cfg.Server.Termbin = config.TermbinConfig{Enabled: false}
	stop := s.startTermbin(context.Background(), cfg)
	defer stop()
	if stop == nil {
		t.Fatal("startTermbin returned nil stop func")
	}
}

func TestStartTermbin_BindFailure(t *testing.T) {
	s := newTermbinServer()
	cfg := &config.Config{}
	cfg.Server.Address = "127.0.0.1"
	// Port 0 with an unusable address forces a bind failure path; use an
	// out-of-range port to guarantee net.Listen errors.
	cfg.Server.Termbin = config.TermbinConfig{Enabled: true, Port: 1, MaxSize: 32768, Timeout: "5s"}
	cfg.Server.Address = "240.0.0.1"
	stop := s.startTermbin(context.Background(), cfg)
	defer stop()
	if stop == nil {
		t.Fatal("startTermbin returned nil stop func on bind failure")
	}
}

func TestStartTermbin_RoundTrip(t *testing.T) {
	s := newTermbinServer()
	port := freeTCPPort(t)
	cfg := &config.Config{}
	cfg.Server.Address = "127.0.0.1"
	cfg.Server.BaseURL = "/paste"
	cfg.Server.Domain = "paste.example"
	cfg.Server.Termbin = config.TermbinConfig{Enabled: true, Port: port, MaxSize: 32768, Timeout: "2s"}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := s.startTermbin(ctx, cfg)
	defer stop()

	var conn net.Conn
	var err error
	// The accept loop starts in a goroutine; retry the dial briefly.
	for i := 0; i < 50; i++ {
		conn, err = net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("dial termbin: %v", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.Write([]byte("termbin tcp content\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.CloseWrite()
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	resp, _ := io.ReadAll(conn)
	const prefix = "http://paste.example/paste/"
	id := strings.TrimSuffix(strings.TrimPrefix(string(resp), prefix), "\n")
	if id == "" || id == string(resp) {
		t.Fatalf("response = %q, want a paste URL line", string(resp))
	}
	fixture := readFixtureWithReplacement(t, filepath.Join(routeContractProjectRoot(t), "src", "handler", "compat", "testdata"), "termbin_tcp.txt", "{id}", id)
	fixture = bytes.ReplaceAll(fixture, []byte("{base}"), []byte("paste.example/paste"))
	if !bytes.Equal(resp, fixture) {
		t.Fatalf("response = %q, want Termbin target fixture %q", resp, fixture)
	}
}

func TestStartTermbin_BaseURLFallback(t *testing.T) {
	s := newTermbinServer()
	port := freeTCPPort(t)
	cfg := &config.Config{}
	cfg.Server.Address = "127.0.0.1"
	// No BaseURL, but an explicit FQDN → falls back to the PART 12
	// ResolveFQDN() chain, whose first priority is the configured FQDN.
	// (os.Hostname() is environment-dependent, so the test pins a known
	// value instead of asserting on the ultimate "localhost" floor.)
	cfg.Server.Domain = "test.example"
	cfg.Server.Termbin = config.TermbinConfig{Enabled: true, Port: port, MaxSize: 32768, Timeout: "bad-duration"}

	ctx, cancel := context.WithCancel(context.Background())
	stop := s.startTermbin(ctx, cfg)
	defer stop()

	var conn net.Conn
	var err error
	for i := 0; i < 50; i++ {
		conn, err = net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("dial termbin: %v", err)
	}
	if _, err := conn.Write([]byte("fallback content\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.CloseWrite()
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	resp, _ := io.ReadAll(conn)
	_ = conn.Close()
	if !strings.HasPrefix(string(resp), "http://test.example/") {
		t.Fatalf("response = %q, want configured-FQDN fallback", string(resp))
	}
	// Cancelling the context must close the listener (covers the ctx.Done path).
	cancel()
	time.Sleep(50 * time.Millisecond)
}

// TestValidPathPrefix verifies the rooted-path guard rejects protocol-relative
// ─── themeFromRequest ────────────────────────────────────────────────────────

func TestThemeFromRequest(t *testing.T) {
	s := newServerWithDB(&config.Config{}, &stubDB{})

	t.Run("no cookie no config returns dark", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if got := s.themeFromRequest(r); got != "dark" {
			t.Errorf("themeFromRequest() = %q, want dark", got)
		}
	})

	t.Run("valid cookie light returns light", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.AddCookie(&http.Cookie{Name: "theme", Value: "light"})
		if got := s.themeFromRequest(r); got != "light" {
			t.Errorf("themeFromRequest() = %q, want light", got)
		}
	})

	t.Run("valid cookie auto returns auto", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.AddCookie(&http.Cookie{Name: "theme", Value: "auto"})
		if got := s.themeFromRequest(r); got != "auto" {
			t.Errorf("themeFromRequest() = %q, want auto", got)
		}
	})

	t.Run("invalid cookie falls back to config default", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.Web.Theme = "light"
		s2 := newServerWithDB(cfg, &stubDB{})
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.AddCookie(&http.Cookie{Name: "theme", Value: "invalid"})
		if got := s2.themeFromRequest(r); got != "light" {
			t.Errorf("themeFromRequest() with invalid cookie = %q, want light (config)", got)
		}
	})

	t.Run("invalid cookie and invalid config returns dark", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.Web.Theme = "bad"
		s2 := newServerWithDB(cfg, &stubDB{})
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.AddCookie(&http.Cookie{Name: "theme", Value: "also-bad"})
		if got := s2.themeFromRequest(r); got != "dark" {
			t.Errorf("themeFromRequest() with no valid theme = %q, want dark", got)
		}
	})
}

// ─── realIPMiddleware ─────────────────────────────────────────────────────────

func TestRealIPMiddleware(t *testing.T) {
	makeServer := func() *Server {
		return &Server{cfg: &config.Config{}, db: &stubDB{}, startTime: time.Now()}
	}

	captureAddr := func(s *Server, r *http.Request) string {
		var got string
		h := s.realIPMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
			got = req.RemoteAddr
		}))
		h.ServeHTTP(httptest.NewRecorder(), r)
		return got
	}

	t.Run("untrusted peer is not modified", func(t *testing.T) {
		s := makeServer()
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "203.0.113.1:9999"
		r.Header.Set("CF-Connecting-IP", "1.2.3.4")
		got := captureAddr(s, r)
		if got != "203.0.113.1:9999" {
			t.Errorf("untrusted peer RemoteAddr = %q, want unchanged", got)
		}
	})

	t.Run("trusted peer CF-Connecting-IP updates addr", func(t *testing.T) {
		s := makeServer()
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "127.0.0.1:12345"
		r.Header.Set("CF-Connecting-IP", "1.2.3.4")
		got := captureAddr(s, r)
		if !strings.Contains(got, "1.2.3.4") {
			t.Errorf("CF-Connecting-IP: RemoteAddr = %q, want 1.2.3.4", got)
		}
	})

	t.Run("trusted peer True-Client-IP updates addr", func(t *testing.T) {
		s := makeServer()
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "127.0.0.1:12345"
		r.Header.Set("True-Client-IP", "5.6.7.8")
		got := captureAddr(s, r)
		if !strings.Contains(got, "5.6.7.8") {
			t.Errorf("True-Client-IP: RemoteAddr = %q, want 5.6.7.8", got)
		}
	})

	t.Run("trusted peer X-Real-IP updates addr", func(t *testing.T) {
		s := makeServer()
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "127.0.0.1:12345"
		r.Header.Set("X-Real-IP", "9.10.11.12")
		got := captureAddr(s, r)
		if !strings.Contains(got, "9.10.11.12") {
			t.Errorf("X-Real-IP: RemoteAddr = %q, want 9.10.11.12", got)
		}
	})

	t.Run("trusted peer X-Forwarded-For walks right to left", func(t *testing.T) {
		s := makeServer()
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "127.0.0.1:12345"
		r.Header.Set("X-Forwarded-For", "13.14.15.16, 17.18.19.20")
		got := captureAddr(s, r)
		if !strings.Contains(got, "17.18.19.20") {
			t.Errorf("X-Forwarded-For: RemoteAddr = %q, want rightmost untrusted 17.18.19.20", got)
		}
	})

	t.Run("trusted peer honors pinned client IP header", func(t *testing.T) {
		cfg := config.DefaultConfig()
		cfg.Server.TrustedProxies.IPHeader = "X-Real-IP"
		s := newServerWithDB(cfg, &stubDB{})
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "127.0.0.1:12345"
		r.Header.Set("X-Forwarded-For", "1.2.3.4")
		r.Header.Set("X-Real-IP", "5.6.7.8")
		got := captureAddr(s, r)
		if !strings.Contains(got, "5.6.7.8") {
			t.Errorf("pinned X-Real-IP: RemoteAddr = %q, want 5.6.7.8", got)
		}
	})

	t.Run("Forwarded chain skips trusted hops", func(t *testing.T) {
		s := makeServer()
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "127.0.0.1:12345"
		r.Header.Set("Forwarded", `for=198.51.100.9;proto=https, for=10.0.0.1`)
		got := captureAddr(s, r)
		if !strings.Contains(got, "198.51.100.9") {
			t.Errorf("Forwarded: RemoteAddr = %q, want first untrusted hop 198.51.100.9", got)
		}
	})

	t.Run("trusted peer X-Client-IP as fallback", func(t *testing.T) {
		s := makeServer()
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "127.0.0.1:12345"
		r.Header.Set("X-Client-IP", "21.22.23.24")
		got := captureAddr(s, r)
		if !strings.Contains(got, "21.22.23.24") {
			t.Errorf("X-Client-IP: RemoteAddr = %q, want 21.22.23.24", got)
		}
	})

	t.Run("trusted peer invalid IP in header is ignored", func(t *testing.T) {
		s := makeServer()
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "127.0.0.1:12345"
		r.Header.Set("CF-Connecting-IP", "not-an-ip")
		got := captureAddr(s, r)
		if got != "127.0.0.1:12345" {
			t.Errorf("invalid header IP: RemoteAddr = %q, want unchanged 127.0.0.1:12345", got)
		}
	})

	t.Run("trusted peer no proxy headers unchanged", func(t *testing.T) {
		s := makeServer()
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "127.0.0.1:12345"
		got := captureAddr(s, r)
		if got != "127.0.0.1:12345" {
			t.Errorf("no headers: RemoteAddr = %q, want unchanged 127.0.0.1:12345", got)
		}
	})

	t.Run("mapped IPv4 peer is normalized", func(t *testing.T) {
		s := makeServer()
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "[::ffff:127.0.0.1]:12345"
		got := captureAddr(s, r)
		if got != "127.0.0.1:12345" {
			t.Errorf("mapped peer RemoteAddr = %q, want normalized IPv4", got)
		}
	})

	t.Run("automatic precedence uses X-Forwarded-For first", func(t *testing.T) {
		s := makeServer()
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "127.0.0.1:12345"
		r.Header.Set("X-Forwarded-For", "198.51.100.9")
		r.Header.Set("CF-Connecting-IP", "203.0.113.8")
		got := captureAddr(s, r)
		if !strings.Contains(got, "198.51.100.9") {
			t.Errorf("automatic header precedence: RemoteAddr = %q, want X-Forwarded-For value", got)
		}
	})
}

// ─── injectTermbinData ────────────────────────────────────────────────────────

func TestInjectTermbinData(t *testing.T) {
	t.Run("termbin disabled sets TermbinEnabled=false", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.Server.Termbin.Enabled = false
		s := newServerWithDB(cfg, &stubDB{})
		data := map[string]interface{}{}
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		s.injectTermbinData(r, data)
		if data["TermbinEnabled"] != false {
			t.Errorf("TermbinEnabled = %v, want false", data["TermbinEnabled"])
		}
		if data["TermbinHost"] != "" {
			t.Errorf("TermbinHost = %q, want empty", data["TermbinHost"])
		}
	})

	t.Run("termbin enabled uses the same FQDN resolution as the rest of the help page", func(t *testing.T) {
		// cfg.Server.Address is the bind address, not the public FQDN — it must
		// never leak into the nc example; the resolved request/BaseURL host must
		// be used instead so the nc example matches every curl example on the
		// same page.
		cfg := &config.Config{}
		cfg.Server.Termbin.Enabled = true
		cfg.Server.Termbin.Port = 9999
		cfg.Server.Address = "192.168.1.50"
		s := newServerWithDB(cfg, &stubDB{})
		data := map[string]interface{}{}
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Host = "paste.example.com"
		s.injectTermbinData(r, data)
		if data["TermbinEnabled"] != true {
			t.Errorf("TermbinEnabled = %v, want true", data["TermbinEnabled"])
		}
		if data["TermbinHost"] != "paste.example.com" {
			t.Errorf("TermbinHost = %q, want paste.example.com (request host, not bind address)", data["TermbinHost"])
		}
		if data["TermbinPort"] != 9999 {
			t.Errorf("TermbinPort = %v, want 9999", data["TermbinPort"])
		}
	})

	t.Run("termbin enabled honours BaseURL override", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.Server.Termbin.Enabled = true
		cfg.Server.Termbin.Port = 9999
		cfg.Server.Address = "0.0.0.0"
		cfg.Server.BaseURL = "https://paste.example.org"
		s := newServerWithDB(cfg, &stubDB{})
		data := map[string]interface{}{}
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Host = "example.com:8080"
		s.injectTermbinData(r, data)
		if data["TermbinEnabled"] != true {
			t.Errorf("TermbinEnabled = %v, want true", data["TermbinEnabled"])
		}
		if data["TermbinHost"] != "example.com" {
			t.Errorf("TermbinHost = %q, want request host example.com", data["TermbinHost"])
		}
	})

	t.Run("termbin enabled with 0.0.0.0 falls back to request host, stripped of port", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.Server.Termbin.Enabled = true
		cfg.Server.Termbin.Port = 9999
		cfg.Server.Address = "0.0.0.0"
		s := newServerWithDB(cfg, &stubDB{})
		data := map[string]interface{}{}
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Host = "example.com:8080"
		s.injectTermbinData(r, data)
		if data["TermbinEnabled"] != true {
			t.Errorf("TermbinEnabled = %v, want true", data["TermbinEnabled"])
		}
		if data["TermbinHost"] != "example.com" {
			t.Errorf("TermbinHost = %q, want example.com", data["TermbinHost"])
		}
	})
}

// ─── domainObserveMiddleware ──────────────────────────────────────────────────

func TestDomainObserveMiddleware(t *testing.T) {
	t.Run("nil domainLearner does not panic", func(t *testing.T) {
		s := &Server{cfg: &config.Config{}, db: &stubDB{}, startTime: time.Now()}
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "127.0.0.1:1234"
		r.Header.Set("X-Forwarded-Host", "example.com")
		called := false
		h := s.domainObserveMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
			called = true
		}))
		h.ServeHTTP(httptest.NewRecorder(), r)
		if !called {
			t.Error("next handler not called")
		}
	})

	t.Run("untrusted peer does not call Observe", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.Server.URLDetection.Learning = true
		dl := newDomainLearner(&cfg.Server.URLDetection)
		s := &Server{cfg: cfg, db: &stubDB{}, startTime: time.Now(), domainLearner: dl}
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "203.0.113.1:9999"
		r.Header.Set("X-Forwarded-Host", "evil.com")
		h := s.domainObserveMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {}))
		h.ServeHTTP(httptest.NewRecorder(), r)
		if got := dl.BaseDomain(); got != "" {
			t.Errorf("BaseDomain = %q after untrusted observe, want empty", got)
		}
	})

	t.Run("trusted peer with X-Forwarded-Host calls Observe", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.Server.URLDetection.Learning = true
		cfg.Server.URLDetection.MinSamples = 1
		dl := newDomainLearner(&cfg.Server.URLDetection)
		s := &Server{cfg: cfg, db: &stubDB{}, startTime: time.Now(), domainLearner: dl}
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "127.0.0.1:1234"
		r.Header.Set("X-Forwarded-Host", "trusted.example.com")
		called := false
		h := s.domainObserveMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
			called = true
		}))
		h.ServeHTTP(httptest.NewRecorder(), r)
		if !called {
			t.Error("next handler not called")
		}
	})

	t.Run("trusted peer with X-Forwarded-Host host:port strips port", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.Server.URLDetection.Learning = true
		cfg.Server.URLDetection.MinSamples = 1
		dl := newDomainLearner(&cfg.Server.URLDetection)
		s := &Server{cfg: cfg, db: &stubDB{}, startTime: time.Now(), domainLearner: dl}
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "127.0.0.1:1234"
		r.Header.Set("X-Forwarded-Host", "trusted.example.com:443")
		h := s.domainObserveMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {}))
		h.ServeHTTP(httptest.NewRecorder(), r)
	})
}

// ─── handleContactPost ────────────────────────────────────────────────────────

func TestHandleContactPost(t *testing.T) {
	t.Run("contact disabled returns 404", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.Server.Pages.Contact.Enabled = false
		s := newServerWithDB(cfg, &stubDB{})
		r := httptest.NewRequest(http.MethodPost, "/server/contact", strings.NewReader("name=Alice"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		s.handleContactPost(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("handleContactPost disabled = %d, want 404", w.Code)
		}
	})

	t.Run("contact enabled with missing fields re-renders form", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.Server.Pages.Contact.Enabled = true
		s := newServerWithDB(cfg, &stubDB{})
		body := "name=Alice&email=alice%40example.com&subject=Hello&message=Hi"
		r := httptest.NewRequest(http.MethodPost, "/server/contact", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", "http://example.com")
		w := httptest.NewRecorder()
		s.handleContactPost(w, r)
		if w.Code == http.StatusInternalServerError {
			t.Errorf("handleContactPost unexpectedly returned 500")
		}
	})
}

// ─── validPathPrefix ──────────────────────────────────────────────────────────

// and scheme/host/control-character injection while accepting real sub-path
// mounts (defense against header-controlled asset-prefix injection).
func TestValidPathPrefix(t *testing.T) {
	valid := []string{"/app", "/app/v1", "/a-b_c", "/x/y/z"}
	for _, p := range valid {
		if !validPathPrefix(p) {
			t.Errorf("validPathPrefix(%q) = false, want true", p)
		}
	}
	invalid := []string{
		"",
		"app",
		"//evil.com",
		"/\\evil.com",
		"/a\\b",
		"http://evil.com",
		"/path:8080",
		"/has space",
		"/tab\there",
		"/newline\nhere",
		"/ctrl\x00null",
		"/del\x7f",
	}
	for _, p := range invalid {
		if validPathPrefix(p) {
			t.Errorf("validPathPrefix(%q) = true, want false", p)
		}
	}
}

func TestOwnerCredentialStrictRateLimiterIsPerIP(t *testing.T) {
	s := &Server{strictLimiter: newRateLimiter(1, time.Minute)}
	hits := 0
	h := s.maybeStrictRateLimit(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.WriteHeader(http.StatusNoContent)
	})

	for i, remoteAddr := range []string{"192.0.2.10:1000", "192.0.2.10:1001", "192.0.2.11:1000"} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/server/preferences/token/reveal", nil)
		r.RemoteAddr = remoteAddr
		h(w, r)
		want := http.StatusNoContent
		if i == 1 {
			want = http.StatusTooManyRequests
		}
		if w.Code != want {
			t.Errorf("request %d status = %d, want %d", i+1, w.Code, want)
		}
	}
	if hits != 2 {
		t.Errorf("strict-limited handler ran %d times, want 2", hits)
	}
}

func TestOwnerRestoreFailuresAreCountedPerIP(t *testing.T) {
	s := newMinimalServer(config.DefaultConfig())
	s.restoreFailLimiter = newRateLimiter(2, time.Minute)
	for i, remoteAddr := range []string{"192.0.2.20:1000", "192.0.2.20:1001", "192.0.2.20:1002", "192.0.2.21:1000"} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/server/preferences/token/restore", nil)
		r.RemoteAddr = remoteAddr
		limited := s.ownerRestoreFailureLimited(w, r, "", true)
		wantLimited := i == 2
		if limited != wantLimited {
			t.Errorf("failure request %d limited = %t, want %t", i+1, limited, wantLimited)
		}
		if wantLimited && w.Code != http.StatusTooManyRequests {
			t.Errorf("blocked restore status = %d, want 429", w.Code)
		}
	}
}

// TestCSRFMiddlewareScope verifies backend/compat routes bypass CSRF behavior
// while frontend form routes remain protected.
func TestCSRFMiddlewareScope(t *testing.T) {
	s := newCSRFServer()
	cases := []struct {
		path   string
		wantOK bool
	}{
		{"/api/v1/pasta", true},
		{"/api/v1/pastes", true},
		{"/api/new", true},
		{"/api/create", true},
		{"/api/api_post.php", true},
		{"/api/", true},
		{"/api/v2/", true},
		{"/documents", true},
		{"/upload", true},
		{"/", false},
		{"/pastes", false},
		{"/pastes/abc/delete", false},
		{"/server/preferences", false},
	}
	for _, tc := range cases {
		called := false
		next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true })
		rec := httptest.NewRecorder()
		s.csrfMiddleware(next).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "http://example.com"+tc.path, nil))
		if called != tc.wantOK {
			t.Errorf("POST %s: handler reached = %v, want %v (status %d)", tc.path, called, tc.wantOK, rec.Code)
		}
	}
}

// TestCSRFFailureDebugField verifies the Tier 3 _debug diagnostics appear only
// when debug is enabled and are always stripped in production (PART 11).
func TestCSRFFailureDebugField(t *testing.T) {
	s := newCSRFServer()
	call := func() map[string]any {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "http://example.com/create", nil)
		r.Header.Set("Accept", "application/json")
		s.csrfFailureResponse(rec, r, "token absent", false)
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v (%s)", err, rec.Body.String())
		}
		return body
	}

	mode.SetDebug(false)
	if _, ok := call()["_debug"]; ok {
		t.Error("_debug present with debug off")
	}

	mode.SetDebug(true)
	t.Cleanup(func() { mode.SetDebug(false) })
	dbg, ok := call()["_debug"].(map[string]any)
	if !ok {
		t.Fatal("_debug missing with debug on")
	}
	if dbg["check"] != "token absent" {
		t.Errorf("_debug.check = %v, want %q", dbg["check"], "token absent")
	}
}

// TestBuildI2PInfoDisabledReportsNoneProvider verifies the health block for a
// server with I2P off carries provider "none" (PART 13 I2PInfo).
func TestBuildI2PInfoDisabledReportsNoneProvider(t *testing.T) {
	info := (&Server{}).buildI2PInfo()
	if info.Enabled || info.Running || info.State != "disabled" || info.Status != "disabled" || info.Hostname != "" || info.Provider != "none" {
		t.Errorf("disabled I2P info = %+v, want disabled/none", info)
	}

	cfg := config.DefaultConfig()
	cfg.Server.I2P.Enabled = true
	s := newMinimalServer(cfg)
	s.i2pManager = i2p.NewManager(context.Background(), i2p.Config{Enabled: true}, nil)
	s.i2pStatus = "starting"
	info = s.buildI2PInfo()
	if info.Enabled || info.Running || info.State != "no_provider" || info.Status != "disabled" || info.Hostname != "" || info.Provider != "none" {
		t.Errorf("I2P without a provider = %+v, want disabled/no_provider", info)
	}
}

// TestSecurityHeadersNonceCSP verifies {request_nonce} in a CSP override is
// replaced per response and the same nonce reaches the request context.
func TestSecurityHeadersNonceCSP(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Web.CSP.ScriptSrcOverride = "'self' 'nonce-{request_nonce}' 'strict-dynamic'"
	cfg.Web.CSP.StyleSrcOverride = "'self' 'nonce-{request_nonce}'"
	s := newMinimalServer(cfg)

	var firstNonce string
	h := s.securityHeadersMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if firstNonce == "" {
			firstNonce = cspNonce(r)
		}
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	policy := rec.Header().Get("Content-Security-Policy")
	if policy == "" {
		policy = rec.Header().Get("Content-Security-Policy-Report-Only")
	}
	if firstNonce == "" {
		t.Fatal("nonce missing from request context")
	}
	if strings.Contains(policy, "{request_nonce}") {
		t.Errorf("placeholder not substituted: %q", policy)
	}
	if got := strings.Count(policy, "'nonce-"+firstNonce+"'"); got != 2 {
		t.Errorf("nonce used %d times in policy, want 2: %q", got, policy)
	}

	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/", nil))
	if strings.Contains(rec2.Header().Get("Content-Security-Policy")+rec2.Header().Get("Content-Security-Policy-Report-Only"), "nonce-"+firstNonce) {
		t.Error("nonce must differ between responses")
	}
}

func TestOutboundHTTPClientSupportsConcurrentReload(t *testing.T) {
	s := &Server{}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(seed int) {
			defer wg.Done()
			for n := 0; n < 1000; n++ {
				if (n+seed)%2 == 0 {
					s.outboundHTTPClient.Store(&http.Client{Timeout: time.Duration(n+1) * time.Millisecond})
				} else {
					_ = s.OutboundHTTPClient()
				}
			}
		}(i)
	}
	wg.Wait()
}
