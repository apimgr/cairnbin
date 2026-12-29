package paths

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func TestToleratePrivateMode(t *testing.T) {
	chmodErr := errors.New("permission denied")
	t.Run("already private", func(t *testing.T) {
		if err := toleratePrivateMode("/config/secrets.yml", 0o600, chmodErr); err != nil {
			t.Fatalf("private mode error = %v, want tolerated warning", err)
		}
	})
	t.Run("accessible mode", func(t *testing.T) {
		err := toleratePrivateMode("/config/secrets.yml", 0o644, chmodErr)
		if err == nil || !strings.Contains(err.Error(), "/config/secrets.yml mode 0644") {
			t.Fatalf("accessible mode error = %v, want path and mode", err)
		}
	})
}

func TestPrivatePathWalkErrorIgnoresDisappearedEntry(t *testing.T) {
	path := "/data/cairnbin/tor/unverified-microdesc-consensus"
	if err := privatePathWalkError(path, &os.PathError{Op: "lstat", Path: path, Err: os.ErrNotExist}); err != nil {
		t.Fatalf("disappeared private-path entry returned an error: %v", err)
	}
}

func TestPrivatePathWalkErrorReportsOtherFailures(t *testing.T) {
	path := "/data/cairnbin/tor/secret"
	err := privatePathWalkError(path, &os.PathError{Op: "lstat", Path: path, Err: os.ErrPermission})
	if err == nil {
		t.Fatal("permission failure was ignored")
	}
}
