package banner

import (
	"io"
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"golang.org/x/term"
)

// BannerConfig contains the CLI client's startup banner values.
type BannerConfig struct {
	AppName   string
	Version   string
	AppMode   string
	Debug     bool
	URLs      []string
	Lang      string
	PublicURL string
	ListenURL string
	TorURL    string
	StartedAt time.Time
}

// PrintStartupBanner prints the CLI client's startup banner through the shared renderer.
func PrintStartupBanner(config BannerConfig) {
	WriteStartupBanner(os.Stdout, config)
}

// WriteStartupBanner renders the CLI banner and writes it once under the log-output lock.
func WriteStartupBanner(writer io.Writer, config BannerConfig) {
	Write(writer, clientBanner(config))
}

// ColorEnabled reports whether ANSI color is allowed for client output.
func ColorEnabled(forceColor *bool) bool {
	return colorEnabled(term.IsTerminal(int(os.Stdout.Fd())), forceColor)
}

func clientBanner(config BannerConfig) Banner {
	binaryName := strings.TrimSpace(config.AppName)
	if binaryName == "" {
		binaryName = "cairnbin-cli"
	}
	version := strings.TrimSpace(config.Version)
	serverURL := strings.TrimSpace(config.PublicURL)
	if serverURL == "" {
		serverURL = strings.TrimSpace(config.ListenURL)
	}
	if serverURL == "" && len(config.URLs) > 0 {
		serverURL = strings.TrimSpace(config.URLs[0])
	}
	lines := []Line{{Icon: "🚀", Plain: binaryName + ": " + version, Fancy: "🚀 " + binaryName + ": 📦 " + version}}
	if serverURL != "" {
		lines = append(lines, Line{Icon: "📡", Plain: "server: " + serverURL})
	}
	return Banner{Groups: [][]Line{lines}, Micro: strings.TrimSpace(binaryName + " " + serverURL)}
}

func colorEnabledForTerminal(isTerminal bool) bool {
	return colorEnabled(isTerminal, nil)
}

func colorEnabled(isTerminal bool, forceColor *bool) bool {
	if !isTerminal || os.Getenv("NO_COLOR") != "" {
		return false
	}
	if forceColor != nil {
		return *forceColor
	}
	if os.Getenv("CAIRNBIN_OUTPUT_COLOR_DISABLED") == "1" {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("TERM")), "dumb") {
		return os.Getenv("CAIRNBIN_OUTPUT_COLOR_FORCE") == "1"
	}
	return true
}

func emojiEnabled() bool {
	return emojiEnabledForTerminal(term.IsTerminal(int(os.Stdout.Fd())))
}

func emojiEnabledForTerminal(isTerminal bool) bool {
	if !isTerminal || os.Getenv("NO_COLOR") != "" || strings.EqualFold(strings.TrimSpace(os.Getenv("TERM")), "dumb") {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("CAIRNBIN_OUTPUT_EMOJI"))) {
	case "true", "yes", "1", "on":
		return true
	case "false", "no", "0", "off":
		return false
	default:
		return true
	}
}

func wrapBannerText(text string, width int) []string {
	if width < 1 || lipgloss.Width(text) <= width {
		return []string{text}
	}
	var lines []string
	var line strings.Builder
	for _, char := range text {
		candidate := line.String() + string(char)
		if line.Len() > 0 && lipgloss.Width(candidate) > width {
			lines = append(lines, line.String())
			line.Reset()
		}
		line.WriteRune(char)
	}
	if line.Len() > 0 {
		lines = append(lines, line.String())
	}
	return lines
}
