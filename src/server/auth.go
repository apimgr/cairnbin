package server

import (
	"context"
	"crypto/sha256"
	"net/http"
	"strconv"
	"strings"
)

// ctxKeyAuthToken carries the bearer/API token presented with the request.
const ctxKeyAuthToken ctxKeyType = 101

// ctxKeyAuthSource records where the token came from, for audit logging and
// metric labelling.
const ctxKeyAuthSource ctxKeyType = 102
const ctxKeyOwnerTokenScope ctxKeyType = 103

// extractRequestToken returns the token presented with the request and the
// name of its source. It returns empty strings when no valid bearer token is
// present. Cookies are deliberately never consulted: API routes must not honour ambient authority
// (PART 8), and the web routes that do accept the owner-token cookie read it
// explicitly in their own handlers.
func extractRequestToken(r *http.Request) (string, string) {
	v := strings.TrimSpace(r.Header.Get("Authorization"))
	const prefix = "bearer "
	if len(v) > len(prefix) && strings.EqualFold(v[:len(prefix)], prefix) {
		if tok := strings.TrimSpace(v[len(prefix):]); tok != "" {
			return tok, "authorization"
		}
	}
	return "", ""
}

// TokenFromContext returns the token attached by authMiddleware and the source
// it was read from. Both are empty when the request presented no credentials.
func TokenFromContext(ctx context.Context) (string, string) {
	tok, _ := ctx.Value(ctxKeyAuthToken).(string)
	src, _ := ctx.Value(ctxKeyAuthSource).(string)
	return tok, src
}

func ownerTokenScopeFromContext(ctx context.Context) string {
	scope, _ := ctx.Value(ctxKeyOwnerTokenScope).(string)
	return scope
}

// authMiddleware resolves the request credential and enforces linked-token
// method scope on API routes. Unauthenticated public routes remain unchanged.
func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, source := extractRequestToken(r)
		if s.authFailureLimiter != nil {
			key := "ip:" + clientIP(r) + ":auth_failures"
			if s.authFailureLimiter.limited(key) {
				s.writeAuthFailureLimit(w, r)
				return
			}
			if token != "" && !s.validBearer(r) {
				allowed, retry := s.authFailureLimiter.allowWithRetry(key)
				if !allowed {
					seconds := int(retry.Seconds())
					if seconds < 1 {
						seconds = 1
					}
					w.Header().Set("Retry-After", strconv.Itoa(seconds))
					writeAPIError(w, r, http.StatusTooManyRequests, "RATE_LIMITED", "errors.rate_limited")
					return
				}
			}
		}
		if token == "" {
			next.ServeHTTP(w, r)
			return
		}
		ctx := context.WithValue(r.Context(), ctxKeyAuthToken, token)
		ctx = context.WithValue(ctx, ctxKeyAuthSource, source)
		if strings.HasPrefix(r.URL.Path, "/api/") {
			if db, ok := s.ownerDB(); ok {
				record, err := db.GetOwnerTokenByHashReadOnly(sha256.Sum256([]byte(token)))
				if err == nil && record.Scope != "" {
					ctx = context.WithValue(ctx, ctxKeyOwnerTokenScope, record.Scope)
					preferencesPath := "/api/" + s.apiVersion() + "/server/preferences"
					isPreferencesRoute := r.URL.Path == preferencesPath || strings.HasPrefix(r.URL.Path, preferencesPath+"/")
					if record.Scope == "read" && !readOnlyHTTPMethod(r.Method) && !strings.HasSuffix(r.URL.Path, "/server/mcp") && !isPreferencesRoute {
						w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope"`)
						writeAPIError(w, r, http.StatusForbidden, "FORBIDDEN", "errors.forbidden")
						return
					}
				}
			}
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func readOnlyHTTPMethod(method string) bool {
	return method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
}

func (s *Server) writeAuthFailureLimit(w http.ResponseWriter, r *http.Request) {
	seconds := int(s.authFailureLimiter.window.Seconds())
	if seconds < 1 {
		seconds = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	writeAPIError(w, r, http.StatusTooManyRequests, "RATE_LIMITED", "errors.rate_limited")
}
