package audit

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestWriter(t *testing.T, cfg Config) (*Writer, string) {
	t.Helper()
	dir := t.TempDir()
	cfg.Dir = dir
	if cfg.Filename == "" {
		cfg.Filename = "audit.log"
	}
	return New(cfg), filepath.Join(dir, cfg.Filename)
}

func readEntries(t *testing.T, path string) []Entry {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open log: %v", err)
	}
	defer func() { _ = f.Close() }()
	var out []Entry
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var e Entry
		if err := json.Unmarshal(line, &e); err != nil {
			t.Fatalf("unmarshal %q: %v", line, err)
		}
		out = append(out, e)
	}
	return out
}

func allEnabled() EventCategories {
	return EventCategories{Configuration: true, Security: true, Backup: true, Server: true}
}

func TestLog_FillsDefaults(t *testing.T) {
	w, path := newTestWriter(t, Config{Enabled: true, Events: allEnabled()})
	w.Log(Entry{Event: "security.status_viewed", Actor: Actor{IP: "203.0.113.9"}})

	entries := readEntries(t, path)
	if len(entries) != 1 {
		t.Fatalf("want 1 entry, got %d", len(entries))
	}
	e := entries[0]
	if len(e.ID) != 26 {
		t.Errorf("id length = %d, want a raw 26-character ULID", len(e.ID))
	}
	if e.Category != "security" {
		t.Errorf("category derived from event = %q, want security", e.Category)
	}
	if e.Severity != SeverityInfo {
		t.Errorf("severity default = %q, want info", e.Severity)
	}
	if e.Result != ResultSuccess {
		t.Errorf("result default = %q, want success", e.Result)
	}
	if e.Actor.Type != "anonymous" {
		t.Errorf("actor type = %q, want anonymous", e.Actor.Type)
	}
	if !strings.HasPrefix(e.Time, "20") || !strings.HasSuffix(e.Time, "Z") {
		t.Errorf("time not ISO8601 UTC: %q", e.Time)
	}
}

func TestLog_HashChainAndRotationAnchor(t *testing.T) {
	w, path := newTestWriter(t, Config{Enabled: true, Events: allEnabled()})
	w.Log(Entry{Event: "server.started"})
	w.Log(Entry{Event: "server.stopped"})
	entries := readEntries(t, path)
	if len(entries) != 2 || entries[0].Prev != zeroHash {
		t.Fatalf("first entries = %#v, first prev should be zero hash", entries)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	firstHash := sha256.Sum256([]byte(lines[0]))
	if got, want := entries[1].Prev, hex.EncodeToString(firstHash[:]); got != want {
		t.Fatalf("second prev = %q, want %q", got, want)
	}
	if err := w.PrepareRotation(); err != nil {
		t.Fatal(err)
	}
	anchor, err := os.ReadFile(filepath.Join(filepath.Dir(path), "audit.anchor"))
	if err != nil {
		t.Fatal(err)
	}
	lastHash := sha256.Sum256([]byte(lines[1]))
	if got, want := strings.TrimSpace(string(anchor)), hex.EncodeToString(lastHash[:]); got != want {
		t.Fatalf("rotation anchor = %q, want %q", got, want)
	}
	info, err := os.Stat(filepath.Join(filepath.Dir(path), "audit.anchor"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("anchor mode = %04o, want 0600", info.Mode().Perm())
	}
}

func TestLog_ReportsBrokenChainOnce(t *testing.T) {
	w, path := newTestWriter(t, Config{Enabled: true, Events: allEnabled()})
	w.Log(Entry{Event: "security.initial_event"})
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data = []byte(strings.Replace(string(data), "initial_event", "tampered_event", 1))
	if err := os.WriteFile(path, data, 0o640); err != nil {
		t.Fatal(err)
	}
	w.Log(Entry{Event: "security.next_event"})
	w2, _ := newTestWriter(t, Config{Enabled: true, Events: allEnabled()})
	w2.cfg.Dir = filepath.Dir(path)
	w2.cfg.Filename = filepath.Base(path)
	w2.Log(Entry{Event: "server.after_restart"})
	w3, _ := newTestWriter(t, Config{Enabled: true, Events: allEnabled()})
	w3.cfg.Dir = filepath.Dir(path)
	w3.cfg.Filename = filepath.Base(path)
	w3.Log(Entry{Event: "server.after_second_restart"})
	count := 0
	for _, entry := range readEntries(t, path) {
		if entry.Event == "security.audit_chain_broken" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("audit_chain_broken count = %d, want exactly one", count)
	}
}

func TestLogSyncsBeforeMirroringAndIncludesAuditID(t *testing.T) {
	w, path := newTestWriter(t, Config{Enabled: true, Events: allEnabled()})
	called := false
	w.SetMirror(MirrorFunc(func(_ int64, _, _, action, actorIP, targetType, targetID, details string, success bool) error {
		called = true
		entries := readEntries(t, path)
		if len(entries) != 1 || entries[0].Event != action {
			t.Fatalf("mirror ran before durable file append: %#v", entries)
		}
		if entries[0].Actor.IP != actorIP || action != "security.status_viewed" || targetType != "endpoint" || targetID != "/server/status" || !success {
			t.Fatalf("mirrored fields differ from file entry: entry=%+v actor_ip=%q target=%s/%s success=%t", entries[0], actorIP, targetType, targetID, success)
		}
		var mirrored map[string]any
		if err := json.Unmarshal([]byte(details), &mirrored); err != nil {
			t.Fatal(err)
		}
		if mirrored["audit_id"] != entries[0].ID {
			t.Fatalf("mirror audit_id = %v, want %q", mirrored["audit_id"], entries[0].ID)
		}
		return nil
	}))
	w.Log(Entry{Event: "security.status_viewed", Actor: Actor{IP: "203.0.113.7"}, Target: &Target{Type: "endpoint", ID: "/server/status"}})
	if !called {
		t.Fatal("database mirror was not called")
	}
}

func TestLogMirrorFailureIsRecordedWithoutRecursion(t *testing.T) {
	w, path := newTestWriter(t, Config{Enabled: true, Events: allEnabled()})
	calls := 0
	w.SetMirror(MirrorFunc(func(int64, string, string, string, string, string, string, string, bool) error {
		calls++
		return errors.New("unavailable")
	}))
	w.Log(Entry{Event: "server.started"})
	entries := readEntries(t, path)
	if len(entries) != 2 || entries[1].Event != "audit.mirror_failed" || entries[1].Details["audit_id"] != entries[0].ID {
		t.Fatalf("mirror failure records = %#v", entries)
	}
	if calls != 1 {
		t.Fatalf("mirror calls = %d, want 1 (failure event must not recurse)", calls)
	}
}

func TestPrepareRotationDetectsTamperedFinalEntry(t *testing.T) {
	w, path := newTestWriter(t, Config{Enabled: true, Events: allEnabled()})
	w.Log(Entry{Event: "server.started"})
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data = []byte(strings.Replace(string(data), "server.started", "server.tampered", 1))
	if err := os.WriteFile(path, data, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := w.PrepareRotation(); err != nil {
		t.Fatal(err)
	}
	entries := readEntries(t, path)
	if len(entries) != 2 || entries[1].Event != "security.audit_chain_broken" {
		t.Fatalf("rotation entries = %#v, want tamper event after edited final entry", entries)
	}
}

func TestLog_SystemActorOmitsIP(t *testing.T) {
	w, path := newTestWriter(t, Config{Enabled: true, Events: allEnabled()})
	w.Log(Entry{Event: "config.file_changed", Actor: Actor{Type: "system", Source: "scheduler"}, Source: "config_file"})
	e := readEntries(t, path)[0]
	if e.Actor.Type != "system" || e.Actor.IP != "" || e.Actor.Source != "scheduler" || e.Source != "config_file" {
		t.Fatalf("system audit actor/source = %+v / %q", e.Actor, e.Source)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"ip":""`) {
		t.Fatalf("system actor must omit actor.ip: %s", data)
	}
}

func TestLog_Append(t *testing.T) {
	w, path := newTestWriter(t, Config{Enabled: true, Events: allEnabled()})
	w.Log(Entry{Event: "server.started"})
	w.Log(Entry{Event: "server.stopped"})
	if got := len(readEntries(t, path)); got != 2 {
		t.Fatalf("want 2 appended entries, got %d", got)
	}
}

func TestLog_DisabledDropsAll(t *testing.T) {
	w, path := newTestWriter(t, Config{Enabled: false, Events: allEnabled()})
	w.Log(Entry{Event: "security.x"})
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("disabled writer should not create the log file")
	}
}

func TestLog_CategoryGating(t *testing.T) {
	w, path := newTestWriter(t, Config{
		Enabled: true,
		Events:  EventCategories{Configuration: true, Security: false, Backup: true, Server: true},
	})
	w.Log(Entry{Event: "security.report_received"})
	w.Log(Entry{Event: "config.changed"})
	entries := readEntries(t, path)
	if len(entries) != 1 {
		t.Fatalf("want 1 entry (security gated off), got %d", len(entries))
	}
	if entries[0].Category != "config" {
		t.Errorf("surviving entry category = %q, want config", entries[0].Category)
	}
}

func TestLog_MaskEmails(t *testing.T) {
	w, path := newTestWriter(t, Config{
		Enabled: true, MaskEmails: true, IncludeUserAgent: true, Events: allEnabled(),
	})
	w.Log(Entry{
		Event:   "security.report_received",
		Reason:  "reported by jane.doe@example.com today",
		Details: map[string]any{"contact": "a@b.com"},
	})
	e := readEntries(t, path)[0]
	if strings.Contains(e.Reason, "jane.doe@example.com") {
		t.Errorf("email not masked in reason: %q", e.Reason)
	}
	if !strings.Contains(e.Reason, "j***@example.com") {
		t.Errorf("masked form missing in reason: %q", e.Reason)
	}
	if c, _ := e.Details["contact"].(string); c != "*@b.com" {
		t.Errorf("single-char local mask = %q, want *@b.com", c)
	}
}

func TestLog_IncludeUserAgentToggle(t *testing.T) {
	w, path := newTestWriter(t, Config{
		Enabled: true, IncludeUserAgent: false, Events: allEnabled(),
	})
	w.Log(Entry{Event: "security.x", Actor: Actor{IP: "1.2.3.4", UserAgent: "curl/8"}})
	e := readEntries(t, path)[0]
	if e.Actor.UserAgent != "" {
		t.Errorf("user agent should be stripped, got %q", e.Actor.UserAgent)
	}
}

func TestLog_NilWriterSafe(t *testing.T) {
	var w *Writer
	if w.Enabled() {
		t.Fatal("nil writer must report disabled")
	}
	w.Log(Entry{Event: "server.started"})
}

func TestMaskEmails_NonEmail(t *testing.T) {
	in := "no address here"
	if got := maskEmails(in); got != in {
		t.Errorf("maskEmails(%q) = %q, want unchanged", in, got)
	}
}
