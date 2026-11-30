package tui

import (
	"os"
	"strings"

	"golang.org/x/term"
)

// DisplayEnv contains the terminal facts used to choose Unicode symbols.
type DisplayEnv struct {
	UnicodeEnabled bool
	StdoutIsTTY    bool
	Term           string
	Locale         string
	OutputCodePage uint32
}

func currentDisplayEnv(enabled bool) DisplayEnv {
	locale := ""
	for _, name := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if value := strings.TrimSpace(os.Getenv(name)); value != "" {
			locale = value
			break
		}
	}
	env := DisplayEnv{
		UnicodeEnabled: enabled,
		StdoutIsTTY:    term.IsTerminal(int(os.Stdout.Fd())),
		Term:           os.Getenv("TERM"),
		Locale:         locale,
	}
	env.OutputCodePage = outputCodePage()
	return env
}

// SupportsUnicode reports whether the configured terminal can safely display
// the Unicode symbol catalog. Color settings do not affect this decision.
func (env DisplayEnv) SupportsUnicode() bool {
	if !env.UnicodeEnabled || !env.StdoutIsTTY || strings.EqualFold(strings.TrimSpace(env.Term), "dumb") {
		return false
	}
	if runtimeIsWindows() {
		return env.OutputCodePage == 65001
	}
	locale := strings.ToUpper(env.Locale)
	return strings.Contains(locale, "UTF-8") || strings.Contains(locale, "UTF8")
}
