package banner

import (
	"io"
	"os"
	"strings"

	"github.com/apimgr/cairnbin/src/common/i18n"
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
	RunningAs       string
	Listening       []string
}

// WriteServerStartupBanner serializes one complete banner write with log output.
func WriteServerStartupBanner(writer io.Writer, info ServerBannerInfo) {
	Write(writer, serverBanner(info))
}

// PrintServerStartupBanner writes the startup banner to stdout.
func PrintServerStartupBanner(info ServerBannerInfo) {
	WriteServerStartupBanner(os.Stdout, info)
}

// RenderServerStartupBanner renders the server banner for the current console width.
func RenderServerStartupBanner(info ServerBannerInfo) string {
	return Render(serverBanner(info))
}

// RenderServerStartupBannerAtWidth renders the server banner at a known width.
func RenderServerStartupBannerAtWidth(info ServerBannerInfo, width int, plain bool) string {
	return RenderAtWidth(serverBanner(info), width, plain)
}

func serverBanner(info ServerBannerInfo) Banner {
	t := func(key string) string { return i18n.Translate(info.Lang, key) }
	modeIcon := "🔒"
	if !strings.HasPrefix(info.AppMode, "production") {
		modeIcon = "🔧"
	}
	lines := []Line{
		{Icon: "🚀", Plain: info.AppName + ": " + info.Version, Fancy: "🚀 " + info.AppName + ": 📦 " + info.Version},
		{Icon: modeIcon, Plain: t("cli.running_in_mode_label") + ": " + info.AppMode},
	}
	if info.RunningAs != "" {
		lines = append(lines, Line{Icon: "👤", Plain: t("cli.banner_running_as_label") + ": " + info.RunningAs})
	}
	for _, address := range info.Listening {
		lines = append(lines, Line{Icon: "📡", Plain: t("cli.banner_listening_label") + ": " + address})
	}
	for _, overlay := range []struct{ icon, url string }{{"🧅", info.OnionURL}, {"🔗", info.I2PURL}} {
		if overlay.url != "" {
			lines = append(lines, Line{Icon: overlay.icon, Plain: overlay.url})
		}
	}
	if info.SMTPAddress != "" {
		lines = append(lines, Line{Icon: "📧", Plain: t("cli.banner_smtp_label") + ": " + info.SMTPAddress})
	}
	for _, url := range info.URLs {
		if url != "" {
			lines = append(lines, Line{Icon: "🌐", Plain: url})
		}
	}
	if info.AdminToken != "" {
		lines = append(lines, Line{Icon: "🔑", Plain: t("cli.banner_admin_token_label") + ": " + info.AdminToken + " (" + t("cli.banner_shown_once") + ")"})
	}
	lines = append(lines, Line{Icon: "✅", Plain: t("cli.banner_started_label") + " " + info.StartupDatetime})
	micro := info.AppName
	microRemainder := ""
	if len(info.URLs) > 0 && info.URLs[0] != "" {
		microRemainder = info.URLs[0]
	}
	var microAfter []string
	if info.AdminToken != "" {
		microAfter = append(microAfter, info.AdminToken)
	}
	return Banner{Groups: [][]Line{lines}, Micro: micro, MicroRemainder: microRemainder, MicroAfter: microAfter}
}
