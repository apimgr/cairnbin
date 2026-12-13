package metric

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestServiceHandlerGrafana(t *testing.T) {
	c := NewWithOptions(Options{
		Version: "1.0.0", Commit: "abc", BuildDate: "2024-01-01",
		StartTime: time.Now(), IncludeRuntime: true,
		ServiceTokens: map[string]string{ServiceGrafana: "graf-token"},
	})
	req := httptest.NewRequest(http.MethodGet, "/server/metrics/grafana", nil)
	req.Header.Set("Authorization", "Bearer graf-token")
	rec := httptest.NewRecorder()
	c.ServiceHandler(ServiceGrafana).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	var dash map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &dash); err != nil {
		t.Fatalf("dashboard response is not JSON: %v", err)
	}
	for _, key := range []string{"uid", "title", "panels", "schemaVersion"} {
		if _, ok := dash[key]; !ok {
			t.Errorf("dashboard is missing required key %q", key)
		}
	}
	if got := dash["schemaVersion"]; got != float64(42) {
		t.Errorf("schemaVersion = %v, want Grafana 12 schema 42", got)
	}
}

func TestServiceHandlerLokiDeliveryStatusUsesItsOwnToken(t *testing.T) {
	c := NewWithOptions(Options{
		Version: "1.0.0", StartTime: time.Now(),
		ServiceTokens: map[string]string{ServiceLoki: "loki-pull-token"},
	})
	c.SetLokiStatusProvider(func() any {
		return map[string]any{
			"enabled": true, "state": "idle", "queue_depth": 0,
			"last_success_at": nil, "last_failure_code": nil,
		}
	})
	handler := c.ServiceHandler(ServiceLoki)
	unauthorized := httptest.NewRecorder()
	handler.ServeHTTP(unauthorized, httptest.NewRequest(http.MethodGet, "/server/metrics/loki", nil))
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", unauthorized.Code)
	}

	request := httptest.NewRequest(http.MethodGet, "/server/metrics/loki", nil)
	request.Header.Set("Authorization", "Bearer loki-pull-token")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("authenticated response = %d %q", response.Code, response.Header().Get("Content-Type"))
	}
	var status map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil {
		t.Fatalf("status response is not JSON: %v", err)
	}
	want := []string{"enabled", "state", "queue_depth", "last_success_at", "last_failure_code"}
	if len(status) != len(want) {
		t.Fatalf("status keys = %#v, want exactly %#v", status, want)
	}
	for _, key := range want {
		if _, ok := status[key]; !ok {
			t.Errorf("status is missing %q", key)
		}
	}
}
