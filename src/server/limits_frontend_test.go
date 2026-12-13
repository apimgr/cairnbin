package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRejectMaxActiveRequestRendersThemedPageForBrowser(t *testing.T) {
	s := newErrorTestServer(t)
	request := httptest.NewRequest(http.MethodGet, "/pastes", nil)
	request.Header.Set("Accept", "text/html")
	response := httptest.NewRecorder()

	s.rejectMaxActiveRequest(response, request)

	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusServiceUnavailable)
	}
	if contentType := response.Header().Get("Content-Type"); !strings.Contains(contentType, "text/html") {
		t.Fatalf("content type = %q, want themed HTML", contentType)
	}
	if response.Header().Get("Retry-After") != "1" {
		t.Fatalf("Retry-After = %q, want 1", response.Header().Get("Retry-After"))
	}
	for _, want := range []string{`class="theme-dark"`, "Service unavailable", `href="/"`} {
		if !strings.Contains(response.Body.String(), want) {
			t.Errorf("themed capacity error page is missing %q", want)
		}
	}
}
