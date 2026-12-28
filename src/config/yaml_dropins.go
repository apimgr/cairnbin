package config

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/apimgr/cairnbin/src/paths"
	"gopkg.in/yaml.v3"
)

type yamlConfigSource struct {
	path string
	data []byte
	mode fs.FileMode
}

const serverYAMLHeader = "# Base configuration. Files in server.d/ override it, credentials are in secrets.yml; see docs/configuration.md.\n"

var configWarnings sync.Map

func warnConfigOnce(key, message string) {
	if _, loaded := configWarnings.LoadOrStore(key, struct{}{}); !loaded {
		log.Print(message)
	}
}

func validatePrivateConfigMode(path string, mode fs.FileMode) error {
	if mode.Perm()&0o077 != 0 {
		return fmt.Errorf("private path enforcement: %s has mode %04o; group and other access are not allowed", path, mode.Perm())
	}
	if mode.Perm() != 0o600 {
		warnConfigOnce("private-file-mode:"+path, fmt.Sprintf("[config] warning: using read-only private file %s with mode %04o", path, mode.Perm()))
	}
	return nil
}

func validateConfigPrivatePaths(configPath string) error {
	for _, path := range []string{configPath, filepath.Join(filepath.Dir(configPath), "secrets.yml")} {
		info, err := os.Stat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("private path enforcement: config file %s must resolve to a regular file", path)
		}
		if err := validatePrivateConfigMode(path, info.Mode()); err != nil {
			return err
		}
	}

	dropInDir, err := resolveDropInDir(configPath, true)
	if err != nil {
		return err
	}
	dirInfo, err := os.Stat(dropInDir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !dirInfo.IsDir() {
		return fmt.Errorf("private path enforcement: drop-in path %s must resolve to a directory", dropInDir)
	}
	if dirInfo.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("private path enforcement: drop-in directory %s has mode %04o; group and other access are not allowed", dropInDir, dirInfo.Mode().Perm())
	}
	entries, err := os.ReadDir(dropInDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if ignoredConfigName(entry.Name()) || !yamlConfigExtension(entry.Name()) {
			continue
		}
		path := filepath.Join(dropInDir, entry.Name())
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("private path enforcement: stat drop-in %s: %w", path, err)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if err := validatePrivateConfigMode(path, info.Mode()); err != nil {
			return err
		}
	}
	return nil
}

func enforceConfigPrivatePaths(configPath string) error {
	configDir := filepath.Dir(configPath)
	configTarget, err := paths.ResolveAppPath(configDir)
	if err != nil {
		return err
	}
	if original, absErr := filepath.Abs(configDir); absErr == nil && configTarget != original {
		log.Printf("[config] resolved app path %s -> %s", configDir, configTarget)
	}
	if err := os.MkdirAll(configTarget, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(configTarget, 0o700); err != nil {
		info, statErr := os.Stat(configTarget)
		if statErr != nil {
			return statErr
		}
		if info.Mode().Perm()&0o077 != 0 {
			return fmt.Errorf("private path enforcement: config directory %s is not private and permissions could not be secured: %w", configDir, err)
		}
		warnConfigOnce("private-config-dir:"+configDir, fmt.Sprintf("[config] warning: using read-only private directory %s with mode %04o", configDir, info.Mode().Perm()))
	}
	for _, path := range []string{
		configPath,
		filepath.Join(configDir, "secrets.yml"),
	} {
		info, err := os.Stat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("private config file %s must resolve to a regular file", path)
		}
		if err := os.Chmod(path, 0o600); err != nil {
			if info.Mode().Perm()&0o077 != 0 {
				return fmt.Errorf("private path enforcement: %s is not private and permissions could not be secured: %w", path, err)
			}
			if err := validatePrivateConfigMode(path, info.Mode()); err != nil {
				return err
			}
		}
	}
	for _, name := range []string{"server.d", "assets", "ssl", "tor", "i2p"} {
		path := filepath.Join(configDir, name)
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return err
		}
		if err := enforcePrivateTree(path); err != nil {
			return err
		}
	}
	return nil
}

func enforcePrivateTree(root string) error {
	target, err := paths.ResolveAppPath(root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	info, err := os.Stat(target)
	if os.IsNotExist(err) {
		if link, linkErr := os.Lstat(root); linkErr == nil && link.Mode()&os.ModeSymlink != 0 {
			if err := os.MkdirAll(target, 0o700); err != nil {
				return err
			}
			info, err = os.Stat(target)
		} else {
			return nil
		}
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("private path %s must resolve to a directory", root)
	}
	if err := os.Chmod(target, 0o700); err != nil {
		if info.Mode().Perm()&0o077 != 0 {
			return fmt.Errorf("private path enforcement: %s is not private and permissions could not be secured: %w", root, err)
		}
		warnConfigOnce("private-dir-mode:"+root, fmt.Sprintf("[config] warning: using read-only private directory %s with mode %04o", root, info.Mode().Perm()))
	}
	return filepath.WalkDir(target, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == root || entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		mode := os.FileMode(0o600)
		if entry.IsDir() {
			mode = 0o700
		}
		if err := os.Chmod(path, mode); err != nil {
			info, statErr := entry.Info()
			if statErr != nil {
				return statErr
			}
			if info.Mode().Perm()&0o077 != 0 {
				return fmt.Errorf("private path enforcement: %s is not private and permissions could not be secured: %w", path, err)
			}
			if err := validatePrivateConfigMode(path, info.Mode()); err != nil {
				return err
			}
		}
		return nil
	})
}

// decodeConfigFiles loads server.yml and server.d drop-ins into cfg. The returned
// map identifies the file that supplied each final scalar/list value.
type configLoadLayers struct {
	configs map[string]*Config
	sources map[string]map[string]string
}

func decodeConfigFiles(configPath string, cfg *Config, includeSecrets ...bool) (map[string]string, error) {
	return decodeConfigFilesWithLayers(configPath, cfg, nil, includeSecrets...)
}

func inspectSecretsFile(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	if len(data) == 0 {
		return false, nil
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return true, err
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return true, fmt.Errorf("line 1: expected a YAML mapping")
	}
	return false, nil
}

func decodeConfigFilesWithLayers(configPath string, cfg *Config, layers *configLoadLayers, includeSecrets ...bool) (map[string]string, error) {
	readOnly := len(includeSecrets) > 1 && includeSecrets[1]
	rootInfo, rootErr := os.Stat(configPath)
	if rootErr == nil {
		if err := validatePrivateConfigMode(configPath, rootInfo.Mode()); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(rootErr) {
		return nil, rootErr
	}
	var rootData []byte
	if rootInfo != nil {
		rootData, rootErr = os.ReadFile(configPath)
	} else if os.IsNotExist(rootErr) {
		rootData = nil
	}
	if rootErr != nil && !os.IsNotExist(rootErr) {
		return nil, rootErr
	}
	if os.IsNotExist(rootErr) {
		rootData = nil
	}
	sources := []yamlConfigSource{{path: configPath, data: rootData}}
	if rootInfo != nil {
		sources[0].mode = rootInfo.Mode()
	}
	dropIns, err := readYAMLDropIns(configPath, readOnly)
	if err != nil {
		return nil, err
	}
	sources = append(sources, dropIns...)
	loadSecrets := len(includeSecrets) == 0 || includeSecrets[0]
	if loadSecrets {
		secretsPath := filepath.Join(filepath.Dir(configPath), "secrets.yml")
		secretInfo, secretErr := os.Stat(secretsPath)
		if secretErr == nil {
			if err := validatePrivateConfigMode(secretsPath, secretInfo.Mode()); err != nil {
				cfg.SecretsUnreadable = true
				return nil, err
			}
		} else if !os.IsNotExist(secretErr) {
			cfg.SecretsUnreadable = true
			return nil, fmt.Errorf("stat secrets file %s: %w", secretsPath, secretErr)
		}
		var secretData []byte
		if secretInfo != nil {
			secretData, secretErr = os.ReadFile(secretsPath)
		}
		if secretErr != nil && !os.IsNotExist(secretErr) {
			cfg.SecretsUnreadable = true
			return nil, fmt.Errorf("read secrets file %s: %w", secretsPath, secretErr)
		}
		if secretErr == nil {
			info := secretInfo
			if info != nil {
				if err := validatePrivateConfigMode(secretsPath, info.Mode()); err != nil {
					cfg.SecretsUnreadable = true
					return nil, err
				}
			}
			if !readOnly && info != nil && info.Mode().Perm() != 0o600 {
				if err := os.Chmod(secretsPath, 0o600); err != nil {
					log.Printf("[config] warning: could not secure %s permissions: %v", secretsPath, err)
				} else {
					info, _ = os.Stat(secretsPath)
				}
			}
			source := yamlConfigSource{path: secretsPath, data: secretData}
			if info != nil {
				source.mode = info.Mode()
			}
			sources = append(sources, source)
		}
	}

	var merged *yaml.Node
	fieldSources := make(map[string]string)
	var overridden []struct{ key, path string }
	if layers != nil {
		layers.configs = make(map[string]*Config, len(sources))
		layers.sources = make(map[string]map[string]string, len(sources))
	}
	for _, source := range sources {
		if len(source.data) == 0 {
			continue
		}
		data := migrateLegacyKeys(source.data)
		var doc yaml.Node
		if err := yaml.Unmarshal(data, &doc); err != nil {
			if source.path == filepath.Join(filepath.Dir(configPath), "secrets.yml") {
				cfg.SecretsUnreadable = true
				return nil, fmt.Errorf("parse secrets file %s: %w", source.path, err)
			}
			log.Printf("[config] warning: ignored invalid configuration file %s: %v", source.path, err)
			continue
		}
		if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
			if source.path == filepath.Join(filepath.Dir(configPath), "secrets.yml") {
				cfg.SecretsUnreadable = true
				return nil, fmt.Errorf("parse secrets file %s: expected a YAML mapping", source.path)
			}
			log.Printf("[config] warning: ignored invalid configuration file %s:1 (expected a mapping)", source.path)
			continue
		}
		if err := sanitizeConfigNode(doc.Content[0], "", source.path); err != nil {
			log.Printf("[config] warning: ignored invalid configuration file %s: %v", source.path, err)
			continue
		}
		filterUnknownConfigKeys(doc.Content[0], "", source.path)
		data, err = yaml.Marshal(&doc)
		if err != nil {
			return nil, fmt.Errorf("encode recognized configuration keys in %s: %w", source.path, err)
		}
		if source.mode.Perm()&0o077 != 0 {
			return nil, fmt.Errorf("private path enforcement: %s has mode %04o; group and other access are not allowed", source.path, source.mode.Perm())
		}
		probe := DefaultConfig()
		var boolWarnings []invalidBoolConfigValue
		runtimeData, err := canonicalToRuntimeYAML(data)
		if err != nil {
			return nil, fmt.Errorf("normalize configuration %s: %w", source.path, err)
		}
		normalizedRuntime := normalizeBoolDocumentWithWarnings(runtimeData, probe, &boolWarnings)
		normalized, err := runtimeToCanonicalYAML(normalizedRuntime)
		if err != nil {
			return nil, fmt.Errorf("encode normalized configuration %s: %w", source.path, err)
		}
		if err := yaml.Unmarshal(normalized, &doc); err != nil || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
			log.Printf("[config] warning: ignored invalid configuration file %s", source.path)
			continue
		}
		for _, warning := range boolWarnings {
			key := canonicalConfigKey(warning.key)
			log.Printf("[config] warning: invalid value in %s:%d (%s); falling through to the next layer", source.path, warning.line, key)
			deleteYAMLPath(doc.Content[0], strings.Split(key, "."))
		}
		normalized, err = yaml.Marshal(&yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{doc.Content[0]}})
		if err != nil {
			return nil, fmt.Errorf("encode normalized configuration %s: %w", source.path, err)
		}
		if err := yaml.Unmarshal(normalized, &doc); err != nil || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
			log.Printf("[config] warning: ignored invalid configuration file %s", source.path)
			continue
		}
		if err := decodeConfig(normalized, probe); err != nil {
			var typeErr *yaml.TypeError
			if !errors.As(err, &typeErr) {
				log.Printf("[config] warning: ignored invalid configuration file %s: %v", source.path, err)
				continue
			}
			logConfigTypeWarnings(source.path, data, typeErr)
			for _, problem := range typeErr.Errors {
				_, key := configErrorLocation(data, problem)
				if key == "configuration" {
					continue
				}
				deleteYAMLPath(doc.Content[0], strings.Split(key, "."))
			}
		}

		node := doc.Content[0]
		if layers != nil {
			lower := DefaultConfig()
			lower.configPath = configPath
			if merged != nil {
				lowerBytes, marshalErr := yaml.Marshal(&yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{cloneYAMLNode(merged)}})
				if marshalErr != nil {
					return nil, fmt.Errorf("encode lower configuration before %s: %w", source.path, marshalErr)
				}
				if decodeErr := decodeConfig(lowerBytes, lower); decodeErr != nil {
					return nil, fmt.Errorf("decode lower configuration before %s: %w", source.path, decodeErr)
				}
			}
			layers.configs[source.path] = lower
			layers.sources[source.path] = cloneStringMap(fieldSources)
			lower.fieldSources = cloneStringMap(fieldSources)
		}
		if merged == nil {
			merged = cloneYAMLNode(node)
			recordYAMLLeafSources(merged, "", source.path, fieldSources)
			continue
		}
		mergeYAMLMapping(merged, node, "", source.path, fieldSources, &overridden)
	}
	if merged != nil {
		expandConfigReferences(merged)
		encoded, err := yaml.Marshal(&yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{merged}})
		if err != nil {
			return nil, fmt.Errorf("encode merged config: %w", err)
		}
		if err := decodeConfig(encoded, cfg); err != nil {
			log.Printf("[config] warning: merged configuration has invalid values: %v", err)
		}
	}
	for _, source := range dropIns {
		log.Printf("[config] loaded drop-in: %s", source.path)
	}
	if shouldLogConfigDebug() {
		for _, item := range overridden {
			log.Printf("[config] DEBUG: overridden key %s winner source %s", item.key, item.path)
		}
	}
	return fieldSources, nil
}

func filterUnknownConfigKeys(node *yaml.Node, parent, source string) {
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
			log.Printf("[config] warning: ignored unknown key in %s:%d (%s)", source, keyNode.Line, fullKey)
			continue
		}
		if prefix {
			filterUnknownConfigKeys(valueNode, fullKey, source)
		}
		filtered = append(filtered, keyNode, valueNode)
	}
	node.Content = filtered
}

func canonicalConfigKeyStatus(key string) (known, prefix bool) {
	parts := strings.Split(key, ".")
	if len(parts) <= 3 && len(parts) > 0 && parts[0] == "scheduler" {
		if len(parts) == 1 || len(parts) == 2 && builtInScheduleIDs[parts[1]] {
			return false, true
		}
		if len(parts) == 3 && builtInScheduleIDs[parts[1]] {
			switch parts[2] {
			case "enabled", "schedule", "retry_on_fail", "retry_delay", "timeout":
				return true, false
			}
		}
	}
	for _, pattern := range canonicalConfigKeyPatterns {
		if configKeyPatternMatches(pattern, key) {
			return true, false
		}
		if configKeyPatternPrefix(pattern, key) {
			prefix = true
		}
	}
	return false, prefix
}

func configKeyPatternMatches(pattern, key string) bool {
	patternParts, keyParts := strings.Split(pattern, "."), strings.Split(key, ".")
	if len(patternParts) != len(keyParts) {
		return false
	}
	for i := range patternParts {
		if !configKeySegmentMatches(patternParts[i], keyParts[i]) {
			return false
		}
	}
	return true
}

func configKeyPatternPrefix(pattern, key string) bool {
	patternParts, keyParts := strings.Split(pattern, "."), strings.Split(key, ".")
	if len(keyParts) >= len(patternParts) {
		return false
	}
	for i := range keyParts {
		if !configKeySegmentMatches(patternParts[i], keyParts[i]) {
			return false
		}
	}
	return true
}

func configKeySegmentMatches(pattern, value string) bool {
	for {
		start := strings.IndexByte(pattern, '{')
		if start < 0 {
			break
		}
		end := strings.IndexByte(pattern[start:], '}')
		if end < 0 {
			break
		}
		pattern = pattern[:start] + "*" + pattern[start+end+1:]
	}
	if pattern == "*" {
		return value != ""
	}
	parts := strings.Split(pattern, "*")
	if !strings.HasPrefix(value, parts[0]) {
		return false
	}
	position := len(parts[0])
	for _, part := range parts[1:] {
		if part == "" {
			continue
		}
		index := strings.Index(value[position:], part)
		if index < 0 {
			return false
		}
		position += index + len(part)
	}
	return strings.HasSuffix(value, parts[len(parts)-1])
}

func expandConfigReferences(node *yaml.Node) {
	if node == nil {
		return
	}
	if node.Kind == yaml.ScalarNode && node.Tag == "!!str" {
		node.Value = expandEnvironmentReferences(node.Value)
	}
	for _, child := range node.Content {
		expandConfigReferences(child)
	}
}

func expandEnvironmentReferences(value string) string {
	var expanded strings.Builder
	for len(value) > 0 {
		start := strings.Index(value, "${")
		if start < 0 {
			expanded.WriteString(value)
			break
		}
		expanded.WriteString(value[:start])
		value = value[start+2:]
		end := strings.IndexByte(value, '}')
		if end < 0 {
			expanded.WriteString("${")
			expanded.WriteString(value)
			break
		}
		reference := value[:end]
		value = value[end+1:]
		name, fallback, hasFallback := strings.Cut(reference, ":-")
		environmentValue, exists := os.LookupEnv(name)
		if !exists || hasFallback && environmentValue == "" {
			environmentValue = fallback
		}
		expanded.WriteString(environmentValue)
	}
	return expanded.String()
}

func cloneStringMap(values map[string]string) map[string]string {
	cloned := make(map[string]string, len(values))
	for key, value := range values {
		cloned[key] = value
	}
	return cloned
}

func logConfigTypeWarnings(source string, data []byte, typeErr *yaml.TypeError) {
	for _, problem := range typeErr.Errors {
		line, key := configErrorLocation(data, problem)
		if strings.Contains(problem, "not found in type") {
			log.Printf("[config] warning: ignored unknown key in %s:%d (%s)", source, line, key)
			continue
		}
		log.Printf("[config] warning: invalid value in %s:%d (%s); falling through to the next layer", source, line, key)
	}
}

func configErrorLocation(data []byte, problem string) (int, string) {
	line := 0
	if prefix, _, ok := strings.Cut(problem, ":"); ok {
		line, _ = strconv.Atoi(strings.TrimPrefix(prefix, "line "))
	}
	if line == 0 {
		return 1, "configuration"
	}
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil || len(document.Content) == 0 {
		return line, "configuration"
	}
	if key := yamlKeyAtLine(document.Content[0], "", line); key != "" {
		return line, key
	}
	return line, "configuration"
}

func yamlKeyAtLine(node *yaml.Node, parent string, line int) string {
	if node == nil {
		return ""
	}
	if node.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(node.Content); i += 2 {
			keyNode, valueNode := node.Content[i], node.Content[i+1]
			key := keyNode.Value
			if parent != "" {
				key = parent + "." + key
			}
			if childKey := yamlKeyAtLine(valueNode, key, line); childKey != "" {
				return childKey
			}
			if keyNode.Line == line || valueNode.Line == line {
				return key
			}
		}
		return ""
	}
	for _, child := range node.Content {
		if key := yamlKeyAtLine(child, parent, line); key != "" {
			return key
		}
	}
	return ""
}

func readYAMLDropIns(configPath string, readOnly ...bool) ([]yamlConfigSource, error) {
	readonly := len(readOnly) > 0 && readOnly[0]
	dir, err := resolveDropInDir(configPath, readonly)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read drop-in directory %s: %w", dir, err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var out []yamlConfigSource
	for _, entry := range entries {
		name := entry.Name()
		if ignoredConfigName(name) || !yamlConfigExtension(name) {
			continue
		}
		path := filepath.Join(dir, name)
		info, err := os.Lstat(path)
		if err != nil {
			return nil, fmt.Errorf("stat drop-in %s: %w", path, err)
		}
		resolved := path
		if info.Mode()&os.ModeSymlink != 0 {
			resolved, err = filepath.EvalSymlinks(path)
			if err != nil {
				continue
			}
			resolved, err = filepath.Abs(resolved)
			if err != nil {
				return nil, fmt.Errorf("resolve drop-in %s: %w", path, err)
			}
			info, err = os.Stat(resolved)
			if err != nil {
				continue
			}
		}
		if !info.Mode().IsRegular() {
			continue
		}
		isSymlink := false
		if linkInfo, statErr := os.Lstat(path); statErr == nil {
			isSymlink = linkInfo.Mode()&os.ModeSymlink != 0
		}
		if !readonly && !isSymlink && info.Mode().Perm() != 0o600 {
			if chmodErr := os.Chmod(resolved, 0o600); chmodErr != nil {
				log.Printf("[config] warning: could not secure drop-in %s: %v", path, chmodErr)
			} else if securedInfo, statErr := os.Stat(resolved); statErr == nil {
				info = securedInfo
			}
		} else if info.Mode().Perm() != 0o600 {
			warnConfigOnce("drop-in-readonly-mode:"+path, fmt.Sprintf("[config] warning: using read-only drop-in %s with mode %04o", path, info.Mode().Perm()))
		}
		if err := validatePrivateConfigMode(path, info.Mode()); err != nil {
			return nil, err
		}
		data, err := os.ReadFile(resolved)
		if err != nil {
			return nil, fmt.Errorf("read drop-in %s: %w", path, err)
		}
		out = append(out, yamlConfigSource{path: path, data: data, mode: info.Mode()})
	}
	return out, nil
}

func resolveDropInDir(configPath string, readOnly ...bool) (string, error) {
	readonly := len(readOnly) > 0 && readOnly[0]
	configDir := filepath.Dir(configPath)
	current := filepath.Join(configDir, "server.d")
	legacy := filepath.Join(configDir, "yaml.d")
	_, currentErr := os.Lstat(current)
	_, legacyErr := os.Lstat(legacy)
	if currentErr == nil {
		if legacyErr == nil {
			warnConfigOnce("legacy-ignored:"+configDir, fmt.Sprintf("[config] warning: ignoring legacy drop-in directory %s because %s exists", legacy, current))
		}
		return current, nil
	}
	if !os.IsNotExist(currentErr) {
		return "", currentErr
	}
	if legacyErr != nil {
		if os.IsNotExist(legacyErr) {
			return current, nil
		}
		return "", legacyErr
	}
	if readonly {
		warnConfigOnce("legacy-readonly:"+configDir, fmt.Sprintf("[config] warning: reading legacy drop-in directory %s as server.d without renaming it", legacy))
		return legacy, nil
	}
	if err := os.Rename(legacy, current); err == nil {
		if err := os.Chmod(current, 0o700); err != nil {
			warnConfigOnce("legacy-mode:"+configDir, fmt.Sprintf("[config] warning: could not secure migrated drop-in directory %s: %v", current, err))
		}
		return current, nil
	}
	warnConfigOnce("legacy-readonly:"+configDir, fmt.Sprintf("[config] warning: could not rename legacy drop-in directory %s; reading it as server.d", legacy))
	return legacy, nil
}

func ignoredConfigName(name string) bool {
	if strings.HasPrefix(name, ".") || strings.HasSuffix(name, "~") {
		return true
	}
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".bak") || strings.HasSuffix(lower, ".orig")
}

func yamlConfigExtension(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".yml") || strings.HasSuffix(lower, ".yaml")
}

func sanitizeConfigNode(node *yaml.Node, parent, source string) error {
	if node == nil {
		return nil
	}
	if node.Kind == yaml.MappingNode {
		counts := make(map[string]int, len(node.Content)/2)
		for i := 0; i+1 < len(node.Content); i += 2 {
			keyNode := node.Content[i]
			if keyNode.Kind != yaml.ScalarNode || keyNode.Tag == "!!null" {
				return fmt.Errorf("%s:%d: config key under %s must be a string", source, keyNode.Line, parent)
			}
			counts[keyNode.Value]++
		}
		duplicates := make(map[string]bool)
		warned := make(map[string]bool)
		for key, count := range counts {
			duplicates[key] = count > 1
		}
		retained := make([]*yaml.Node, 0, len(node.Content))
		for i := 0; i+1 < len(node.Content); i += 2 {
			keyNode, valueNode := node.Content[i], node.Content[i+1]
			fullKey := keyNode.Value
			if parent != "" {
				fullKey = parent + "." + keyNode.Value
			}
			if duplicates[keyNode.Value] {
				if !warned[keyNode.Value] {
					log.Printf("[config] warning: invalid duplicate value in %s:%d (%s); falling through to the next layer", source, keyNode.Line, fullKey)
					warned[keyNode.Value] = true
				}
				continue
			}
			if valueNode.Kind == yaml.ScalarNode && valueNode.Tag == "!!null" {
				log.Printf("[config] warning: invalid null value in %s:%d (%s); falling through to the next layer", source, valueNode.Line, fullKey)
				continue
			}
			if err := sanitizeConfigNode(valueNode, fullKey, source); err != nil {
				return err
			}
			retained = append(retained, keyNode, valueNode)
		}
		node.Content = retained
		return nil
	}
	for _, child := range node.Content {
		if err := sanitizeConfigNode(child, parent, source); err != nil {
			return err
		}
	}
	return nil
}

func cloneYAMLNode(node *yaml.Node) *yaml.Node {
	if node == nil {
		return nil
	}
	copyNode := *node
	copyNode.Content = make([]*yaml.Node, len(node.Content))
	for i, child := range node.Content {
		copyNode.Content[i] = cloneYAMLNode(child)
	}
	if node.Alias != nil {
		copyNode.Alias = cloneYAMLNode(node.Alias)
	}
	return &copyNode
}

func mergeYAMLMapping(base, overlay *yaml.Node, parent, source string, sources map[string]string, overridden *[]struct{ key, path string }) {
	positions := make(map[string]int, len(base.Content)/2)
	for i := 0; i+1 < len(base.Content); i += 2 {
		positions[base.Content[i].Value] = i + 1
	}
	for i := 0; i+1 < len(overlay.Content); i += 2 {
		keyNode := cloneYAMLNode(overlay.Content[i])
		value := overlay.Content[i+1]
		key := keyNode.Value
		fullKey := key
		if parent != "" {
			fullKey = parent + "." + key
		}
		position, exists := positions[key]
		if !exists {
			base.Content = append(base.Content, keyNode, cloneYAMLNode(value))
			positions[key] = len(base.Content) - 1
			recordYAMLLeafSources(value, fullKey, source, sources)
			continue
		}
		old := base.Content[position]
		if old.Kind == yaml.MappingNode && value.Kind == yaml.MappingNode {
			mergeYAMLMapping(old, value, fullKey, source, sources, overridden)
			continue
		}
		*overridden = append(*overridden, struct{ key, path string }{fullKey, source})
		for path := range sources {
			if path == fullKey || strings.HasPrefix(path, fullKey+".") {
				delete(sources, path)
			}
		}
		base.Content[position] = cloneYAMLNode(value)
		recordYAMLLeafSources(value, fullKey, source, sources)
	}
}

func recordYAMLLeafSources(node *yaml.Node, parent, source string, sources map[string]string) {
	if node != nil && node.Kind == yaml.MappingNode && len(node.Content) > 0 {
		for i := 0; i+1 < len(node.Content); i += 2 {
			key := node.Content[i].Value
			fullKey := key
			if parent != "" {
				fullKey = parent + "." + key
			}
			recordYAMLLeafSources(node.Content[i+1], fullKey, source, sources)
		}
		return
	}
	if parent != "" {
		sources[parent] = source
	}
}

// SourceFile reports which configuration file supplied the effective value at
// a dotted key path. An empty result means the value came from defaults/env.
func (c *Config) SourceFile(key string) string {
	if c == nil {
		return ""
	}
	if source := c.fieldSources[key]; source != "" {
		return source
	}
	canonicalKey := canonicalAliasKey(canonicalConfigKey(key))
	if source := c.fieldSources[canonicalKey]; source != "" {
		return source
	}
	return c.fieldSources[runtimeConfigKey(key)]
}

// IsDropInOverride reports whether a key's value came from server.d rather than
// server.yml. It is used when generated values must not override a drop-in.
func (c *Config) IsDropInOverride(key string) bool {
	if c == nil {
		return false
	}
	source := c.SourceFile(key)
	return source != "" && source != c.configPath
}

func configFilesFingerprint(configPath string) string {
	var b strings.Builder
	appendFile := func(path string, includeContents bool) {
		b.WriteString(path)
		info, err := os.Lstat(path)
		if err != nil {
			b.WriteString("\x00" + err.Error() + "\x00")
			return
		}
		fmt.Fprintf(&b, "\x00%o:%d:%d", info.Mode(), info.Size(), info.ModTime().UnixNano())
		actual := path
		if info.Mode()&os.ModeSymlink != 0 {
			target, readErr := os.Readlink(path)
			b.WriteString("\x00" + target)
			if readErr != nil {
				return
			}
			actual, err = filepath.EvalSymlinks(path)
			if err != nil {
				b.WriteString("\x00" + err.Error())
				return
			}
			actualInfo, statErr := os.Stat(actual)
			if statErr != nil {
				b.WriteString("\x00" + statErr.Error())
				return
			}
			fmt.Fprintf(&b, "\x00%o:%d:%d", actualInfo.Mode(), actualInfo.Size(), actualInfo.ModTime().UnixNano())
		}
		if includeContents {
			data, readErr := os.ReadFile(actual)
			if readErr == nil {
				b.WriteString("\x00" + fmt.Sprintf("%x", sha256.Sum256(data)))
			} else {
				b.WriteString("\x00" + readErr.Error())
			}
		}
	}
	appendFile(configPath, true)
	dir, err := resolveDropInDir(configPath)
	if err != nil {
		b.WriteString("\x00" + err.Error())
		return fmt.Sprintf("%x", sha256.Sum256([]byte(b.String())))
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		b.WriteString("\x00" + dir + ":" + err.Error())
	} else {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, entry := range entries {
			path := filepath.Join(dir, entry.Name())
			appendFile(path, entry.Type().IsRegular() || entry.Type()&os.ModeSymlink != 0)
		}
	}
	appendFile(filepath.Join(filepath.Dir(configPath), "secrets.yml"), true)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(b.String())))
}
