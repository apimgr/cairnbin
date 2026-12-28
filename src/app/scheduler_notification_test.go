package app

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestSchedulerFailureEmailGate(t *testing.T) {
	var gate schedulerFailureEmailGate
	first := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

	if gate.begin("GeoIP Database Refresh", true, first) {
		t.Fatal("retrying failure reserved an email")
	}
	if !gate.begin("GeoIP Database Refresh", false, first) {
		t.Fatal("final failure did not reserve its first email")
	}
	if gate.begin("GeoIP Database Refresh", false, first.Add(23*time.Hour)) {
		t.Fatal("repeated failure reserved an email inside 24 hours")
	}
	if !gate.begin("Blocklist Refresh", false, first.Add(time.Hour)) {
		t.Fatal("separate task failure was suppressed")
	}
	gate.reset("GeoIP Database Refresh")
	if !gate.begin("GeoIP Database Refresh", false, first.Add(2*time.Hour)) {
		t.Fatal("successful task did not reset failure email suppression")
	}
}

func TestSchedulerFailureEmailGateReleasesFailedDelivery(t *testing.T) {
	var gate schedulerFailureEmailGate
	at := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	if !gate.begin("Update Checker", false, at) {
		t.Fatal("first failure did not reserve an email")
	}
	gate.release("Update Checker", at)
	if !gate.begin("Update Checker", false, at.Add(time.Second)) {
		t.Fatal("failed delivery incorrectly suppressed the next email")
	}
}

func TestBackupTestArchivePaths(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{
		"cairnbin_backup_2026-12-26.tar.gz",
		"cairnbin_backup_2026-12-27.tar.gz.enc",
		"cairnbin-daily.tar.gz.enc",
		"cairnbin-hourly.tar.gz",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("archive"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := backupTestArchivePaths(dir, "cairnbin", "")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		filepath.Join(dir, "cairnbin_backup_2026-12-27.tar.gz.enc"),
		filepath.Join(dir, "cairnbin-daily.tar.gz.enc"),
		filepath.Join(dir, "cairnbin-hourly.tar.gz"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("default backup test set = %v, want %v", got, want)
	}
	got, err = backupTestArchivePaths(dir, "cairnbin", "cairnbin-hourly.tar.gz")
	if err != nil || !reflect.DeepEqual(got, []string{filepath.Join(dir, "cairnbin-hourly.tar.gz")}) {
		t.Fatalf("named backup test set = %v, err=%v", got, err)
	}
}
