package config

import (
	"bytes"
	"fmt"
	"reflect"
	"strings"

	"gopkg.in/yaml.v3"
)

var runtimeServerSections = map[string]string{
	"branding": "branding", "seo": "seo", "scheduler": "scheduler", "tokens": "token",
	"metrics": "metrics", "geoip": "geoip", "tor": "tor", "i2p": "i2p", "logs": "log",
	"notifications": "notify", "ssl": "ssl", "database": "db", "backup": "backup",
	"update": "update", "cli": "cli", "i18n": "i18n", "cache": "cache", "trusted_proxies": "proxy",
	"url_detection": "url_detection", "termbin": "termbin", "maintenance": "maintenance",
	"contact": "contact", "pages": "page", "privacy": "privacy", "tracking": "tracking",
	"healthz": "healthz", "compression": "compression", "security": "security", "debug": "debug",
	"restore": "restore", "compliance": "compliance",
}

var canonicalServerSections = func() map[string]string {
	out := make(map[string]string, len(runtimeServerSections))
	for runtime, canonical := range runtimeServerSections {
		out[canonical] = runtime
	}
	return out
}()

func canonicalToRuntimeYAML(data []byte) ([]byte, error) {
	var root map[string]any
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	if root == nil {
		return data, nil
	}
	server := ensureMap(root, "server")
	for canonical, runtime := range canonicalServerSections {
		if value, exists := root[canonical]; exists {
			if canonical == "scheduler" {
				value = canonicalSchedulerToRuntime(value)
			}
			server[runtime] = mergeRuntimeValue(server[runtime], value)
			delete(root, canonical)
		}
	}
	canonicalFieldsToRuntime(root)
	if value, exists := root["token"]; exists {
		server["tokens"] = mergeRuntimeValue(server["tokens"], value)
		delete(root, "token")
	}
	if value, exists := root["data"].(map[string]any); exists {
		if dir, ok := value["dir"]; ok {
			server["data_dir"] = dir
			delete(value, "dir")
		}
	}
	if value, exists := server["pid"]; exists {
		if _, hasLegacy := server["pidfile"]; !hasLegacy {
			server["pidfile"] = value
		}
		delete(server, "pid")
	}
	if web, ok := root["web"].(map[string]any); ok {
		if value, exists := web["cors"]; exists {
			server["cors"] = mergeRuntimeValue(server["cors"], value)
			delete(web, "cors")
		}
		if value, exists := web["csrf"]; exists {
			server["csrf"] = mergeRuntimeValue(server["csrf"], value)
			delete(web, "csrf")
		}
	}
	if limit, ok := root["limit"].(map[string]any); ok {
		limits, rateLimits := splitLimitConfig(limit)
		if len(limits) > 0 {
			server["limits"] = mergeRuntimeValue(server["limits"], limits)
		}
		if len(rateLimits) > 0 {
			server["rate_limit"] = mergeRuntimeValue(server["rate_limit"], rateLimits)
		}
		delete(root, "limit")
	}
	return yaml.Marshal(root)
}

func runtimeToCanonicalYAML(data []byte) ([]byte, error) {
	var root map[string]any
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	server, ok := root["server"].(map[string]any)
	if !ok {
		return data, nil
	}
	runtimeFieldsToCanonical(root)
	for runtime, canonical := range runtimeServerSections {
		if value, exists := server[runtime]; exists {
			if runtime == "scheduler" {
				value = runtimeSchedulerToCanonical(value)
			}
			root[canonical] = mergeRuntimeValue(root[canonical], value)
			delete(server, runtime)
		}
	}
	if value, exists := server["tokens"]; exists {
		root["token"] = mergeRuntimeValue(root["token"], value)
		delete(server, "tokens")
	}
	if value, exists := server["data_dir"]; exists {
		dataConfig := ensureMap(root, "data")
		dataConfig["dir"] = value
		delete(server, "data_dir")
	}
	if value, exists := server["pidfile"]; exists {
		server["pid"] = value
		delete(server, "pidfile")
	}
	delete(server, "lang")
	if value, exists := server["cors"]; exists {
		web := ensureMap(root, "web")
		web["cors"] = value
		delete(server, "cors")
	}
	if value, exists := server["csrf"]; exists {
		web := ensureMap(root, "web")
		web["csrf"] = value
		delete(server, "csrf")
	}
	limit := ensureMap(root, "limit")
	if value, exists := server["limits"]; exists {
		mergeMapInto(limit, value)
		delete(server, "limits")
	}
	if value, exists := server["rate_limit"]; exists {
		mergeMapInto(limit, value)
		delete(server, "rate_limit")
	}
	if len(limit) == 0 {
		delete(root, "limit")
	}
	if len(server) == 0 {
		delete(root, "server")
	}
	var document yaml.Node
	encoded, err := yaml.Marshal(root)
	if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(encoded, &document); err != nil {
		return nil, err
	}
	stripUnknownCanonicalConfigKeys(document.Content[0], "")
	return yaml.Marshal(&document)
}

func canonicalSchedulerToRuntime(value any) any {
	scheduler, ok := value.(map[string]any)
	if !ok {
		return value
	}
	runtime := make(map[string]any, len(scheduler))
	tasks := make(map[string]any)
	for key, item := range scheduler {
		switch key {
		case "timezone", "catch_up_window":
			runtime[key] = item
		case "tasks":
			mergeMapInto(tasks, item)
		default:
			tasks[key] = item
		}
	}
	if len(tasks) > 0 {
		runtime["tasks"] = tasks
	}
	return runtime
}

func runtimeSchedulerToCanonical(value any) any {
	scheduler, ok := value.(map[string]any)
	if !ok {
		return value
	}
	canonical := make(map[string]any, len(scheduler))
	for key, item := range scheduler {
		if key != "tasks" {
			canonical[key] = item
		}
	}
	if tasks, ok := scheduler["tasks"].(map[string]any); ok {
		for id, task := range tasks {
			canonical[id] = mergeRuntimeValue(canonical[id], task)
		}
	}
	return canonical
}

func stripUnknownCanonicalConfigKeys(node *yaml.Node, parent string) {
	if node == nil || node.Kind != yaml.MappingNode {
		return
	}
	filtered := make([]*yaml.Node, 0, len(node.Content))
	for i := 0; i+1 < len(node.Content); i += 2 {
		keyNode, valueNode := node.Content[i], node.Content[i+1]
		key := keyNode.Value
		fullKey := key
		if parent != "" {
			fullKey = parent + "." + key
		}
		known, prefix := canonicalConfigKeyStatus(fullKey)
		if !known && !prefix {
			continue
		}
		if prefix {
			stripUnknownCanonicalConfigKeys(valueNode, fullKey)
		}
		filtered = append(filtered, keyNode, valueNode)
	}
	node.Content = filtered
}

type configPathAlias struct {
	canonical string
	runtime   string
}

var configPathAliases = map[string][]configPathAlias{
	"log": {
		{"custom", "defaults.custom"},
		{"rotate", "defaults.rotate"},
		{"keep", "defaults.keep"},
		{"access.type", "access.format"},
		{"access.file", "access.filename"},
		{"server.type", "server.format"},
		{"server.file", "server.filename"},
		{"error.type", "error.format"},
		{"error.file", "error.filename"},
		{"app.type", "app.format"},
		{"app.file", "app.filename"},
		{"auth.type", "auth.format"},
		{"auth.file", "auth.filename"},
		{"audit.type", "audit.format"},
		{"audit.file", "audit.filename"},
		{"security.type", "security.format"},
		{"security.file", "security.filename"},
		{"debug.type", "debug.format"},
		{"debug.file", "debug.filename"},
		{"syslog.tls_verify_peer", "syslog.tls.verify_peer"},
		{"syslog.tls_ca_file", "syslog.tls.ca_file"},
		{"syslog.tls_client_cert_file", "syslog.tls.client_cert_file"},
		{"syslog.tls_client_key_file", "syslog.tls.client_key_file"},
	},
	"notify": {
		{"email.smtp_host", "email.smtp.host"},
		{"email.smtp_port", "email.smtp.port"},
		{"email.smtp_username", "email.smtp.username"},
		{"email.smtp_password", "email.smtp.password"},
		{"email.smtp_tls", "email.smtp.tls"},
		{"email.from_name", "email.from.name"},
		{"email.from_email", "email.from.email"},
		{"email.events_startup", "email.events.startup"},
		{"email.events_shutdown", "email.events.shutdown"},
		{"email.events_backup_complete", "email.events.backup_complete"},
		{"email.events_backup_failed", "email.events.backup_failed"},
		{"email.events_ssl_expiring", "email.events.ssl_expiring"},
		{"email.events_ssl_renewed", "email.events.ssl_renewed"},
		{"email.events_ssl_renewal_failed", "email.events.ssl_renewal_failed"},
		{"email.events_security_alert", "email.events.security_alert"},
		{"email.events_scheduler_error", "email.events.scheduler_error"},
		{"email.events_update_available", "email.events.update_available"},
		{"email.events_update_installed", "email.events.update_installed"},
		{"email.events_update_failed", "email.events.update_failed"},
		{"email.events_update_staged", "email.events.update_staged"},
	},
	"backup": {{"encryption.password", "encryption_password"}},
	"privacy": {
		{"consent.policy_text", "consent.policy.text"},
		{"consent.policy_url", "consent.policy.url"},
		{"consent.policy_version", "consent.policy.version"},
		{"consent.buttons_accept", "consent.buttons.accept"},
		{"consent.buttons_decline", "consent.buttons.decline"},
		{"cookies.preferences_enabled", "cookies.preferences.enabled"},
		{"cookies.analytics_enabled", "cookies.analytics.enabled"},
	},
	"web": {
		{"headers.clear_site_data_on_token_revocation", "headers.clear_site_data.on_token_revocation"},
		{"headers.clear_site_data_on_consent_withdrawal", "headers.clear_site_data.on_consent_withdrawal"},
		{"headers.clear_site_data_execution_contexts", "headers.clear_site_data.execution_contexts"},
		{"headers.nel_enabled", "headers.nel.enabled"},
		{"headers.nel_max_age_seconds", "headers.nel.max_age_seconds"},
		{"headers.nel_include_subdomains", "headers.nel.include_subdomains"},
		{"headers.nel_sample_rate", "headers.nel.sample_rate"},
	},
}

func canonicalFieldsToRuntime(root map[string]any) {
	for section, aliases := range configPathAliases {
		container := root["server"].(map[string]any)
		if section == "web" {
			container = root
		}
		runtimeSection, ok := container[runtimeServerSection(section)].(map[string]any)
		if !ok {
			continue
		}
		for _, alias := range aliases {
			moveConfigPath(runtimeSection, alias.canonical, alias.runtime, false)
		}
	}
	if contact, ok := root["server"].(map[string]any)["contact"].(map[string]any); ok {
		contactWebhookFields(contact, false)
	}
}

func runtimeFieldsToCanonical(root map[string]any) {
	server, _ := root["server"].(map[string]any)
	for section, aliases := range configPathAliases {
		container := server
		if section == "web" {
			container = root
		}
		runtimeSection, ok := container[runtimeServerSection(section)].(map[string]any)
		if !ok {
			continue
		}
		for _, alias := range aliases {
			moveConfigPath(runtimeSection, alias.canonical, alias.runtime, true)
		}
	}
	if contact, ok := server["contact"].(map[string]any); ok {
		contactWebhookFields(contact, true)
	}
}

func runtimeServerSection(canonical string) string {
	if runtime, ok := canonicalServerSections[canonical]; ok {
		return runtime
	}
	return canonical
}

func contactWebhookFields(contact map[string]any, toCanonical bool) bool {
	changed := false
	for _, role := range []string{"admin", "security", "abuse", "general", "dpo"} {
		roleConfig, ok := contact[role].(map[string]any)
		if !ok {
			continue
		}
		webhooks, _ := roleConfig["webhooks"].(map[string]any)
		if toCanonical {
			for transport, value := range webhooks {
				key := "webhooks_" + transport
				if _, exists := roleConfig[key]; !exists {
					roleConfig[key] = value
				}
				changed = true
			}
			if len(webhooks) > 0 {
				delete(roleConfig, "webhooks")
			}
			continue
		}
		for key, value := range roleConfig {
			if strings.HasPrefix(key, "webhooks_") {
				if webhooks == nil {
					webhooks = map[string]any{}
					roleConfig["webhooks"] = webhooks
				}
				transport := strings.TrimPrefix(key, "webhooks_")
				webhooks[transport] = value
				delete(roleConfig, key)
				changed = true
			}
		}
	}
	return changed
}

func moveConfigPath(root map[string]any, canonicalPath, runtimePath string, toCanonical bool) {
	fromPath, toPath := canonicalPath, runtimePath
	if toCanonical {
		fromPath, toPath = runtimePath, canonicalPath
	}
	value, exists := lookupConfigPath(root, fromPath)
	if !exists {
		return
	}
	setConfigPath(root, toPath, value)
	deleteConfigPath(root, fromPath)
}

func lookupConfigPath(root map[string]any, path string) (any, bool) {
	parts := strings.Split(path, ".")
	current := root
	for _, part := range parts[:len(parts)-1] {
		next, ok := current[part].(map[string]any)
		if !ok {
			return nil, false
		}
		current = next
	}
	value, ok := current[parts[len(parts)-1]]
	return value, ok
}

func setConfigPath(root map[string]any, path string, value any) {
	parts := strings.Split(path, ".")
	current := root
	for _, part := range parts[:len(parts)-1] {
		next, ok := current[part].(map[string]any)
		if !ok {
			next = map[string]any{}
			current[part] = next
		}
		current = next
	}
	current[parts[len(parts)-1]] = value
}

func deleteConfigPath(root map[string]any, path string) {
	parts := strings.Split(path, ".")
	current := root
	parents := make([]map[string]any, 0, len(parts)-1)
	keys := make([]string, 0, len(parts)-1)
	for _, part := range parts[:len(parts)-1] {
		next, ok := current[part].(map[string]any)
		if !ok {
			return
		}
		parents = append(parents, current)
		keys = append(keys, part)
		current = next
	}
	delete(current, parts[len(parts)-1])
	for i := len(parents) - 1; i >= 0 && len(current) == 0; i-- {
		delete(parents[i], keys[i])
		current = parents[i]
	}
}

func canonicalizeLegacyFields(root map[string]any) bool {
	changed := false
	for section, aliases := range configPathAliases {
		values, ok := root[section].(map[string]any)
		if !ok {
			continue
		}
		for _, alias := range aliases {
			legacy, hasLegacy := lookupConfigPath(values, alias.runtime)
			_, hasCanonical := lookupConfigPath(values, alias.canonical)
			if hasLegacy {
				if !hasCanonical {
					setConfigPath(values, alias.canonical, legacy)
				}
				deleteConfigPath(values, alias.runtime)
				changed = true
			}
		}
	}
	if contact, ok := root["contact"].(map[string]any); ok {
		changed = contactWebhookFields(contact, true) || changed
	}
	return changed
}

func splitLimitConfig(values map[string]any) (map[string]any, map[string]any) {
	limitFields := structYAMLFields(reflect.TypeOf(LimitsConfig{}))
	rateFields := structYAMLFields(reflect.TypeOf(RateLimitConfig{}))
	limits, rateLimits := map[string]any{}, map[string]any{}
	for key, value := range values {
		switch {
		case rateFields[key]:
			rateLimits[key] = value
		case limitFields[key]:
			limits[key] = value
		default:
			limits[key] = value
		}
	}
	return limits, rateLimits
}

func structYAMLFields(t reflect.Type) map[string]bool {
	fields := map[string]bool{}
	for i := 0; i < t.NumField(); i++ {
		name := strings.Split(t.Field(i).Tag.Get("yaml"), ",")[0]
		if name != "" && name != "-" {
			fields[name] = true
		}
	}
	return fields
}

func mergeRuntimeValue(existing, incoming any) any {
	if existing == nil {
		return incoming
	}
	if incoming == nil {
		return existing
	}
	oldMap, oldOK := existing.(map[string]any)
	newMap, newOK := incoming.(map[string]any)
	if !oldOK || !newOK {
		return incoming
	}
	return mergeLegacyMapping(oldMap, newMap)
}

func mergeMapInto(target map[string]any, value any) {
	if source, ok := value.(map[string]any); ok {
		for key, item := range source {
			target[key] = mergeRuntimeValue(target[key], item)
		}
	}
}

func canonicalConfigKey(key string) string {
	parts := strings.Split(key, ".")
	if len(parts) < 2 || parts[0] != "server" {
		return key
	}
	if parts[1] == "pidfile" {
		parts[1] = "pid"
		return strings.Join(parts, ".")
	}
	if parts[1] == "data_dir" {
		return appendCanonicalTail("data.dir", parts[2:])
	}
	if parts[1] == "cors" || parts[1] == "csrf" {
		return "web." + strings.Join(parts[1:], ".")
	}
	if canonical, ok := runtimeServerSections[parts[1]]; ok {
		return appendCanonicalTail(canonical, parts[2:])
	}
	if parts[1] == "rate_limit" || parts[1] == "limits" {
		return appendCanonicalTail("limit", parts[2:])
	}
	return key
}

func runtimeConfigKey(key string) string {
	parts := strings.Split(key, ".")
	if len(parts) < 2 {
		return key
	}
	if key == "data.dir" {
		return "server.data_dir"
	}
	if parts[0] == "web" && (parts[1] == "cors" || parts[1] == "csrf") {
		return "server." + strings.Join(parts[1:], ".")
	}
	if parts[0] == "server" {
		return key
	}
	if parts[0] == "limit" {
		if structYAMLFields(reflect.TypeOf(RateLimitConfig{}))[parts[1]] {
			return "server.rate_limit." + strings.Join(parts[1:], ".")
		}
		return "server.limits." + strings.Join(parts[1:], ".")
	}
	if runtime, ok := canonicalServerSections[parts[0]]; ok {
		return "server." + runtime + "." + strings.Join(parts[1:], ".")
	}
	if parts[0] == "token" {
		return "server.tokens." + strings.Join(parts[1:], ".")
	}
	return key
}

func appendCanonicalTail(section string, tail []string) string {
	if len(tail) == 0 {
		return section
	}
	return section + "." + strings.Join(tail, ".")
}

func canonicalAliasKey(key string) string {
	if strings.HasPrefix(key, "contact.") {
		parts := strings.Split(key, ".")
		if len(parts) >= 4 && parts[2] == "webhooks" {
			return strings.Join(parts[:2], ".") + ".webhooks_" + strings.Join(parts[3:], "_")
		}
	}
	for section, aliases := range configPathAliases {
		prefix := section + "."
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		tail := strings.TrimPrefix(key, prefix)
		for _, alias := range aliases {
			if tail == alias.runtime || strings.HasPrefix(tail, alias.runtime+".") {
				return prefix + alias.canonical + strings.TrimPrefix(tail, alias.runtime)
			}
		}
	}
	return key
}

func encodeCanonicalConfig(cfg *Config) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := yaml.NewEncoder(&buffer)
	encoder.SetIndent(2)
	if err := encoder.Encode(cfg); err != nil {
		return nil, fmt.Errorf("encode configuration: %w", err)
	}
	if err := encoder.Close(); err != nil {
		return nil, fmt.Errorf("finish configuration encoding: %w", err)
	}
	return runtimeToCanonicalYAML(buffer.Bytes())
}

// MarshalCanonical encodes runtime configuration using the root-level YAML
// sections documented by AI.md.
func MarshalCanonical(cfg *Config) ([]byte, error) {
	return encodeCanonicalConfig(cfg)
}
