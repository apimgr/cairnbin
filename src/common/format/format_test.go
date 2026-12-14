package format

import (
	"math"
	"testing"
	"time"
)

func TestDuration(t *testing.T) {
	cases := []struct {
		name string
		value time.Duration
		want string
	}{
		{"zero", 0, "0 seconds"},
		{"seconds", 45 * time.Second, "45 seconds"},
		{"minutes and seconds", 2*time.Minute + 5*time.Second, "2 minutes 5 seconds"},
		{"hours and minutes", time.Hour + 30*time.Minute, "1 hour 30 minutes"},
		{"days and hours", 3*24*time.Hour + 4*time.Hour + 30*time.Minute, "3 days 4 hours"},
		{"negative", -time.Second, "0 seconds"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Duration("en", tc.value); got != tc.want {
				t.Errorf("Duration(%v) = %q, want %q", tc.value, got, tc.want)
			}
		})
	}
}

func TestSize(t *testing.T) {
	cases := []struct {
		bytes int64
		want  string
	}{
		{1, "1 byte"},
		{512, "512 bytes"},
		{1024, "1 kilobyte"},
		{2560, "2.5 kilobytes"},
	}
	for _, tc := range cases {
		if got := Size("en", tc.bytes); got != tc.want {
			t.Errorf("Size(%d) = %q, want %q", tc.bytes, got, tc.want)
		}
	}
}

func TestCount(t *testing.T) {
	cases := []struct {
		lang  string
		value int64
		want  string
	}{
		{"en", 12847, "12,847"},
		{"de", 12847, "12.847"},
		{"fr", 12847, "12\u202f847"},
		{"en", math.MinInt64, "-9,223,372,036,854,775,808"},
	}
	for _, tc := range cases {
		if got := Count(tc.lang, tc.value); got != tc.want {
			t.Errorf("Count(%q, %d) = %q, want %q", tc.lang, tc.value, got, tc.want)
		}
	}
}
