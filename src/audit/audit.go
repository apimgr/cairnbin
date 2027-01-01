// Package audit implements the OCSF and CEF audit-log writer (AI.md PART 11,
// "Audit Log"). The writer is append-only, concurrency-safe, and never blocks
// a request: write failures are reported to stderr and swallowed.
package audit

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Severity levels (AI.md "Severity Levels").
const (
	SeverityInfo     = "info"
	SeverityWarn     = "warn"
	SeverityError    = "error"
	SeverityCritical = "critical"
)

// Result values (AI.md required field `result`).
const (
	ResultSuccess = "success"
	ResultFailure = "failure"
)

// Actor identifies who performed an action.
type Actor struct {
	Type      string `json:"type"`
	ID        string `json:"id,omitempty"`
	IP        string `json:"ip,omitempty"`
	UserAgent string `json:"user_agent,omitempty"`
	Source    string `json:"source,omitempty"`
}

// Target identifies what was acted upon (optional).
type Target struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// Entry is a single audit record serialized as one JSON line. Field order in
// the struct is the canonical JSON key order (id, time, event, ...).
type Entry struct {
	ID       string         `json:"id"`
	Time     string         `json:"time"`
	Event    string         `json:"event"`
	Category string         `json:"category"`
	Severity string         `json:"severity"`
	Actor    Actor          `json:"actor"`
	Source   string         `json:"source,omitempty"`
	Target   *Target        `json:"target,omitempty"`
	Details  map[string]any `json:"details,omitempty"`
	Result   string         `json:"result"`
	Reason   string         `json:"reason,omitempty"`
	Prev     string         `json:"prev"`
}

// EventCategories toggles which event categories are recorded
// (AI.md `server.logs.audit.events`).
type EventCategories struct {
	Configuration bool
	Security      bool
	Backup        bool
	Server        bool
}

// Config configures the audit writer (resolved from server.logs.audit).
type Config struct {
	Enabled          bool
	Dir              string
	Filename         string
	Format           string
	ProjectName      string
	VendorName       string
	ProductVersion   string
	PCIDSS           bool
	IncludeUserAgent bool
	MaskEmails       bool
	MaskUsernames    bool
	Events           EventCategories
}

// Mirror receives a record after its authoritative JSONL entry is synced.
type Mirror interface {
	InsertAuditMirror(timestamp int64, level, category, action, actorIP, targetType, targetID, details string, success bool) error
}

// MirrorFunc adapts a function into a Mirror.
type MirrorFunc func(timestamp int64, level, category, action, actorIP, targetType, targetID, details string, success bool) error

func (f MirrorFunc) InsertAuditMirror(timestamp int64, level, category, action, actorIP, targetType, targetID, details string, success bool) error {
	return f(timestamp, level, category, action, actorIP, targetType, targetID, details, success)
}

// Writer appends audit entries to the audit log file.
type Writer struct {
	mu          sync.Mutex
	cfg         Config
	initialized bool
	prevHash    string
	mirror      Mirror
	remoteHook  func(severity, line string)
}

// New returns a Writer for the given config. A nil Writer, or one whose config
// is disabled, silently drops all entries — callers never need a nil check.
func New(cfg Config) *Writer {
	if cfg.Filename == "" {
		cfg.Filename = "audit.log"
	}
	return &Writer{cfg: cfg}
}

// Enabled reports whether the writer will record entries.
func (w *Writer) Enabled() bool {
	return w != nil && w.cfg.Enabled && w.cfg.Dir != ""
}

// SetMirror configures the best-effort queryable database mirror.
func (w *Writer) SetMirror(mirror Mirror) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.mirror = mirror
	w.mu.Unlock()
}

func (w *Writer) SetRemoteHook(hook func(severity, line string)) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.remoteHook = hook
	w.mu.Unlock()
}

// categoryEnabled maps an event category to its config toggle. Unknown
// categories default to enabled so new event types are never silently dropped.
func (w *Writer) categoryEnabled(category string) bool {
	switch category {
	case "config":
		return w.cfg.Events.Configuration
	case "security":
		return w.cfg.Events.Security
	case "backup":
		return w.cfg.Events.Backup
	case "server", "scheduler":
		return w.cfg.Events.Server
	default:
		return true
	}
}

// Log records one entry. Missing id/time/severity/result are filled with
// sensible defaults. The call is non-blocking-safe and never returns an error;
// write failures are logged to stderr and swallowed so auditing never breaks a
// request (AI.md: logging must not block the operation).
func (w *Writer) Log(e Entry) {
	if !w.Enabled() {
		return
	}
	if e.Category == "" {
		if i := strings.IndexByte(e.Event, '.'); i > 0 {
			e.Category = e.Event[:i]
		}
	}
	if !w.categoryEnabled(e.Category) {
		return
	}

	now := time.Now().UTC()
	if e.ID == "" {
		if id, err := newULID(now); err == nil {
			e.ID = id
		}
	}
	if e.Time == "" {
		e.Time = now.Format("2006-01-02T15:04:05.000Z07:00")
	}
	if e.Severity == "" {
		e.Severity = SeverityInfo
	}
	if e.Result == "" {
		e.Result = ResultSuccess
	}
	if e.Actor.Type == "" {
		if e.Actor.IP == "" {
			e.Actor.Type = "system"
		} else {
			e.Actor.Type = "anonymous"
		}
	}
	// Client addresses belong in access/security logs unless PCI-DSS requires
	// the origin on network events.
	if !w.cfg.PCIDSS || !isNetworkEvent(e.Event) {
		e.Actor.IP = ""
	}
	for key := range e.Details {
		normalized := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(key, "_", ""), ".", ""))
		if normalized == "ip" || normalized == "clientip" || normalized == "actorip" {
			delete(e.Details, key)
		}
	}
	if !w.cfg.IncludeUserAgent {
		e.Actor.UserAgent = ""
	} else if e.Actor.Type == "system" {
		e.Actor.UserAgent = ""
	} else {
		e.Actor.UserAgent = sanitizeUserAgent(e.Actor.UserAgent)
	}
	e.Actor.UserAgent = maskEmails(e.Actor.UserAgent)
	e.Reason = maskEmails(e.Reason)
	for key, value := range e.Details {
		if text, ok := value.(string); ok {
			text = maskEmails(text)
			if w.cfg.MaskUsernames && isUsernameKey(key) {
				text = maskUsername(text)
			}
			e.Details[key] = text
		}
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	w.ensureChainLocked()
	w.appendLocked(e, true)
}

func (w *Writer) appendLocked(e Entry, mirror bool) {
	e.Prev = w.prevHash
	line, err := marshalEntry(e, w.cfg)
	if err != nil {
		log.Printf("audit: marshal failed: %v", err)
		return
	}
	f, err := os.OpenFile(filepath.Join(w.cfg.Dir, w.cfg.Filename), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o640)
	if err != nil {
		log.Printf("audit: open failed: %v", err)
		return
	}
	lineHash := hashLine(line)
	if _, err := f.Write(append(line, '\n')); err != nil {
		log.Printf("audit: write failed: %v", err)
		w.initialized = false
		_ = f.Close()
		return
	}
	w.prevHash = lineHash
	if err := f.Sync(); err != nil {
		log.Printf("audit: fsync failed: %v", err)
		w.initialized = false
		_ = f.Close()
		return
	}
	if err := f.Close(); err != nil {
		log.Printf("audit: close failed: %v", err)
		return
	}
	if mirror && w.remoteHook != nil {
		w.remoteHook(e.Severity, string(line))
	}
	if mirror && w.mirror != nil && e.Event != "audit.mirror_failed" {
		if err := w.mirrorEntry(e); err != nil {
			log.Printf("audit.mirror_failed: audit_id=%s", e.ID)
			w.appendLocked(Entry{
				Event: "audit.mirror_failed", Category: "server", Severity: SeverityWarn,
				Actor: Actor{Type: "system"}, Details: map[string]any{"audit_id": e.ID}, Result: ResultFailure,
			}, false)
		}
	}
}

func (w *Writer) mirrorEntry(e Entry) error {
	details := make(map[string]any, len(e.Details)+7)
	for key, value := range e.Details {
		details[key] = value
	}
	details["audit_id"] = e.ID
	details["actor_type"] = e.Actor.Type
	if e.Actor.ID != "" {
		details["actor_id"] = e.Actor.ID
	}
	if e.Source != "" {
		details["source"] = e.Source
	}
	if e.Reason != "" {
		details["reason"] = e.Reason
	}
	if e.Actor.UserAgent != "" {
		details["user_agent"] = e.Actor.UserAgent
	}
	details["prev"] = e.Prev
	detailsJSON, err := json.Marshal(details)
	if err != nil {
		return err
	}
	at, err := time.Parse(time.RFC3339Nano, e.Time)
	if err != nil {
		return err
	}
	targetType, targetID := "", ""
	if e.Target != nil {
		targetType, targetID = e.Target.Type, e.Target.ID
	}
	return w.mirror.InsertAuditMirror(at.Unix(), e.Severity, e.Category, e.Event, e.Actor.IP, targetType, targetID, string(detailsJSON), e.Result == ResultSuccess)
}

// PrepareRotation verifies the active chain and writes the anchor before the
// logging manager renames or prunes the current audit file.
func (w *Writer) PrepareRotation() error {
	if !w.Enabled() {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ensureChainLocked()
	checkpoint := w.prevHash
	last, issue, reported, err := inspectChain(filepath.Join(w.cfg.Dir, w.cfg.Filename), filepath.Join(w.cfg.Dir, "audit.anchor"))
	if err != nil {
		return err
	}
	if issue == nil && checkpoint != "" && last != checkpoint {
		issue = &chainIssue{reason: "chain_mismatch"}
	}
	if issue != nil && !reported {
		w.reportChainIssueLocked(issue)
		last = w.prevHash
	}
	if last == "" {
		last = w.prevHash
	}
	if err := writeAnchor(w.cfg.Dir, last); err != nil {
		return err
	}
	w.prevHash = last
	w.initialized = true
	return nil
}

// maskEmails replaces the local part of any email-like token with its first
// character plus "***", preserving the domain (e.g. "jane@x.com" -> "j***@x.com").
// Single-character local parts become "*@domain".
func maskEmails(s string) string {
	if s == "" || !strings.Contains(s, "@") {
		return s
	}
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == '\t' || r == ',' || r == ';' || r == '<' || r == '>' || r == '"'
	})
	for _, tok := range fields {
		at := strings.IndexByte(tok, '@')
		if at <= 0 || at == len(tok)-1 {
			continue
		}
		domain := tok[at+1:]
		if !strings.Contains(domain, ".") {
			continue
		}
		local := tok[:at]
		var masked string
		if len(local) == 1 {
			masked = "*@" + domain
		} else {
			masked = local[:1] + "***@" + domain
		}
		s = strings.Replace(s, tok, masked, 1)
	}
	return s
}

func isUsernameKey(key string) bool {
	normalized := strings.ToLower(strings.NewReplacer("_", "", ".", "", "-", "").Replace(key))
	return normalized == "username" || normalized == "attemptedname" || normalized == "loginname"
}

func maskUsername(s string) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) == 0 {
		return ""
	}
	return string(runes[0]) + strings.Repeat("*", len(runes)-1)
}
