package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/apimgr/cairnbin/src/common/i18n"
	"github.com/apimgr/cairnbin/src/config"
)

func TestSelfHealingHealthResponseKeepsNullableFields(t *testing.T) {
	encoded, err := json.Marshal(SelfHealingInfo{Enabled: true})
	if err != nil {
		t.Fatalf("marshal self-healing info: %v", err)
	}
	body := string(encoded)
	for _, want := range []string{`"enabled":true`, `"exhausted":false`, `"attempts":0`, `"last_attempt":null`, `"next_attempt":null`} {
		if !strings.Contains(body, want) {
			t.Errorf("self-healing JSON missing %s in %s", want, body)
		}
	}
}

func TestHealthCheckLabelsUseLocalizedFiniteAndDynamicKeys(t *testing.T) {
	tests := []struct {
		lang, key, want string
	}{
		{"en", "database", "🗄️ Database"},
		{"en", "geoip_country", "🌍 GeoIP country"},
		{"en", "blocklist_ads", "🛡️ Blocklist: ads"},
		{"es", "cve_nvd", "🛡️ Datos CVE"},
		{"en", "trivy_db", "🛡️ Trivy database"},
		{"fr", "certificates_tls", "🔐 Certificats : tls"},
		{"en", "unregistered_key", "Check: unregistered_key"},
	}
	for _, test := range tests {
		if got := healthCheckLabel(test.lang, test.key); got != test.want {
			t.Errorf("healthCheckLabel(%q, %q) = %q, want %q", test.lang, test.key, got, test.want)
		}
	}
}

func TestHealthLabelsExistInEveryLocale(t *testing.T) {
	keys := []string{
		"health.check.database",
		"health.check.cache",
		"health.check.disk",
		"health.check.scheduler",
		"health.check.geoip_country",
		"health.check.cve_nvd",
		"health.check.trivy_db",
		"health.check.unknown",
		"health.check_kind.blocklist",
		"health.check_kind.data",
		"health.check_kind.geoip",
		"health.check_kind.certificates",
		"health.degraded_reasons_title",
		"health.degraded_reasons.server_token_invalid",
		"health.degraded_reasons.secrets_unreadable",
		"health.degraded_reasons.config_conflict",
		"health.degraded_reasons.config_migration_failed",
		"health.auto_refresh_prefix",
		"health.auto_refresh_suffix",
		"health.pause_refresh",
		"health.resume_refresh",
	}
	for _, lang := range i18n.SupportedCodes() {
		for _, key := range keys {
			if got := i18n.Translate(lang, key); got == key {
				t.Errorf("locale %s has missing translation for %s", lang, key)
			}
		}
		if got := healthCheckLabel(lang, "blocklist_ads"); strings.Contains(got, "{") || got == i18n.Translate(lang, "health.check.unknown") {
			t.Errorf("locale %s has incomplete dynamic check label: %q", lang, got)
		}
	}
}

func TestHealthDegradedReasonUsesCurrentLocaleKeys(t *testing.T) {
	if got := healthDegradedReasonLabel("en", "config_migration_failed"); got != "Legacy configuration value could not be migrated" {
		t.Fatalf("migration degraded reason = %q", got)
	}
}

func TestOverlayStartingStatusIsLocalizedInHTMLAndFrontendText(t *testing.T) {
	features := FeaturesInfo{
		Tor: TorInfo{Enabled: true, Status: "starting"},
		I2P: I2PInfo{Enabled: true, Status: "starting"},
	}
	if got := healthOverlayStatusLabel("en", "starting"); got != "Starting" {
		t.Fatalf("starting overlay label = %q, want localized Starting", got)
	}

	var frontendText strings.Builder
	writeHealthFrontendText(&frontendText, HealthResponse{
		Project:  ProjectInfo{Name: "Cairnbin", Tagline: "Share safely"},
		Status:   "healthy",
		Features: features,
	}, "en")
	if got := frontendText.String(); strings.Count(got, "starting") != 2 {
		t.Fatalf("frontend text should preserve both overlay status words:\n%s", got)
	}
	if strings.Contains(frontendText.String(), "Starting") {
		t.Fatalf("frontend text localized a fixed overlay status:\n%s", frontendText.String())
	}

	var unavailableText strings.Builder
	writeHealthFrontendText(&unavailableText, HealthResponse{
		Features: FeaturesInfo{Tor: TorInfo{Status: "unavailable"}},
	}, "en")
	if !strings.Contains(unavailableText.String(), "unavailable") {
		t.Fatalf("frontend text did not preserve unavailable status:\n%s", unavailableText.String())
	}

	cfg := config.DefaultConfig()
	s := New(&stubDB{}, cfg, nil, "1.0.0", "abc1234", "2026-01-05T14:03:07Z", t.TempDir(), t.TempDir())
	request := httptest.NewRequest("GET", "/server/healthz", nil)
	html, err := s.renderTemplateToString(request, "healthz.html", map[string]interface{}{
		"Health": HealthResponse{
			Project:    ProjectInfo{Name: "Cairnbin", Tagline: "Share safely"},
			Status:     "healthy",
			Version:    "1.0.0",
			Mode:       "production",
			DBType:     "postgres",
			DBLocality: "remote",
			Features:   features,
		},
		"UptimeDisplay": "1 minute",
		"SiteTitle":     cfg.Web.SiteTitle,
	})
	if err != nil {
		t.Fatalf("render health HTML: %v", err)
	}
	if strings.Count(html, ">Starting</span>") != 2 {
		t.Fatalf("health HTML should label both overlays as Starting:\n%s", html)
	}
	if !strings.Contains(html, "PostgreSQL (remote)") {
		t.Fatalf("health HTML should show database engine and locality:\n%s", html)
	}
}

func TestHealthGuidanceReportsExhaustedRecovery(t *testing.T) {
	var output strings.Builder
	writeHealthFrontendGuidance(&output, HealthResponse{
		Maintenance: &MaintenanceInfo{
			SelfHealing: SelfHealingInfo{Enabled: true, Exhausted: true, Attempts: 3},
		},
	}, "en")
	if !strings.Contains(output.String(), "Attempts exhausted") {
		t.Errorf("exhausted recovery guidance = %q", output.String())
	}
	if strings.Contains(output.String(), "Next attempt") {
		t.Errorf("exhausted recovery reports next attempt: %q", output.String())
	}
}

func TestOwnerTokenTimeUsesLocaleDateTime(t *testing.T) {
	if got := ownerTokenTime("en", "UTC", "2026-01-05T14:03:07Z"); got != "January 05, 2026 at 14:03:07 UTC" {
		t.Errorf("owner token time = %q, want localized date-time", got)
	}
}

func TestWriteHealthFrontendTextHumanizesValues(t *testing.T) {
	var output strings.Builder
	writeHealthFrontendText(&output, HealthResponse{
		Project:   ProjectInfo{Name: "Cairnbin", Tagline: "Share safely"},
		Status:    "healthy",
		Version:   "1.0.0",
		GoVersion: "go1.26.0",
		Build:     BuildInfo{Commit: "abc1234", Date: "2026-01-05T14:03:07Z"},
		Uptime:    "1m 5s",
		Mode:      "production",
		Timestamp: time.Date(2026, 1, 5, 14, 3, 7, 0, time.UTC),
		Checks:    ChecksInfo{Database: "ok", Cache: "ok", Disk: "ok", Scheduler: "ok"},
		Stats:     StatsInfo{RequestsTotal: 12847, Requests24h: 45678, ActiveConns: 42},
	}, "en")

	body := output.String()
	for _, want := range []string{"1 minute 5 seconds", "January 05, 2026 at 14:03:07 UTC", "12,847", "45,678", "SQLite (local)"} {
		if !strings.Contains(body, want) {
			t.Errorf("health text missing %q in %q", want, body)
		}
	}
	if strings.Contains(body, "1m 5s") || strings.Contains(body, "2026-01-05T14:03:07Z") {
		t.Errorf("health text contains machine-formatted values: %q", body)
	}
}

func TestWriteHealthFrontendTextIncludesLocalizedGuidance(t *testing.T) {
	nextAttempt := time.Date(2026, 1, 5, 14, 4, 0, 0, time.UTC)
	var output strings.Builder
	writeHealthFrontendText(&output, HealthResponse{
		Project:        ProjectInfo{Name: "Cairnbin", Tagline: "Share safely"},
		Status:         "maintenance",
		Version:        "1.0.0",
		GoVersion:      "go1.26.0",
		Uptime:         "45s",
		Mode:           "production",
		Timestamp:      time.Date(2026, 1, 5, 14, 3, 7, 0, time.UTC),
		PendingRestart: true,
		RestartReason:  []string{"db.url"},
		Maintenance: &MaintenanceInfo{
			Reason:  "database_connection",
			Message: "Database connection failed",
			Since:   time.Date(2026, 1, 5, 14, 0, 0, 0, time.UTC),
			SelfHealing: SelfHealingInfo{
				Enabled:     true,
				Attempts:    3,
				NextAttempt: &nextAttempt,
			},
		},
	}, "en")

	body := output.String()
	for _, want := range []string{"Maintenance in Progress: Database connection failed", "Reason:", "Since:", "Recovery:", "Next attempt:", "Restart Required", "Configuration"} {
		if !strings.Contains(body, want) {
			t.Errorf("health guidance missing %q in %q", want, body)
		}
	}
	if strings.Contains(body, "database_connection") || strings.Contains(body, "db.url") {
		t.Errorf("health guidance exposed a machine value: %q", body)
	}
}
