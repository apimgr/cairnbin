package main

import (
	"os"
	"testing"
)

func TestConfigureColorEnvironmentAllowsExplicitColorOnDumbTerminal(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	configureColorEnvironment("yes", "dumb", true)
	if _, exists := os.LookupEnv("NO_COLOR"); exists {
		t.Fatal("--color=yes did not clear NO_COLOR for TERM=dumb")
	}
}

func TestConfigureColorEnvironmentDoesNotLetConfigOverrideDumbTerminal(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	configureColorEnvironment("yes", "dumb", false)
	if os.Getenv("NO_COLOR") != "1" {
		t.Fatal("config color override enabled colors for TERM=dumb")
	}
}

func TestConfigureColorEnvironmentKeepsDumbTerminalPlainByDefault(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	configureColorEnvironment("auto", "dumb")
	if got := os.Getenv("NO_COLOR"); got != "1" {
		t.Fatalf("NO_COLOR = %q, want 1", got)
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
