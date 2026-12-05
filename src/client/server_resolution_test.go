package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestDomainServerURL(t *testing.T) {
	tests := []struct {
		name, domain, port, want string
	}{
		{"empty", "", "8080", ""},
		{"host default scheme", "paste.example.com", "", "https://paste.example.com"},
		{"host and port", "paste.example.com", "8080", "https://paste.example.com:8080"},
		{"port 80", "paste.example.com", "80", "http://paste.example.com:80"},
		{"url ignores port", "http://paste.example.com/base", "8080", "http://paste.example.com/base"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := domainServerURL(tt.domain, tt.port); got != tt.want {
				t.Fatalf("domainServerURL() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestResolveServerCandidatesChecksIdentityAndPriority(t *testing.T) {
	makeServer := func(name string, ok bool) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/autodiscover" {
				t.Errorf("path = %q", r.URL.Path)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": ok, "data": map[string]string{"name": name}})
		}))
	}
	wrong := makeServer("other", true)
	defer wrong.Close()
	correct := makeServer(projectName, true)
	defer correct.Close()
	got, err := resolveServerCandidates([]serverCandidate{
		{url: wrong.URL, source: "cli.yml"},
		{url: correct.URL, source: "OfficialSite"},
	}, projectName, time.Second)
	if err != nil || got != correct.URL {
		t.Fatalf("resolved = %q, %v; want %q", got, err, correct.URL)
	}
	_, err = resolveServerCandidates([]serverCandidate{{url: wrong.URL, source: "--server", explicit: true}}, projectName, time.Second)
	if err == nil {
		t.Fatal("explicit wrong-project server should fail")
	}
}

func TestVerifyServerAutodiscoverRequiresEnvelopeAndProjectName(t *testing.T) {
	for _, tc := range []struct {
		name string
		body map[string]any
		want bool
	}{
		{"matching", map[string]any{"ok": true, "data": map[string]string{"name": projectName}}, true},
		{"wrong project", map[string]any{"ok": true, "data": map[string]string{"name": "other"}}, false},
		{"not ok", map[string]any{"ok": false, "data": map[string]string{"name": projectName}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(tc.body)
			}))
			defer srv.Close()
			err := verifyServerAutodiscover(srv.URL, projectName, time.Second)
			if (err == nil) != tc.want {
				t.Fatalf("verifyServerAutodiscover() error = %v, want success %t", err, tc.want)
			}
		})
	}
}
