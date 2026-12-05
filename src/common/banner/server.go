package banner

import (
	"io"
	"os"
	"strings"

	"github.com/apimgr/cairnbin/src/common/i18n"
	"github.com/apimgr/cairnbin/src/logging"
	"github.com/charmbracelet/lipgloss"
	"golang.org/x/term"
)

// ServerBannerInfo contains the resolved values shown by the server startup banner.
type ServerBannerInfo struct {
	AppName         string
	Version         string
	AppMode         string
	StartupDatetime string
	URLs            []string
	OnionURL        string
	I2PURL          string
	SMTPAddress     string
	AdminToken      string
	Lang            string
}

type bannerLine struct {
	plain string
	fancy string
}

// WriteServerStartupBanner serializes one complete banner write with log output.
func WriteServerStartupBanner(w io.Writer, info ServerBannerInfo) {
	unlock := logging.LockStandardLogOutput()
	defer unlock()
	_, _ = w.Write([]byte(RenderServerStartupBanner(info)))
}

// PrintServerStartupBanner writes the startup banner to stdout.
func PrintServerStartupBanner(info ServerBannerInfo) {
	WriteServerStartupBanner(os.Stdout, info)
}

type ServerBannerLayout struct {
	Width int
	Plain bool
}

func stdoutLayout() ServerBannerLayout {
	fd := int(os.Stdout.Fd())
	width, _, err := term.GetSize(fd)
	emoji := strings.ToLower(strings.TrimSpace(os.Getenv("CAIRNBIN_OUTPUT_EMOJI")))
	plain := err != nil || !term.IsTerminal(fd) || os.Getenv("NO_COLOR") != "" || strings.EqualFold(strings.TrimSpace(os.Getenv("TERM")), "dumb") || emoji == "false" || emoji == "no" || emoji == "0" || emoji == "off"
	if width < 1 {
		width = 80
	}
	return ServerBannerLayout{Width: width, Plain: plain}
}

// RenderServerStartupBanner builds the banner and optional first-start token line as one string.
func RenderServerStartupBanner(info ServerBannerInfo) string {
	return renderServerStartupBanner(info, stdoutLayout())
}

func RenderServerStartupBannerAtWidth(info ServerBannerInfo, width int, plain bool) string {
	return renderServerStartupBanner(info, ServerBannerLayout{Width: width, Plain: plain})
}

func renderServerStartupBanner(info ServerBannerInfo, target ServerBannerLayout) string {
	groups := bannerGroups(info)
	var out strings.Builder
	switch {
	case target.Plain:
		writeGroups(&out, groups, false, target.Width)
	case target.Width < 40:
		firstURL := ""
		if len(info.URLs) > 0 {
			firstURL = info.URLs[0]
		}
		line := strings.TrimSpace(info.AppName + " " + firstURL)
		out.WriteString(line + "\n")
	case target.Width < 60:
		writeGroups(&out, groups, false, target.Width)
	case target.Width < 80:
		writeGroups(&out, groups, true, target.Width)
	default:
		if box := renderBox(groups, target.Width); box != "" {
			out.WriteString(box)
		} else {
			writeGroups(&out, groups, true, target.Width)
		}
	}
	if info.AdminToken != "" {
		out.WriteString(i18n.Translate(info.Lang, "cli.banner_admin_token_label") + ": " + info.AdminToken + "\n")
	}
	return out.String()
}

func bannerGroups(info ServerBannerInfo) [][]bannerLine {
	t := func(key string) string { return i18n.Translate(info.Lang, key) }
	modeIcon := "🔒"
	if !strings.HasPrefix(info.AppMode, "production") {
		modeIcon = "🔧"
	}
	groups := [][]bannerLine{{
		{plain: info.AppName + " · " + info.Version, fancy: "🚀 " + info.AppName + " · 📦 " + info.Version},
	}, {
		{plain: t("cli.running_in_mode_label") + ": " + info.AppMode, fancy: modeIcon + " " + t("cli.running_in_mode_label") + ": " + info.AppMode},
	}}
	var overlays []bannerLine
	for _, row := range []struct{ icon, key, value string }{
		{"🧅", "cli.banner_onion_label", info.OnionURL},
		{"🔗", "cli.banner_i2p_label", info.I2PURL},
		{"📧", "cli.banner_smtp_label", info.SMTPAddress},
	} {
		if row.value != "" {
			overlays = append(overlays, bannerLine{plain: t(row.key) + ": " + row.value, fancy: row.icon + " " + t(row.key) + ": " + row.value})
		}
	}
	if len(overlays) > 0 {
		groups = append(groups, overlays)
	}
	var listening []bannerLine
	for _, url := range info.URLs {
		if url != "" {
			listening = append(listening, bannerLine{plain: t("cli.banner_listening_label") + " " + url, fancy: "📡 " + t("cli.banner_listening_label") + " " + url})
		}
	}
	listening = append(listening, bannerLine{
		plain: t("cli.banner_started_label") + " " + info.StartupDatetime,
		fancy: "✅ " + t("cli.banner_started_label") + " " + info.StartupDatetime,
	})
	return append(groups, listening)
}

func writeGroups(out *strings.Builder, groups [][]bannerLine, fancy bool, width int) {
	for _, group := range groups {
		for _, line := range group {
			text := line.plain
			if fancy {
				text = line.fancy
			}
			for _, wrapped := range wrapLine(text, width) {
				out.WriteString(wrapped + "\n")
			}
		}
	}
}

func renderBox(groups [][]bannerLine, width int) string {
	inner := 0
	for _, group := range groups {
		for _, line := range group {
			inner = max(inner, lipgloss.Width(line.fancy))
		}
	}
	if inner+6 > width {
		return ""
	}
	bar := strings.Repeat("─", inner+4)
	var out strings.Builder
	out.WriteString("╭" + bar + "╮\n")
	for groupIndex, group := range groups {
		for _, line := range group {
			padding := inner - lipgloss.Width(line.fancy)
			out.WriteString("│  " + line.fancy + strings.Repeat(" ", padding) + "  │\n")
		}
		if groupIndex < len(groups)-1 {
			out.WriteString("├" + bar + "┤\n")
		}
	}
	out.WriteString("╰" + bar + "╯\n")
	return out.String()
}

func wrapLine(line string, width int) []string {
	if width < 1 || lipgloss.Width(line) <= width {
		return []string{line}
	}
	var lines []string
	var current strings.Builder
	for _, r := range line {
		candidate := current.String() + string(r)
		if current.Len() > 0 && lipgloss.Width(candidate) > width {
			lines = append(lines, current.String())
			current.Reset()
		}
		current.WriteRune(r)
	}
	if current.Len() > 0 {
		lines = append(lines, current.String())
	}
	return lines
}
