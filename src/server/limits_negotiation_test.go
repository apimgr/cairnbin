package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRejectMaxActiveRequestReturnsPlainTextForTextClient(t *testing.T) {
	s := newErrorTestServer(t)
	request := httptest.NewRequest(http.MethodGet, "/pastes", nil)
	request.Header.Set("Accept", "text/plain")
	response := httptest.NewRecorder()

	s.rejectMaxActiveRequest(response, request)

	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusServiceUnavailable)
	}
	if contentType := response.Header().Get("Content-Type"); contentType != "text/plain; charset=utf-8" {
		t.Fatalf("content type = %q, want text/plain", contentType)
	}
	if got, want := response.Body.String(), "ERROR: MAINTENANCE: Service unavailable\n"; got != want {
		t.Fatalf("body = %q, want %q", got, want)
	}
}
