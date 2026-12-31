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
	"metrics": "metric", "geoip": "geoip", "tor": "tor", "i2p": "i2p", "logs": "logging",
	"notifications": "notify", "ssl": "ssl", "database": "db", "backup": "backup",
	"update": "update", "cli": "cli", "i18n": "i18n", "cache": "cache", "trusted_proxies": "proxy",
	"url_detection": "url_detection", "termbin": "termbin", "maintenance": "maintenance",
	"contact": "contact", "pages": "page", "privacy": "privacy",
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
	moveCanonicalCacheToRuntime(server)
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
		server["pidfile"] = value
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
	moveRuntimeCacheToCanonical(root)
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
	"server": {
		{"operator_token", "token"},
	},
	"metrics": {
		{"loki.push_token", "loki.token.push"},
		{"loki.status_token", "loki.token.pull"},
		{"loki.user", "loki.username"},
	},
	"ssl": {
		{"letsencrypt.dns.provider", "letsencrypt.dns_provider"},
		{"letsencrypt.dns.credentials", "letsencrypt.dns_credentials"},
	},
	"page": {
		{"contact.captcha.provider", "contact.captcha"},
		{"contact.captcha.site_key", "contact.captcha_site_key"},
		{"contact.captcha.secret_key", "contact.captcha_secret_key"},
	},
	"logging": {
		{"custom", "defaults.custom"},
		{"rotate", "defaults.rotate"},
		{"retention", "defaults.keep"},
		{"access_log", "access"},
		{"server_log", "server"},
		{"error_log", "error"},
		{"app_log", "app"},
		{"auth_log", "auth"},
		{"audit_log", "audit"},
		{"security_log", "security"},
		{"debug_log", "debug"},
	},
	"notify": {
		{"email.smtp.user", "email.smtp.username"},
		{"email.smtp.tls.mode", "email.smtp.tls"},
		{"email.from.address", "email.from.email"},
	},
	"backup": {{"encryption.password", "encryption_password"}},
	"privacy": {
		{"consent.policy_text", "consent.policy.text"},
		{"consent.policy_url", "consent.policy.url"},
		{"consent.policy_version", "consent.policy.version"},
		{"consent.buttons_accept", "consent.buttons.accept"},
		{"consent.buttons_decline", "consent.buttons.decline"},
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
		var runtimeSection map[string]any
		var ok bool
		if section == "server" {
			runtimeSection, ok = container, true
		} else {
			runtimeSection, ok = container[runtimeServerSection(section)].(map[string]any)
		}
		if !ok {
			continue
		}
		for _, alias := range aliases {
			moveConfigPath(runtimeSection, alias.canonical, alias.runtime, false)
		}
		if section == "logging" {
			normalizeLoggingFileFields(runtimeSection, false)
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
		var runtimeSection map[string]any
		var ok bool
		if section == "server" {
			runtimeSection, ok = container, true
		} else {
			runtimeSection, ok = container[runtimeServerSection(section)].(map[string]any)
		}
		if !ok {
			continue
		}
		if section == "logging" {
			normalizeLoggingFileFields(runtimeSection, true)
		}
		for _, alias := range aliases {
			moveConfigPath(runtimeSection, alias.canonical, alias.runtime, true)
		}
	}
	if contact, ok := server["contact"].(map[string]any); ok {
		contactWebhookFields(contact, true)
	}
}

func normalizeLoggingFileFields(logging map[string]any, toCanonical bool) {
	for _, name := range []string{"access", "server", "error", "app", "auth", "audit", "security", "debug"} {
		section, ok := logging[name].(map[string]any)
		if !ok {
			continue
		}
		from, to := "file", "filename"
		if toCanonical {
			from, to = to, from
		}
		if value, exists := section[from]; exists {
			section[to] = value
			delete(section, from)
		}
	}
}

func runtimeServerSection(canonical string) string {
	if runtime, ok := canonicalServerSections[canonical]; ok {
		return runtime
	}
	return canonical
}

func moveCanonicalCacheToRuntime(server map[string]any) {
	database, _ := server["database"].(map[string]any)
	databaseCache, _ := database["cache"].(map[string]any)
	cache, _ := server["cache"].(map[string]any)
	if cache == nil {
		cache = map[string]any{}
		server["cache"] = cache
	}
	for _, key := range []string{"type", "url", "host", "port", "password", "db", "pool_size", "min_idle", "timeout", "key_prefix", "ttl"} {
		if value, ok := databaseCache[key]; ok {
			target := key
			if key == "key_prefix" {
				target = "prefix"
			}
			cache[target] = value
			delete(databaseCache, key)
		}
	}
	if value, ok := databaseCache["user"]; ok {
		cache["username"] = value
		delete(databaseCache, "user")
	}
	if tlsSettings, ok := databaseCache["tls"].(map[string]any); ok {
		mode, _ := tlsSettings["mode"].(string)
		cache["tls"] = mode != "" && mode != "off"
		cache["tls_skip_verify"] = mode == "require"
		for source, target := range map[string]string{"ca": "tls_ca", "cert": "tls_cert", "key": "tls_key"} {
			if value, exists := tlsSettings[source]; exists {
				cache[target] = value
			}
		}
		delete(databaseCache, "tls")
	}
}

func moveRuntimeCacheToCanonical(root map[string]any) {
	cache, _ := root["cache"].(map[string]any)
	if cache == nil {
		return
	}
	database := ensureMap(root, "db")
	databaseCache := ensureMap(database, "cache")
	for _, key := range []string{"type", "url", "host", "port", "username", "password", "db", "pool_size", "min_idle", "timeout", "prefix", "ttl", "tls", "tls_skip_verify", "tls_ca", "tls_cert", "tls_key"} {
		if value, ok := cache[key]; ok {
			target := key
			switch key {
			case "username":
				target = "user"
			case "prefix":
				target = "key_prefix"
			case "tls_ca", "tls_cert", "tls_key":
				continue
			}
			databaseCache[target] = value
			delete(cache, key)
		}
	}
	mode := "off"
	if enabled, _ := databaseCache["tls"].(bool); enabled {
		mode = "verify-full"
		if skipVerify, _ := databaseCache["tls_skip_verify"].(bool); skipVerify {
			mode = "require"
		}
	}
	if _, exists := databaseCache["tls"]; exists || cacheTLSFiles(cache) {
		tlsSettings := map[string]any{"mode": mode}
		for source, target := range map[string]string{"tls_ca": "ca", "tls_cert": "cert", "tls_key": "key"} {
			if value, ok := cache[source]; ok {
				tlsSettings[target] = value
				delete(cache, source)
			}
		}
		databaseCache["tls"] = tlsSettings
		delete(databaseCache, "tls_skip_verify")
	}
	if len(cache) == 0 {
		delete(root, "cache")
	}
}

func cacheTLSFiles(cache map[string]any) bool {
	for _, key := range []string{"tls_ca", "tls_cert", "tls_key"} {
		if value, ok := cache[key]; ok && value != "" {
			return true
		}
	}
	return false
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
	return mergeConfigMapping(oldMap, newMap)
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
	if parts[1] == "data_dir" {
		return appendCanonicalTail("data.dir", parts[2:])
	}
	if parts[1] == "cache" {
		return appendCanonicalTail("db.cache", parts[2:])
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
	if len(parts) > 2 && parts[0] == "db" && parts[1] == "cache" {
		return "server.cache." + strings.Join(parts[2:], ".")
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
