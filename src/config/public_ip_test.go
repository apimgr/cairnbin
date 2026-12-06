package config

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLookupPublicIPv4AcceptsOnlyPublicIPv4(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		code int
		want string
	}{
		{name: "public IPv4", body: "8.8.8.8\n", code: http.StatusOK, want: "8.8.8.8"},
		{name: "non-200 response", body: "8.8.8.8", code: http.StatusForbidden, want: ""},
		{name: "private IPv4", body: "192.168.1.2", code: http.StatusOK, want: ""},
		{name: "loopback IPv4", body: "127.0.0.1", code: http.StatusOK, want: ""},
		{name: "IPv6", body: "2001:4860:4860::8888", code: http.StatusOK, want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.code)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			if got := lookupPublicIPv4(server.Client(), server.URL); got != tc.want {
				t.Fatalf("lookupPublicIPv4() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPublicIPLookupEndpoints(t *testing.T) {
	want := []string{
		"http://ifcfg.us",
		"http://ifconfig.co/ip",
		"http://ifconfig.me/ip",
		"http://api.ipify.org",
		"http://icanhazip.com",
		"http://checkip.amazonaws.com",
	}
	if len(publicIPLookupEndpoints) != len(want) {
		t.Fatalf("public IP endpoint count = %d, want %d", len(publicIPLookupEndpoints), len(want))
	}
	for index, endpoint := range want {
		if publicIPLookupEndpoints[index] != endpoint {
			t.Errorf("public IP endpoint %d = %q, want %q", index, publicIPLookupEndpoints[index], endpoint)
		}
	}
}

func TestLookupPublicIPAcceptsOnlyRequestedFamily(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("2001:4860:4860::8888\n"))
	}))
	defer server.Close()
	if got := lookupPublicIP(server.Client(), server.URL, "tcp6"); got != "2001:4860:4860::8888" {
		t.Fatalf("IPv6 lookup = %q, want public IPv6", got)
	}
	if got := lookupPublicIP(server.Client(), server.URL, "tcp4"); got != "" {
		t.Fatalf("IPv4 lookup = %q, want empty for IPv6 response", got)
	}
}

func TestLookupPublicIPDoesNotFollowRedirects(t *testing.T) {
	final := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("8.8.8.8"))
	}))
	defer final.Close()

	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, final.URL, http.StatusFound)
	}))
	defer redirect.Close()

	if got := lookupPublicIP(redirect.Client(), redirect.URL, "tcp4"); got != "" {
		t.Fatalf("redirect response lookup = %q, want empty", got)
	}
}
