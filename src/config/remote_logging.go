package config

import (
	"fmt"
	"log"
	"net"
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

func boolPointer(value bool) *bool { return &value }

func validateRemoteLogging(cfg *Config) {
	remote := &cfg.Server.Logging.Remote
	loki := &remote.Loki
	if loki.Auth.Type == "" {
		loki.Auth.Type = "none"
	}
	if loki.Labels.Service == "" {
		loki.Labels.Service = "cairnbin"
	}
	if loki.BatchSize <= 0 || loki.BatchSize > 10000 {
		loki.BatchSize = 1000
	}
	if loki.QueueCapacity <= 0 || loki.QueueCapacity > 100000 {
		loki.QueueCapacity = 10000
	}
	if duration, err := time.ParseDuration(loki.FlushInterval); err != nil || duration <= 0 {
		loki.FlushInterval = "1s"
	}
	if loki.Enabled {
		if err := validateLokiConfig(*loki); err != nil {
			log.Printf("[config] WARNING: invalid server.logs.remote.loki configuration (%v), disabling Loki delivery", err)
			loki.Enabled = false
		}
	}

	syslog := &remote.Syslog
	if syslog.Transport == "" {
		syslog.Transport = "udp"
	}
	if syslog.Facility == "" {
		syslog.Facility = "user"
	}
	if syslog.AppName == "" {
		syslog.AppName = "cairnbin"
	}
	if syslog.TLS.VerifyPeer == nil {
		enabled := true
		syslog.TLS.VerifyPeer = &enabled
	}
	if syslog.Enabled {
		if err := validateSyslogConfig(*syslog); err != nil {
			log.Printf("[config] WARNING: invalid server.logs.remote.syslog configuration (%v), disabling remote syslog", err)
			syslog.Enabled = false
		}
	}
}

func validateLokiConfig(cfg RemoteLokiConfig) error {
	u, err := url.Parse(strings.TrimSpace(cfg.PushURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || !strings.HasSuffix(u.Path, "/loki/api/v1/push") {
		return fmt.Errorf("push_url must be an absolute HTTP(S) URL ending in /loki/api/v1/push")
	}
	if u.Fragment != "" {
		return fmt.Errorf("push_url cannot contain a fragment")
	}
	for key := range u.Query() {
		switch strings.ToLower(key) {
		case "password", "pwd", "token", "authtoken", "auth_token", "access_token", "refresh_token", "client_secret", "secret_key", "api_key", "apikey", "api-key", "authorization":
			return fmt.Errorf("push_url cannot carry credentials")
		}
	}
	switch cfg.Auth.Type {
	case "none":
	case "bearer":
		if strings.TrimSpace(cfg.Auth.BearerToken) == "" {
			return fmt.Errorf("bearer authentication requires bearer_token")
		}
	case "basic":
		if cfg.Auth.Username == "" || cfg.Auth.Password == "" {
			return fmt.Errorf("basic authentication requires username and password")
		}
	default:
		return fmt.Errorf("auth.type must be none, bearer, or basic")
	}
	if strings.ContainsAny(cfg.TenantID, "\r\n") || strings.ContainsAny(cfg.Labels.Service, "\r\n") || strings.ContainsAny(cfg.Labels.Environment, "\r\n") {
		return fmt.Errorf("tenant and label values cannot contain line breaks")
	}
	return nil
}

func validateSyslogConfig(cfg RemoteSyslogConfig) error {
	if _, err := syslogAddress(cfg.Address, cfg.Transport); err != nil {
		return err
	}
	switch cfg.Transport {
	case "udp", "tcp", "tls":
	default:
		return fmt.Errorf("transport must be udp, tcp, or tls")
	}
	if _, ok := validSyslogFacilities[strings.ToLower(cfg.Facility)]; !ok {
		return fmt.Errorf("facility is not a valid syslog facility")
	}
	for _, name := range []string{cfg.TLS.CAFile, cfg.TLS.ClientCertFile, cfg.TLS.ClientKeyFile} {
		if name == "" {
			continue
		}
		if filepath.IsAbs(name) {
			return fmt.Errorf("TLS paths must be relative to config_dir/ssl")
		}
		clean := filepath.Clean(name)
		if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return fmt.Errorf("TLS paths must stay inside config_dir/ssl")
		}
	}
	if (cfg.TLS.ClientCertFile == "") != (cfg.TLS.ClientKeyFile == "") {
		return fmt.Errorf("client_cert_file and client_key_file must be configured together")
	}
	if cfg.Transport != "tls" && (cfg.TLS.CAFile != "" || cfg.TLS.ClientCertFile != "" || cfg.TLS.ClientKeyFile != "") {
		return fmt.Errorf("TLS files require transport: tls")
	}
	return nil
}

func syslogAddress(address, transport string) (string, error) {
	address = strings.TrimSpace(address)
	if address == "" {
		return "", fmt.Errorf("address is required")
	}
	defaultPort := "514"
	if transport == "tls" {
		defaultPort = "6514"
	}
	if host, port, err := net.SplitHostPort(address); err == nil {
		if host == "" || port == "" {
			return "", fmt.Errorf("address must include a host and port")
		}
		return net.JoinHostPort(host, port), nil
	}
	if strings.HasPrefix(address, "[") || strings.Count(address, ":") == 1 {
		return "", fmt.Errorf("invalid address %q", address)
	}
	return net.JoinHostPort(strings.Trim(address, "[]"), defaultPort), nil
}

var validSyslogFacilities = map[string]struct{}{
	"kern": {}, "user": {}, "mail": {}, "daemon": {}, "auth": {}, "syslog": {},
	"lpr": {}, "news": {}, "uucp": {}, "cron": {}, "authpriv": {}, "ftp": {},
	"ntp": {}, "audit": {}, "alert": {}, "clock": {}, "local0": {}, "local1": {},
	"local2": {}, "local3": {}, "local4": {}, "local5": {}, "local6": {}, "local7": {},
}
