package app

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrintMergedConfigShowsDatabaseDirEnvironmentGroup(t *testing.T) {
	databaseDir := filepath.Join(t.TempDir(), "sqlite")
	t.Setenv("DATABASE_DIR", databaseDir)
	var output bytes.Buffer
	if err := printMergedConfig(&output, filepath.Join(t.TempDir(), "server.yml")); err != nil {
		t.Fatalf("print merged config: %v", err)
	}
	want := "environment.DATABASE_DIR: " + databaseDir + " (source: environment)"
	if !strings.Contains(output.String(), want) {
		t.Fatalf("config output does not contain %q", want)
	}
}
