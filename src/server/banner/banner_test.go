package banner

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
)

func TestServerBannerLayouts(t *testing.T) {
	info := ServerBannerInfo{
		AppName:         "cairnbin",
		Version:         "1.2.3",
		AppMode:         "development [debugging]",
		StartupDatetime: "December 04, 2026 at 18:19:15 EST",
		URLs:            []string{"https://pste.us"},
		OnionURL:        "http://example.onion",
		I2PURL:          "http://example.b32.i2p",
		SMTPAddress:     "127.0.0.1:2525",
		AdminToken:      "adm_12345678901234567890123456789012",
	}
	tests := []struct {
		name  string
		width int
		plain bool
		want  []string
		avoid []string
	}{
		{name: "plain", width: 80, plain: true, want: []string{"cairnbin · 1.2.3", "Running in mode: development [debugging]", "Tor: http://example.onion", "I2P: http://example.b32.i2p", "SMTP: 127.0.0.1:2525", "Listening on https://pste.us", "Server started on December 04, 2026 at 18:19:15 EST", "Admin token (shown once): " + info.AdminToken}, avoid: []string{"🚀", "🔒", "📡", "╭", "╰"}},
		{name: "medium", width: 59, want: []string{"cairnbin · 1.2.3", "Running in mode:", "Tor:", "I2P:", "SMTP:", "Listening on", "Server started on"}, avoid: []string{"🚀", "📡", "╭"}},
		{name: "large", width: 79, want: []string{"🚀 cairnbin · 📦 1.2.3", "🔧 Running in mode:", "🧅 Tor:", "🔗 I2P:", "📧 SMTP:", "📡 Listening on", "✅ Server started on"}, avoid: []string{"╭", "╰"}},
		{name: "boxed", width: 120, want: []string{"╭", "🚀 cairnbin · 📦 1.2.3", "🔧", "🧅 Tor:", "🔗 I2P:", "📧 SMTP:", "📡 Listening on", "✅ Server started on", "╰"}},
		{name: "small", width: 39, want: []string{"cairnbin https://pste.us"}, avoid: []string{"Running in mode", "Tor:", "I2P:", "SMTP:"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := renderServerStartupBanner(info, layout{width: test.width, plain: test.plain})
			last := -1
			for _, text := range test.want {
				index := strings.Index(got, text)
				if index < 0 {
					t.Errorf("banner does not contain %q: %q", text, got)
					continue
				}
				if index < last {
					t.Errorf("banner line %q is out of order: %q", text, got)
				}
				last = index
			}
			for _, text := range test.avoid {
				if strings.Contains(got, text) {
					t.Errorf("banner unexpectedly contains %q: %q", text, got)
				}
			}
			if test.name != "small" {
				lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
				for _, line := range lines[:len(lines)-1] {
					if width := lipgloss.Width(line); width > test.width {
						t.Errorf("banner line width %d exceeds %d: %q", width, test.width, line)
					}
				}
			}
			if !strings.HasSuffix(got, "Admin token (shown once): "+info.AdminToken+"\n") {
				t.Errorf("admin token line is not immediately after the banner: %q", got)
			}
		})
	}
}

func TestServerBannerIsOneWrite(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	var output singleWriteBuffer
	WriteServerStartupBanner(&output, ServerBannerInfo{
		AppName: "cairnbin", Version: "test", AppMode: "production",
		StartupDatetime: "December 04, 2026 at 18:19:15 EST",
	})
	if output.writes != 1 {
		t.Fatalf("banner writes = %d, want one", output.writes)
	}
}

type singleWriteBuffer struct {
	bytes.Buffer
	writes int
}

func (w *singleWriteBuffer) Write(value []byte) (int, error) {
	w.writes++
	return w.Buffer.Write(value)
}

func TestServerBannerWithoutOptionalValues(t *testing.T) {
	got := renderServerStartupBanner(ServerBannerInfo{
		AppName: "cairnbin", Version: "test", AppMode: "production",
		StartupDatetime: time.Date(2026, 12, 4, 18, 19, 15, 0, time.UTC).Format(time.RFC3339),
	}, layout{width: 80, plain: true})
	for _, text := range []string{"Tor:", "I2P:", "SMTP:"} {
		if strings.Contains(got, text) {
			t.Errorf("banner contains absent optional field %q: %q", text, got)
		}
	}
}
