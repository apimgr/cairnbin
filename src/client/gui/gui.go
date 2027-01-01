//go:build windows || darwin

package gui

import (
	_ "github.com/gogpu/gg/gpu"

	"github.com/gogpu/gogpu"
	"github.com/gogpu/ui/app"
	"github.com/gogpu/ui/desktop"

	"github.com/apimgr/cairnbin/src/common/display"
)

// IsGUIAvailable reports whether a display is present and this is not a
// remote (SSH/Mosh) session. It defers to the shared display package's
// DisplayModeGUI auto-detection (which also honors TERM=dumb) rather than
// re-implementing the checks inline.
func IsGUIAvailable() bool {
	return display.DetectDisplayEnv().IsAutoDetectDisplayModeGUI()
}

// LaunchGUI opens the gogpu/ui window through gogpu/gogpu on Windows and macOS.
func LaunchGUI(config *Config) error {
	setUILang(config.Lang)
	SetAPIVersion(config.APIVersion)

	gogpuApp := gogpu.NewApp(gogpu.DefaultConfig().
		WithTitle("cairnbin CLI").
		WithSize(800, 600))

	uiApp := app.New(
		app.WithWindowProvider(gogpuApp),
		app.WithPlatformProvider(gogpuApp),
		app.WithEventSource(gogpuApp.EventSource()),
		app.WithTheme(newTheme(config.Theme)),
	)

	st := &guiState{app: uiApp, config: config, close: gogpuApp.Close, saveConfig: true}
	if config.Server == "" {
		st.showSetup()
	} else {
		st.showList()
	}

	return desktop.Run(gogpuApp, uiApp)
}
