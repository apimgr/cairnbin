package config

import (
	"reflect"
	"testing"

	"github.com/apimgr/cairnbin/src/common/i18n"
)

func TestValidateI18n(t *testing.T) {
	c := I18nConfig{DefaultLanguage: "xx", AvailableLanguages: []string{"DE", "de", "bogus", "fr"}, FallbackLanguage: "zz", CookieName: "bad name", CookieMaxAge: "nope"}
	validateI18n(&c)
	if !reflect.DeepEqual(c.AvailableLanguages, []string{"de", "fr"}) {
		t.Errorf("available list = %v, want normalized supported languages", c.AvailableLanguages)
	}
	if c.DefaultLanguage != "de" {
		t.Errorf("default = %q, want first available language", c.DefaultLanguage)
	}
	if c.FallbackLanguage != "en" || c.CookieName != "lang" || c.CookieMaxAge != "365d" || c.I18nCookieSeconds() != 365*24*3600 {
		t.Errorf("sanitized = %+v", c)
	}
	empty := I18nConfig{}
	validateI18n(&empty)
	if !reflect.DeepEqual(empty.AvailableLanguages, i18n.SupportedCodes()) || empty.DefaultLanguage != "en" {
		t.Errorf("empty config = %+v", empty)
	}
}

func TestValidateI18nAllowsSingleAvailableLanguage(t *testing.T) {
	c := I18nConfig{DefaultLanguage: "fr", AvailableLanguages: []string{"fr"}, FallbackLanguage: "fr"}
	validateI18n(&c)
	if !reflect.DeepEqual(c.AvailableLanguages, []string{"fr"}) {
		t.Errorf("available = %v, want the configured language", c.AvailableLanguages)
	}
	if c.DefaultLanguage != "fr" || c.FallbackLanguage != "fr" {
		t.Errorf("language defaults = %q/%q, want fr/fr", c.DefaultLanguage, c.FallbackLanguage)
	}
}
