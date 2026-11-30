package main

import (
	"os"
	"testing"
)

func TestConfigureColorEnvironmentAllowsExplicitColorOnDumbTerminal(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	configureColorEnvironment("yes", "dumb")
	if _, exists := os.LookupEnv("NO_COLOR"); exists {
		t.Fatal("--color=yes did not clear NO_COLOR for TERM=dumb")
	}
}

func TestConfigureColorEnvironmentKeepsDumbTerminalPlainByDefault(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	configureColorEnvironment("auto", "dumb")
	if got := os.Getenv("NO_COLOR"); got != "1" {
		t.Fatalf("NO_COLOR = %q, want 1", got)
	}
}
