package server

import (
	"net/http"
	"strings"
	"time"
)

// authFailureFloor is the minimum time a covered authentication response takes
// (PART 11 "Identical auth response timing"): padding outcomes to the same
// floor stops an attacker telling "no such token" from "wrong owner" by timing.
const authFailureFloor = 100 * time.Millisecond

// authFloorWriter delays a covered response header until
// authFailureFloor has elapsed since the request started.
type authFloorWriter struct {
	http.ResponseWriter
	start   time.Time
	padFor  func(status int) bool
	started bool
}

// WriteHeader pads covered statuses to the floor, then forwards the header.
func (w *authFloorWriter) WriteHeader(status int) {
	if !w.started {
		w.started = true
		if w.padFor(status) {
			if remaining := authFailureFloor - time.Since(w.start); remaining > 0 {
				time.Sleep(remaining)
			}
		}
	}
	w.ResponseWriter.WriteHeader(status)
}

// Write ensures an implicit 200 still goes through WriteHeader exactly once.
func (w *authFloorWriter) Write(b []byte) (int, error) {
	if !w.started {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

// Flush forwards to the underlying writer when it supports flushing.
func (w *authFloorWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *authFloorWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// authFailureFloorMiddleware pads both outcomes on credential-dependent paths,
// so success does not reveal a faster path than failure. Missing-credential
// 401/403 responses and credentialed mutating 404 responses are padded too.
func (s *Server) authFailureFloorMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mutating := r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions
		presented := hasBearerCredential(r)
		if cookie, err := r.Cookie(ownerCookieName); err == nil && cookie.Value != "" {
			presented = true
		}
		if strings.TrimSpace(r.URL.Query().Get("security_id")) != "" {
			presented = true
		}
		path := strings.TrimRight(r.URL.Path, "/")
		securityContact := strings.HasSuffix(path, "/server/contact")
		authSensitivePath := strings.Contains(path, "/server/preferences") ||
			strings.HasSuffix(path, "/server/auth/check") || strings.Contains(path, "/pastes/")
		if mutating {
			tok, _ := extractRequestToken(r)
			presented = presented || tok != ""
		}
		fw := &authFloorWriter{
			ResponseWriter: w,
			start:          time.Now(),
			padFor: func(status int) bool {
				if status == http.StatusTooManyRequests {
					return false
				}
				return status == http.StatusUnauthorized || status == http.StatusForbidden || securityContact ||
					(presented && authSensitivePath) || (status == http.StatusNotFound && mutating && presented)
			},
		}
		next.ServeHTTP(fw, r)
	})
}
