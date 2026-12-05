package database

import (
	"net/url"
	"strings"
	"testing"
)

func TestValidateLibSQLRejectsCredentialAndTLSQueryParameters(t *testing.T) {
	for _, key := range []string{"token", "authToken", "auth_token", "jwt", "tls"} {
		t.Run(key, func(t *testing.T) {
			if err := validateLibSQL("libsql://database.example.com?" + key + "=hidden"); err == nil || strings.Contains(err.Error(), "hidden") {
				t.Fatalf("validateLibSQL error = %v, want a redacted rejection", err)
			}
		})
	}
	if err := validateLibSQL("libsql://database.example.com"); err != nil {
		t.Fatalf("validateLibSQL() rejected clean URL: %v", err)
	}
}

func TestValidateLibSQLHTTPRestrictsTargetsToPrivateNetworks(t *testing.T) {
	for _, tc := range []struct {
		url    string
		wantOK bool
	}{
		{"http://127.0.0.1:8080", true},
		{"http://192.168.1.10:8080", true},
		{"http://8.8.8.8:8080", false},
	} {
		err := validateLibSQL(tc.url)
		if (err == nil) != tc.wantOK {
			t.Errorf("validateLibSQL(%q) error = %v, wantOK %v", tc.url, err, tc.wantOK)
		}
	}
}

func TestValidateLibSQLRejectsUnsupportedSchemesAndEmbeddedCredentials(t *testing.T) {
	for _, rawURL := range []string{
		"sqlite://localhost/db",
		"ftp://localhost/db",
		"https:///missing-host",
	} {
		if err := validateLibSQL(rawURL); err == nil || strings.Contains(err.Error(), "password") {
			t.Errorf("validateLibSQL(%q) error = %v, want safe rejection", rawURL, err)
		}
	}
	for _, rawURL := range []string{
		(&url.URL{Scheme: "https", User: url.UserPassword("user", "password"), Host: "db.example.com"}).String(),
		(&url.URL{Scheme: "http", User: url.UserPassword("user", "password"), Host: "127.0.0.1:8080"}).String(),
	} {
		if err := validateLibSQL(rawURL); err != nil {
			t.Errorf("validateLibSQL(%q) rejected credential-bearing secret URL: %v", rawURL, err)
		}
	}
}
