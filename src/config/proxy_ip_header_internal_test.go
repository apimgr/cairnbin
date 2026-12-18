package config

import "testing"

func TestValidProxyIPHeader(t *testing.T) {
	cases := []struct {
		value string
		want  bool
	}{
		{"auto", true},
		{"X-Forwarded-For", true},
		{"X_Custom-Header", true},
		{"", false},
		{"bad header", false},
		{"header/value", false},
	}
	for _, tc := range cases {
		t.Run(tc.value, func(t *testing.T) {
			if got := validProxyIPHeader(tc.value); got != tc.want {
				t.Errorf("validProxyIPHeader(%q) = %t, want %t", tc.value, got, tc.want)
			}
		})
	}
}
