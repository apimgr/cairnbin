package sourcehealth

import (
	"testing"
)

func TestRecordResponseTracksPermanentRemovalAndRecovery(t *testing.T) {
	sources.Lock()
	sources.byID = make(map[string]sourceState)
	sources.Unlock()
	t.Cleanup(func() {
		sources.Lock()
		sources.byID = make(map[string]sourceState)
		sources.Unlock()
	})

	RecordResponse("nvd", "https://example.test/feed?token=secret", 404)
	if !Gone("nvd") || Status("nvd") != 404 {
		t.Fatal("404 response was not recorded as a permanent removal")
	}
	sources.Lock()
	got := sources.byID["nvd"].url
	sources.Unlock()
	if got != "https://example.test/feed?token=REDACTED" {
		t.Fatalf("stored URL = %q, want credential-redacted URL", got)
	}

	RecordResponse("nvd", "https://example.test/feed", 503)
	if !Gone("nvd") {
		t.Fatal("transient 503 cleared permanent removal state")
	}
	RecordResponse("nvd", "https://example.test/feed", 200)
	if Gone("nvd") || Status("nvd") != 0 {
		t.Fatal("successful response did not clear permanent removal state")
	}
}

func TestSanitizeURLRemovesCredentials(t *testing.T) {
	got := sanitizeURL("https://user:password@example.test/feed?api_key=secret&format=json")
	if got != "https://example.test/feed?api_key=REDACTED&format=json" {
		t.Fatalf("sanitizeURL() = %q", got)
	}
}
