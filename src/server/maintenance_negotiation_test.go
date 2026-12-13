package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apimgr/cairnbin/src/health"
)

func TestMaintenanceMiddlewareReturnsPlainTextForTextClient(t *testing.T) {
	s := newErrorTestServer(t)
	s.maintenance = health.New(health.Config{SelfHealingEnabled: true})
	s.maintenance.Enter(health.ReasonDatabaseConnection, "Database connection failed")
	request := httptest.NewRequest(http.MethodPost, "/pastes", nil)
	request.Header.Set("Accept", "text/plain")
	response := httptest.NewRecorder()

	s.maintenanceMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("write handler ran during maintenance")
	})).ServeHTTP(response, request)

	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusServiceUnavailable)
	}
	if contentType := response.Header().Get("Content-Type"); !strings.Contains(contentType, "text/plain") {
		t.Fatalf("content type = %q, want text/plain", contentType)
	}
	if got, want := response.Body.String(), "ERROR: MAINTENANCE: Service unavailable\n"; got != want {
		t.Fatalf("body = %q, want %q", got, want)
	}
}

func TestDatabaseSyncMaintenanceOmitsSelfHealingDetail(t *testing.T) {
	s := &Server{db: mirrorStateStub{stubDB: &stubDB{fallbackAvailable: true}, syncing: true}}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/pastes", nil)
	request.Header.Set("Accept", "application/json")
	response := httptest.NewRecorder()

	s.maintenanceMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("write handler ran during database sync")
	})).ServeHTTP(response, request)

	var body struct {
		Details map[string]any `json:"details"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode maintenance response: %v", err)
	}
	if _, ok := body.Details["self_healing"]; ok {
		t.Errorf("database_sync details include self_healing: %v", body.Details)
	}
}
