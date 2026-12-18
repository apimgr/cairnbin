package app

import (
	"strings"
	"testing"
)

func TestSafeDatabaseURLRedactsURLAndNativePasswords(t *testing.T) {
	for _, value := range []string{
		"postgresql://operator:secret@db.example.test:5432/app",
		"postgresql://operator:p@ss:/word?#[] %zz@db.example.test:5432/app?sslmode=require",
		"host=db.example.test user=operator password='secret value' sslmode=require",
		"Server=db.example.test;Database=app;Password={secret;value};Encrypt=True",
	} {
		got := safeDatabaseURL(value)
		if strings.Contains(got, "secret") {
			t.Errorf("safeDatabaseURL(%q) leaked a credential", value)
		}
		if !strings.Contains(got, "********") {
			t.Errorf("safeDatabaseURL(%q) = %q did not mark the redacted credential", value, got)
		}
	}
}
