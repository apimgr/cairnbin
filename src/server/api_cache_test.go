package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAPICacheControlMiddleware(t *testing.T) {
	tests := []struct {
		name       string
		path       string
		wantHeader string
	}{
		{name: "versioned API", path: "/api/v1/server/healthz", wantHeader: "private, no-store"},
		{name: "API alias", path: "/api/healthz", wantHeader: "private, no-store"},
		{name: "API root", path: "/api", wantHeader: "private, no-store"},
		{name: "MCP root alias", path: "/mcp", wantHeader: "private, no-store"},
		{name: "web route", path: "/server/healthz", wantHeader: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := apiCacheControlMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			}))
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			handler.ServeHTTP(rec, req)
			if got := rec.Header().Get("Cache-Control"); got != tt.wantHeader {
				t.Fatalf("Cache-Control = %q, want %q", got, tt.wantHeader)
			}
		})
	}
}
