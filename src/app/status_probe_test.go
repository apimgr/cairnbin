package app

import "testing"

func TestStatusProbeTarget(t *testing.T) {
	tests := []struct {
		name       string
		ports      string
		address    string
		sslEnabled bool
		wantURL    string
		wantPort   string
	}{
		{name: "http", ports: "64580", address: "127.0.0.1", wantURL: "http://127.0.0.1:64580/api/healthz", wantPort: "64580"},
		{name: "configured tls", ports: "8443", address: "127.0.0.1", sslEnabled: true, wantURL: "https://127.0.0.1:8443/api/healthz", wantPort: "8443"},
		{name: "dual", ports: "8080:8443", address: "127.0.0.1", wantURL: "http://127.0.0.1:8080/api/healthz", wantPort: "8080"},
		{name: "https only", ports: "0:8443", address: "127.0.0.1", wantURL: "https://127.0.0.1:8443/api/healthz", wantPort: "8443"},
		{name: "ipv6 wildcard", ports: "64580", address: "[::]", wantURL: "http://localhost:64580/api/healthz", wantPort: "64580"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			gotURL, gotPort, err := statusProbeTarget(test.ports, test.address, test.sslEnabled)
			if err != nil {
				t.Fatalf("statusProbeTarget: %v", err)
			}
			if gotURL != test.wantURL || gotPort != test.wantPort {
				t.Fatalf("statusProbeTarget = (%q, %q), want (%q, %q)", gotURL, gotPort, test.wantURL, test.wantPort)
			}
		})
	}
}

func TestStatusProbeTargetRejectsMissingPort(t *testing.T) {
	if _, _, err := statusProbeTarget("", "127.0.0.1", false); err == nil {
		t.Fatal("statusProbeTarget accepted an empty port")
	}
}
