package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type specVersionFile struct {
	Server struct {
		Version string `yaml:"spec_version"`
	} `yaml:"server"`
}

func ReadStoredSpecVersion(configDir string) (exists bool, version string, err error) {
	path := filepath.Join(configDir, "server.yml")
	if _, err := os.Lstat(path); err != nil {
		if os.IsNotExist(err) {
			return false, "", nil
		}
		return false, "", fmt.Errorf("inspect server configuration version: %w", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return true, "", fmt.Errorf("read server configuration version: %w", err)
	}
	var stored specVersionFile
	if err := yaml.Unmarshal(data, &stored); err != nil {
		return true, "", fmt.Errorf("parse server configuration version: %w", err)
	}
	return true, strings.TrimSpace(stored.Server.Version), nil
}

type ResetDirectory struct {
	Path string
	Keep []string
}

// ResetOutdatedManagedConfig removes configuration files written before the
// no-migrations cutoff so the next normal load creates current defaults.
func ResetOutdatedManagedConfig(configDir string) (reset bool, recordedVersion string, err error) {
	return resetManagedConfig(configDir, false, "", nil)
}

// ResetManagedConfig removes managed configuration after the database marker
// confirms that the installation predates the current reset cutoff.
func ResetManagedConfig(configDir, recordedVersion string) (reset bool, err error) {
	reset, _, err = resetManagedConfig(configDir, true, recordedVersion, nil)
	return reset, err
}

func ResetManagedApplication(configDir, recordedVersion string, directories []ResetDirectory) (reset bool, err error) {
	reset, _, err = resetManagedConfig(configDir, true, recordedVersion, directories)
	return reset, err
}

func resetManagedConfig(configDir string, force bool, databaseVersion string, directories []ResetDirectory) (reset bool, recordedVersion string, err error) {
	if force {
		recordedVersion = databaseVersion
	}
	rootPath := filepath.Join(configDir, "server.yml")
	if !force {
		if _, err := os.Lstat(rootPath); err == nil {
			data, readErr := os.ReadFile(rootPath)
			if readErr != nil {
				return false, "", fmt.Errorf("read server configuration for reset check: %w", readErr)
			}
			var stored specVersionFile
			if parseErr := yaml.Unmarshal(data, &stored); parseErr != nil {
				return false, "", fmt.Errorf("parse server configuration for reset check: %w", parseErr)
			}
			recordedVersion = strings.TrimSpace(stored.Server.Version)
		} else if !os.IsNotExist(err) {
			return false, "", fmt.Errorf("inspect server configuration for reset check: %w", err)
		}
	}
	if !force {
		managedFiles := []string{"server.yml", "server.yaml", "secrets.yml", "server.d", "yaml.d"}
		found := false
		for _, name := range managedFiles {
			path := filepath.Join(configDir, name)
			if _, err := os.Lstat(path); err == nil {
				found = true
				break
			} else if !os.IsNotExist(err) {
				return false, recordedVersion, fmt.Errorf("inspect managed configuration %s: %w", path, err)
			}
		}
		if !found {
			return false, recordedVersion, nil
		}
	}

	if !force && specVersionAtOrAfterCutoff(recordedVersion) {
		return false, recordedVersion, nil
	}
	if err := preserveResetConnections(configDir); err != nil {
		return false, recordedVersion, err
	}

	if _, err := clearManagedConfigDirExcept(configDir, map[string]struct{}{
		"server.yml": {}, "secrets.yml": {}, "server.d": {}, "ssl": {}, "tor": {}, "i2p": {},
	}); err != nil {
		return false, recordedVersion, err
	}
	dropInDir := filepath.Join(configDir, "server.d")
	if _, err := os.Lstat(dropInDir); err == nil {
		if _, err := clearManagedConfigDir(dropInDir); err != nil {
			return false, recordedVersion, err
		}
	} else if !os.IsNotExist(err) {
		return false, recordedVersion, fmt.Errorf("inspect server drop-ins during reset: %w", err)
	}
	for _, directory := range directories {
		if strings.TrimSpace(directory.Path) == "" {
			continue
		}
		keep := make(map[string]struct{}, len(directory.Keep))
		for _, name := range directory.Keep {
			keep[name] = struct{}{}
		}
		if _, err := clearManagedConfigDirExcept(directory.Path, keep); err != nil && !os.IsNotExist(err) {
			return false, recordedVersion, fmt.Errorf("wipe reset directory %s: %w", directory.Path, err)
		}
	}
	if err := RemoveConfigValue(rootPath, "server.spec_version"); err != nil && !os.IsNotExist(err) {
		return false, recordedVersion, fmt.Errorf("remove reset marker from server configuration: %w", err)
	}
	return true, recordedVersion, nil
}

func preserveResetConnections(configDir string) error {
	serverPath := filepath.Join(configDir, "server.yml")
	serverConnection := map[string]any{}
	secretConnection := map[string]any{}
	mergeFile := func(path string, target map[string]any) error {
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read connection settings from %s: %w", path, err)
		}
		var root map[string]any
		if err := yaml.Unmarshal(data, &root); err != nil {
			return fmt.Errorf("parse connection settings from %s: %w", path, err)
		}
		if db, ok := root["db"].(map[string]any); ok {
			mergeResetMap(target, db)
		}
		return nil
	}
	if err := mergeFile(serverPath, serverConnection); err != nil {
		return err
	}
	dropInDir := filepath.Join(configDir, "server.d")
	if entries, err := os.ReadDir(dropInDir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !yamlConfigExtension(entry.Name()) || ignoredConfigName(entry.Name()) {
				continue
			}
			if err := mergeFile(filepath.Join(dropInDir, entry.Name()), serverConnection); err != nil {
				return err
			}
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read server drop-ins for reset: %w", err)
	}
	if err := mergeFile(filepath.Join(configDir, "secrets.yml"), secretConnection); err != nil {
		return err
	}
	secrets := map[string]any{}
	if len(secretConnection) > 0 {
		secrets["db"] = secretConnection
	}
	server := map[string]any{}
	if len(serverConnection) > 0 {
		server["db"] = serverConnection
	}
	serverNode := map[string]any{"server": map[string]any{"spec_version": 0}}
	mergeResetMap(serverNode, server)
	if err := writePrivateYAML(filepath.Join(configDir, "secrets.yml"), marshalResetYAML(secrets), ".reset-secrets.*.tmp"); err != nil {
		return fmt.Errorf("rewrite reset secrets file: %w", err)
	}
	if err := writePrivateYAML(serverPath, marshalResetYAML(serverNode), ".reset-server.*.tmp"); err != nil {
		return fmt.Errorf("rewrite reset server file: %w", err)
	}
	return nil
}

func mergeResetMap(target, source map[string]any) {
	for key, value := range source {
		incoming, incomingMap := value.(map[string]any)
		current, currentMap := target[key].(map[string]any)
		if incomingMap && currentMap {
			mergeResetMap(current, incoming)
			continue
		}
		if incomingMap {
			copy := map[string]any{}
			mergeResetMap(copy, incoming)
			target[key] = copy
			continue
		}
		target[key] = value
	}
}

func marshalResetYAML(value map[string]any) []byte {
	data, err := yaml.Marshal(value)
	if err != nil {
		return []byte("{}\n")
	}
	return data
}

func clearManagedConfigDir(dir string) (bool, error) {
	return clearManagedConfigDirExcept(dir, nil)
}

func clearManagedConfigDirExcept(dir string, keep map[string]struct{}) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, fmt.Errorf("read managed configuration directory %s: %w", dir, err)
	}
	changed := false
	for _, entry := range entries {
		if _, ok := keep[entry.Name()]; ok {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		info, err := os.Lstat(path)
		if err != nil {
			return changed, fmt.Errorf("inspect managed configuration entry %s: %w", path, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			if err := os.Remove(path); err != nil {
				return changed, fmt.Errorf("remove managed configuration symlink %s: %w", path, err)
			}
			changed = true
			continue
		}
		if info.IsDir() {
			nestedChanged, nestedErr := clearManagedConfigDir(path)
			if nestedErr != nil {
				return changed || nestedChanged, nestedErr
			}
			changed = changed || nestedChanged
			continue
		}
		if !info.Mode().IsRegular() {
			return changed, fmt.Errorf("managed configuration entry %s is not a regular file or directory", path)
		}
		if err := os.Remove(path); err != nil {
			return changed, fmt.Errorf("remove managed configuration file %s: %w", path, err)
		}
		changed = true
	}
	return changed, nil
}

func specVersionAtOrAfterCutoff(version string) bool {
	if _, err := time.Parse("200601021504", version); err != nil {
		return false
	}
	return version >= CurrentSpecVersion()
}

// SpecVersionAtOrAfterCutoff reports whether a stored specification version is
// valid and at least the current reset cutoff.
func SpecVersionAtOrAfterCutoff(version string) bool {
	return specVersionAtOrAfterCutoff(version)
}
