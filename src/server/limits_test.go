package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"github.com/apimgr/cairnbin/src/config"
)

func TestMaxActiveRequests(t *testing.T) {
	cpuDefault := runtime.NumCPU() * 64
	if cpuDefault < 32 {
		cpuDefault = 32
	}
	if cpuDefault > 4096 {
		cpuDefault = 4096
	}
	cases := []struct {
		name     string
		override *int
		want     int
	}{
		{name: "CPU default", want: cpuDefault},
		{name: "valid override", override: intPointer(7), want: 7},
		{name: "maximum override", override: intPointer(65536), want: 65536},
		{name: "invalid override falls back", override: intPointer(0), want: cpuDefault},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := maxActiveRequests(tc.override); got != tc.want {
				t.Fatalf("maxActiveRequests() = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestMaxActiveRequestsRejectsWithoutQueueing(t *testing.T) {
	limit := 1
	cfg := config.DefaultConfig()
	cfg.Server.Limits.MaxActiveRequests = &limit
	s := &Server{cfg: cfg}
	started := make(chan struct{})
	release := make(chan struct{})
	handler := s.maxActiveRequestsMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		w.WriteHeader(http.StatusNoContent)
	}))
	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	}()
	<-started

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/pastes", nil))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("rejected status = %d, want %d", response.Code, http.StatusServiceUnavailable)
	}
	if response.Header().Get("Retry-After") != "1" {
		t.Fatalf("Retry-After = %q, want 1", response.Header().Get("Retry-After"))
	}
	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("API capacity error is not JSON: %v", err)
	}
	if body["error"] != "SERVICE_UNAVAILABLE" {
		t.Fatalf("API capacity error = %#v, want SERVICE_UNAVAILABLE", body["error"])
	}

	close(release)
	<-firstDone
	if got := s.activeRequests.Load(); got != 0 {
		t.Fatalf("active requests after handler completion = %d, want 0", got)
	}
}

func TestMaxRequestBodyRejectsOversizedDeclaredLength(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.Limits.MaxBodySize = 3
	s := &Server{cfg: cfg}
	handler := s.maxRequestBodyMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("handler ran for a request larger than max_body_size")
	}))
	request := httptest.NewRequest(http.MethodPost, "/api/v1/pastes", strings.NewReader("four"))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d, want %d", response.Code, http.StatusRequestEntityTooLarge)
	}
	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("oversized body error is not JSON: %v", err)
	}
	if body["error"] != "CONTENT_TOO_LARGE" {
		t.Fatalf("oversized body error = %#v, want CONTENT_TOO_LARGE", body["error"])
	}
}

func TestMaxRequestBodyRejectsOversizedChunkedRequest(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.Limits.MaxBodySize = 3
	s := &Server{cfg: cfg}
	handler := s.maxRequestBodyMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("handler ran for a chunked request larger than max_body_size")
	}))
	request := httptest.NewRequest(http.MethodPost, "/api/v1/pastes", strings.NewReader("four"))
	request.ContentLength = -1
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized chunked body status = %d, want %d", response.Code, http.StatusRequestEntityTooLarge)
	}
	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("oversized chunked body error is not JSON: %v", err)
	}
	if body["error"] != "CONTENT_TOO_LARGE" {
		t.Fatalf("oversized chunked body error = %#v, want CONTENT_TOO_LARGE", body["error"])
	}
}

func intPointer(value int) *int {
	return &value
}
