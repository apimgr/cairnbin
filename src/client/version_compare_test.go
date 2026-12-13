package main

import "testing"

func TestCLIVersionOutdated(t *testing.T) {
	tests := []struct {
		name      string
		current   string
		published string
		want      bool
	}{
		{name: "older stable", current: "1.9.9", published: "1.10.0", want: true},
		{name: "same stable", current: "1.10.0", published: "1.10.0"},
		{name: "newer stable", current: "2.0.0", published: "1.10.0"},
		{name: "older beta", current: "20260101000000-beta", published: "20260201000000-beta", want: true},
		{name: "same beta", current: "20260201000000-beta", published: "20260201000000-beta"},
		{name: "different devel id", current: "abc1234", published: "def5678", want: true},
		{name: "same devel id case insensitive", current: "ABC1234", published: "abc1234"},
		{name: "format mismatch", current: "1.2.3", published: "20260201000000-beta", want: true},
		{name: "invalid current", current: "unknown", published: "1.2.3", want: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := cliVersionOutdated(test.current, test.published); got != test.want {
				t.Errorf("cliVersionOutdated(%q, %q) = %v, want %v", test.current, test.published, got, test.want)
			}
		})
	}
}
