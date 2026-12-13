package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apimgr/cairnbin/src/health"
)

func TestMaintenanceMiddlewareRendersThemedPageForBrowserWrite(t *testing.T) {
	s := newErrorTestServer(t)
	s.maintenance = health.New(health.Config{SelfHealingEnabled: true})
	s.maintenance.Enter(health.ReasonDatabaseConnection, "Database connection failed")
	req := httptest.NewRequest(http.MethodPost, "/pastes", nil)
	req.Header.Set("Accept", "text/html")
	response := httptest.NewRecorder()

	s.maintenanceMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("write handler ran during maintenance")
	})).ServeHTTP(response, req)

	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusServiceUnavailable)
	}
	if contentType := response.Header().Get("Content-Type"); !strings.Contains(contentType, "text/html") {
		t.Fatalf("content type = %q, want themed HTML", contentType)
	}
	for _, want := range []string{`class="theme-dark"`, "Service unavailable", `href="/"`} {
		if !strings.Contains(response.Body.String(), want) {
			t.Errorf("themed maintenance page is missing %q", want)
		}
	}
	if response.Header().Get("X-Maintenance-Mode") != "true" || response.Header().Get("X-Maintenance-Reason") != health.ReasonDatabaseConnection || response.Header().Get("Retry-After") == "" {
		t.Errorf("maintenance headers = %v", response.Header())
	}
}
