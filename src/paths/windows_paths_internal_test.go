package paths

import (
	"path/filepath"
	"testing"
)

func TestGetConfigDir_WindowsAdministratorPath(t *testing.T) {
	previousOS := detectedOS
	previousRootCheck := rootCheck
	previousContainerCheck := containerCheck
	detectedOS = "windows"
	rootCheck = func() bool { return true }
	containerCheck = func() bool { return false }
	t.Cleanup(func() {
		detectedOS = previousOS
		rootCheck = previousRootCheck
		containerCheck = previousContainerCheck
	})
	t.Setenv("ProgramData", `C:\ProgramData`)

	if got, want := GetConfigDir("cairnbin"), filepath.Join(`C:\ProgramData`, "apimgr", "cairnbin", "config"); got != want {
		t.Errorf("Windows administrator config dir = %q, want %q", got, want)
	}
}
