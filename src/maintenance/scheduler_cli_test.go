package maintenance_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apimgr/cairnbin/src/database"
	"github.com/apimgr/cairnbin/src/maintenance"
	"gopkg.in/yaml.v3"
)

func TestSetSchedulerTaskEnabledUpdatesItsCurrentDropInSource(t *testing.T) {
	configDir := t.TempDir()
	path := filepath.Join(configDir, "server.d", "20-scheduler.yml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("scheduler:\n  timezone: UTC\n  backup_hourly:\n    enabled: false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := maintenance.SetSchedulerTaskEnabled(configDir, "backup_hourly", true); err != nil {
		t.Fatalf("SetSchedulerTaskEnabled: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := yaml.Unmarshal(data, &document); err != nil {
		t.Fatalf("unmarshal updated drop-in: %v", err)
	}
	scheduler := document["scheduler"].(map[string]any)
	backup := scheduler["backup_hourly"].(map[string]any)
	if backup["enabled"] != true || scheduler["timezone"] != "UTC" {
		t.Fatalf("updated drop-in lost or misstated values: %#v", document)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("scheduler drop-in mode = %04o, want 0600", info.Mode().Perm())
	}
}

func TestSetSchedulerTaskEnabledRejectsUnsafeID(t *testing.T) {
	if err := maintenance.SetSchedulerTaskEnabled(t.TempDir(), "../server", false); err == nil {
		t.Fatal("unsafe scheduler task id was accepted")
	}
}

func TestSetSchedulerTaskEnabledPreservesInvalidConfig(t *testing.T) {
	configDir := t.TempDir()
	path := filepath.Join(configDir, "server.yml")
	original := []byte("server: disabled\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := maintenance.SetSchedulerTaskEnabled(configDir, "backup_hourly", true); err != nil {
		t.Fatalf("SetSchedulerTaskEnabled preserves an unrelated invalid server value: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := yaml.Unmarshal(got, &document); err != nil {
		t.Fatalf("unmarshal updated configuration: %v", err)
	}
	if document["server"] != "disabled" {
		t.Fatalf("unrelated invalid server value changed: %#v", document["server"])
	}
	scheduler, ok := document["scheduler"].(map[string]any)
	if !ok || scheduler["backup_hourly"] == nil {
		t.Fatalf("scheduler setting was not added to the base config: %#v", document["scheduler"])
	}
}

func TestPrintSchedulerTasksSortsAndShowsFailures(t *testing.T) {
	var output strings.Builder
	if err := maintenance.PrintSchedulerTasks(&output, []database.TaskState{
		{TaskID: "zeta", LastStatus: "pending"},
		{TaskID: "alpha", LastStatus: "failed", FailCount: 2},
	}); err != nil {
		t.Fatalf("print scheduler tasks: %v", err)
	}
	got := output.String()
	if strings.Index(got, "alpha") > strings.Index(got, "zeta") || !strings.Contains(got, "failed") || !strings.Contains(got, "2") {
		t.Fatalf("scheduler list is unsorted or omits failure state: %s", got)
	}
}
