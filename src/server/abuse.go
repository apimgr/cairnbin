package server

import (
	"crypto/sha256"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/apimgr/cairnbin/src/audit"
	"github.com/apimgr/cairnbin/src/common/email"
	"github.com/apimgr/cairnbin/src/config"
	"github.com/apimgr/cairnbin/src/database"
	"github.com/apimgr/cairnbin/src/model"
)

// floodWindow is the fixed counting window for request-flood detection.
const floodWindow = time.Minute
const abuseMultiplier = 10
const abuseBlockDuration = time.Hour

// maxTrackedIPs bounds the per-IP flood counters so a spoofed-source flood
// cannot grow server memory without limit.
const maxTrackedIPs = 100000

// tempBlock is one automatic, expiring IP block (PART 11 "IP Block Management").
type tempBlock struct {
	reason       string
	blockedAt    time.Time
	expiresAt    time.Time
	offenseCount int
}

type floodCounter struct {
	buckets map[int64]abuseBucket
}

type tokenAbuseCounter struct {
	buckets map[int64]abuseBucket
}

type abuseBucket struct {
	total   int
	classes [3]int
}

// ipBlocks tracks temporary (auto) blocks and per-IP request counts.
type ipBlocks struct {
	mu            sync.Mutex
	blocks        map[string]*tempBlock
	counters      map[string]*floodCounter
	tokenCounters map[[32]byte]*tokenAbuseCounter
	tokenBlocks   map[[32]byte]time.Time
	// offenses remembers repeat offenders across expiries.
	offenses map[string]int
	loaded   bool
	loadAt   time.Time
}

func newIPBlocks() *ipBlocks {
	return &ipBlocks{
		blocks:        map[string]*tempBlock{},
		counters:      map[string]*floodCounter{},
		tokenCounters: map[[32]byte]*tokenAbuseCounter{},
		tokenBlocks:   map[[32]byte]time.Time{},
		offenses:      map[string]int{},
	}
}

// blocked reports whether ip currently has an unexpired temporary block.
func (b *ipBlocks) blocked(ip string, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	blk, ok := b.blocks[ip]
	if !ok {
		return false
	}
	if !now.Before(blk.expiresAt) {
		delete(b.blocks, ip)
		return false
	}
	return true
}

// hit counts one request from ip and reports whether the per-window count has
// exceeded threshold.
func (b *ipBlocks) hit(ip, class string, now time.Time, classThreshold, globalThreshold int) (bool, string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	c, ok := b.counters[ip]
	if !ok {
		if len(b.counters) >= maxTrackedIPs {
			for k, v := range b.counters {
				if abuseBucketsExpired(v.buckets, now) {
					delete(b.counters, k)
				}
			}
			if len(b.counters) >= maxTrackedIPs {
				return false, ""
			}
		}
		c = &floodCounter{buckets: map[int64]abuseBucket{}}
		b.counters[ip] = c
	}
	classIndex := abuseClassIndex(class)
	second := now.Unix()
	for stamp := range c.buckets {
		if stamp < second-int64(floodWindow/time.Second) {
			delete(c.buckets, stamp)
		}
	}
	bucket := c.buckets[second]
	bucket.total++
	bucket.classes[classIndex]++
	c.buckets[second] = bucket
	total := 0
	classCount := 0
	for _, bucket := range c.buckets {
		total += bucket.total
		classCount += bucket.classes[classIndex]
	}
	if classCount > classThreshold {
		return true, class
	}
	if total > globalThreshold {
		return true, "global"
	}
	return false, ""
}

func (b *ipBlocks) tokenHit(token [32]byte, class string, now time.Time, threshold int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if expires, ok := b.tokenBlocks[token]; ok {
		if now.Before(expires) {
			return true
		}
		delete(b.tokenBlocks, token)
	}
	c, ok := b.tokenCounters[token]
	if !ok {
		if len(b.tokenCounters) >= maxTrackedIPs {
			for key, value := range b.tokenCounters {
				if abuseBucketsExpired(value.buckets, now) {
					delete(b.tokenCounters, key)
				}
			}
			if len(b.tokenCounters) >= maxTrackedIPs {
				return false
			}
		}
		c = &tokenAbuseCounter{buckets: map[int64]abuseBucket{}}
		b.tokenCounters[token] = c
	}
	classIndex := abuseClassIndex(class)
	second := now.Unix()
	for stamp := range c.buckets {
		if stamp < second-int64(floodWindow/time.Second) {
			delete(c.buckets, stamp)
		}
	}
	bucket := c.buckets[second]
	bucket.classes[classIndex]++
	c.buckets[second] = bucket
	classCount := 0
	for _, bucket := range c.buckets {
		classCount += bucket.classes[classIndex]
	}
	if classCount <= threshold {
		return false
	}
	b.tokenBlocks[token] = now.Add(abuseBlockDuration)
	delete(b.tokenCounters, token)
	return true
}

func abuseClassIndex(class string) int {
	switch class {
	case "write":
		return 1
	case "health":
		return 2
	default:
		return 0
	}
}

func (b *ipBlocks) tokenBlocked(token [32]byte, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	expires, ok := b.tokenBlocks[token]
	if !ok {
		return false
	}
	if !now.Before(expires) {
		delete(b.tokenBlocks, token)
		return false
	}
	return true
}

// block records a temporary block and returns the new offense count.
func (b *ipBlocks) block(ip, reason string, now time.Time, dur time.Duration) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.offenses[ip]++
	b.blocks[ip] = &tempBlock{reason: reason, blockedAt: now, expiresAt: now.Add(dur), offenseCount: b.offenses[ip]}
	delete(b.counters, ip)
	return b.offenses[ip]
}

func (b *ipBlocks) snapshot(ip string) *tempBlock {
	b.mu.Lock()
	defer b.mu.Unlock()
	block := b.blocks[ip]
	if block == nil {
		return nil
	}
	copy := *block
	return &copy
}

// sweep releases expired blocks and stale counters; it returns the released IPs.
// The scheduler calls it every minute (PART 11 auto-release).
func (b *ipBlocks) sweep(now time.Time) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var released []string
	for ip, blk := range b.blocks {
		if !now.Before(blk.expiresAt) {
			delete(b.blocks, ip)
			released = append(released, ip)
		}
	}
	for ip, c := range b.counters {
		if abuseBucketsExpired(c.buckets, now) {
			delete(b.counters, ip)
		}
	}
	for token, c := range b.tokenCounters {
		if abuseBucketsExpired(c.buckets, now) {
			delete(b.tokenCounters, token)
		}
	}
	for token, expires := range b.tokenBlocks {
		if !now.Before(expires) {
			delete(b.tokenBlocks, token)
		}
	}
	return released
}

func abuseBucketsExpired(buckets map[int64]abuseBucket, now time.Time) bool {
	for stamp := range buckets {
		if stamp >= now.Unix()-int64(floodWindow/time.Second) {
			return false
		}
	}
	return true
}

// release removes a temporary block (used when an IP is allowlisted).
func (b *ipBlocks) release(ip string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.blocks[ip]
	delete(b.blocks, ip)
	return ok
}

func (b *ipBlocks) restore(blocks []model.IPBlock) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, block := range blocks {
		if _, exists := b.blocks[block.IP]; exists || block.ExpiresAt == nil {
			continue
		}
		b.blocks[block.IP] = &tempBlock{
			reason:       block.Reason,
			blockedAt:    block.BlockedAt,
			expiresAt:    *block.ExpiresAt,
			offenseCount: block.OffenseCount,
		}
		b.offenses[block.IP] = block.OffenseCount
	}
	b.loaded = true
}

func (b *ipBlocks) beginLoad(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.loaded || (!b.loadAt.IsZero() && now.Sub(b.loadAt) < 30*time.Second) {
		return false
	}
	b.loadAt = now
	return true
}

func (b *ipBlocks) markLoaded() {
	b.mu.Lock()
	b.loaded = true
	b.mu.Unlock()
}

func (b *ipBlocks) releaseWhere(shouldRelease func(string) bool) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var released []string
	for ip := range b.blocks {
		if shouldRelease(ip) {
			delete(b.blocks, ip)
			released = append(released, ip)
		}
	}
	return released
}

// SweepIPBlocks releases expired temporary IP blocks and audits each release.
// It is registered as a scheduler task that runs every minute.
func (s *Server) SweepIPBlocks() int {
	released := s.ipBlocks.sweep(time.Now())
	for _, ip := range released {
		if err := s.deletePersistedIPBlock(ip); err != nil {
			log.Printf("security: failed to remove expired IP block %s from database: %v", ip, err)
		}
		s.auditLog(nil, audit.Entry{
			Event:    "security.ip_unblocked",
			Severity: audit.SeverityInfo,
			Result:   audit.ResultSuccess,
			Target:   &audit.Target{Type: "ip", ID: ip},
			Reason:   "block expired",
		})
	}
	return len(released)
}

func (s *Server) loadPersistedIPBlocks() {
	if s.ipBlocks == nil || !s.ipBlocks.beginLoad(time.Now()) {
		return
	}
	store, ok := s.db.(database.TemporaryIPBlockStore)
	if !ok {
		s.ipBlocks.markLoaded()
		return
	}
	blocks, err := store.LoadTemporaryIPBlocks(time.Now())
	if err != nil {
		log.Printf("security: failed to load temporary IP blocks: %v", err)
		return
	}
	s.ipBlocks.restore(blocks)
	if cfg := s.liveCfg(); cfg != nil {
		s.releaseAllowlistedIPBlocks(cfg)
	}
}

func (s *Server) persistIPBlock(ip string, block *tempBlock) error {
	store, ok := s.db.(database.TemporaryIPBlockStore)
	if !ok {
		return nil
	}
	expiresAt := block.expiresAt
	return store.UpsertTemporaryIPBlock(model.IPBlock{
		IP:           ip,
		Type:         model.BlockTypeTemporary,
		Reason:       block.reason,
		BlockedAt:    block.blockedAt,
		ExpiresAt:    &expiresAt,
		OffenseCount: block.offenseCount,
		AutoBlocked:  true,
	})
}

func (s *Server) deletePersistedIPBlock(ip string) error {
	store, ok := s.db.(database.TemporaryIPBlockStore)
	if !ok {
		return nil
	}
	return store.DeleteTemporaryIPBlock(ip)
}

func (s *Server) releaseAllowlistedIPBlocks(cfg *config.Config) {
	if s.ipBlocks == nil || cfg == nil {
		return
	}
	allowlist := newAllowlistSet(cfg.Server.Security.AllowlistCIDRs())
	released := s.ipBlocks.releaseWhere(func(ip string) bool {
		parsed := net.ParseIP(ip)
		return parsed != nil && allowlist.contains(parsed)
	})
	for _, ip := range released {
		if err := s.deletePersistedIPBlock(ip); err != nil {
			log.Printf("security: failed to remove allowlisted IP block %s from database: %v", ip, err)
		}
		s.auditLog(nil, audit.Entry{
			Event:    "security.ip_unblocked",
			Severity: audit.SeverityInfo,
			Result:   audit.ResultSuccess,
			Target:   &audit.Target{Type: "ip", ID: ip},
			Reason:   "added to allowlist",
		})
	}
}

// requestIP extracts the connection's client IP string.
func requestIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// abuseMiddleware enforces permanent (config) and temporary (auto) IP blocks
// and runs request-flood detection. Allowlisted clients bypass it entirely, so
// a trusted IP is never auto-blocked (PART 11 allowlist rules). It runs right
// after the blocklist (execution step 6) and before rate limiting.
func (s *Server) abuseMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.loadPersistedIPBlocks()
		if isAllowlisted(r.Context()) {
			next.ServeHTTP(w, r)
			return
		}
		cfg := s.liveCfg()
		ipStr := requestIP(r)
		ip := net.ParseIP(ipStr)

		if ip != nil && len(cfg.Server.Security.BlockedIPs) > 0 && newAllowlistSet(cfg.Server.Security.BlockedIPs).contains(ip) {
			writeAPIError(w, r, http.StatusForbidden, "FORBIDDEN", "errors.forbidden")
			return
		}

		now := time.Now()
		if s.ipBlocks.blocked(ipStr, now) {
			writeAPIError(w, r, http.StatusForbidden, "FORBIDDEN", "errors.forbidden")
			return
		}

		class := requestAbuseClass(r)
		limit := abuseClassLimit(cfg, class)
		threshold := safeAbuseThreshold(limit.Requests, limit.Window)
		globalThreshold := safeAbuseThreshold(cfg.Server.RateLimit.GlobalBurst, int(floodWindow/time.Second))
		flooded, reason := s.ipBlocks.hit(ipStr, class, now, threshold, globalThreshold)
		if flooded {
			offenses := s.ipBlocks.block(ipStr, "request flood", now, abuseBlockDuration)
			if err := s.persistIPBlock(ipStr, s.ipBlocks.snapshot(ipStr)); err != nil {
				log.Printf("security: failed to persist temporary IP block %s: %v", ipStr, err)
			}
			s.auditIPBlocked(r, ipStr, "request flood", abuseBlockDuration, offenses)
			go s.alertSecurityAbuse("IP automatically blocked: request flood", ipStr,
				fmt.Sprintf("endpoint class %s exceeded its threshold; blocked for %s", reason, abuseBlockDuration))
			writeAPIError(w, r, http.StatusForbidden, "FORBIDDEN", "errors.forbidden")
			return
		}
		if s.validBearer(r) {
			digest := bearerDigest(r)
			if s.ipBlocks.tokenBlocked(digest, now) {
				writeAPIError(w, r, http.StatusTooManyRequests, "RATE_LIMITED", "errors.rate_limited")
				return
			}
			if s.ipBlocks.tokenHit(digest, class, now, threshold) {
				s.securityLog("abuse.api_abuse", "token_fingerprint", fmt.Sprintf("%x", digest[:8]), "endpoint_class", class)
				go s.alertSecurityAbuse("API token throttled: abuse threshold exceeded", "not applicable (token-scoped)",
					fmt.Sprintf("Token fingerprint: SHA-256 prefix %x; endpoint class %s exceeded its per-token threshold; throttled for %s", digest[:8], class, abuseBlockDuration))
				writeAPIError(w, r, http.StatusTooManyRequests, "RATE_LIMITED", "errors.rate_limited")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func requestAbuseClass(r *http.Request) string {
	path := strings.TrimSuffix(r.URL.Path, "/")
	if path == "/healthz" || strings.HasSuffix(path, "/healthz") || strings.HasSuffix(path, "/healthz.txt") {
		return "health"
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return "read"
	default:
		return "write"
	}
}

func abuseClassLimit(cfg *config.Config, class string) config.RateLimitEndpoint {
	limit := cfg.Server.RateLimit.Read
	switch class {
	case "write":
		limit = cfg.Server.RateLimit.Write
	case "health":
		limit = cfg.Server.RateLimit.Health
	}
	return limit
}

func safeAbuseThreshold(requests, window int) int {
	maxInt := int(^uint(0) >> 1)
	if requests < 1 {
		requests = 1
	}
	if window < 1 {
		window = int(floodWindow / time.Second)
	}
	if requests > maxInt/int(floodWindow/time.Second) {
		return maxInt
	}
	normalized := requests * int(floodWindow/time.Second)
	normalized /= window
	if requests*int(floodWindow/time.Second)%window != 0 {
		normalized++
	}
	if normalized > maxInt/abuseMultiplier {
		return maxInt
	}
	return normalized * abuseMultiplier
}

func bearerDigest(r *http.Request) [32]byte {
	const prefix = "Bearer "
	return sha256.Sum256([]byte(strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), prefix))))
}

func (s *Server) auditIPBlocked(r *http.Request, ip, reason string, dur time.Duration, offenses int) {
	s.securityLog("security.ip_blocked", "ip", ip, "reason", reason, "duration", dur.String())
	s.auditLog(r, audit.Entry{
		Event:    "security.ip_blocked",
		Severity: audit.SeverityWarn,
		Result:   audit.ResultSuccess,
		Target:   &audit.Target{Type: "ip", ID: ip},
		Reason:   reason,
		Details:  map[string]any{"duration": dur.String(), "offense_count": offenses, "auto_blocked": true},
	})
	s.auditLog(r, audit.Entry{
		Event:    "abuse.request_flood",
		Severity: audit.SeverityWarn,
		Result:   audit.ResultSuccess,
		Target:   &audit.Target{Type: "ip", ID: ip},
		Reason:   reason,
		Details:  map[string]any{"duration": dur.String(), "offense_count": offenses},
	})
	s.auditLog(r, audit.Entry{
		Event:    "security.suspicious_activity",
		Severity: audit.SeverityWarn,
		Result:   audit.ResultFailure,
		Target:   &audit.Target{Type: "ip", ID: ip},
		Reason:   reason,
		Details:  map[string]any{"activity": "request_flood"},
	})
}

// alertIPBlocked emails the operator about an automatic block. It is a no-op
// when SMTP is not configured or no admin address is set ("No SMTP = No emails").
func (s *Server) alertSecurityAbuse(event, subject, details string) {
	cfg := s.liveCfg()
	if !cfg.Server.Notifications.Email.Events.SecurityAlert {
		return
	}
	m := email.New(&cfg.Server.Notifications.Email, cfg.Web.SiteTitle, cfg.StartupBaseURL(), cfg.ResolveFQDN(), cfg.Server.Lang)
	if !m.Enabled() {
		return
	}
	to := strings.TrimSpace(cfg.AdminEmail())
	if to == "" {
		return
	}
	if err := m.Send(to, "security_alert", map[string]string{
		"event":     event,
		"ip":        subject,
		"details":   details,
		"timestamp": time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		log.Printf("abuse: security alert send failed: %v", err)
	}
}
