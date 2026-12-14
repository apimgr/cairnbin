package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestFormatCLIOutput(t *testing.T) {
	tests := []struct {
		name     string
		color    string
		enabled  bool
		want     string
		wantANSI bool
	}{
		{name: "colored success", color: "10", enabled: true, want: "\x1b[38;5;10mPaste created\x1b[0m", wantANSI: true},
		{name: "plain output", color: "10", enabled: false, want: "Paste created"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := formatCLIOutput("Paste created", test.color, test.enabled)
			if got != test.want {
				t.Fatalf("formatCLIOutput() = %q, want %q", got, test.want)
			}
			if strings.Contains(got, "\x1b[") != test.wantANSI {
				t.Errorf("ANSI presence = %t, want %t", strings.Contains(got, "\x1b["), test.wantANSI)
			}
		})
	}
}

func TestWriteCLIOutputAndErrorStreams(t *testing.T) {
	var stdout bytes.Buffer
	writeCLIOutput(&stdout, formatCLIOutput("Paste created", "10", true))
	if got, want := stdout.String(), "\x1b[38;5;10mPaste created\x1b[0m\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}

	var stderr bytes.Buffer
	writeCLIError(&stderr, "Error: request failed", "9", false)
	if got, want := stderr.String(), "Error: request failed\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}

	stderr.Reset()
	writeCLIError(&stderr, "Error: request failed", "9", true)
	if got, want := stderr.String(), "\x1b[38;5;9mError: request failed\x1b[0m\n"; got != want {
		t.Errorf("colored stderr = %q, want %q", got, want)
	}
}
