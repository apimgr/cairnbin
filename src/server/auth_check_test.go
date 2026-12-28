package server

import (
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/apimgr/cairnbin/src/config"
)

func TestAuthCheckRejectsMissingAndInvalidBearer(t *testing.T) {
	s := New(&stubDB{}, config.DefaultConfig(), nil, "1.0.0", "abc", "now", t.TempDir(), t.TempDir())
	for _, authorization := range []string{"", "Basic abc", "Bearer invalid"} {
		r := httptest.NewRequest("GET", "/api/v1/server/auth/check", nil)
		if authorization != "" {
			r.Header.Set("Authorization", authorization)
		}
		w := httptest.NewRecorder()
		s.router.ServeHTTP(w, r)
		if w.Code != 401 || (authorization != "" && strings.Contains(w.Body.String(), authorization)) {
			t.Errorf("authorization %q: status=%d response=%q", authorization, w.Code, w.Body.String())
		}
	}
}

func TestInvalidBearerLockoutBlocksValidCredentialByIP(t *testing.T) {
	valid := "operator-secret"
	s := &Server{authFailureLimiter: newRateLimiter(2, time.Minute), operatorTokenHash: sha256.Sum256([]byte(valid))}
	handler := s.authMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	for i := 0; i < 2; i++ {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/pastes", nil)
		r.Header.Set("Authorization", "Bearer invalid-token")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("invalid request %d status=%d, want request to reach route", i+1, w.Code)
		}
	}
	anonymous := httptest.NewRequest(http.MethodGet, "/api/v1/pastes", nil)
	anonymousResult := httptest.NewRecorder()
	handler.ServeHTTP(anonymousResult, anonymous)
	if anonymousResult.Code != http.StatusTooManyRequests || anonymousResult.Header().Get("Retry-After") == "" {
		t.Fatalf("anonymous request during lockout status=%d retry=%q", anonymousResult.Code, anonymousResult.Header().Get("Retry-After"))
	}
	r := httptest.NewRequest(http.MethodGet, "/api/v1/pastes", nil)
	r.Header.Set("Authorization", "Bearer "+valid)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("valid credential during lockout status=%d retry=%q body=%s", w.Code, w.Header().Get("Retry-After"), w.Body.String())
	}
}

func TestRequireOperatorTokenRejectsOwnerTokenWithForbidden(t *testing.T) {
	s, ownerToken := ownerTokenTestServer(t)
	s.operatorTokenHash = sha256.Sum256([]byte("operator-token"))
	request := httptest.NewRequest(http.MethodPost, "/api/v1/server/schedulers/task/enable", nil)
	request.Header.Set("Authorization", "Bearer "+ownerToken)
	response := httptest.NewRecorder()
	s.requireOperatorToken(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("owner token reached operator-only handler")
	})).ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("owner token status=%d, want %d; body=%s", response.Code, http.StatusForbidden, response.Body.String())
	}
	if got := response.Header().Get("WWW-Authenticate"); got != `Bearer error="insufficient_scope"` {
		t.Fatalf("WWW-Authenticate=%q, want insufficient_scope", got)
	}
}

func TestAuthCheckReturnsOperatorKindWithoutToken(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.Token = "operator-secret-value"
	s := New(&stubDB{}, cfg, nil, "1.0.0", "abc", "now", t.TempDir(), t.TempDir())
	for _, scheme := range []string{"Bearer", "bearer", "BEARER", "bEaReR"} {
		r := httptest.NewRequest("GET", "/api/v1/server/auth/check", nil)
		r.Header.Set("Authorization", scheme+" "+cfg.Server.Token)
		w := httptest.NewRecorder()
		s.router.ServeHTTP(w, r)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"kind"`) || !strings.Contains(w.Body.String(), `"operator"`) || strings.Contains(w.Body.String(), cfg.Server.Token) {
			t.Fatalf("scheme %q operator check status=%d response=%q", scheme, w.Code, w.Body.String())
		}
	}
}

func TestSharedAuthFailureBudgets(t *testing.T) {
	t.Run("existing token prefix", func(t *testing.T) {
		db := &stubDB{apiTokenPrefixes: map[string]bool{"own_abcd": true, "own_efgh": true}}
		s := &Server{
			db:                db,
			authPrefixLimiter: newRateLimiter(2, time.Minute),
			authGlobalLimiter: newRateLimiter(20, time.Minute),
		}
		if _, limited := s.recordSharedAuthFailure("own_abcd" + strings.Repeat("1", 28)); limited {
			t.Fatal("first same-prefix failure was limited")
		}
		if _, limited := s.recordSharedAuthFailure("own_efgh" + strings.Repeat("1", 28)); limited {
			t.Fatal("different existing prefix was blocked by the first prefix budget")
		}
		if _, limited := s.recordSharedAuthFailure("own_abcd" + strings.Repeat("1", 27)); limited {
			t.Fatal("malformed token consumed the existing-prefix budget")
		}
		if _, limited := s.recordSharedAuthFailure("own_abcd" + strings.Repeat("1", 28)); limited {
			t.Fatal("valid-format token hit the prefix budget before its configured limit")
		}
		if _, limited := s.recordSharedAuthFailure("own_abcd" + strings.Repeat("1", 28)); !limited {
			t.Fatal("prefix budget did not limit the first attempt past its configured limit")
		}
	})

	t.Run("global failures", func(t *testing.T) {
		s := &Server{authGlobalLimiter: newRateLimiter(1, time.Minute)}
		if _, limited := s.recordSharedAuthFailure("malformed"); limited {
			t.Fatal("first global failure was limited")
		}
		if _, limited := s.recordSharedAuthFailure("malformed"); !limited {
			t.Fatal("global budget did not limit the second failure")
		}
	})
}

func TestValidBearerIgnoresSharedAuthFailureBudgets(t *testing.T) {
	const operatorToken = "adm_0123456789abcdefghijklmnopqrstuv"
	s := &Server{
		operatorTokenHash:  sha256.Sum256([]byte(operatorToken)),
		authFailureLimiter: newRateLimiter(5, time.Minute),
		authPrefixLimiter:  newRateLimiter(1, time.Minute),
		authGlobalLimiter:  newRateLimiter(1, time.Minute),
	}
	s.authPrefixLimiter.allowWithRetry("prefix:adm_0123:auth_failures")
	s.authGlobalLimiter.allowWithRetry("global:auth_failures")
	request := httptest.NewRequest(http.MethodGet, "/api/v1/pastes", nil)
	request.Header.Set("Authorization", "Bearer "+operatorToken)
	recorder := httptest.NewRecorder()
	called := false
	s.authMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })).ServeHTTP(recorder, request)
	if !called || recorder.Code != http.StatusOK {
		t.Fatalf("valid bearer reached handler=%v status=%d, want true/200", called, recorder.Code)
	}
}
