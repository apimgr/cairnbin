package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/apimgr/cairnbin/src/common/i18n"
	"github.com/apimgr/cairnbin/src/config"
)

func TestSecurityResearcherContactEncryption(t *testing.T) {
	key := bytes.Repeat([]byte{0x42}, 32)
	sealed, err := encryptSecurityResearcherContact(key, "researcher@example.com", "public-key")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("researcher@example.com")) || bytes.Contains(sealed, []byte("public-key")) {
		t.Fatalf("encrypted contact contains plaintext: %q", sealed)
	}
	got, err := decryptSecurityResearcherContact(key, sealed)
	if err != nil {
		t.Fatal(err)
	}
	if got.Email != "researcher@example.com" || got.GPG != "public-key" {
		t.Fatalf("decrypted contact = %+v", got)
	}
	if _, err := decryptSecurityResearcherContact(bytes.Repeat([]byte{0x24}, 32), sealed); err == nil {
		t.Fatal("wrong key decrypted researcher contact")
	}
}

func TestSecurityReportLanguageUsesCookieThenHeaderThenConfiguredDefault(t *testing.T) {
	i18n.Configure(i18n.Settings{
		Enabled: true, DefaultLanguage: "de", AvailableLanguages: []string{"en", "fr", "de"}, CookieName: "research-lang",
	})
	t.Cleanup(func() { i18n.Configure(i18n.Settings{}) })
	cfg := config.DefaultConfig()
	cfg.Server.I18n.DefaultLanguage = "de"

	request := httptest.NewRequest("GET", "/server/contact?lang=fr", nil)
	request.Header.Set("Accept-Language", "en")
	request.AddCookie(&http.Cookie{Name: "research-lang", Value: "de"})
	if got := securityReportLanguage(request, cfg); got != "de" {
		t.Fatalf("cookie language = %q, want de", got)
	}
	request = httptest.NewRequest("GET", "/server/contact?lang=fr", nil)
	request.Header.Set("Accept-Language", "en")
	if got := securityReportLanguage(request, cfg); got != "en" {
		t.Fatalf("header language = %q, want en (query must be ignored)", got)
	}
	request = httptest.NewRequest("GET", "/server/contact", nil)
	if got := securityReportLanguage(request, cfg); got != "de" {
		t.Fatalf("default language = %q, want de", got)
	}
}
