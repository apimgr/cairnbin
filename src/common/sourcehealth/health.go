package sourcehealth

import (
	"log"
	"net/url"
	"strings"
	"sync"
	"time"
)

type sourceState struct {
	status      int
	url         string
	lastWarnDay string
}

var sources = struct {
	sync.Mutex
	byID        map[string]sourceState
	updateFails map[string]bool
}{byID: make(map[string]sourceState), updateFails: make(map[string]bool)}

// RecordResponse tracks permanent source removals and clears them after a later
// successful response. Warnings are rate-limited to one per source per UTC day.
func RecordResponse(id, rawURL string, status int) {
	if strings.TrimSpace(id) == "" {
		return
	}
	sources.Lock()
	defer sources.Unlock()
	state := sources.byID[id]
	if status != 404 && status != 410 && status != 401 && status != 403 && status != 405 {
		if status >= 200 && status < 300 {
			delete(sources.byID, id)
		}
		return
	}
	safeURL := sanitizeURL(rawURL)
	state.status = status
	state.url = safeURL
	if status == 401 || status == 403 || status == 405 {
		today := time.Now().UTC().Format("2006-01-02")
		if state.lastWarnDay != today {
			log.Printf("WARN: Data source %s configuration failure: HTTP %d for %s", id, status, safeURL)
			state.lastWarnDay = today
		}
		sources.byID[id] = state
		return
	}
	today := time.Now().UTC().Format("2006-01-02")
	if state.lastWarnDay != today {
		log.Printf("WARN: Data source %s is gone: HTTP %d for %s", id, status, safeURL)
		state.lastWarnDay = today
	}
	sources.byID[id] = state
}

// RecordUpdateFailure marks a dataset update as degraded until a later full
// update succeeds.
func RecordUpdateFailure(id string) {
	if strings.TrimSpace(id) == "" {
		return
	}
	sources.Lock()
	sources.updateFails[id] = true
	sources.Unlock()
}

// RecordUpdateSuccess clears a prior dataset update failure.
func RecordUpdateSuccess(id string) {
	if strings.TrimSpace(id) == "" {
		return
	}
	sources.Lock()
	delete(sources.updateFails, id)
	sources.Unlock()
}

// UpdateFailed reports whether the latest completed dataset update failed.
func UpdateFailed(id string) bool {
	sources.Lock()
	defer sources.Unlock()
	return sources.updateFails[id]
}

// Gone reports whether a source returned a permanent-removal status.
func Gone(id string) bool {
	sources.Lock()
	defer sources.Unlock()
	state, ok := sources.byID[id]
	return ok && (state.status == 404 || state.status == 410)
}

// ConfigurationFailed reports whether a source rejected the configured
// request with an authentication or method status.
func ConfigurationFailed(id string) bool {
	sources.Lock()
	defer sources.Unlock()
	state, ok := sources.byID[id]
	return ok && (state.status == 401 || state.status == 403 || state.status == 405)
}

// Status returns the permanent HTTP status for a source, or zero when it is
// not currently known to be gone.
func Status(id string) int {
	sources.Lock()
	defer sources.Unlock()
	return sources.byID[id].status
}

func sanitizeURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	u.User = nil
	query := u.Query()
	for key := range query {
		lower := strings.ToLower(key)
		if strings.Contains(lower, "token") || strings.Contains(lower, "key") || strings.Contains(lower, "password") || lower == "auth" {
			query.Set(key, "REDACTED")
		}
	}
	u.RawQuery = query.Encode()
	return u.String()
}
