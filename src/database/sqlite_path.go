package database

import (
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
)

// ResolveSQLitePath returns the absolute file path used by the SQLite opener.
// Relative paths are rooted at dataDir; file URLs are decoded and queries are refused.
func ResolveSQLitePath(configured, dataDir string) (string, error) {
	value := strings.TrimSpace(configured)
	if value == "" {
		value = filepath.Join(dataDir, "server.db")
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return "", fmt.Errorf("server.database.url: invalid SQLite location")
	}
	switch strings.ToLower(parsed.Scheme) {
	case "file", "sqlite":
		if parsed.RawQuery != "" || parsed.ForceQuery {
			return "", fmt.Errorf("server.database.url: SQLite query options are not allowed")
		}
		if parsed.Fragment != "" || parsed.Opaque != "" || (parsed.Host != "" && parsed.Host != "localhost") {
			return "", fmt.Errorf("server.database.url: invalid SQLite file URL")
		}
		value = parsed.Path
	case "":
		if strings.Contains(value, "://") {
			return "", fmt.Errorf("server.database.url: invalid SQLite location")
		}
	default:
		return "", fmt.Errorf("server.database.url: unsupported SQLite URL scheme")
	}
	if value == "" {
		return "", fmt.Errorf("server.database.url: SQLite path is empty")
	}
	if !filepath.IsAbs(value) {
		value = filepath.Join(dataDir, value)
	}
	absolute, err := filepath.Abs(filepath.Clean(value))
	if err != nil {
		return "", fmt.Errorf("server.database.url: resolve SQLite path")
	}
	return absolute, nil
}
