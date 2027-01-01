//go:build !linux && !windows && !darwin

package main

import "time"

// runGUI is unreachable on platforms without a GUI backend because
// guiAvailable is compiled to a constant false there.
func runGUI(server, lang string, cfg cliConfig, token string, timeout time.Duration, retries int, retryDelay time.Duration) {
}
