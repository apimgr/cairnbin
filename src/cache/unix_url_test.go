package cache

import "testing"

func TestParseUnixCacheURL(t *testing.T) {
	for _, tc := range []struct {
		url      string
		password string
		db       int
	}{
		{url: "unix:///run/valkey/valkey.sock?db=0"},
		{url: "unix://:secret@/run/valkey.sock?db=3", password: "secret", db: 3},
	} {
		opts, err := parseUnixCacheURL(tc.url)
		if err != nil {
			t.Fatalf("parseUnixCacheURL(%q): %v", tc.url, err)
		}
		if opts.Network != "unix" || opts.Addr == "" || opts.Password != tc.password || opts.DB != tc.db {
			t.Errorf("parseUnixCacheURL(%q) = %+v", tc.url, opts)
		}
	}
}

func TestParseUnixCacheURLRejectsInvalidInput(t *testing.T) {
	for _, rawURL := range []string{"unix://relative.sock", "unix:///run/cache.sock?db=-1", "unix://user:pass@/run/cache.sock"} {
		if _, err := parseUnixCacheURL(rawURL); err == nil {
			t.Errorf("parseUnixCacheURL(%q) unexpectedly succeeded", rawURL)
		}
	}
}

func TestParseUnixCacheHostUsesSeparateCredentialsAndDatabase(t *testing.T) {
	opts, err := parseUnixCacheHostOptions("unix:///run/valkey/valkey.sock", "cache-user", "cache-password", 4)
	if err != nil {
		t.Fatalf("parseUnixCacheHostOptions: %v", err)
	}
	if opts.Network != "unix" || opts.Addr != "/run/valkey/valkey.sock" || opts.Username != "cache-user" || opts.Password != "cache-password" || opts.DB != 4 {
		t.Fatalf("socket options = %+v", opts)
	}
}
