package paths

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProjectTempRootUsesExplicitProjectOverride(t *testing.T) {
	projectRoot := filepath.Join(t.TempDir(), "project-temp")
	t.Setenv("PROJECT_TMP_DIR", projectRoot)
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "ignored"))

	got, err := ProjectTempRoot("apimgr", "cairnbin")
	if err != nil {
		t.Fatalf("ProjectTempRoot: %v", err)
	}
	if got != projectRoot {
		t.Fatalf("ProjectTempRoot() = %q, want %q", got, projectRoot)
	}
	info, err := os.Stat(got)
	if err != nil {
		t.Fatalf("stat project temp root: %v", err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("project temp root permissions = %04o, want 0700", info.Mode().Perm())
	}
}

func TestProjectTempRootFallsBackToHomeLocalTmp(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PROJECT_TMP_DIR", "")
	t.Setenv("TMPDIR", "")
	t.Setenv("HOME", home)

	got, err := ProjectTempRoot("apimgr", "cairnbin")
	if err != nil {
		t.Fatalf("ProjectTempRoot: %v", err)
	}
	want := filepath.Join(home, ".local", "tmp", "apimgr", "cairnbin")
	if got != want {
		t.Fatalf("ProjectTempRoot() = %q, want %q", got, want)
	}
}
