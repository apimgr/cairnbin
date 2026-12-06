package server

import (
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/apimgr/cairnbin/src/config"
)

func newErrorTestServer(t *testing.T) *Server {
	t.Helper()
	s := &Server{
		cfg:       &config.Config{Web: config.WebConfig{SiteTitle: "Cairnbin", Theme: "dark"}},
		version:   "test",
		buildDate: "2026-01-01",
	}
	tmpl, err := s.buildTemplates()
	if err != nil {
		t.Fatalf("build templates: %v", err)
	}
	s.templates = tmpl
	return s
}

func TestErrorCodeForStatus(t *testing.T) {
	cases := map[int]string{
		http.StatusBadRequest:          "BAD_REQUEST",
		http.StatusUnauthorized:        "UNAUTHORIZED",
		http.StatusForbidden:           "FORBIDDEN",
		http.StatusNotFound:            "NOT_FOUND",
		http.StatusMethodNotAllowed:    "METHOD_NOT_ALLOWED",
		http.StatusConflict:            "CONFLICT",
		http.StatusTooManyRequests:     "RATE_LIMITED",
		http.StatusBadGateway:          "BAD_GATEWAY",
		http.StatusServiceUnavailable:  "MAINTENANCE",
		http.StatusInternalServerError: "SERVER_ERROR",
		http.StatusTeapot:              "SERVER_ERROR",
	}
	for status, want := range cases {
		if got := errorCodeForStatus(status); got != want {
			t.Errorf("status %d: got %q, want %q", status, got, want)
		}
	}
}

func TestRenderErrorPageJSON(t *testing.T) {
	s := newErrorTestServer(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/missing", nil)
	req.Header.Set("Accept", "application/json")

	s.renderErrorPage(rec, req, http.StatusNotFound, "gone")

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status: got %d, want 404", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Errorf("content-type: got %q", ct)
	}
	body := rec.Body.String()
	for _, want := range []string{`"ok": false`, `"error": "NOT_FOUND"`, `"message": "gone"`} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q: %s", want, body)
		}
	}
}

func TestRenderErrorPageHTML(t *testing.T) {
	s := newErrorTestServer(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/missing", nil)
	req.Header.Set("Accept", "text/html")

	s.renderErrorPage(rec, req, http.StatusNotFound, "no such paste")

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status: got %d, want 404", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Errorf("content-type: got %q", ct)
	}
	body := rec.Body.String()
	for _, want := range []string{"404", "Not Found", "no such paste", `class="theme-dark"`, "Cairnbin"} {
		if !strings.Contains(body, want) {
			t.Errorf("html body missing %q", want)
		}
	}
	for _, want := range []string{
		"\n  <meta charset=\"UTF-8\">",
		"\n  <title>404 Not Found",
		"\n  <a href=\"#main-content\"",
		"\n<main id=\"main-content\" class=\"site-main\">",
		`<section class="stack text-center" aria-labelledby="error-title">`,
		`<h1 class="page-title" id="error-title">404</h1>`,
		`<p class="page-lead">Not Found</p>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("HTML must retain two-space nesting %q", want)
		}
	}
	if strings.Contains(body, `class="section-card"`) || strings.Contains(body, `class="container container-sm"`) {
		t.Error("error page must follow the shared stack layout without a wrapper card")
	}
}

func TestRenderErrorPageDefaultMessage(t *testing.T) {
	s := newErrorTestServer(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req.Header.Set("Accept", "application/json")

	s.renderErrorPage(rec, req, http.StatusInternalServerError, "")

	if !strings.Contains(rec.Body.String(), "Internal Server Error") {
		t.Errorf("expected default status text in body: %s", rec.Body.String())
	}
}

func TestRenderErrorPageNoTemplatesFallback(t *testing.T) {
	s := &Server{cfg: &config.Config{Web: config.WebConfig{SiteTitle: "P", Theme: "dark"}}}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req.Header.Set("Accept", "text/html")

	s.renderErrorPage(rec, req, http.StatusNotFound, "boom")

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status: got %d, want 404", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Errorf("browser fallback content-type = %q, want HTML", ct)
	}
	if !strings.Contains(rec.Body.String(), "<!DOCTYPE html>") || strings.Contains(rec.Body.String(), `"ok":false`) {
		t.Errorf("browser fallback should be minimal HTML: %s", rec.Body.String())
	}
}

func TestRecovererRendersThemed500(t *testing.T) {
	s := newErrorTestServer(t)
	log.SetOutput(io.Discard)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	h := s.recoverer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept", "text/html")

	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status: got %d, want 500", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "500") {
		t.Errorf("expected themed 500 page")
	}
}

// TestRenderFallbackError verifies the last-resort error response honors
// content negotiation using plain strings only.
func TestRenderFallbackError(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/x", nil)
	r.Header.Set("Accept", "text/html")
	w := httptest.NewRecorder()
	renderFallbackError(w, r, http.StatusInternalServerError)
	if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "<h1>500 Internal Server Error</h1>") {
		t.Errorf("html fallback = %d %q", w.Code, w.Body.String())
	}

	r = httptest.NewRequest(http.MethodGet, "/x", nil)
	r.Header.Set("Accept", "application/json")
	w = httptest.NewRecorder()
	renderFallbackError(w, r, http.StatusInternalServerError)
	if w.Header().Get("Content-Type") != "application/json" || !strings.Contains(w.Body.String(), `"error":"SERVER_ERROR"`) || !strings.HasSuffix(w.Body.String(), "\n") {
		t.Errorf("json fallback = %q", w.Body.String())
	}
}
