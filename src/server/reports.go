package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"math/rand/v2"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/apimgr/cairnbin/src/audit"
	"github.com/apimgr/cairnbin/src/database"
)

const (
	// reportsMaxBody bounds one browser report; real reports are well under 8 KiB.
	reportsMaxBody = 64 << 10
	// reportsPerMinute is the default per-IP ceiling across all report types
	// (`web.reports.rate_limit_per_minute`, PART 11).
	reportsPerMinute = 60
	// reportField caps every logged report field (PART 11 sanitization stage 4).
	reportField = 200
)

// reportLimiter throttles the public reports endpoints per client IP.
var reportLimiter = newRateLimiter(reportsPerMinute, time.Minute)

// reportBurstLimiter caps reports per ten seconds per IP (`web.reports.rate_limit_per_ip_burst`);
// nil until configureReportLimits runs.
var reportBurstLimiter *rateLimiter

// configureReportLimits applies web.reports.* to the shared report limiters.
func configureReportLimits(perMinute, burst int) {
	if perMinute <= 0 || burst <= 0 {
		return
	}
	reportLimiter = newRateLimiter(perMinute, time.Minute)
	reportBurstLimiter = newRateLimiter(burst, 10*time.Second)
}

// reportName restricts the {name} path segment to the documented report
// groups; anything else is a 404 so the endpoint never becomes a free-form sink.
var reportNames = map[string]bool{
	"csp": true, "nel": true, "default": true,
}

// sanitizeReportURL drops the query string and fragment (which may carry
// tokens), then truncates, per the Output Sanitization Pipeline (PART 11).
func sanitizeReportURL(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Scheme != "" {
		u.RawQuery = ""
		u.Fragment = ""
		u.User = nil
		raw = u.String()
	} else if i := strings.IndexAny(raw, "?#"); i >= 0 {
		raw = raw[:i]
	}
	return sanitizeReportText(raw)
}

// sanitizeReportText strips control characters and truncates.
func sanitizeReportText(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	if len(s) > reportField {
		s = s[:reportField]
	}
	return s
}

// cspViolation holds the sanitized fields logged for a CSP violation.
type cspViolation struct {
	blocked   string
	directive string
	document  string
}

// parseCSPReports extracts modern Reporting API CSP violations.
func parseCSPReports(body []byte) []cspViolation {
	var batch []struct {
		Type string         `json:"type"`
		URL  string         `json:"url"`
		Body map[string]any `json:"body"`
	}
	var out []cspViolation
	if json.Unmarshal(body, &batch) == nil {
		for _, rep := range batch {
			if rep.Type == "csp-violation" && rep.Body != nil {
				out = append(out, fromCSPMap(rep.Body))
			}
		}
	}
	return out
}

func parseLegacyCSPReport(body []byte) []cspViolation {
	var legacy struct {
		Report map[string]any `json:"csp-report"`
	}
	if json.Unmarshal(body, &legacy) != nil || legacy.Report == nil {
		return nil
	}
	return []cspViolation{fromCSPMap(legacy.Report)}
}

type networkErrorReport struct {
	errorType string
	phase     string
	method    string
	protocol  string
	status    string
}

func parseNetworkErrorReports(body []byte) []networkErrorReport {
	var batch []struct {
		Type string         `json:"type"`
		Body map[string]any `json:"body"`
	}
	if json.Unmarshal(body, &batch) != nil {
		return nil
	}
	out := make([]networkErrorReport, 0, len(batch))
	for _, report := range batch {
		if report.Type != "network-error" || report.Body == nil {
			continue
		}
		out = append(out, networkErrorReport{
			errorType: sanitizeReportText(strField(report.Body, "type")),
			phase:     sanitizeReportText(strField(report.Body, "phase")),
			method:    sanitizeReportText(strField(report.Body, "method")),
			protocol:  sanitizeReportText(strField(report.Body, "protocol")),
			status:    sanitizeReportText(numberField(report.Body, "status_code")),
		})
	}
	return out
}

func numberField(m map[string]any, key string) string {
	if v, ok := m[key].(float64); ok {
		return strconv.FormatInt(int64(v), 10)
	}
	return ""
}

func strField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok {
			return v
		}
	}
	return ""
}

func fromCSPMap(m map[string]any) cspViolation {
	return cspViolation{
		blocked:   sanitizeReportURL(strField(m, "blocked-uri", "blockedURL", "blockedURI")),
		directive: sanitizeReportText(strField(m, "violated-directive", "effectiveDirective", "effective-directive")),
		document:  sanitizeReportURL(strField(m, "document-uri", "documentURL", "documentURI")),
	}
}

// handleReports receives browser-emitted reports (CSP, NEL, deprecation, ...).
// It accepts application/csp-report, application/reports+json and
// application/json, is rate limited per IP, logs sanitized fields, and always
// answers 204 without echoing anything the client sent (PART 11 "Reports
// Endpoint").
func (s *Server) handleReports(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if !reportNames[name] {
		writeAPIError(w, r, http.StatusNotFound, "NOT_FOUND", "errors.not_found")
		return
	}
	ip := clientIP(r)
	minuteAllowed, burstAllowed, retryAfter := s.consumeReportLimits(ip, time.Now())
	if !minuteAllowed || !burstAllowed {
		retry := int(retryAfter.Seconds())
		if retry < 1 {
			retry = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	wantMedia := "application/reports+json"
	if name == "csp" {
		wantMedia = "application/csp-report"
	}
	if mt != wantMedia {
		writeAPIError(w, r, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "errors.invalid_format")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, reportsMaxBody))
	if err != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if name == "csp" || name == "default" {
		// web.csp.reports_sample_rate: log only this fraction of reports.
		sampleRate := 1.0
		if cfg := s.liveCfg(); cfg != nil {
			sampleRate = cfg.Web.CSP.ReportsSampleRate
		}
		if sampleRate < 1 && rand.Float64() >= sampleRate {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		violations := parseCSPReports(body)
		if name == "csp" {
			violations = parseLegacyCSPReport(body)
		}
		for range violations {
			s.securityLog("security.csp_violation", "ip", ip, "route", name, "media_type", mt)
			s.auditLog(r, audit.Entry{
				Event:    "security.csp_violation",
				Severity: audit.SeverityWarn,
				Result:   audit.ResultFailure,
				Target:   &audit.Target{Type: "endpoint", ID: r.URL.Path},
				Details:  map[string]any{"ip": ip, "route": name, "media_type": mt},
			})
		}
		if name == "default" {
			count := reportBatchCount(body)
			if count > len(violations) {
				s.logBrowserReports(r, ip, name, mt, count-len(violations))
			}
		}
	}
	if name == "nel" {
		sampleRate := 1.0
		if cfg := s.liveCfg(); cfg != nil {
			sampleRate = cfg.Web.Headers.NEL.SampleRate
		}
		if sampleRate < 1 && rand.Float64() >= sampleRate {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		networkReports := parseNetworkErrorReports(body)
		if len(networkReports) > 0 {
			s.logBrowserReports(r, ip, name, mt, len(networkReports))
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func reportBatchCount(body []byte) int {
	var batch []struct {
		Type string          `json:"type"`
		Body json.RawMessage `json:"body"`
	}
	if json.Unmarshal(body, &batch) == nil {
		count := 0
		for _, report := range batch {
			var fields map[string]json.RawMessage
			if report.Type != "" && json.Unmarshal(report.Body, &fields) == nil && fields != nil {
				count++
			}
		}
		return count
	}
	return 0
}

func (s *Server) logBrowserReports(r *http.Request, ip, route, media string, count int) {
	s.securityLog("security.browser_report", "ip", ip, "route", route, "media_type", media, "count", strconv.Itoa(count))
	s.auditLog(r, audit.Entry{Event: "security.browser_report", Severity: audit.SeverityInfo, Result: audit.ResultSuccess, Target: &audit.Target{Type: "endpoint", ID: r.URL.Path}, Details: map[string]any{"ip": ip, "route": route, "media_type": media, "count": count}})
}

func (s *Server) consumeReportLimits(ip string, now time.Time) (bool, bool, time.Duration) {
	canonical := ip
	if parsed := net.ParseIP(ip); parsed != nil {
		canonical = parsed.String()
	}
	mac := hmac.New(sha256.New, s.installSecret)
	_, _ = mac.Write([]byte("reports\x00" + canonical))
	identity := hex.EncodeToString(mac.Sum(nil))
	minuteLimit, burstLimit := reportsPerMinute, 10
	if cfg := s.liveCfg(); cfg != nil {
		if cfg.Web.Reports.RateLimitPerMinute > 0 {
			minuteLimit = cfg.Web.Reports.RateLimitPerMinute
		}
		if cfg.Web.Reports.RateLimitPerIPBurst > 0 {
			burstLimit = cfg.Web.Reports.RateLimitPerIPBurst
		}
	}
	if store, ok := s.db.(database.RateLimitDB); ok {
		minuteOK, minuteRetry, minuteErr := store.CheckRateLimit("reports_minute:"+identity, now, minuteLimit, time.Minute)
		burstOK, burstRetry, burstErr := store.CheckRateLimit("reports_burst:"+identity, now, burstLimit, 10*time.Second)
		if minuteErr == nil && burstErr == nil {
			if minuteRetry > burstRetry {
				return minuteOK, burstOK, minuteRetry
			}
			return minuteOK, burstOK, burstRetry
		}
	}
	minuteOK, minuteRetry := reportLimiter.allowWithRetry(ip)
	burstOK := true
	var burstRetry time.Duration
	if reportBurstLimiter != nil {
		burstOK, burstRetry = reportBurstLimiter.allowWithRetry(ip)
	}
	if minuteRetry > burstRetry {
		return minuteOK, burstOK, minuteRetry
	}
	return minuteOK, burstOK, burstRetry
}
