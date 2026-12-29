package sourcehealth

import (
	"net/url"
	"testing"
)

func TestRecordResponseTracksPermanentRemovalAndRecovery(t *testing.T) {
	sources.Lock()
	sources.byID = make(map[string]sourceState)
	sources.updateFails = make(map[string]bool)
	sources.Unlock()
	t.Cleanup(func() {
		sources.Lock()
		sources.byID = make(map[string]sourceState)
		sources.updateFails = make(map[string]bool)
		sources.Unlock()
	})

	RecordResponse("nvd", (&url.URL{Scheme: "https", Host: "example.test", Path: "/feed", RawQuery: url.Values{"token": {"secret"}}.Encode()}).String(), 404)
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

func TestUpdateFailurePersistsUntilFullUpdateSucceeds(t *testing.T) {
	RecordUpdateFailure("nvd")
	if !UpdateFailed("nvd") {
		t.Fatal("failed dataset update was not recorded")
	}
	RecordResponse("nvd", "https://example.test/feed", 200)
	if !UpdateFailed("nvd") {
		t.Fatal("one successful page cleared a failed dataset update")
	}
	RecordUpdateSuccess("nvd")
	if UpdateFailed("nvd") {
		t.Fatal("successful full update did not clear the failure")
	}
}

func TestConfigurationFailureTracksAuthenticationAndMethodStatuses(t *testing.T) {
	sources.Lock()
	sources.byID = make(map[string]sourceState)
	sources.updateFails = make(map[string]bool)
	sources.Unlock()
	t.Cleanup(func() {
		sources.Lock()
		sources.byID = make(map[string]sourceState)
		sources.updateFails = make(map[string]bool)
		sources.Unlock()
	})
	for _, status := range []int{401, 403, 405} {
		RecordResponse("nvd", "https://example.test/feed", status)
		if !ConfigurationFailed("nvd") {
			t.Fatalf("HTTP %d was not recorded as a configuration failure", status)
		}
		if Gone("nvd") {
			t.Fatalf("HTTP %d was incorrectly classified as a gone source", status)
		}
	}
	RecordResponse("nvd", "https://example.test/feed", 503)
	if !ConfigurationFailed("nvd") {
		t.Fatal("transient failure cleared configuration failure state")
	}
	RecordResponse("nvd", "https://example.test/feed", 200)
	if ConfigurationFailed("nvd") {
		t.Fatal("successful response did not clear configuration failure state")
	}
}

func TestSanitizeURLRemovesCredentials(t *testing.T) {
	rawURL := (&url.URL{
		Scheme: "https",
		User:   url.UserPassword("user", "password"),
		Host:   "example.test",
		Path:   "/feed",
		RawQuery: url.Values{
			"api_key": {"secret"},
			"format":  {"json"},
		}.Encode(),
	}).String()
	got := sanitizeURL(rawURL)
	if got != "https://example.test/feed?api_key=REDACTED&format=json" {
		t.Fatalf("sanitizeURL() = %q", got)
	}
}
