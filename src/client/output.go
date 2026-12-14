package main

import (
	"fmt"
	"io"
	"os"

	"github.com/apimgr/cairnbin/src/common/banner"
	"github.com/apimgr/cairnbin/src/common/theme"
)

var cliOutputPalette = theme.TerminalPaletteDark

func setCLIOutputTheme(themeMode string) {
	cliOutputPalette = theme.GetTerminalPalette(themeMode)
}

func formatCLIOutput(message, ansiColor string, colorEnabled bool) string {
	if !colorEnabled {
		return message
	}
	return fmt.Sprintf("\x1b[38;5;%sm%s\x1b[0m", ansiColor, message)
}

func printCLISuccess(message string) {
	writeCLIOutput(os.Stdout, formatCLIOutput(message, cliOutputPalette.Success, banner.ColorEnabled(nil)))
}

func printCLIError(message string) {
	writeCLIError(os.Stderr, message, cliOutputPalette.Error, banner.ColorEnabled(nil))
}

func writeCLIOutput(writer io.Writer, message string) {
	_, _ = fmt.Fprintln(writer, message)
}

func writeCLIError(writer io.Writer, message, ansiColor string, colorEnabled bool) {
	writeCLIOutput(writer, formatCLIOutput(message, ansiColor, colorEnabled))
}
