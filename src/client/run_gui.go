//go:build gui && !freebsd && !netbsd && !openbsd

package main

import (
	"fmt"
	"os"
	"time"

	"github.com/apimgr/cairnbin/src/client/gui"
	"github.com/apimgr/cairnbin/src/client/paths"
	"github.com/apimgr/cairnbin/src/client/setup"
	"github.com/apimgr/cairnbin/src/common/banner"
)

// runGUI launches the native GUI window. When no server is configured, the
// GUI's setup screen collects it — the same contract as runTUI's wizard, so
// the two modes behave identically on a fresh install.
func runGUI(server, lang string, cfg cliConfig, token string, timeout time.Duration, retries int, retryDelay time.Duration) {
	banner.WriteStartupBanner(checkedStdoutWriter{os.Stdout}, banner.BannerConfig{
		AppName: binName(), Version: Version, PublicURL: server, Lang: lang,
	})
	gui.SetRequestPolicy(timeout, retries, retryDelay)
	guiCfg := gui.Config{
		Server:     server,
		APIVersion: cfg.Server.APIVersion,
		Token:  token,
		Lang:   lang,
		TestSetup: func(serverURL, apiToken string) (setup.ServerInfo, error) {
			info, err := setup.TestConnection(serverURL, apiToken, cfg.Server.APIVersion, fmt.Sprintf("%s-cli/%s", projectName, Version))
			if err != nil {
				return info, err
			}
			if err := verifyServerAutodiscover(serverURL, projectName, 5*time.Second); err != nil {
				return setup.ServerInfo{}, err
			}
			return info, nil
		},
		SaveSetup:    saveCLISetup,
		SetAutostart: gui.SetAutostart,
		CfgPath:      paths.Resolved(),
		Theme:        cfg.TUI.Theme,
	}
	if err := gui.LaunchGUI(&guiCfg); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %s\n", binName(), tf("op_tui", "error", err))
		os.Exit(exitGeneral)
	}
}
