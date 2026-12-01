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
}
