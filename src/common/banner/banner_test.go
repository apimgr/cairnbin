package banner

import (
	"bytes"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
)

func TestSharedBannerLayouts(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	banner := Banner{
		Groups: [][]Line{{
			{Icon: "🚀", Plain: "cairnbin-cli: 1.2.3", Fancy: "🚀 cairnbin-cli: 📦 1.2.3"},
			{Icon: "📡", Plain: "server: https://paste.example.com"},
		}},
		Micro: "cairnbin-cli https://paste.example.com",
	}
	tests := []struct {
		name  string
		width int
		plain bool
		want  []string
		avoid []string
	}{
		{name: "plain", width: 100, plain: true, want: []string{"cairnbin-cli: 1.2.3", "server: https://paste.example.com"}, avoid: []string{"🚀", "📡", "╭"}},
		{name: "small", width: 39, want: []string{"cairnbin-cli", "https://paste.example.com"}, avoid: []string{"🚀", "server:"}},
		{name: "medium", width: 59, want: []string{"cairnbin-cli: 1.2.3", "server: https://paste.example.com"}, avoid: []string{"🚀", "📡", "╭"}},
		{name: "large", width: 79, want: []string{"🚀 cairnbin-cli: 📦 1.2.3", "📡 server: https://paste.example.com"}, avoid: []string{"╭", "╰"}},
		{name: "xlarge", width: 120, want: []string{"╭", "🚀 cairnbin-cli", "📡 server:", "╰"}, avoid: []string{"├"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := RenderAtWidth(banner, test.width, test.plain)
			for _, want := range test.want {
				if !strings.Contains(got, want) {
					t.Errorf("banner missing %q: %q", want, got)
				}
			}
			for _, avoid := range test.avoid {
				if strings.Contains(got, avoid) {
					t.Errorf("banner unexpectedly contains %q: %q", avoid, got)
				}
			}
			for _, line := range strings.Split(strings.TrimSuffix(got, "\n"), "\n") {
				if width := lipgloss.Width(line); width > test.width {
					t.Errorf("line width %d exceeds %d: %q", width, test.width, line)
				}
			}
		})
	}
}

func TestSharedBannerWrapsLongMicroURL(t *testing.T) {
	got := RenderAtWidth(Banner{Micro: "cli https://long.example.test/path"}, 12, false)
	for _, line := range strings.Split(strings.TrimSuffix(got, "\n"), "\n") {
		if width := lipgloss.Width(line); width > 12 {
			t.Errorf("micro line width %d exceeds 12: %q", width, line)
		}
	}
}

func TestServerMicroLayoutKeepsNameBeforeWrappedURL(t *testing.T) {
	info := ServerBannerInfo{AppName: "Cairnbin", URLs: []string{"https://example.test/a-long-path"}, AdminToken: "adm_123"}
	got := RenderAtWidth(serverBanner(info), 20, false)
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	if lines[0] != "Cairnbin" {
		t.Fatalf("first micro line = %q, want app name", lines[0])
	}
	if !strings.HasPrefix(lines[1], "https://") {
		t.Fatalf("second micro line = %q, want URL", lines[1])
	}
	if lines[len(lines)-1] != info.AdminToken {
		t.Fatalf("last micro line = %q, want the bare token", lines[len(lines)-1])
	}
	for _, line := range lines {
		if width := lipgloss.Width(line); width > 20 {
			t.Errorf("micro line width %d exceeds 20: %q", width, line)
		}
	}
	wide := RenderAtWidth(serverBanner(info), 80, false)
	if strings.HasSuffix(wide, info.AdminToken+"\n") {
		t.Fatalf("wide layout repeats the token after its labeled line: %q", wide)
	}
}

func TestSharedBannerWriteUsesOneWrite(t *testing.T) {
	var writer singleWriteBuffer
	Write(&writer, Banner{Groups: [][]Line{{{Plain: "banner"}}}})
	if writer.writes != 1 {
		t.Fatalf("banner writes = %d, want one", writer.writes)
	}
}

func TestClientBannerContainsBinaryAndServer(t *testing.T) {
	got := RenderAtWidth(clientBanner(BannerConfig{
		AppName: "cairnbin-cli", Version: "1.2.3", PublicURL: "https://paste.example.com",
	}), 59, false)
	if !strings.Contains(got, "cairnbin-cli: 1.2.3") || !strings.Contains(got, "server: https://paste.example.com") {
		t.Fatalf("client banner is missing required lines: %q", got)
	}
}

func TestColorAndEmojiPolicies(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm")
	t.Setenv("CAIRNBIN_OUTPUT_COLOR_DISABLED", "")
	t.Setenv("CAIRNBIN_OUTPUT_COLOR_FORCE", "")
	t.Setenv("CAIRNBIN_OUTPUT_EMOJI", "")
	if !colorEnabledForTerminal(true) || !emojiEnabledForTerminal(true) {
		t.Fatal("color and emojis should be enabled on a capable TTY")
	}
	t.Setenv("NO_COLOR", "1")
	if colorEnabledForTerminal(true) || emojiEnabledForTerminal(true) {
		t.Fatal("NO_COLOR must disable color and emojis")
	}
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "dumb")
	if colorEnabledForTerminal(true) || emojiEnabledForTerminal(true) {
		t.Fatal("TERM=dumb must disable color and emojis by default")
	}
	t.Setenv("CAIRNBIN_OUTPUT_COLOR_FORCE", "1")
	if !colorEnabledForTerminal(true) || emojiEnabledForTerminal(true) {
		t.Fatal("explicit dumb-terminal color override must enable color only")
	}
	if colorEnabledForTerminal(false) {
		t.Fatal("color must remain disabled off a TTY")
	}
	forceOn := true
	if !colorEnabled(true, &forceOn) {
		t.Fatal("explicit color-on must enable color on a TTY")
	}
	forceOff := false
	if colorEnabled(true, &forceOff) {
		t.Fatal("explicit color-off must disable color on a TTY")
	}
	t.Setenv("NO_COLOR", "1")
	if colorEnabled(true, &forceOn) {
		t.Fatal("NO_COLOR must override explicit color-on")
	}
}

type singleWriteBuffer struct {
	bytes.Buffer
	writes int
}

func (writer *singleWriteBuffer) Write(value []byte) (int, error) {
	writer.writes++
	return writer.Buffer.Write(value)
}
