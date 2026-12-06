package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/apimgr/cairnbin/src/config"
)

func TestMCPOriginUsesTrustedOriginsInsteadOfRequestHost(t *testing.T) {
	t.Setenv("DOMAIN", "")
	cfg := config.DefaultConfig()
	cfg.Server.Port = "8080"
	s := &Server{cfg: cfg, domainLearner: newDomainLearner(nil)}

	req := httptest.NewRequest("POST", "http://evil.example/mcp", nil)
	req.Host = "evil.example"
	req.Header.Set("Origin", "http://evil.example")
	if s.mcpOriginAllowed(req) {
		t.Fatal("request Host echoed as Origin must not be trusted")
	}

	req.Header.Set("Origin", "http://localhost:8080")
	if !s.mcpOriginAllowed(req) {
		t.Fatal("loopback own origin should be trusted when DOMAIN is empty")
	}
}

func TestMCPOriginAllowsConfiguredPublicOriginButNotWildcard(t *testing.T) {
	t.Setenv("DOMAIN", "")
	cfg := config.DefaultConfig()
	cfg.Server.Port = "8080"
	cfg.Server.Cors.AllowedOrigins = []string{"https://client.example"}
	s := &Server{cfg: cfg, domainLearner: newDomainLearner(nil)}
	req := httptest.NewRequest("POST", "http://localhost:8080/mcp", nil)
	req.Header.Set("Origin", "https://client.example")
	if !s.mcpOriginAllowed(req) {
		t.Fatal("explicit CORS origin should be accepted")
	}

	cfg.Server.Cors.AllowedOrigins = []string{"*"}
	req.Header.Set("Origin", "https://client.example")
	if s.mcpOriginAllowed(req) {
		t.Fatal("wildcard CORS fallback must not authorize MCP Origin")
	}
}

func TestMCPOriginAcceptsConfiguredDomainAndLearnedHosts(t *testing.T) {
	t.Setenv("DOMAIN", "paste.example.com,api.example.com")
	cfg := config.DefaultConfig()
	cfg.Server.Port = "80,443"
	domains := newDomainLearner(nil)
	domains.baseDomain = "learned.example.net"
	domains.wildcardDomain = "*.learned.example.net"
	s := &Server{cfg: cfg, domainLearner: domains}

	for _, origin := range []string{"https://paste.example.com", "http://api.example.com", "https://sub.learned.example.net"} {
		req := httptest.NewRequest("POST", "http://localhost/mcp", nil)
		req.Header.Set("Origin", origin)
		if !s.mcpOriginAllowed(req) {
			t.Errorf("configured own origin %q was rejected", origin)
		}
	}
}

func TestLearnedOriginUsesConfiguredListenerScheme(t *testing.T) {
	t.Setenv("DOMAIN", "")
	cfg := config.DefaultConfig()
	cfg.Server.Port = "80"
	domains := newDomainLearner(nil)
	domains.baseDomain = "learned.example.net"
	domains.wildcardDomain = "*.learned.example.net"
	s := &Server{cfg: cfg, domainLearner: domains}

	if s.ownOriginAllowed("https://sub.learned.example.net") {
		t.Fatal("learned host must not allow an HTTPS origin when only HTTP is served")
	}
	if !s.ownOriginAllowed("http://sub.learned.example.net") {
		t.Fatal("learned host should allow the listener's HTTP origin")
	}
}

func TestWebSocketOriginUsesOwnOriginSet(t *testing.T) {
	t.Setenv("DOMAIN", "")
	cfg := config.DefaultConfig()
	cfg.Server.Port = "8080"
	s := &Server{cfg: cfg, domainLearner: newDomainLearner(nil)}
	called := false
	h := s.csrfMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))

	req := httptest.NewRequest("GET", "http://evil.example/socket", nil)
	req.Host = "evil.example"
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Origin", "http://evil.example")
	response := httptest.NewRecorder()
	h.ServeHTTP(response, req)
	if response.Code != http.StatusForbidden || called {
		t.Fatalf("DNS-rebinding WebSocket request: status=%d handler_called=%t", response.Code, called)
	}

	req = httptest.NewRequest("GET", "http://localhost:8080/socket", nil)
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Origin", "http://localhost:8080")
	response = httptest.NewRecorder()
	h.ServeHTTP(response, req)
	if response.Code != http.StatusOK || !called {
		t.Fatalf("own-origin WebSocket request: status=%d handler_called=%t", response.Code, called)
	}
}

func TestNormalizeOriginRejectsNonOrigins(t *testing.T) {
	for _, value := range []string{"", "https://example.com/path", "https://user@example.com", "javascript://example.com", "https://example.com:99999"} {
		if got, ok := normalizeOrigin(value); ok {
			t.Errorf("normalizeOrigin(%q) = %q, true; want invalid", value, got)
		}
	}
}
