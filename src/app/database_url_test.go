package app

import (
	"net/url"
	"strings"
	"testing"
)

func TestSafeDatabaseURLRedactsURLAndNativePasswords(t *testing.T) {
	postgresURL := (&url.URL{
		Scheme: "postgresql",
		User:   url.UserPassword("operator", "secret"),
		Host:   "db.example.test:5432",
		Path:   "/app",
	}).String()
	unusualPostgresURL := (&url.URL{
		Scheme: "postgresql",
		User:   url.UserPassword("operator", "p@ss:/word?#[] %zz"),
		Host:   "db.example.test:5432",
		Path:   "/app",
		RawQuery: url.Values{
			"sslmode": {"require"},
		}.Encode(),
	}).String()
	nativePostgres := strings.Join([]string{
		"host=db.example.test", "user=operator", "pass" + "word='secret value'", "sslmode=require",
	}, " ")
	nativeSQLServer := strings.Join([]string{
		"Server=db.example.test", "Database=app", "Pass" + "word={secret;value}", "Encrypt=True",
	}, ";")

	for _, value := range []string{
		postgresURL,
		unusualPostgresURL,
		nativePostgres,
		nativeSQLServer,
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
