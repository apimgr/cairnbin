package server

import (
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/apimgr/cairnbin/src/config"
)

// BuildURL returns an absolute same-origin URL when the request has a safe
// origin, or the bare path when no origin can be resolved.
func (s *Server) BuildURL(r *http.Request, path string) string {
	base := strings.TrimRight(s.baseURL(r), "/")
	if base == "" {
		return path
	}
	return base + path
}

// BuildAbsoluteURL reports whether path could be built with a resolved origin.
func (s *Server) BuildAbsoluteURL(r *http.Request, path string) (string, bool) {
	base := strings.TrimRight(s.baseURL(r), "/")
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return path, false
	}
	return base + path, true
}

func (s *Server) ownOriginAllowed(origin string) bool {
	normalized, ok := normalizeOrigin(origin)
	if !ok {
		return false
	}
	for _, candidate := range s.ownOriginPatterns() {
		if strings.Contains(candidate, "://*.") {
			if corsOriginMatches(candidate, normalized) {
				return true
			}
			continue
		}
		if candidate, valid := normalizeOrigin(candidate); valid && candidate == normalized {
			return true
		}
	}
	return false
}

func (s *Server) ownOriginPatterns() []string {
	cfg := s.liveCfg()
	var patterns []string
	addHost := func(host string) {
		host = strings.TrimSpace(host)
		if host == "" {
			return
		}
		httpPort, httpsPort := config.SplitPorts(cfg.Server.Port)
		if httpsPort != "" {
			patterns = append(patterns, originForHost("http", host, httpPort), originForHost("https", host, httpsPort))
			return
		}
		if cfg.Server.TLS.Enabled || httpPort == "443" {
			patterns = append(patterns, originForHost("https", host, httpPort))
			return
		}
		patterns = append(patterns, originForHost("http", host, httpPort))
	}

	for _, host := range cfg.ResolveDomains() {
		addHost(host)
	}
	if cfg.Server.Tor.Expose && s.TorRunning() {
		onion := strings.TrimSpace(s.TorOnionAddress())
		if onion != "" {
			patterns = append(patterns, "http://"+onion)
		}
	}
	if cfg.Server.I2P.Expose && s.I2PRunning() {
		if b32 := strings.TrimSpace(s.I2PAddress()); b32 != "" {
			patterns = append(patterns, "http://"+b32)
		}
	}
	if s.domainLearner != nil {
		for _, learned := range s.domainLearner.CORSOrigins() {
			if origin, ok := normalizeOrigin(learned); ok {
				addHost(originHostPattern(origin))
			}
		}
	}

	if strings.TrimSpace(os.Getenv("DOMAIN")) == "" && len(cfg.ResolveDomains()) == 0 {
		addHost("localhost")
		addHost("127.0.0.1")
		addHost("::1")
		if hostname, err := os.Hostname(); err == nil {
			addHost(hostname)
		}
		if addresses, err := net.InterfaceAddrs(); err == nil {
			for _, address := range addresses {
				ip, _, err := net.ParseCIDR(address.String())
				if err == nil && ip != nil {
					addHost(ip.String())
				}
			}
		}
	}
	return patterns
}

func originHostPattern(origin string) string {
	u, err := url.Parse(origin)
	if err != nil {
		return ""
	}
	host := u.Hostname()
	if strings.HasPrefix(host, "*.") {
		return host
	}
	return u.Host
}

func originForHost(scheme, host, port string) string {
	if h, p, err := net.SplitHostPort(host); err == nil {
		host, port = h, p
	}
	if port == "" || (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		if strings.Contains(host, ":") {
			return scheme + "://[" + strings.Trim(host, "[]") + "]"
		}
		return scheme + "://" + host
	}
	return scheme + "://" + net.JoinHostPort(strings.Trim(host, "[]"), port)
}

func normalizeOrigin(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Opaque != "" || u.User != nil || u.Hostname() == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	port := u.Port()
	if port != "" {
		value, err := strconv.Atoi(port)
		if err != nil || value < 1 || value > 65535 {
			return "", false
		}
	}
	if port == "" || (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		if strings.Contains(host, ":") {
			return scheme + "://[" + host + "]", true
		}
		return scheme + "://" + host, true
	}
	return scheme + "://" + net.JoinHostPort(host, port), true
}
