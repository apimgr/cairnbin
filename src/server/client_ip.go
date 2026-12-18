package server

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

var automaticClientIPHeaders = []string{
	"X-Forwarded-For",
	"Forwarded",
	"CF-Connecting-IP",
	"True-Client-IP",
	"X-Real-IP",
	"X-Client-IP",
}

func normalizeClientIP(value string) (netip.Addr, bool) {
	value = strings.TrimSpace(value)
	if value == "" || strings.EqualFold(value, "unknown") || strings.HasPrefix(value, "_") {
		return netip.Addr{}, false
	}
	value = strings.Trim(value, `"`)
	if addr, err := netip.ParseAddr(value); err == nil {
		return addr.WithZone("").Unmap(), true
	}
	if addrPort, err := netip.ParseAddrPort(value); err == nil {
		return addrPort.Addr().WithZone("").Unmap(), true
	}
	if strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]") {
		if addr, err := netip.ParseAddr(strings.Trim(value, "[]")); err == nil {
			return addr.WithZone("").Unmap(), true
		}
	}
	if host, _, err := net.SplitHostPort(value); err == nil {
		if addr, parseErr := netip.ParseAddr(host); parseErr == nil {
			return addr.WithZone("").Unmap(), true
		}
	}
	return netip.Addr{}, false
}

func forwardedClientHops(values []string) []string {
	var hops []string
	for _, value := range values {
		for _, element := range splitQuoted(value, ',') {
			for _, parameter := range splitQuoted(element, ';') {
				name, raw, ok := strings.Cut(strings.TrimSpace(parameter), "=")
				if !ok || !strings.EqualFold(strings.TrimSpace(name), "for") {
					continue
				}
			raw = strings.TrimSpace(raw)
				if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
					raw = strings.ReplaceAll(raw[1:len(raw)-1], `\"`, `"`)
				}
				hops = append(hops, raw)
				break
			}
		}
	}
	return hops
}

func splitQuoted(value string, separator byte) []string {
	var parts []string
	start := 0
	quoted, escaped := false, false
	for i := 0; i < len(value); i++ {
		if escaped {
			escaped = false
			continue
		}
		if quoted && value[i] == '\\' {
			escaped = true
			continue
		}
		if value[i] == '"' {
			quoted = !quoted
			continue
		}
		if value[i] == separator && !quoted {
			parts = append(parts, value[start:i])
			start = i + 1
		}
	}
	return append(parts, value[start:])
}

func clientIPFromChain(peer netip.Addr, hops []string, trusted func(netip.Addr) bool) netip.Addr {
	if len(hops) > 32 {
		hops = hops[len(hops)-32:]
	}
	nearest := peer
	for i := len(hops) - 1; i >= 0; i-- {
		hop, ok := normalizeClientIP(hops[i])
		if !ok {
			return nearest
		}
		if !trusted(hop) {
			return hop
		}
		nearest = hop
	}
	if len(hops) > 0 {
		if leftmost, ok := normalizeClientIP(hops[0]); ok {
			return leftmost
		}
	}
	return peer
}

func headerClientIP(r *http.Request, name string, peer netip.Addr, trusted func(netip.Addr) bool) (netip.Addr, bool) {
	values := r.Header.Values(name)
	if len(values) == 0 {
		return netip.Addr{}, false
	}
	if strings.EqualFold(name, "Forwarded") {
		hops := forwardedClientHops(values)
		if len(hops) == 0 {
			return netip.Addr{}, false
		}
		return clientIPFromChain(peer, hops, trusted), true
	}
	if strings.EqualFold(name, "X-Forwarded-For") || len(values) > 1 || strings.Contains(values[0], ",") {
		var hops []string
		for _, value := range values {
			hops = append(hops, strings.Split(value, ",")...)
		}
		return clientIPFromChain(peer, hops, trusted), true
	}
	if addr, ok := normalizeClientIP(values[0]); ok {
		return addr, true
	}
	return netip.Addr{}, false
}

func remoteAddrWithPeerPort(addr netip.Addr, peer string) string {
	if _, port, err := net.SplitHostPort(peer); err == nil && port != "" {
		return net.JoinHostPort(addr.String(), port)
	}
	return addr.String()
}

func (s *Server) isTrustedAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	addr = addr.WithZone("").Unmap()
	ip := net.ParseIP(addr.String())
	for _, network := range privateNets {
		if network.Contains(ip) {
			return true
		}
	}
	cfg := s.liveCfg()
	if listenIP, ok := normalizeClientIP(cfg.Server.Address); ok {
		if !listenIP.IsUnspecified() && listenIP.Is4() && addr.Is4() && netip.PrefixFrom(listenIP, 24).Contains(addr) {
			return true
		}
		if !listenIP.IsUnspecified() && listenIP.Is6() && !listenIP.Is4In6() && addr.Is6() && !addr.Is4In6() && netip.PrefixFrom(listenIP, 64).Contains(addr) {
			return true
		}
	}
	for _, entry := range cfg.Server.TrustedProxies.Additional {
		entry = strings.TrimSpace(entry)
		if prefix, err := netip.ParsePrefix(entry); err == nil {
			if prefix.Addr().Is4In6() && prefix.Bits() >= 96 {
				prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
			}
			if prefix.Contains(addr) {
				return true
			}
			continue
		}
		if trustedIP, ok := normalizeClientIP(entry); ok && trustedIP == addr {
			return true
		}
	}
	s.resolvedProxyMu.RLock()
	defer s.resolvedProxyMu.RUnlock()
	for _, ips := range s.resolvedProxyIPs {
		for _, resolvedIP := range ips {
			if candidate, ok := normalizeClientIP(resolvedIP.String()); ok && candidate == addr {
				return true
			}
		}
	}
	return false
}
