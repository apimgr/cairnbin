package banner

import (
	"io"
	"os"
	"strings"

	"github.com/apimgr/cairnbin/src/logging"
	"github.com/charmbracelet/lipgloss"
	"golang.org/x/term"
)

// Line is one banner line in plain and decorated forms.
type Line struct {
	Icon  string
	Plain string
	Fancy string
}

func (line Line) fancy() string {
	if line.Fancy != "" {
		return line.Fancy
	}
	if line.Icon != "" {
		return line.Icon + " " + line.Plain
	}
	return line.Plain
}

// Banner describes the grouped lines and narrow-terminal form for any binary.
type Banner struct {
	Groups         [][]Line
	Micro          string
	MicroRemainder string
	MicroAfter     []string
}

// Write renders and writes the complete banner once while holding the log-output lock.
func Write(writer io.Writer, banner Banner) {
	unlock := logging.LockStandardLogOutput()
	defer unlock()
	_, _ = writer.Write([]byte(Render(banner)))
}

// Render writes one banner string using the current stdout terminal width.
func Render(banner Banner) string {
	fd := int(os.Stdout.Fd())
	width, _, err := term.GetSize(fd)
	if width < 1 {
		width = 80
	}
	return renderAtWidthForTerminal(banner, width, err != nil)
}

// RenderAtWidthForTerminal applies the current stdout policy at a supplied width.
func RenderAtWidthForTerminal(banner Banner, width int) string {
	return renderAtWidthForTerminal(banner, width, false)
}

func renderAtWidthForTerminal(banner Banner, width int, sizeUnavailable bool) string {
	fd := int(os.Stdout.Fd())
	plain := sizeUnavailable || !term.IsTerminal(fd) || os.Getenv("NO_COLOR") != "" || strings.EqualFold(strings.TrimSpace(os.Getenv("TERM")), "dumb") || !emojiEnabled()
	return RenderAtWidth(banner, width, plain)
}

// RenderAtWidth renders a banner at a known width, primarily for tests and TUI views.
func RenderAtWidth(banner Banner, width int, plain bool) string {
	if width < 1 {
		width = 80
	}
	var out strings.Builder
	writeLines := func(fancy bool) {
		for _, group := range banner.Groups {
			for _, line := range group {
				value := line.Plain
				if fancy {
					value = line.fancy()
				}
				for _, wrapped := range wrapBannerText(value, width) {
					out.WriteString(wrapped + "\n")
				}
			}
		}
	}
	switch {
	case plain:
		writeLines(false)
	case width < 40:
		micro := []string{banner.Micro}
		if banner.MicroRemainder != "" {
			if lipgloss.Width(banner.Micro+" "+banner.MicroRemainder) <= width {
				micro[0] += " " + banner.MicroRemainder
			} else {
				micro = append(micro, banner.MicroRemainder)
			}
		}
		for _, line := range micro {
			for _, wrapped := range wrapBannerText(line, width) {
				out.WriteString(wrapped + "\n")
			}
		}
		for _, line := range banner.MicroAfter {
			for _, wrapped := range wrapBannerText(line, width) {
				out.WriteString(wrapped + "\n")
			}
		}
	case width < 60:
		writeLines(false)
	case width < 80:
		writeLines(true)
	default:
		if box, ok := renderGenericBox(banner.Groups, width); ok {
			if colorEnabledForTerminal(term.IsTerminal(int(os.Stdout.Fd()))) {
				box = lipgloss.NewStyle().Foreground(lipgloss.Color("39")).Render(box)
			}
			out.WriteString(box)
		} else {
			writeLines(true)
		}
	}
	output := out.String()
	if plain && colorEnabledForTerminal(term.IsTerminal(int(os.Stdout.Fd()))) {
		return lipgloss.NewStyle().Foreground(lipgloss.Color("39")).Render(output)
	}
	return output
}

func renderGenericBox(groups [][]Line, width int) (string, bool) {
	inner := 0
	for _, group := range groups {
		for _, line := range group {
			inner = max(inner, lipgloss.Width(line.fancy()))
		}
	}
	if inner+6 > width {
		return "", false
	}
	bar := strings.Repeat("─", inner+4)
	var out strings.Builder
	out.WriteString("╭" + bar + "╮\n")
	for groupIndex, group := range groups {
		if groupIndex > 0 {
			out.WriteString("├" + bar + "┤\n")
		}
		for _, line := range group {
			fancy := line.fancy()
			out.WriteString("│  " + fancy + strings.Repeat(" ", inner-lipgloss.Width(fancy)) + "  │\n")
		}
	}
	out.WriteString("╰" + bar + "╯\n")
	return out.String(), true
}
