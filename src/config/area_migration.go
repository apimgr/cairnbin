package config

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

var serverAreaFiles = map[string]string{
	"branding": "branding.yml", "seo": "branding.yml",
	"pages": "pages.yml", "contact": "contact.yml",
	"privacy": "privacy.yml", "compliance": "privacy.yml", "tracking": "privacy.yml",
	"security": "security.yml", "rate_limit": "security.yml", "geoip": "security.yml",
	"limits": "security.yml", "tokens": "security.yml", "data": "security.yml",
	"logs": "logs.yml", "metrics": "metrics.yml", "notifications": "notifications.yml",
	"tor": "tor.yml", "i2p": "i2p.yml",
	"maintenance": "maintenance.yml", "scheduler": "maintenance.yml", "update": "maintenance.yml",
	"backup": "maintenance.yml", "restore": "maintenance.yml",
	"auth": "accounts.yml", "users": "accounts.yml", "orgs": "accounts.yml",
	"session": "accounts.yml", "admin": "accounts.yml", "admin_path": "accounts.yml",
	"cors": "web.yml", "csrf": "web.yml", "compression": "web.yml", "healthz": "web.yml",
	"i18n": "web.yml", "url_detection": "web.yml",
}

var serverNodeKeys = map[string]bool{
	"port": true, "address": true, "fqdn": true, "mode": true, "lang": true,
	"api_version": true, "baseurl": true, "user": true, "group": true,
	"pidfile": true, "daemonize": true, "debug": true, "database": true,
	"cache": true, "ssl": true, "trusted_proxies": true, "cluster": true,
}

const serverYAMLHeader = "# This node only: listen, identity, database, cache, ssl. The rest is in yaml.d/ and credentials are in secrets.yml.\n"

// migrateAreaFiles moves the sections of a legacy monolithic server.yml into
// their assigned yaml.d area files while preserving the merged configuration.
func migrateAreaFiles(configPath string) error {
	return migrateAreaFilesWithPrecedence(configPath, false)
}

func migrateAreaFilesWithPrecedence(configPath string, rootLast bool) error {
	originalData, err := os.ReadFile(configPath)
	if err != nil {
		return err
	}
	data := migrateLegacyKeys(originalData)
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return nil
	}
	if len(document.Content) == 0 || document.Content[0].Kind != yaml.MappingNode {
		return nil
	}
	dir := filepath.Dir(configPath)
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if info.Mode().Perm()&0o200 == 0 {
		log.Printf("[config] area migration skipped: config directory %s is read-only", dir)
		return nil
	}
	root := document.Content[0]
	areas := make(map[string]*yaml.Node)
	rootChanged := false
	yamlSources, err := readYAMLDropIns(configPath)
	if err != nil {
		return err
	}
	dropInOverrides := make(map[string]map[string]bool)
	blockedAreas := make(map[string]bool)
	updatedDropIns := make(map[string][]byte)
	for _, source := range yamlSources {
		migrated := migrateLegacyKeys(source.data)
		var dropDocument yaml.Node
		if err := yaml.Unmarshal(migrated, &dropDocument); err != nil || len(dropDocument.Content) == 0 || dropDocument.Content[0].Kind != yaml.MappingNode {
			continue
		}
		collectAreaDropInOverrides(dropDocument.Content[0], dropInOverrides)
		if areaForFilename(filepath.Base(source.path)) != "" {
			blockedAreas[filepath.Base(source.path)] = true
		}
		if !bytes.Equal(migrated, source.data) {
			encoded, err := marshalYAML2(&dropDocument)
			if err != nil {
				return err
			}
			updatedDropIns[source.path] = encoded
		}
	}
	if rootLast {
		dropInOverrides = make(map[string]map[string]bool)
		blockedAreas = make(map[string]bool)
	}
	rootChanged = moveAreaSections(root, areas, "", dropInOverrides, blockedAreas)
	rootChanged = !bytes.Equal(data, originalData) || rootChanged
	if !rootChanged && len(updatedDropIns) == 0 {
		return nil
	}
	if len(areas) == 0 {
		for path, updated := range updatedDropIns {
			original, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if err := writePrivateYAML(path+".bak", original, ".dropin.yml.bak-*"); err != nil {
				return fmt.Errorf("backup before legacy migration of %s: %w", path, err)
			}
			if err := writePrivateYAML(path, updated, ".dropin-*.tmp"); err != nil {
				return err
			}
		}
		if !bytes.Equal(data, originalData) {
			if err := writePrivateYAML(configPath+".bak", originalData, ".server.yml.bak-*"); err != nil {
				return fmt.Errorf("backup before legacy migration: %w", err)
			}
			data = append([]byte(serverYAMLHeader), data...)
			return writePrivateYAML(configPath, data, ".server.yml-*")
		}
		return nil
	}
	backupPath := configPath + ".bak"
	if err := writePrivateYAML(backupPath, originalData, ".server.yml.bak-*"); err != nil {
		return fmt.Errorf("backup before area migration: %w", err)
	}
	yamlDir := filepath.Join(dir, "yaml.d")
	if err := os.MkdirAll(yamlDir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(yamlDir, 0o700); err != nil {
		return err
	}
	for name, moved := range areas {
		if blockedAreas[name] {
			continue
		}
		areaPath := filepath.Join(yamlDir, name)
		encoded, err := marshalYAML2(&yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{moved}})
		if err != nil {
			return err
		}
		if err := writePrivateYAML(areaPath, encoded, ".area-*.tmp"); err != nil {
			return err
		}
	}
	for path, updated := range updatedDropIns {
		if updated != nil {
			original, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if err := writePrivateYAML(path+".bak", original, ".dropin.yml.bak-*"); err != nil {
				return fmt.Errorf("backup before area migration of %s: %w", path, err)
			}
			if err := writePrivateYAML(path, updated, ".dropin-*.tmp"); err != nil {
				return err
			}
		}
	}
	if rootChanged {
		encoded, err := marshalYAML2(&document)
		if err != nil {
			return err
		}
		encoded = append([]byte(serverYAMLHeader), encoded...)
		if err := writePrivateYAML(configPath, encoded, ".server.yml-*"); err != nil {
			return err
		}
	}
	return nil
}

func moveAreaSections(root *yaml.Node, areas map[string]*yaml.Node, currentArea string, dropInOverrides map[string]map[string]bool, blockedAreas map[string]bool) bool {
	changed := false
	preservedServerKeys := make(map[string]bool)
	serverIndex := mappingValueIndex(root, "server")
	if serverIndex >= 0 {
		serverNode := root.Content[serverIndex]
		for i := 0; i+1 < len(serverNode.Content); i += 2 {
			key := serverNode.Content[i].Value
			if serverNodeKeys[key] {
				continue
			}
			area := serverAreaFiles[key]
			if area == "" {
				continue
			}
			if blockedAreas[area] {
				preservedServerKeys[key] = true
				continue
			}
			value, keep := withoutDropInOverrides(serverNode.Content[i+1], []string{"server", key}, dropInOverrides[area])
			if keep {
				setYAMLSubtree(areaMapping(areas, area), []string{"server", key}, value)
			}
		}
		for i := len(serverNode.Content) - 2; i >= 0; i -= 2 {
			if !serverNodeKeys[serverNode.Content[i].Value] && !preservedServerKeys[serverNode.Content[i].Value] {
				serverNode.Content = append(serverNode.Content[:i], serverNode.Content[i+2:]...)
				changed = true
			}
		}
		if len(serverNode.Content) == 0 {
			deleteYAMLPath(root, []string{"server"})
		}
	}
	for i := len(root.Content) - 2; i >= 0; i -= 2 {
		key := root.Content[i].Value
		if key == "server" || key == "database" {
			continue
		}
		area := areaForTopLevelKey(key)
		if blockedAreas[area] {
			continue
		}
		value, keep := withoutDropInOverrides(root.Content[i+1], []string{key}, dropInOverrides[area])
		if keep {
			setYAMLSubtree(areaMapping(areas, area), []string{key}, value)
		}
		root.Content = append(root.Content[:i], root.Content[i+2:]...)
		changed = true
	}
	return changed
}

func collectAreaDropInOverrides(root *yaml.Node, overrides map[string]map[string]bool) {
	serverIndex := mappingValueIndex(root, "server")
	if serverIndex >= 0 {
		server := root.Content[serverIndex]
		for i := 0; i+1 < len(server.Content); i += 2 {
			key := server.Content[i].Value
			if serverNodeKeys[key] {
				continue
			}
			area := serverAreaFiles[key]
			if area == "" {
				continue
			}
			if overrides[area] == nil {
				overrides[area] = make(map[string]bool)
			}
			collectYAMLLeafPaths(server.Content[i+1], []string{"server", key}, overrides[area])
		}
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		key := root.Content[i].Value
		if key == "server" || key == "database" {
			continue
		}
		area := areaForTopLevelKey(key)
		if overrides[area] == nil {
			overrides[area] = make(map[string]bool)
		}
		collectYAMLLeafPaths(root.Content[i+1], []string{key}, overrides[area])
	}
}

func areaForTopLevelKey(key string) string {
	switch key {
	case "web":
		return "web.yml"
	case "tor":
		return "tor.yml"
	case "data":
		return "security.yml"
	case "cli":
		return "maintenance.yml"
	default:
		return "app.yml"
	}
}

func collectYAMLLeafPaths(node *yaml.Node, path []string, paths map[string]bool) {
	if node.Kind != yaml.MappingNode || len(node.Content) == 0 {
		paths[yamlPathKey(path)] = true
		return
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		collectYAMLLeafPaths(node.Content[i+1], append(append([]string(nil), path...), node.Content[i].Value), paths)
	}
}

func withoutDropInOverrides(node *yaml.Node, path []string, overrides map[string]bool) (*yaml.Node, bool) {
	if overrides[yamlPathKey(path)] {
		return nil, false
	}
	copy := cloneYAMLNode(node)
	if copy.Kind != yaml.MappingNode {
		return copy, true
	}
	if len(copy.Content) == 0 {
		return copy, true
	}
	for i := len(copy.Content) - 2; i >= 0; i -= 2 {
		childPath := append(append([]string(nil), path...), copy.Content[i].Value)
		child, keep := withoutDropInOverrides(copy.Content[i+1], childPath, overrides)
		if keep {
			copy.Content[i+1] = child
		} else {
			copy.Content = append(copy.Content[:i], copy.Content[i+2:]...)
		}
	}
	return copy, len(copy.Content) > 0
}

func yamlPathKey(path []string) string {
	return strings.Join(path, ".")
}

func areaForFilename(name string) string {
	for _, candidate := range []string{"branding.yml", "web.yml", "pages.yml", "contact.yml", "privacy.yml", "security.yml", "logs.yml", "metrics.yml", "notifications.yml", "tor.yml", "i2p.yml", "maintenance.yml", "accounts.yml", "app.yml"} {
		if name == candidate {
			return candidate
		}
	}
	return ""
}

func mappingValueIndex(mapping *yaml.Node, key string) int {
	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return -1
	}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return i + 1
		}
	}
	return -1
}

func areaMapping(areas map[string]*yaml.Node, name string) *yaml.Node {
	if areas[name] == nil {
		areas[name] = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	}
	return areas[name]
}

func setYAMLSubtree(root *yaml.Node, path []string, value *yaml.Node) {
	if len(path) == 0 {
		return
	}
	if root.Kind != yaml.MappingNode {
		root.Kind = yaml.MappingNode
		root.Tag = "!!map"
	}
	index := mappingValueIndex(root, path[0])
	if len(path) == 1 {
		if index >= 0 {
			if root.Content[index].Kind == yaml.MappingNode && value.Kind == yaml.MappingNode {
				var overridden []struct{ key, path string }
				mergeYAMLMapping(root.Content[index], value, "", "", make(map[string]string), &overridden)
			} else {
				root.Content[index] = value
			}
		} else {
			root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: path[0]}, value)
		}
		return
	}
	if index < 0 {
		root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: path[0]}, &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"})
		index = len(root.Content) - 1
	}
	setYAMLSubtree(root.Content[index], path[1:], value)
}
