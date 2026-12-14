package server

import (
	"strings"
	"testing"

	"github.com/apimgr/cairnbin/src/common/i18n"
	"github.com/apimgr/cairnbin/src/config"
)

// TestRenderTrackingScript verifies provider tags stay external while executable
// provider configuration is served only from the same-origin endpoint.
func TestRenderTrackingScript(t *testing.T) {
	cases := []struct {
		name     string
		track    config.TrackingConfig
		wantTags []string
		wantBody []string
	}{
		{name: "disabled empty"},
		{name: "disabled none", track: config.TrackingConfig{Type: "none"}},
		{name: "unknown type", track: config.TrackingConfig{Type: "bogus", ID: "x"}},
		{name: "google ga4", track: config.TrackingConfig{Type: "google", ID: "G-ABC123"}, wantTags: []string{"googletagmanager.com/gtag/js?id=G-ABC123", "/mount/server/tracking.js"}, wantBody: []string{"gtag('config',\"G-ABC123\")"}},
		{name: "google legacy", track: config.TrackingConfig{Type: "google", ID: "UA-123-1"}, wantTags: []string{"google-analytics.com/analytics.js", "/mount/server/tracking.js"}, wantBody: []string{"ga('create',\"UA-123-1\",'auto')"}},
		{name: "matomo", track: config.TrackingConfig{Type: "matomo", ID: "3", URL: "https://m.example.com"}, wantTags: []string{"/mount/server/tracking.js"}, wantBody: []string{"m.example.com/matomo.php", "m.example.com/matomo.js", `setSiteId',"3"`}},
		{name: "piwik", track: config.TrackingConfig{Type: "piwik", ID: "7", URL: "https://p.example.com/"}, wantTags: []string{"/mount/server/tracking.js"}, wantBody: []string{"p.example.com/matomo.js", `setSiteId',"7"`}},
		{name: "owa", track: config.TrackingConfig{Type: "owa", ID: "site1", URL: "https://owa.example.com"}, wantTags: []string{"/mount/server/tracking.js"}, wantBody: []string{"owa.example.com/", `setSiteId',"site1"`}},
		{name: "fathom cloud", track: config.TrackingConfig{Type: "fathom", ID: "ABCDEF"}, wantTags: []string{"cdn.usefathom.com/script.js", `data-site="ABCDEF"`}},
		{name: "plausible cloud", track: config.TrackingConfig{Type: "plausible", ID: "example.com"}, wantTags: []string{"plausible.io/js/script.js", `data-domain="example.com"`}},
		{name: "umami", track: config.TrackingConfig{Type: "umami", ID: "uuid-1", URL: "https://u.example.com"}, wantTags: []string{"u.example.com/script.js", `data-website-id="uuid-1"`}},
		{name: "simple", track: config.TrackingConfig{Type: "simple"}, wantTags: []string{"scripts.simpleanalyticscdn.com/latest.js"}},
		{name: "cloudflare", track: config.TrackingConfig{Type: "cloudflare", ID: "tok123"}, wantTags: []string{"cloudflareinsights.com/beacon.min.js", `&#34;token&#34;:&#34;tok123&#34;`}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := string(renderTrackingScript(tc.track, "/mount"))
			if len(tc.wantTags) == 0 && got != "" {
				t.Fatalf("want no tracking tags, got %q", got)
			}
			if strings.Contains(got, "<script>") {
				t.Fatalf("tracking tags contain inline executable script: %s", got)
			}
			for _, want := range tc.wantTags {
				if !strings.Contains(got, want) {
					t.Errorf("tags missing %q: %s", want, got)
				}
			}
			body := trackingScriptBody(tc.track)
			if len(tc.wantBody) == 0 && body != "" {
				t.Fatalf("want no tracking body, got %q", body)
			}
			for _, want := range tc.wantBody {
				if !strings.Contains(body, want) {
					t.Errorf("tracking body missing %q: %s", want, body)
				}
			}
		})
	}
}

// TestBuildConsentClientConfig verifies the client consent config reflects the
// not-sold and sold variants and the opt-out defaults (PART 31).
func TestBuildConsentClientConfig(t *testing.T) {
	cfg := &config.Config{}
	p := &cfg.Server.Privacy
	p.Consent.ShowUntilAcknowledged = true
	p.Consent.Position = "top"
	p.Consent.Message = "We use cookies."
	p.Consent.MessageIfSold = "We use and sell cookies."
	p.Consent.Policy.Text = "Privacy Policy"
	p.Consent.Policy.URL = "/server/privacy"
	p.Consent.Buttons.Accept = "Accept"
	p.Consent.Buttons.Decline = "Decline"
	p.Consent.ShowPreferences = true
	p.Consent.PreferencesText = "Manage Preferences"
	p.Cookies.PreferencesEnabled = true
	p.Cookies.AnalyticsEnabled = true
	cfg.Server.Tracking.Type = "plausible"
	cfg.Server.Tracking.ID = "example.com"

	t.Run("not sold", func(t *testing.T) {
		c := buildConsentClientConfig(cfg)
		if c.Message != "We use cookies." {
			t.Errorf("Message = %q, want not-sold variant", c.Message)
		}
		if c.Position != "top" {
			t.Errorf("Position = %q, want top", c.Position)
		}
		if c.DefaultPreferences || c.DefaultAnalytics {
			t.Errorf("defaults = (%v,%v), want both false until visitor consent", c.DefaultPreferences, c.DefaultAnalytics)
		}
		if !c.PreferencesOffered || !c.AnalyticsOffered {
			t.Errorf("offered = (%v,%v), want both true", c.PreferencesOffered, c.AnalyticsOffered)
		}
		if !c.AnalyticsConfigured {
			t.Error("AnalyticsConfigured = false, want true")
		}
		if c.DataSold {
			t.Error("DataSold = true, want false")
		}
		if !strings.Contains(c.Descriptions.Analytics, i18n.Translate("en", "privacy.cookies.analytics_suffix_not_sold")) {
			t.Errorf("analytics desc = %q, want not-sold suffix", c.Descriptions.Analytics)
		}
	})

	t.Run("sold", func(t *testing.T) {
		p.Data.Sold = true
		c := buildConsentClientConfig(cfg)
		if c.Message != "We use and sell cookies." {
			t.Errorf("Message = %q, want sold variant", c.Message)
		}
		if !c.DataSold {
			t.Error("DataSold = false, want true")
		}
		if !strings.Contains(c.Descriptions.Analytics, i18n.Translate("en", "privacy.cookies.analytics_suffix_sold")) {
			t.Errorf("analytics desc = %q, want sold suffix", c.Descriptions.Analytics)
		}
	})

	t.Run("unoffered categories remain off", func(t *testing.T) {
		p.Cookies.PreferencesEnabled = false
		p.Cookies.AnalyticsEnabled = false
		c := buildConsentClientConfig(cfg)
		if c.PreferencesOffered || c.AnalyticsOffered || c.DefaultPreferences || c.DefaultAnalytics {
			t.Errorf("offered/defaults = (%v,%v,%v,%v), want all false", c.PreferencesOffered, c.AnalyticsOffered, c.DefaultPreferences, c.DefaultAnalytics)
		}
	})
}

func TestBuildConsentClientConfigLocalizesDefaultsAndPreservesOverrides(t *testing.T) {
	cfg := config.DefaultConfig()
	for _, lang := range []string{"en", "es", "fr", "de", "ar", "it", "ja", "zh"} {
		got := buildConsentClientConfig(cfg, lang)
		if want := i18n.Translate(lang, "privacy.consent_banner"); got.Message != want {
			t.Errorf("%s default consent message = %q, want %q", lang, got.Message, want)
		}
		if want := i18n.Translate(lang, "privacy.cookies.essential"); got.Descriptions.Essential != want {
			t.Errorf("%s essential description = %q, want %q", lang, got.Descriptions.Essential, want)
		}
	}

	cfg.Server.Privacy.Consent.Message = "Operator consent copy"
	got := buildConsentClientConfig(cfg, "es")
	if got.Message != "Operator consent copy" || got.Descriptions.Essential != i18n.Translate("es", "privacy.cookies.essential") {
		t.Errorf("operator consent override/localized essential description mismatch: message=%q essential=%q", got.Message, got.Descriptions.Essential)
	}
}

// TestConsentPosition verifies banner position normalization.
func TestConsentPosition(t *testing.T) {
	if got := consentPosition("top"); got != "top" {
		t.Errorf("top = %q", got)
	}
	if got := consentPosition(""); got != "bottom" {
		t.Errorf("empty = %q, want bottom", got)
	}
	if got := consentPosition("weird"); got != "bottom" {
		t.Errorf("weird = %q, want bottom", got)
	}
}
