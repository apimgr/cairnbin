package tui

import "testing"

func TestDisplayEnvSupportsUnicodeGates(t *testing.T) {
	valid := DisplayEnv{UnicodeEnabled: true, StdoutIsTTY: true, Term: "xterm-256color", Locale: "en_US.UTF-8", OutputCodePage: 65001}
	if !valid.SupportsUnicode() {
		t.Fatal("valid UTF-8 terminal should enable Unicode")
	}
	cases := []DisplayEnv{
		{StdoutIsTTY: true, Term: "xterm-256color", Locale: "en_US.UTF-8", OutputCodePage: 65001},
		{UnicodeEnabled: true, Term: "xterm-256color", Locale: "en_US.UTF-8", OutputCodePage: 65001},
		{UnicodeEnabled: true, StdoutIsTTY: true, Term: "dumb", Locale: "en_US.UTF-8", OutputCodePage: 65001},
	}
	for _, env := range cases {
		if env.SupportsUnicode() {
			t.Errorf("terminal environment %#v should select ASCII", env)
		}
	}
	if runtimeIsWindows() {
		valid.OutputCodePage = 437
	} else {
		valid.Locale = "en_US.ISO-8859-1"
	}
	if valid.SupportsUnicode() {
		t.Error("unknown or non-UTF-8 encoding should select ASCII")
	}
}
