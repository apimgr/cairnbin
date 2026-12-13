package paths

import (
	"errors"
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
