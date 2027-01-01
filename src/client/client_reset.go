package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/apimgr/cairnbin/src/client/paths"
	"github.com/apimgr/cairnbin/src/config"
	"gopkg.in/yaml.v3"
)

type clientSpecRecord struct {
	App struct {
		SpecVersion string `yaml:"spec_version"`
	} `yaml:"app"`
}

func clientCommandSkipsReset(args []string) bool {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--help", "-h", "--version", "-v":
			return true
		case "--shell":
			if i+1 < len(args) && args[i+1] == "completions" {
				return true
			}
		case "--server", "--format", "--color", "--update", "--lang", "--token", "--token-file", "--config", "--file", "--text":
			i++
		case "--debug":
		default:
			if strings.HasPrefix(arg, "-") {
				continue
			}
			if arg == "help" || (i+1 < len(args) && (args[i+1] == "help" || args[i+1] == "--help" || args[i+1] == "-h")) {
				return true
			}
			return false
		}
	}
	return false
}

func prepareClientState(configPath string) error {
	configPath, err := filepath.Abs(configPath)
	if err != nil {
		return err
	}
	version, configExists, err := readClientSpecVersion(configPath)
	if err != nil {
		return err
	}
	priorData := clientHasPriorData([]string{paths.DataDir()})
	stale := (configExists && version != "" && clientSpecVersionOlder(version, config.CurrentSpecVersion())) ||
		((!configExists || version == "") && priorData)
	if stale && config.AppReset {
		if err := resetClientTrees(configPath); err != nil {
			return err
		}
		return writeClientSpecRecord(configPath, config.CurrentSpecVersion(), false)
	}
	if stale {
		return nil
	}
	return writeClientSpecRecord(configPath, config.CurrentSpecVersion(), true)
}

func clientSpecVersionOlder(version, required string) bool {
	if _, err := time.Parse("200601021504", version); err != nil {
		return true
	}
	if _, err := time.Parse("200601021504", required); err != nil {
		return true
	}
	return version < required
}

func readClientSpecVersion(path string) (string, bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if !info.Mode().IsRegular() {
		return "", true, fmt.Errorf("config path is not a regular file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", true, err
	}
	var record clientSpecRecord
	if err := yaml.Unmarshal(data, &record); err != nil {
		return "", true, err
	}
	return record.App.SpecVersion, true, nil
}

func clientHasPriorData(roots []string) bool {
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !isClientPreservedPath(root, entry.Name(), entry.IsDir()) {
				return true
			}
		}
	}
	return false
}

func resetClientTrees(configPath string) error {
	configRoot := filepath.Dir(paths.ConfigFile())
	dataRoot, cacheRoot, logRoot := paths.DataDir(), paths.CacheDir(), paths.LogDir()
	for _, root := range []string{configRoot, dataRoot, cacheRoot, logRoot} {
		if err := clearClientDirectory(root, configPath, root == configRoot); err != nil {
			return err
		}
	}
	return nil
}

func clearClientDirectory(root, recordPath string, isConfig bool) error {
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		info, err = os.Stat(root)
		if err != nil {
			return fmt.Errorf("inspect linked client directory %s: %w", root, err)
		}
	}
	if !info.IsDir() {
		return fmt.Errorf("client state path is not a directory: %s", root)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		path := filepath.Join(root, entry.Name())
		if isConfig && filepath.Clean(path) == filepath.Clean(recordPath) {
			continue
		}
		if isClientPreservedPath(root, entry.Name(), entry.IsDir()) {
			continue
		}
		if isConfig && pathContains(path, recordPath) {
			if err := clearClientTreeExcept(path, recordPath); err != nil {
				return err
			}
			continue
		}
		if err := removeClientPath(path); err != nil {
			return err
		}
	}
	return nil
}

func isClientPreservedPath(root, name string, isDir bool) bool {
	switch filepath.Clean(root) {
	case filepath.Clean(clientConfigDirectory()):
		return isDir && (name == "ssl" || name == "tor" || name == "i2p")
	case filepath.Clean(paths.DataDir()):
		return isDir && (name == "tor" || name == "i2p")
	case filepath.Clean(paths.LogDir()):
		return (name == "audit.log" || name == "audit.log.anchor") && !isDir || name == "audit" && isDir
	default:
		return false
	}
}

func removeClientPath(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
		entries, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := removeClientPath(filepath.Join(path, entry.Name())); err != nil {
				return err
			}
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func writeClientSpecRecord(path, version string, preserve bool) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	var document yaml.Node
	if preserve {
		data, err := os.ReadFile(path)
		if err == nil {
			if err := yaml.Unmarshal(data, &document); err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if document.Kind == 0 || len(document.Content) == 0 {
		document = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	root := document.Content[0]
	if root.Kind != yaml.MappingNode {
		return fmt.Errorf("client config root must be a mapping")
	}
	var app *yaml.Node
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "app" {
			app = root.Content[i+1]
			break
		}
	}
	if app == nil {
		app = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "app"}, app)
	}
	if app.Kind != yaml.MappingNode {
		return fmt.Errorf("client config app value must be a mapping")
	}
	for i := 0; i+1 < len(app.Content); i += 2 {
		if app.Content[i].Value == "spec_version" {
			app.Content[i+1].Value = version
			app.Content[i+1].Tag = "!!str"
			goto marshal
		}
	}
	app.Content = append(app.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "spec_version"}, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: version})

marshal:
	var encoded strings.Builder
	encoder := yaml.NewEncoder(&encoded)
	encoder.SetIndent(2)
	if err := encoder.Encode(&document); err != nil {
		return err
	}
	if err := encoder.Close(); err != nil {
		return err
	}
	data := []byte(encoded.String())
	temp, err := os.CreateTemp(filepath.Dir(path), ".cli-record-*")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer func() { _ = os.Remove(tempPath) }()
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return err
	}
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tempPath, path); err != nil {
		return err
	}
	return nil
}

func clientConfigDirectory() string { return filepath.Dir(paths.ConfigFile()) }

func pathContains(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func clearClientTreeExcept(root, keep string) error {
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return removeClientPath(root)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		path := filepath.Join(root, entry.Name())
		if filepath.Clean(path) == filepath.Clean(keep) {
			continue
		}
		if pathContains(path, keep) {
			if err := clearClientTreeExcept(path, keep); err != nil {
				return err
			}
			continue
		}
		if err := removeClientPath(path); err != nil {
			return err
		}
	}
	return nil
}
