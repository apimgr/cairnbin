package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// ─── AuthStubRedirect ─────────────────────────────────────────────────────────

func TestAuthStubRedirect(t *testing.T) {
	for _, tc := range []struct {
		method       string
		status       int
		cacheControl string
	}{
		{method: http.MethodGet, status: http.StatusFound},
		{method: http.MethodPost, status: http.StatusSeeOther, cacheControl: "no-store"},
	} {
		t.Run(tc.method, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "/login", nil)
			rr := httptest.NewRecorder()

			AuthStubRedirect(rr, req)

			if rr.Code != tc.status {
				t.Errorf("AuthStubRedirect: got status %d, want %d", rr.Code, tc.status)
			}
			if loc := rr.Header().Get("Location"); loc != "/" {
				t.Errorf("AuthStubRedirect: Location = %q; want /", loc)
			}
			if got := rr.Header().Get("Cache-Control"); got != tc.cacheControl {
				t.Errorf("AuthStubRedirect: Cache-Control = %q; want %q", got, tc.cacheControl)
			}
		})
	}
}
