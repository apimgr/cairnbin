package server

import (
	"net/http"
	"strings"
)

// apiCacheControlMiddleware defaults API-class responses to private storage.
// A handler may opt into the public response cache only when it implements the
// PART 9 cache scope and emits its matching 30-second policy itself.
func apiCacheControlMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api" || r.URL.Path == "/mcp" {
			w.Header().Set("Cache-Control", "private, no-store")
		}
		next.ServeHTTP(w, r)
	})
}
