package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/apimgr/cairnbin/src/common/sourcehealth"
	"github.com/apimgr/cairnbin/src/config"
	bolt "go.etcd.io/bbolt"
)

func TestSecurityDataHealthUsesValidatedCopiesAndSeventyTwoHourAge(t *testing.T) {
	dataDir := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Server.DataDir = dataDir
	cfg.Data.Trivy.Enabled = true
	nvdDir := filepath.Join(dataDir, "security", "cve")
	trivyDir := filepath.Join(dataDir, "security", "trivy")
	for _, dir := range []string{nvdDir, trivyDir} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(nvdDir, "nvd.json"), []byte(`[{"id":"CVE-2026-1234"}]`), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nvdDir, ".last_updated"), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	db, err := bolt.Open(filepath.Join(trivyDir, "trivy.db"), 0o640, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		root, err := tx.CreateBucketIfNotExists([]byte("vulnerability"))
		if err != nil {
			return err
		}
		source, err := root.CreateBucketIfNotExists([]byte("nvd"))
		if err != nil {
			return err
		}
		return source.Put([]byte("CVE-2026-1234"), []byte(`{"id":"CVE-2026-1234"}`))
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	metadata, err := json.Marshal(map[string]any{"Version": 2, "NextUpdate": time.Now().Add(time.Hour).UTC()})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(trivyDir, "metadata.json"), metadata, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(trivyDir, ".last_updated"), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	sourcehealth.RecordResponse("nvd", "https://example.test/feed", 200)
	sourcehealth.RecordUpdateSuccess("nvd")
	sourcehealth.RecordUpdateSuccess("trivy")
	sourcehealth.RecordResponse("trivy", "https://registry.example.test/v2/trivy/manifests/2", 200)
	t.Cleanup(func() {
		sourcehealth.RecordUpdateSuccess("nvd")
		sourcehealth.RecordUpdateSuccess("trivy")
		sourcehealth.RecordResponse("trivy", "https://registry.example.test/v2/trivy/manifests/2", 200)
	})
	s := newMinimalServer(cfg)
	s.dataDir = dataDir
	s.registerSecurityDataHealthChecks(cfg)
	checks := s.datasetChecks.Refresh(time.Now().UTC())
	if len(checks) != 2 || checks[0].Key != "cve_nvd" || checks[0].Status != "ok" || checks[1].Key != "trivy_db" || checks[1].Status != "ok" {
		t.Fatalf("valid security data checks = %+v, want cve_nvd and trivy_db ok", checks)
	}

	sourcehealth.RecordUpdateFailure("nvd")
	sourcehealth.RecordUpdateFailure("trivy")
	checks = s.datasetChecks.Refresh(time.Now().UTC())
	if checks[0].Status != "degraded" || checks[1].Status != "degraded" {
		t.Fatalf("failed update checks = %+v, want both degraded", checks)
	}
	sourcehealth.RecordResponse("trivy", "https://registry.example.test/v2/trivy/manifests/2", 404)
	checks = s.datasetChecks.Refresh(time.Now().UTC())
	if checks[1].Status != "error" {
		t.Fatalf("gone Trivy source check = %+v, want trivy_db error", checks[1])
	}
	sourcehealth.RecordResponse("trivy", "https://registry.example.test/v2/trivy/manifests/2", 200)
	sourcehealth.RecordUpdateSuccess("nvd")
	sourcehealth.RecordUpdateSuccess("trivy")
	stale := time.Now().UTC().Add(-73*time.Hour).Format(time.RFC3339) + "\n"
	for _, path := range []string{filepath.Join(nvdDir, ".last_updated"), filepath.Join(trivyDir, ".last_updated")} {
		if err := os.WriteFile(path, []byte(stale), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	checks = s.datasetChecks.Refresh(time.Now().UTC())
	if checks[0].Status != "degraded" || checks[1].Status != "degraded" {
		t.Fatalf("stale security data checks = %+v, want both degraded", checks)
	}
}

func TestSecurityDataHealthReportsErrorWithoutValidCopies(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.DataDir = t.TempDir()
	cfg.Data.Trivy.Enabled = true
	s := newMinimalServer(cfg)
	s.dataDir = cfg.Server.DataDir
	s.registerSecurityDataHealthChecks(cfg)
	checks := s.datasetChecks.Refresh(time.Now().UTC())
	if len(checks) != 2 || checks[0].Key != "cve_nvd" || checks[0].Status != "error" || checks[1].Key != "trivy_db" || checks[1].Status != "error" {
		t.Fatalf("missing security data checks = %+v, want both error", checks)
	}
}
