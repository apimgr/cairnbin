package config

import (
	"net/url"
	"testing"
)

func TestNormalizeLibSQLURLRemovesAllQueryOptions(t *testing.T) {
	clean, token := normalizeLibSQLURL("libsql://db.example.com?authToken=secret&tls=true&other=value")
	if token != "secret" {
		t.Fatalf("extracted token = %q, want token value", token)
	}
	parsed, err := url.Parse(clean)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.RawQuery != "" {
		t.Errorf("normalized libSQL URL retained query options: %q", parsed.RawQuery)
	}
}
