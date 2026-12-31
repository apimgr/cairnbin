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
	for _, section := range []string{"metric", "geoip", "tor", "i2p", "logging", "notify", "ssl", "db", "backup", "update", "cli", "i18n", "cache", "limit", "proxy", "url_detection", "termbin", "maintenance", "contact", "page", "privacy", "tracking", "healthz", "compression", "security", "debug", "restore", "compliance", "scheduler", "branding", "seo", "token"} {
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

func TestCanonicalFieldNamesTranslateToRuntimeAndBack(t *testing.T) {
	input := []byte("server:\n  port: 64123\nlogging:\n  level: debug\n  custom: '%s'\n  access_log:\n    format: json\n    file: access.json\n  syslog:\n    tls:\n      verify_peer: false\nnotify:\n  email:\n    smtp:\n      host: mail.example.com\n      port: 2525\n      user: mail-user\n      tls:\n        mode: starttls\n    from:\n      name: Cairnbin\n      address: mail@example.com\n    events:\n      security_alert: true\ncontact:\n  admin:\n    webhooks_telegram: https://hooks.example.com/admin\n    webhooks_telegram_secret: signing-secret\nbackup:\n  encryption:\n    password: backup-secret\nprivacy:\n  consent:\n    policy_url: /privacy-policy\n    buttons_accept: Accept cookies\n  cookies:\n    analytics_enabled: false\nweb:\n  headers:\n    clear_site_data_on_token_revocation: false\n    nel_enabled: false\n")
	cfg := DefaultConfig()
	if err := decodeConfig(input, cfg); err != nil {
		t.Fatalf("decode canonical config: %v", err)
	}
	connectionCfg := DefaultConfig()
	connections := []byte("server:\n  operator_token: adm_abcdefghijklmnopqrstuvwxyz123456\nsecurity:\n  encryption_key: aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n  encryption_key_version: v1\nupdate:\n  branch: beta\ndb:\n  url: libsql://db.example.test\n  cache:\n    type: valkey\n    url: valkey://cache.example.test:6379\nssl:\n  letsencrypt:\n    dns:\n      credentials:\n        DNSUPDATE_TSIG_SECRET: test-secret\n")
	var filteredDocument yaml.Node
	if err := yaml.Unmarshal(connections, &filteredDocument); err != nil {
		t.Fatalf("parse current connection keys: %v", err)
	}
	filterUnknownConfigKeys(filteredDocument.Content[0], "", "current-keys.yml")
	connections, err := yaml.Marshal(&filteredDocument)
	if err != nil {
		t.Fatalf("marshal filtered current connection keys: %v", err)
	}
	if err := decodeConfig(connections, connectionCfg); err != nil {
		t.Fatalf("decode current connection and secret keys: %v", err)
	}
	if connectionCfg.Server.Token != "adm_abcdefghijklmnopqrstuvwxyz123456" || connectionCfg.Server.Update.Branch != "beta" || connectionCfg.Server.Database.Path != "libsql://db.example.test" || connectionCfg.Server.Cache.URL != "valkey://cache.example.test:6379" || connectionCfg.Server.TLS.LetsEncrypt.DNSCredentials["DNSUPDATE_TSIG_SECRET"] != "test-secret" {
		t.Fatalf("current keys did not decode: token_set=%t branch=%q db=%q cache=%q dns_count=%d", connectionCfg.Server.Token != "", connectionCfg.Server.Update.Branch, connectionCfg.Server.Database.Path, connectionCfg.Server.Cache.URL, len(connectionCfg.Server.TLS.LetsEncrypt.DNSCredentials))
	}
	runtimeData, err := canonicalToRuntimeYAML(connections)
	if err != nil {
		t.Fatalf("canonicalToRuntimeYAML: %v", err)
	}
	var boolWarnings []invalidBoolConfigValue
	runtimeData = normalizeBoolDocumentWithWarnings(runtimeData, DefaultConfig(), &boolWarnings)
	normalizedData, err := runtimeToCanonicalYAML(runtimeData)
	if err != nil {
		t.Fatalf("runtimeToCanonicalYAML: %v", err)
	}
	normalizedCfg := DefaultConfig()
	if err := decodeConfig(normalizedData, normalizedCfg); err != nil {
		t.Fatalf("decode normalized current connection keys: %v; YAML: %s", err, normalizedData)
	}
	if normalizedCfg.Server.Token != connectionCfg.Server.Token || normalizedCfg.Server.Update.Branch != connectionCfg.Server.Update.Branch || normalizedCfg.Server.Database.Path != connectionCfg.Server.Database.Path || normalizedCfg.Server.Cache.URL != connectionCfg.Server.Cache.URL || normalizedCfg.Server.TLS.LetsEncrypt.DNSCredentials["DNSUPDATE_TSIG_SECRET"] != "test-secret" {
		t.Fatalf("normalized current keys did not decode: token_set=%t branch=%q db=%q cache=%q dns_count=%d; YAML: %s", normalizedCfg.Server.Token != "", normalizedCfg.Server.Update.Branch, normalizedCfg.Server.Database.Path, normalizedCfg.Server.Cache.URL, len(normalizedCfg.Server.TLS.LetsEncrypt.DNSCredentials), normalizedData)
	}
	if cfg.Server.Logging.Access.Format != "json" || cfg.Server.Logging.Access.Filename != "access.json" || cfg.Server.Logging.Defaults.Custom != "%s" || cfg.Server.Logging.Syslog.TLS.VerifyPeer == nil || *cfg.Server.Logging.Syslog.TLS.VerifyPeer {
		t.Fatalf("canonical log keys did not reach runtime fields: %+v", cfg.Server.Logging)
	}
	if cfg.Server.Notifications.Email.SMTP.Host != "mail.example.com" || cfg.Server.Notifications.Email.SMTP.Port != 2525 || cfg.Server.Notifications.Email.From.Name != "Cairnbin" || !cfg.Server.Notifications.Email.Events.SecurityAlert {
		t.Fatalf("canonical notification keys did not reach runtime fields: %+v", cfg.Server.Notifications.Email)
	}
	cfg.fieldSources = map[string]string{"notify.email.smtp.host": "dropin.yml"}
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
	if strings.Contains(string(encoded), "smtp_host:") || strings.Contains(string(encoded), "filename:") || strings.Contains(string(encoded), "runtime-only.log") || strings.Contains(string(encoded), "token_length") || strings.Contains(string(encoded), "llms:\n    enabled") {
		t.Fatalf("runtime-only field names leaked into canonical output:\n%s", encoded)
	}
	logConfig := root["logging"].(map[string]any)
	access := logConfig["access_log"].(map[string]any)
	if access["format"] != "json" || access["file"] != "access.json" {
		t.Fatalf("canonical logging output lost values: %#v", access)
	}
	notify := root["notify"].(map[string]any)["email"].(map[string]any)
	smtp := notify["smtp"].(map[string]any)
	from := notify["from"].(map[string]any)
	events := notify["events"].(map[string]any)
	if smtp["host"] != "mail.example.com" || smtp["port"] != 2525 || smtp["user"] != "mail-user" || from["name"] != "Cairnbin" || from["address"] != "mail@example.com" || events["security_alert"] != true {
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

func TestUnknownSpecKeysAreFilteredBeforeDecode(t *testing.T) {
	var document yaml.Node
	input := []byte("web:\n  llms:\n    enabled: false\n    include_endpoints: false\nnotify:\n  email:\n    enabled: true\n    smtp:\n      host: mail.example.com\ncontact:\n  admin:\n    webhooks_example: https://hooks.example.com/admin\n")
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
	if !strings.Contains(filtered, "include_endpoints: false") || !strings.Contains(filtered, "host: mail.example.com") || !strings.Contains(filtered, "webhooks_example:") {
		t.Fatalf("canonical keys were lost while filtering:\n%s", filtered)
	}
}
