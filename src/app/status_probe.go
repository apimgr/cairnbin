package app

import (
	"errors"
	"net"
	"net/url"
	"strings"

	"github.com/apimgr/cairnbin/src/config"
)

func statusProbeTarget(portSpec, address string, sslEnabled bool) (string, string, error) {
	httpPort, httpsPort := config.SplitPorts(portSpec)
	port, scheme := httpPort, "http"
	if port == "" && httpsPort != "" {
		port, scheme = httpsPort, "https"
	} else if httpsPort == "" && (sslEnabled || port == "443") {
		scheme = "https"
	}
	if port == "" {
		return "", "", errors.New("status probe port is missing")
	}
	if address == "" || address == "0.0.0.0" || address == "[::]" || address == "::" {
		address = "localhost"
	}
	target := url.URL{
		Scheme: scheme,
		Host:   net.JoinHostPort(strings.Trim(address, "[]"), port),
		Path:   "/api/healthz",
	}
	return target.String(), port, nil
}
