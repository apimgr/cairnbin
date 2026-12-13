package main

import (
	"os"
	"testing"
)

func TestConfigureColorEnvironmentDoesNotOverrideNoColor(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	configureColorEnvironment("yes", "dumb", true)
	if os.Getenv("NO_COLOR") != "1" {
		t.Fatal("--color=yes overrode NO_COLOR")
	}
	if os.Getenv("CAIRNBIN_OUTPUT_COLOR_FORCE") != "" {
		t.Fatal("--color=yes enabled ANSI color while NO_COLOR was set")
	}
}

func TestConfigureColorEnvironmentDoesNotLetConfigOverrideDumbTerminal(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	configureColorEnvironment("yes", "dumb", false)
	if os.Getenv("NO_COLOR") != "" || os.Getenv("CAIRNBIN_OUTPUT_COLOR_FORCE") != "" {
		t.Fatal("config color override enabled ANSI color for TERM=dumb")
	}
}

func TestConfigureColorEnvironmentKeepsDumbTerminalPlainByDefault(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	configureColorEnvironment("auto", "dumb")
	if got := os.Getenv("NO_COLOR"); got != "" {
		t.Fatalf("NO_COLOR = %q, want unchanged", got)
	}
	if os.Getenv("CAIRNBIN_OUTPUT_COLOR_FORCE") != "" {
		t.Fatal("auto enabled ANSI color for TERM=dumb")
	}
}

func TestConfigureColorEnvironmentAllowsExplicitOnForDumbTerminal(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	configureColorEnvironment("on", "dumb", true)
	if os.Getenv("CAIRNBIN_OUTPUT_COLOR_FORCE") != "1" {
		t.Fatal("explicit --color=on did not enable the dumb-terminal color override")
	}
}

func TestConfigureEmojiEnvironmentOverridesNoColorExceptDumb(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	configureEmojiEnvironment("true", "xterm")
	if got := os.Getenv("CAIRNBIN_OUTPUT_EMOJI"); got != "true" {
		t.Fatalf("emoji override = %q, want true", got)
	}
	configureEmojiEnvironment("true", "dumb")
	if got := os.Getenv("CAIRNBIN_OUTPUT_EMOJI"); got != "false" {
		t.Fatalf("TERM=dumb emoji override = %q, want false", got)
	}
}
