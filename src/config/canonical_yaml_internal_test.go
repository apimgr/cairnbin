package config

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestMarshalCanonicalRoundTripsEveryRuntimeSection(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Server.Database.Type = "postgres"
	cfg.Server.Metrics.IncludeRuntime = false
	cfg.Server.Logging.Level = "debug"
	cfg.Server.Logging.App.Filename = "runtime-only.log"
	cfg.Server.I18n.Enabled = false
	cfg.Web.LLMs.Enabled = false
	cfg.Server.CSRF.TokenLength = 99
	cfg.Server.RateLimit.Read.Requests = 17
	cfg.Server.Limits.MaxBodySize = 4096
	cfg.Server.Tor.Enabled = false
	cfg.Server.PIDFile = false
	cfg.Server.DataDir = "/srv/cairnbin/data"
	cfg.Server.CLI.BinaryDownload.Dir = "/srv/cairnbin/distribution"
	cfg.Server.CLI.BinaryDownload.RequireAuth = true
	cfg.Tracking = TrackingConfig{Type: "matomo", ID: "1", URL: "https://analytics.example.test"}
	cfg.Web.Security.Policy = "# Custom disclosure policy"

	encoded, err := MarshalCanonical(cfg)
	if err != nil {
		t.Fatalf("MarshalCanonical: %v", err)
	}
	var root map[string]any
	if err := yaml.Unmarshal(encoded, &root); err != nil {
		t.Fatalf("parse canonical YAML: %v", err)
	}
	for _, section := range []string{"metrics", "geoip", "tor", "i2p", "log", "notify", "ssl", "db", "backup", "update", "cli", "i18n", "cache", "limit", "proxy", "url_detection", "termbin", "maintenance", "contact", "page", "privacy", "tracking", "healthz", "compression", "security", "debug", "restore", "compliance", "scheduler", "branding", "seo", "token"} {
		if _, ok := root[section]; !ok {
			t.Errorf("canonical YAML omits root section %q", section)
		}
	}
	server, ok := root["server"].(map[string]any)
	if !ok {
		t.Fatal("canonical YAML omits server identity section")
	}
	for _, forbidden := range []string{"metrics", "database", "logs", "notifications", "cache", "tor", "geoip", "ssl", "rate_limit", "limits", "pidfile", "data_dir", "security", "tracking"} {
		if _, ok := server[forbidden]; ok {
			t.Errorf("server.%s remains nested instead of using its canonical section", forbidden)
		}
	}
	if server["pid"] != false {
		t.Errorf("server.pid = %#v, want false", server["pid"])
	}
	data := root["data"].(map[string]any)
	tracking := root["tracking"].(map[string]any)
	if tracking["type"] != "matomo" || tracking["id"] != "1" || tracking["url"] != "https://analytics.example.test" {
		t.Errorf("canonical root tracking = %#v", tracking)
	}
	if data["dir"] != "/srv/cairnbin/data" {
		t.Errorf("data.dir = %#v", data["dir"])
	}
	cli := root["cli"].(map[string]any)["binary_download"].(map[string]any)
	if cli["dir"] != "/srv/cairnbin/distribution" || cli["require_auth"] != true {
		t.Errorf("canonical CLI distribution config = %#v", cli)
	}
	web := root["web"].(map[string]any)
	security := web["security"].(map[string]any)
	if security["policy"] != "# Custom disclosure policy" {
		t.Errorf("canonical web.security.policy = %#v", security["policy"])
	}

	decoded := DefaultConfig()
	if err := decodeConfig(encoded, decoded); err != nil {
		t.Fatalf("decode canonical YAML: %v", err)
	}
	if decoded.Server.Database.Type != "postgres" || decoded.Server.Logging.Level != "debug" || decoded.Server.Metrics.IncludeRuntime || decoded.Server.RateLimit.Read.Requests != 17 || decoded.Server.Limits.MaxBodySize != 4096 || decoded.Server.Tor.Enabled || decoded.Server.PIDFile || decoded.Server.DataDir != "/srv/cairnbin/data" || decoded.Server.CLI.BinaryDownload.Dir != "/srv/cairnbin/distribution" || !decoded.Server.CLI.BinaryDownload.RequireAuth || decoded.Web.Security.Policy != "# Custom disclosure policy" {
		t.Fatalf("canonical round trip lost runtime values: server=%+v", decoded.Server)
	}
}

func TestCanonicalToRuntimeMovesLegacyServerTrackingToRoot(t *testing.T) {
	got, err := canonicalToRuntimeYAML([]byte("server:\n  tracking:\n    type: matomo\n    id: '1'\n"))
	if err != nil {
		t.Fatalf("canonicalToRuntimeYAML: %v", err)
	}
	var root map[string]any
	if err := yaml.Unmarshal(got, &root); err != nil {
		t.Fatalf("parse runtime YAML: %v", err)
	}
	server := root["server"].(map[string]any)
	if _, ok := server["tracking"]; ok {
		t.Fatal("legacy server.tracking was not removed")
	}
	tracking := root["tracking"].(map[string]any)
	if tracking["type"] != "matomo" || tracking["id"] != "1" {
		t.Fatalf("root tracking = %#v", tracking)
	}
}

func TestCanonicalTrackingTakesPrecedenceOverLegacyServerTracking(t *testing.T) {
	got, err := canonicalToRuntimeYAML([]byte("tracking:\n  type: plausible\n  id: canonical\nserver:\n  tracking:\n    type: matomo\n    id: legacy\n    url: https://analytics.example.test\n"))
	if err != nil {
		t.Fatalf("canonicalToRuntimeYAML: %v", err)
	}
	var root map[string]any
	if err := yaml.Unmarshal(got, &root); err != nil {
		t.Fatalf("parse runtime YAML: %v", err)
	}
	tracking := root["tracking"].(map[string]any)
	if tracking["type"] != "plausible" || tracking["id"] != "canonical" || tracking["url"] != "https://analytics.example.test" {
		t.Fatalf("merged tracking = %#v", tracking)
	}
}

func TestMigrateLegacyServerSectionsToCanonicalRootWithCanonicalPrecedence(t *testing.T) {
	input := []byte("server:\n  metrics:\n    include_system: false\n  database:\n    driver: sqlite\n    url: sqlite.db\n  logs:\n    level: warn\n  tor:\n    enabled: false\n  rate_limit:\n    read:\n      requests: 99\ndb:\n  driver: postgres\n  url: postgres://db/app\nmetrics:\n  include_runtime: false\nlog:\n  level: debug\nlimit:\n  read:\n    requests: 7\n")
	var root map[string]any
	if err := yaml.Unmarshal(migrateLegacyKeys(input), &root); err != nil {
		t.Fatalf("parse migrated config: %v", err)
	}
	server, _ := root["server"].(map[string]any)
	if _, ok := server["database"]; ok {
		t.Fatal("legacy server.database remains nested")
	}
	db := root["db"].(map[string]any)
	if db["driver"] != "postgres" || db["url"] != "postgres://db/app" {
		t.Fatalf("canonical db values lost precedence: %#v", db)
	}
	metrics := root["metrics"].(map[string]any)
	if metrics["include_system"] != false || metrics["include_runtime"] != false {
		t.Fatalf("metrics values were not merged: %#v", metrics)
	}
	logConfig := root["log"].(map[string]any)
	if logConfig["level"] != "debug" {
		t.Fatalf("canonical log.level lost precedence: %#v", logConfig)
	}
	limit := root["limit"].(map[string]any)["read"].(map[string]any)
	if limit["requests"] != 7 {
		t.Fatalf("canonical limit value lost precedence: %#v", limit)
	}
	if strings.Contains(string(migrateLegacyKeys(input)), "server:\n  metrics:") {
		t.Fatal("legacy server section was not moved to canonical root")
	}
}

func TestCanonicalFieldNamesTranslateToRuntimeAndBack(t *testing.T) {
	input := []byte("server:\n  port: 64123\nlog:\n  level: debug\n  custom: '%s'\n  access:\n    type: json\n    file: access.json\n  syslog:\n    tls_verify_peer: false\nnotify:\n  email:\n    smtp_host: mail.example.com\n    smtp_port: 2525\n    from_name: Cairnbin\n    events_security_alert: true\ncontact:\n  admin:\n    webhooks_telegram: https://hooks.example.com/admin\n    webhooks_telegram_secret: signing-secret\nbackup:\n  encryption:\n    password: backup-secret\nprivacy:\n  consent:\n    policy_url: /privacy-policy\n    buttons_accept: Accept cookies\n  cookies:\n    analytics_enabled: false\nweb:\n  headers:\n    clear_site_data_on_token_revocation: false\n    nel_enabled: false\n")
	cfg := DefaultConfig()
	if err := decodeConfig(input, cfg); err != nil {
		t.Fatalf("decode canonical config: %v", err)
	}
	if cfg.Server.Logging.Access.Format != "json" || cfg.Server.Logging.Access.Filename != "access.json" || cfg.Server.Logging.Defaults.Custom != "%s" || cfg.Server.Logging.Syslog.TLS.VerifyPeer == nil || *cfg.Server.Logging.Syslog.TLS.VerifyPeer {
		t.Fatalf("canonical log keys did not reach runtime fields: %+v", cfg.Server.Logging)
	}
	if cfg.Server.Notifications.Email.SMTP.Host != "mail.example.com" || cfg.Server.Notifications.Email.SMTP.Port != 2525 || cfg.Server.Notifications.Email.From.Name != "Cairnbin" || !cfg.Server.Notifications.Email.Events.SecurityAlert {
		t.Fatalf("canonical notification keys did not reach runtime fields: %+v", cfg.Server.Notifications.Email)
	}
	cfg.fieldSources = map[string]string{"notify.email.smtp_host": "dropin.yml"}
	if cfg.SourceFile("server.notifications.email.smtp.host") != "dropin.yml" {
		t.Fatalf("runtime source lookup did not resolve canonical key: %q", cfg.SourceFile("server.notifications.email.smtp.host"))
	}
	if cfg.Server.Contact.Admin.Webhooks["telegram"] != "https://hooks.example.com/admin" {
		t.Fatalf("canonical contact webhook did not reach runtime field: %+v", cfg.Server.Contact.Admin.Webhooks)
	}
	if cfg.Server.Contact.Admin.Webhooks["telegram_secret"] != "signing-secret" || cfg.Server.Backup.EncryptionPassword != "backup-secret" {
		t.Fatalf("canonical secret fields did not reach runtime fields: webhook=%+v backup=%q", cfg.Server.Contact.Admin.Webhooks, cfg.Server.Backup.EncryptionPassword)
	}
	if cfg.Server.Privacy.Consent.Policy.URL != "/privacy-policy" || cfg.Server.Privacy.Consent.Buttons.Accept != "Accept cookies" || cfg.Server.Privacy.Cookies.AnalyticsEnabled || cfg.Web.Headers.ClearSiteData.OnTokenRevocation || cfg.Web.Headers.NEL.Enabled {
		t.Fatalf("canonical privacy/web fields did not reach runtime fields: privacy=%+v headers=%+v", cfg.Server.Privacy, cfg.Web.Headers)
	}

	encoded, err := MarshalCanonical(cfg)
	if err != nil {
		t.Fatalf("MarshalCanonical: %v", err)
	}
	var root map[string]any
	if err := yaml.Unmarshal(encoded, &root); err != nil {
		t.Fatalf("parse canonical output: %v", err)
	}
	if strings.Contains(string(encoded), "smtp:\n") || strings.Contains(string(encoded), "filename:") || strings.Contains(string(encoded), "format:") || strings.Contains(string(encoded), "runtime-only.log") || strings.Contains(string(encoded), "token_length") || strings.Contains(string(encoded), "llms:\n    enabled") {
		t.Fatalf("runtime-only field names leaked into canonical output:\n%s", encoded)
	}
	logConfig := root["log"].(map[string]any)
	access := logConfig["access"].(map[string]any)
	if access["type"] != "json" || access["file"] != "access.json" {
		t.Fatalf("canonical log output lost values: %#v", access)
	}
	notify := root["notify"].(map[string]any)["email"].(map[string]any)
	if notify["smtp_host"] != "mail.example.com" || notify["smtp_port"] != 2525 || notify["from_name"] != "Cairnbin" || notify["events_security_alert"] != true {
		t.Fatalf("canonical notification output lost values: %#v", notify)
	}
	contact := root["contact"].(map[string]any)["admin"].(map[string]any)
	backup := root["backup"].(map[string]any)["encryption"].(map[string]any)
	if contact["webhooks_telegram"] != "https://hooks.example.com/admin" || contact["webhooks_telegram_secret"] != "signing-secret" || backup["password"] != "backup-secret" {
		t.Fatalf("canonical secret output lost values: contact=%#v backup=%#v", contact, backup)
	}
	privacy := root["privacy"].(map[string]any)
	consent := privacy["consent"].(map[string]any)
	privacyCookies := privacy["cookies"].(map[string]any)
	webHeaders := root["web"].(map[string]any)["headers"].(map[string]any)
	if consent["policy_url"] != "/privacy-policy" || consent["buttons_accept"] != "Accept cookies" || privacyCookies["analytics_enabled"] != false || webHeaders["clear_site_data_on_token_revocation"] != false || webHeaders["nel_enabled"] != false {
		t.Fatalf("canonical privacy/web output lost values: consent=%#v cookies=%#v headers=%#v", consent, privacyCookies, webHeaders)
	}
}

func TestLegacyFieldNamesMigrateInPlaceToCanonicalNames(t *testing.T) {
	input := []byte("server:\n  logs:\n    access:\n      format: json\n      filename: access.json\n  notifications:\n    email:\n      smtp:\n        host: mail.example.com\n      events:\n        security_alert: true\n  contact:\n    admin:\n      webhooks:\n        telegram: https://hooks.example.com/admin\n")
	migrated := migrateLegacyKeys(input)
	var root map[string]any
	if err := yaml.Unmarshal(migrated, &root); err != nil {
		t.Fatalf("parse migrated config: %v", err)
	}
	logConfig := root["log"].(map[string]any)["access"].(map[string]any)
	if logConfig["type"] != "json" || logConfig["file"] != "access.json" {
		t.Fatalf("legacy log keys did not migrate: %#v", logConfig)
	}
	notify := root["notify"].(map[string]any)["email"].(map[string]any)
	if notify["smtp_host"] != "mail.example.com" || notify["events_security_alert"] != true {
		t.Fatalf("legacy notification keys did not migrate: %#v", notify)
	}
	admin := root["contact"].(map[string]any)["admin"].(map[string]any)
	if admin["webhooks_telegram"] != "https://hooks.example.com/admin" {
		t.Fatalf("legacy webhook key did not migrate: %#v", admin)
	}
	if !strings.Contains(string(migrated), "smtp_host: mail.example.com") || strings.Contains(string(migrated), "smtp:\n") {
		t.Fatalf("legacy SMTP fields did not migrate to canonical key names:\n%s", migrated)
	}
}

func TestUnknownSpecKeysAreFilteredBeforeDecode(t *testing.T) {
	var document yaml.Node
	input := []byte("web:\n  llms:\n    enabled: false\n    include_endpoints: false\nnotify:\n  email:\n    enabled: true\n    smtp_host: mail.example.com\ncontact:\n  admin:\n    webhooks_example: https://hooks.example.com/admin\n")
	if err := yaml.Unmarshal(input, &document); err != nil {
		t.Fatalf("parse test YAML: %v", err)
	}
	filterUnknownConfigKeys(document.Content[0], "", "test.yml")
	encoded, err := yaml.Marshal(&document)
	if err != nil {
		t.Fatalf("encode filtered YAML: %v", err)
	}
	filtered := string(encoded)
	if strings.Contains(filtered, "enabled: false") || strings.Contains(filtered, "enabled: true") {
		t.Fatalf("unknown keys were retained:\n%s", filtered)
	}
	if !strings.Contains(filtered, "include_endpoints: false") || !strings.Contains(filtered, "smtp_host: mail.example.com") || !strings.Contains(filtered, "webhooks_example:") {
		t.Fatalf("canonical keys were lost while filtering:\n%s", filtered)
	}
}
