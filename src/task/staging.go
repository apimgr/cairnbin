package task

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func CleanupUpdateStaging(dataDir string) error {
	if err := RecoverTrivyStaging(dataDir); err != nil {
		return fmt.Errorf("recover Trivy staging: %w", err)
	}
	for _, item := range []struct {
		dir      string
		prefixes []string
	}{
		{filepath.Join(dataDir, "security", "blocklists"), []string{".cairnbin-", ".dl-", ".last_updated-"}},
		{filepath.Join(dataDir, "security", "cve"), []string{".cairnbin-nvd-", ".nvd-update-"}},
		{filepath.Join(dataDir, "security", "trivy"), []string{".cairnbin-trivy-", ".dl-"}},
	} {
		if err := cleanupOwnedStaging(item.dir, item.prefixes...); err != nil {
			return fmt.Errorf("cleanup %s staging files: %w", item.dir, err)
		}
	}
	return nil
}

func cleanupOwnedStaging(dir string, prefixes ...string) error {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		owned := false
		for _, prefix := range prefixes {
			if strings.HasPrefix(entry.Name(), prefix) {
				owned = true
				break
			}
		}
		if !owned {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		info, err := os.Lstat(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return fmt.Errorf("inspect staging file %s: %w", entry.Name(), err)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove staging file %s: %w", entry.Name(), err)
		}
	}
	return nil
}
