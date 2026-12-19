package task

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCleanupUpdateStagingRemovesOnlyOwnedRegularFiles(t *testing.T) {
	dir := t.TempDir()
	owned := filepath.Join(dir, ".cairnbin-feed-123.tmp")
	other := filepath.Join(dir, "operator.tmp")
	for _, path := range []string{owned, other} {
		if err := os.WriteFile(path, []byte("staged"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := cleanupOwnedStaging(dir, ".cairnbin-"); err != nil {
		t.Fatalf("cleanup owned staging: %v", err)
	}
	if _, err := os.Lstat(owned); !os.IsNotExist(err) {
		t.Fatalf("owned staging file remains: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("unowned file was removed: %v", err)
	}
	link := filepath.Join(dir, ".cairnbin-link.tmp")
	if err := os.Symlink(other, link); err == nil {
		if err := cleanupOwnedStaging(dir, ".cairnbin-"); err != nil {
			t.Fatalf("cleanup symlink: %v", err)
		}
		if _, err := os.Lstat(link); err != nil {
			t.Fatalf("symlink was followed or removed: %v", err)
		}
	}
}

func TestCleanupUpdateStagingScopesDataOwners(t *testing.T) {
	dataDir := t.TempDir()
	blocklists := filepath.Join(dataDir, "security", "blocklists")
	cve := filepath.Join(dataDir, "security", "cve")
	trivy := filepath.Join(dataDir, "security", "trivy")
	for _, dir := range []string{blocklists, cve, trivy} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	paths := []string{
		filepath.Join(blocklists, ".cairnbin-list.tmp"),
		filepath.Join(blocklists, ".dl-legacy-download.tmp"),
		filepath.Join(blocklists, ".last_updated-legacy-marker.tmp"),
		filepath.Join(cve, ".cairnbin-nvd-feed.tmp"),
		filepath.Join(cve, ".nvd-update-legacy-feed.tmp"),
		filepath.Join(trivy, ".cairnbin-trivy-layer.tmp"),
		filepath.Join(trivy, ".dl-legacy-layer.tmp"),
		filepath.Join(blocklists, ".dl-legacy-no-suffix"),
		filepath.Join(blocklists, ".last_updated-legacy-no-suffix"),
		filepath.Join(cve, ".nvd-update-legacy-no-suffix"),
		filepath.Join(trivy, ".dl-legacy-no-suffix"),
	}
	for _, path := range paths {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := CleanupUpdateStaging(dataDir); err != nil {
		t.Fatalf("cleanup update staging: %v", err)
	}
	for _, path := range paths {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("staging file %s remains: %v", path, err)
		}
	}
}
