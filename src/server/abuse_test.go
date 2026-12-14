package server

import (
	"context"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/apimgr/cairnbin/src/config"
	"github.com/apimgr/cairnbin/src/database"
	"github.com/apimgr/cairnbin/src/model"
)

func newAbuseServer(readLimit int) *Server {
	cfg := config.DefaultConfig()
	cfg.Server.RateLimit.Read.Requests = readLimit
	return &Server{cfg: cfg, ipBlocks: newIPBlocks()}
}

func serveAbuse(s *Server, remote string, allowlisted bool) int {
	return serveAbuseRequest(s, remote, http.MethodGet, "/", allowlisted, "")
}

func serveAbuseRequest(s *Server, remote, method, path string, allowlisted bool, token string) int {
	h := s.abuseMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	r := httptest.NewRequest(method, path, nil)
	r.RemoteAddr = remote
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if allowlisted {
		r = r.WithContext(context.WithValue(r.Context(), ctxKeyAllowlisted, true))
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec.Code
}

func TestAbuse_RequestFloodBlocksIP(t *testing.T) {
	s := newAbuseServer(2)
	for i := 0; i < 20; i++ {
		if code := serveAbuse(s, "203.0.113.5:1000", false); code != http.StatusOK {
			t.Fatalf("request %d status=%d, want 200 under the threshold", i+1, code)
		}
	}
	if code := serveAbuse(s, "203.0.113.5:1000", false); code != http.StatusForbidden {
		t.Errorf("request over threshold status=%d, want 403", code)
	}
	if code := serveAbuse(s, "203.0.113.5:1000", false); code != http.StatusForbidden {
		t.Errorf("blocked IP status=%d, want 403 while the block is active", code)
	}
	if code := serveAbuse(s, "203.0.113.6:1000", false); code != http.StatusOK {
		t.Errorf("a different IP status=%d, want 200", code)
	}
}

func TestAbuseThresholdNormalizesConfiguredWindow(t *testing.T) {
	tests := []struct {
		name     string
		requests int
		window   int
		want     int
	}{
		{name: "same as abuse window", requests: 120, window: 60, want: 1200},
		{name: "longer configured window rounds up", requests: 120, window: 900, want: 80},
		{name: "fractional normalized limit rounds up", requests: 3, window: 90, want: 20},
		{name: "invalid window uses abuse window", requests: 3, window: 0, want: 30},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := safeAbuseThreshold(tt.requests, tt.window); got != tt.want {
				t.Fatalf("safeAbuseThreshold(%d, %d) = %d, want %d", tt.requests, tt.window, got, tt.want)
			}
		})
	}
}

func TestAbuseTemporaryBlockPersistsAcrossServerRestart(t *testing.T) {
	db, err := database.NewDatabase("sqlite", filepath.Join(t.TempDir(), "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	cfg := config.DefaultConfig()
	cfg.Server.RateLimit.Read.Requests = 1
	cfg.Server.RateLimit.Read.Window = 60
	first := &Server{db: db, cfg: cfg, ipBlocks: newIPBlocks()}
	for i := 0; i < 11; i++ {
		code := serveAbuse(first, "203.0.113.20:1000", false)
		if i < 10 && code != http.StatusOK {
			t.Fatalf("request %d status=%d, want 200 before flood threshold", i+1, code)
		}
		if i == 10 && code != http.StatusForbidden {
			t.Fatalf("request over flood threshold status=%d, want 403", code)
		}
	}

	second := &Server{db: db, cfg: cfg, ipBlocks: newIPBlocks()}
	second.loadPersistedIPBlocks()
	if !second.ipBlocks.blocked("203.0.113.20", time.Now()) {
		t.Fatal("temporary IP block was not restored from the database")
	}
}

func TestAllowlistingReleasesPersistedTemporaryBlock(t *testing.T) {
	db, err := database.NewDatabase("sqlite", filepath.Join(t.TempDir(), "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := db.(database.TemporaryIPBlockStore)
	now := time.Now().UTC().Truncate(time.Second)
	expiresAt := now.Add(time.Hour)
	if err := store.UpsertTemporaryIPBlock(model.IPBlock{
		IP:           "203.0.113.20",
		Type:         model.BlockTypeTemporary,
		AutoBlocked:  true,
		Reason:       "request flood",
		BlockedAt:    now,
		ExpiresAt:    &expiresAt,
		OffenseCount: 1,
	}); err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cfg.Server.Security.Allowlist = []config.AllowlistEntry{{CIDR: "203.0.113.0/24"}}
	s := &Server{db: db, cfg: cfg, ipBlocks: newIPBlocks()}
	s.loadPersistedIPBlocks()
	if s.ipBlocks.blocked("203.0.113.20", now) {
		t.Fatal("allowlisted IP remained temporarily blocked")
	}
	blocks, err := store.LoadTemporaryIPBlocks(now)
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 0 {
		t.Fatalf("persisted blocks after allowlisting = %#v, want none", blocks)
	}
}

func TestAbuse_AllowlistedIPIsNeverBlocked(t *testing.T) {
	s := newAbuseServer(1)
	for i := 0; i < 10; i++ {
		if code := serveAbuse(s, "198.51.100.1:1", true); code != http.StatusOK {
			t.Fatalf("allowlisted request %d status=%d, want 200", i+1, code)
		}
	}
}

func TestAbuse_PermanentBlockedIPsFromConfig(t *testing.T) {
	s := newAbuseServer(100)
	s.cfg.Server.Security.BlockedIPs = []string{"192.0.2.0/24", "2001:db8::1"}
	if code := serveAbuse(s, "192.0.2.77:5", false); code != http.StatusForbidden {
		t.Errorf("CIDR-blocked IP status=%d, want 403", code)
	}
	if code := serveAbuse(s, "[2001:db8::1]:5", false); code != http.StatusForbidden {
		t.Errorf("single-IP-blocked status=%d, want 403", code)
	}
	if code := serveAbuse(s, "192.0.3.1:5", false); code != http.StatusOK {
		t.Errorf("unblocked IP status=%d, want 200", code)
	}
	if code := serveAbuse(s, "192.0.2.77:5", true); code != http.StatusOK {
		t.Errorf("allowlisted IP in a blocked range status=%d, want 200", code)
	}
}

func TestAbuse_TemporaryBlockExpiresAndSweeps(t *testing.T) {
	b := newIPBlocks()
	now := time.Now()
	if n := b.block("203.0.113.9", "request flood", now, time.Minute); n != 1 {
		t.Errorf("first offense count = %d, want 1", n)
	}
	if !b.blocked("203.0.113.9", now.Add(30*time.Second)) {
		t.Error("block should be active before expiry")
	}
	if b.blocked("203.0.113.9", now.Add(2*time.Minute)) {
		t.Error("block should have expired")
	}

	b.block("203.0.113.10", "request flood", now, time.Minute)
	if n := b.block("203.0.113.10", "request flood", now, time.Minute); n != 2 {
		t.Errorf("repeat offense count = %d, want 2", n)
	}
	released := b.sweep(now.Add(2 * time.Minute))
	if len(released) != 1 || released[0] != "203.0.113.10" {
		t.Errorf("sweep released %v, want [203.0.113.10]", released)
	}
	if b.release("203.0.113.10") {
		t.Error("release of an already-swept block should report false")
	}
}

func TestAbuse_UsesEndpointClasses(t *testing.T) {
	s := newAbuseServer(1)
	s.cfg.Server.RateLimit.Write.Requests = 2
	for i := 0; i < 20; i++ {
		if code := serveAbuseRequest(s, "203.0.113.11:1", http.MethodPost, "/write", false, ""); code != http.StatusOK {
			t.Fatalf("write request %d status=%d, want 200 below write threshold", i+1, code)
		}
	}
	if code := serveAbuseRequest(s, "203.0.113.11:1", http.MethodPost, "/write", false, ""); code != http.StatusForbidden {
		t.Fatalf("write request over threshold status=%d, want 403", code)
	}
}

func TestAbuse_ValidTokenIsThrottledWithoutBlockingSharedIP(t *testing.T) {
	s := newAbuseServer(1)
	token := "test-valid-token"
	s.operatorTokenHash = sha256.Sum256([]byte(token))
	for i := 0; i < 10; i++ {
		remote := "203.0.113." + strconv.Itoa(i+1) + ":1"
		if code := serveAbuseRequest(s, remote, http.MethodGet, "/api/v1/pastes", false, token); code != http.StatusOK {
			t.Fatalf("token request %d status=%d, want 200 below per-token threshold", i+1, code)
		}
	}
	if code := serveAbuseRequest(s, "203.0.113.20:1", http.MethodGet, "/api/v1/pastes", false, token); code != http.StatusTooManyRequests {
		t.Fatalf("token request over threshold status=%d, want 429", code)
	}
	if s.ipBlocks.blocked("203.0.113.20", time.Now()) {
		t.Fatal("API abuse signal must not block the shared client IP")
	}
	if code := serveAbuse(s, "203.0.113.20:1", false); code != http.StatusOK {
		t.Fatalf("anonymous request from shared IP status=%d, want 200", code)
	}
}
