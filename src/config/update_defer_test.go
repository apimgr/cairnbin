package config

import (
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func TestParseUpdateDefer(t *testing.T) {
	tests := []struct {
		value string
		want  time.Duration
		bad   bool
	}{
		{"", 0, false},
		{"0", 0, false},
		{"30", 30 * 24 * time.Hour, false},
		{"30d", 30 * 24 * time.Hour, false},
		{"1d12h", 36 * time.Hour, false},
		{"1.5h", 90 * time.Minute, false},
		{"-1d", 0, true},
		{"NaN", 0, true},
		{"invalid", 0, true},
	}
	for _, test := range tests {
		t.Run(test.value, func(t *testing.T) {
			got, err := ParseUpdateDefer(test.value)
			if test.bad {
				if err == nil {
					t.Fatalf("ParseUpdateDefer(%q) = %s, want error", test.value, got)
				}
				return
			}
			if err != nil || got != test.want {
				t.Fatalf("ParseUpdateDefer(%q) = %s, %v; want %s", test.value, got, err, test.want)
			}
		})
	}
}

func TestUpdateDeferLoadsBareNumberAndDuration(t *testing.T) {
	for _, test := range []struct {
		value string
		want  time.Duration
	}{
		{"30", 30 * 24 * time.Hour},
		{"30d", 30 * 24 * time.Hour},
	} {
		var cfg struct {
			Update UpdateConfig `yaml:"update"`
		}
		if err := yaml.Unmarshal([]byte("update:\n  defer: "+test.value+"\n"), &cfg); err != nil {
			t.Fatalf("decode defer %q: %v", test.value, err)
		}
		validateUpdate(&cfg.Update)
		if got := cfg.Update.DeferDuration(); got != test.want {
			t.Errorf("defer %q = %s, want %s", test.value, got, test.want)
		}
	}
}
