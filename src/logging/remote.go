package logging

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// RemoteOptions configures optional asynchronous log sinks.
type RemoteOptions struct {
	IncludeDebug bool
	Secrets      []string
	OnDrop       func()
	Loki         RemoteLokiOptions
	Syslog       RemoteSyslogOptions
}

// LokiDeliveryStatus contains local queue and delivery state without exposing
// the configured destination or any log content.
type LokiDeliveryStatus struct {
	Enabled         bool    `json:"enabled"`
	State           string  `json:"state"`
	QueueDepth      int     `json:"queue_depth"`
	LastSuccessAt   *string `json:"last_success_at"`
	LastFailureCode *string `json:"last_failure_code"`
}

type RemoteLokiOptions struct {
	Enabled       bool
	PushURL       string
	TenantID      string
	AuthType      string
	BearerToken   string
	Username      string
	Password      string
	Service       string
	Environment   string
	BatchSize     int
	FlushInterval string
	QueueCapacity int
	IncludeDebug  bool
}

type RemoteSyslogOptions struct {
	Enabled        bool
	Address        string
	Transport      string
	AppName        string
	Facility       string
	ConfigDir      string
	VerifyPeer     bool
	CAFile         string
	ClientCertFile string
	ClientKeyFile  string
	IncludeDebug   bool
}

type remoteEvent struct {
	time     time.Time
	category string
	level    string
	line     string
}

type remoteDispatcher struct {
	mu           sync.Mutex
	closed       bool
	lokiQueue    chan remoteEvent
	syslogQueue  chan remoteEvent
	options      RemoteOptions
	ctx          context.Context
	cancel       context.CancelFunc
	syslogTLS    *tls.Config
	syslogTarget string
	wg           sync.WaitGroup
	lastWarn     atomic.Int64
	lokiStatusMu sync.RWMutex
	lokiState    string
	lokiSuccess  *time.Time
	lokiFailure  *string
}

func newRemoteDispatcher(options RemoteOptions) *remoteDispatcher {
	ctx, cancel := context.WithCancel(context.Background())
	d := &remoteDispatcher{options: options, ctx: ctx, cancel: cancel}
	d.lokiState = "disabled"
	if options.Loki.Enabled {
		if !validLokiPushURL(options.Loki.PushURL) {
			log.Printf("logging: remote Loki sink disabled: push_url must be an absolute HTTP(S) URL ending in /loki/api/v1/push")
		} else {
			capacity := options.Loki.QueueCapacity
			if capacity < 1 {
				capacity = 10000
			}
			d.lokiQueue = make(chan remoteEvent, capacity)
			d.lokiState = "idle"
			d.wg.Add(1)
			go d.runLoki()
		}
	}
	if options.Syslog.Enabled {
		target, err := syslogTarget(options.Syslog.Address, options.Syslog.Transport)
		var tlsConfig *tls.Config
		if err == nil {
			if options.Syslog.Transport == "tls" {
				tlsConfig, err = remoteSyslogTLSConfig(options.Syslog)
			}
		}
		if err != nil {
			log.Printf("logging: remote syslog sink disabled: %v", err)
		} else {
			capacity := 10000
			d.syslogTarget = target
			d.syslogTLS = tlsConfig
			d.syslogQueue = make(chan remoteEvent, capacity)
			d.wg.Add(1)
			go d.runSyslog()
		}
	}
	return d
}

func (d *remoteDispatcher) lokiDeliveryStatus() LokiDeliveryStatus {
	if d == nil {
		return LokiDeliveryStatus{State: "disabled"}
	}
	status := LokiDeliveryStatus{
		Enabled:    d.lokiQueue != nil,
		QueueDepth: len(d.lokiQueue),
	}
	d.lokiStatusMu.RLock()
	status.State = d.lokiState
	if status.State == "" {
		if status.Enabled {
			status.State = "idle"
		} else {
			status.State = "disabled"
		}
	}
	if d.lokiSuccess != nil {
		value := d.lokiSuccess.UTC().Format(time.RFC3339)
		status.LastSuccessAt = &value
	}
	if d.lokiFailure != nil {
		value := *d.lokiFailure
		status.LastFailureCode = &value
	}
	d.lokiStatusMu.RUnlock()
	return status
}

func (d *remoteDispatcher) setLokiSending() {
	d.lokiStatusMu.Lock()
	d.lokiState = "sending"
	d.lokiStatusMu.Unlock()
}

func (d *remoteDispatcher) setLokiSuccess(at time.Time) {
	d.lokiStatusMu.Lock()
	d.lokiState = "idle"
	d.lokiSuccess = &at
	d.lokiFailure = nil
	d.lokiStatusMu.Unlock()
}

func (d *remoteDispatcher) setLokiFailure(err error) {
	code := lokiFailureCode(err)
	d.lokiStatusMu.Lock()
	d.lokiState = "error"
	d.lokiFailure = &code
	d.lokiStatusMu.Unlock()
}

func lokiFailureCode(err error) string {
	if err == nil {
		return ""
	}
	var networkError net.Error
	if errors.As(err, &networkError) {
		return "network_error"
	}
	message := err.Error()
	if strings.HasPrefix(message, "push returned HTTP ") {
		return "http_error"
	}
	return "delivery_error"
}

func (d *remoteDispatcher) emit(category, level, line string) {
	if d == nil || line == "" {
		return
	}
	line = redactRemoteLine(line, d.options.Secrets)
	event := remoteEvent{time: time.Now().UTC(), category: category, level: strings.ToLower(level), line: line}
	debug := strings.EqualFold(level, "debug")
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return
	}
	if d.lokiQueue != nil && (!debug || (d.options.IncludeDebug && d.options.Loki.IncludeDebug)) {
		select {
		case d.lokiQueue <- event:
		default:
			d.drop()
		}
	}
	if d.syslogQueue != nil && (!debug || (d.options.IncludeDebug && d.options.Syslog.IncludeDebug)) {
		select {
		case d.syslogQueue <- event:
		default:
			d.drop()
		}
	}
}

func (d *remoteDispatcher) drop() {
	if d.options.OnDrop != nil {
		d.options.OnDrop()
	}
	now := time.Now().Unix()
	previous := d.lastWarn.Load()
	if now-previous >= 60 && d.lastWarn.CompareAndSwap(previous, now) {
		_, _ = fmt.Fprintln(os.Stderr, "WARN remote log queue full; newest event dropped")
	}
}

func (d *remoteDispatcher) close() {
	if d == nil {
		return
	}
	d.mu.Lock()
	if !d.closed {
		d.closed = true
		d.cancel()
	}
	d.mu.Unlock()
	d.wg.Wait()
}

func (d *remoteDispatcher) runLoki() {
	defer d.wg.Done()
	options := d.options.Loki
	batchSize := options.BatchSize
	if batchSize < 1 {
		batchSize = 1000
	}
	flushInterval, err := time.ParseDuration(options.FlushInterval)
	if err != nil || flushInterval <= 0 {
		flushInterval = time.Second
	}
	client := &http.Client{Timeout: 10 * time.Second}
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()
	batch := make([]remoteEvent, 0, batchSize)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		d.setLokiSending()
		if err := d.sendLokiBatch(client, batch); err != nil {
			d.setLokiFailure(err)
			d.warnFailure("Loki", err)
		} else {
			d.setLokiSuccess(time.Now().UTC())
		}
		batch = batch[:0]
	}
	for {
		select {
		case <-d.ctx.Done():
			return
		case event, ok := <-d.lokiQueue:
			if !ok {
				flush()
				return
			}
			batch = append(batch, event)
			if len(batch) >= batchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}

func (d *remoteDispatcher) sendLokiBatch(client *http.Client, events []remoteEvent) error {
	type stream struct {
		Stream map[string]string `json:"stream"`
		Values [][2]string       `json:"values"`
	}
	streams := make(map[string]*stream)
	keys := make([]string, 0)
	for _, event := range events {
		labels := map[string]string{"service": d.options.Loki.Service, "level": event.level}
		if labels["service"] == "" {
			labels["service"] = "cairnbin"
		}
		if d.options.Loki.Environment != "" {
			labels["environment"] = d.options.Loki.Environment
		}
		key := labels["service"] + "\x00" + labels["level"] + "\x00" + labels["environment"]
		current := streams[key]
		if current == nil {
			current = &stream{Stream: labels}
			streams[key] = current
			keys = append(keys, key)
		}
		current.Values = append(current.Values, [2]string{strconv.FormatInt(event.time.UnixNano(), 10), event.line})
	}
	sort.Strings(keys)
	body := struct {
		Streams []*stream `json:"streams"`
	}{Streams: make([]*stream, 0, len(keys))}
	for _, key := range keys {
		body.Streams = append(body.Streams, streams[key])
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("encode batch: %w", err)
	}
	for attempt := 0; attempt < 4; attempt++ {
		request, err := http.NewRequestWithContext(d.ctx, http.MethodPost, d.options.Loki.PushURL, bytes.NewReader(encoded))
		if err != nil {
			return err
		}
		request.Header.Set("Content-Type", "application/json")
		if d.options.Loki.TenantID != "" {
			request.Header.Set("X-Scope-OrgID", d.options.Loki.TenantID)
		}
		switch strings.ToLower(d.options.Loki.AuthType) {
		case "bearer":
			request.Header.Set("Authorization", "Bearer "+d.options.Loki.BearerToken)
		case "basic":
			request.SetBasicAuth(d.options.Loki.Username, d.options.Loki.Password)
		}
		response, err := client.Do(request)
		if err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
			_ = response.Body.Close()
			if response.StatusCode >= 200 && response.StatusCode < 300 {
				return nil
			}
			if response.StatusCode < 500 && response.StatusCode != http.StatusRequestTimeout && response.StatusCode != http.StatusTooManyRequests {
				return fmt.Errorf("push returned HTTP %d", response.StatusCode)
			}
			err = fmt.Errorf("push returned HTTP %d", response.StatusCode)
		}
		if attempt == 3 {
			return err
		}
		time.Sleep(time.Duration(1<<attempt) * 100 * time.Millisecond)
	}
	return nil
}

func (d *remoteDispatcher) runSyslog() {
	defer d.wg.Done()
	for {
		select {
		case <-d.ctx.Done():
			return
		case event := <-d.syslogQueue:
			if err := d.sendSyslog(event); err != nil {
				d.warnFailure("syslog", err)
			}
		}
	}
}

func (d *remoteDispatcher) sendSyslog(event remoteEvent) error {
	options := d.options.Syslog
	message := formatRFC5424(event, options)
	for attempt := 0; attempt < 4; attempt++ {
		dialer := net.Dialer{Timeout: 3 * time.Second}
		var conn net.Conn
		var err error
		switch options.Transport {
		case "udp":
			conn, err = dialer.Dial("udp", d.syslogTarget)
		case "tcp":
			conn, err = dialer.Dial("tcp", d.syslogTarget)
		case "tls":
			conn, err = tls.DialWithDialer(&dialer, "tcp", d.syslogTarget, d.syslogTLS)
		default:
			return fmt.Errorf("unsupported transport %q", options.Transport)
		}
		if err == nil {
			_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
			payload := []byte(message)
			if options.Transport == "tcp" || options.Transport == "tls" {
				payload = []byte(strconv.Itoa(len(message)) + " " + message)
			}
			if options.Transport == "udp" {
				var written int
				written, err = conn.Write(payload)
				if err == nil && written != len(payload) {
					err = io.ErrShortWrite
				}
			} else {
				err = writeSyslogFrame(conn, payload)
			}
			_ = conn.Close()
			if err == nil {
				return nil
			}
		}
		if attempt == 3 {
			return err
		}
		time.Sleep(time.Duration(1<<attempt) * 100 * time.Millisecond)
	}
	return nil
}

func writeSyslogFrame(writer io.Writer, payload []byte) error {
	for len(payload) > 0 {
		written, err := writer.Write(payload)
		if err != nil {
			return err
		}
		if written == 0 {
			return io.ErrShortWrite
		}
		payload = payload[written:]
	}
	return nil
}

func (d *remoteDispatcher) warnFailure(sink string, err error) {
	now := time.Now().Unix()
	previous := d.lastWarn.Load()
	if now-previous >= 60 && d.lastWarn.CompareAndSwap(previous, now) {
		_, _ = fmt.Fprintf(os.Stderr, "WARN remote %s log delivery failed: %v\n", sink, err)
	}
}

func redactRemoteLine(line string, secrets []string) string {
	line = remoteSensitiveQueryRE.ReplaceAllString(line, "${1}${2}=[redacted]")
	line = remoteAuthorizationRE.ReplaceAllString(line, "${1}[redacted]")
	for _, secret := range secrets {
		if secret = strings.TrimSpace(secret); len(secret) > 0 {
			line = strings.ReplaceAll(line, secret, "xxxxx")
		}
	}
	return line
}

var (
	remoteSensitiveQueryRE = regexp.MustCompile(`(?i)([?&])([a-z0-9_-]*(?:token|session|code|key|password|passwd|secret|auth|pwd|credential)[a-z0-9_-]*)=([^&\s"'<>]*)`)
	remoteAuthorizationRE  = regexp.MustCompile(`(?i)((?:proxy-)?authorization\s*:\s*)(?:bearer|basic)\s+[a-z0-9._~+/-]+=*`)
)

func validLokiPushURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || !strings.HasSuffix(u.Path, "/loki/api/v1/push") {
		return false
	}
	for key := range u.Query() {
		switch strings.ToLower(key) {
		case "password", "pwd", "token", "authtoken", "auth_token", "access_token", "refresh_token", "client_secret", "secret_key", "api_key", "apikey", "api-key", "authorization":
			return false
		}
	}
	return true
}

func syslogTarget(address, transport string) (string, error) {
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
	if strings.HasPrefix(address, "[") {
		return "", fmt.Errorf("invalid address %q", address)
	}
	if strings.Count(address, ":") == 1 {
		return "", fmt.Errorf("invalid host:port address %q", address)
	}
	return net.JoinHostPort(strings.Trim(address, "[]"), defaultPort), nil
}

func remoteSyslogTLSConfig(options RemoteSyslogOptions) (*tls.Config, error) {
	sslDir := filepath.Join(options.ConfigDir, "ssl")
	resolve := func(value string) (string, error) {
		if value == "" {
			return "", nil
		}
		if filepath.IsAbs(value) {
			return "", fmt.Errorf("TLS paths must be relative to config_dir/ssl")
		}
		path := filepath.Join(sslDir, filepath.Clean(value))
		rel, err := filepath.Rel(sslDir, path)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return "", fmt.Errorf("TLS paths must stay inside config_dir/ssl")
		}
		return path, nil
	}
	caPath, err := resolve(options.CAFile)
	if err != nil {
		return nil, err
	}
	certPath, err := resolve(options.ClientCertFile)
	if err != nil {
		return nil, err
	}
	keyPath, err := resolve(options.ClientKeyFile)
	if err != nil {
		return nil, err
	}
	if (certPath == "") != (keyPath == "") {
		return nil, fmt.Errorf("client_cert_file and client_key_file must be configured together")
	}
	config := &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: !options.VerifyPeer} //nolint:gosec // Explicit operator setting; verification is enabled by default.
	if caPath != "" {
		pem, err := os.ReadFile(caPath)
		if err != nil {
			return nil, fmt.Errorf("read custom CA file: %w", err)
		}
		roots, err := x509.SystemCertPool()
		if err != nil || roots == nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("custom CA file contains no certificates")
		}
		config.RootCAs = roots
	}
	if certPath != "" {
		if err := os.Chmod(keyPath, 0o600); err != nil {
			return nil, fmt.Errorf("set client key permissions: %w", err)
		}
		certificate, err := tls.LoadX509KeyPair(certPath, keyPath)
		if err != nil {
			return nil, fmt.Errorf("load client certificate: %w", err)
		}
		config.Certificates = []tls.Certificate{certificate}
	}
	return config, nil
}

func formatRFC5424(event remoteEvent, options RemoteSyslogOptions) string {
	facility := syslogFacilities[strings.ToLower(options.Facility)]
	severity := syslogSeverity(event.level)
	priority := facility*8 + severity
	hostname, err := os.Hostname()
	if err != nil || hostname == "" {
		hostname = "-"
	}
	appName := syslogToken(options.AppName, 48)
	if appName == "" {
		appName = "cairnbin"
	}
	structured := fmt.Sprintf(`[meta@32473 category="%s" level="%s"]`, escapeStructured(event.category), escapeStructured(event.level))
	return fmt.Sprintf("<%d>1 %s %s %s %d %s %s %s", priority, event.time.UTC().Format(time.RFC3339Nano), syslogToken(hostname, 255), appName, os.Getpid(), syslogToken(event.category, 32), structured, syslogMessage(event.line))
}

func syslogToken(value string, max int) string {
	value = strings.Map(func(r rune) rune {
		if r < 33 || r > 126 || strings.ContainsRune(`";=`, r) {
			return -1
		}
		return r
	}, value)
	if len(value) > max {
		value = value[:max]
	}
	if value == "" {
		return "-"
	}
	return value
}

func escapeStructured(value string) string {
	value = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return ' '
		}
		return r
	}, value)
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `"`, `\"`)
	return strings.ReplaceAll(value, "]", `\]`)
}

func syslogMessage(value string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' || r < 32 || r == 127 {
			return ' '
		}
		return r
	}, value)
}

func syslogSeverity(level string) int {
	switch strings.ToLower(level) {
	case "error", "critical", "fatal":
		return 3
	case "warn", "warning":
		return 4
	case "debug", "trace":
		return 7
	default:
		return 6
	}
}

var syslogFacilities = map[string]int{
	"kern": 0, "user": 1, "mail": 2, "daemon": 3, "auth": 4, "syslog": 5,
	"lpr": 6, "news": 7, "uucp": 8, "cron": 9, "authpriv": 10, "ftp": 11,
	"ntp": 12, "audit": 13, "alert": 14, "clock": 15,
	"local0": 16, "local1": 17, "local2": 18, "local3": 19, "local4": 20,
	"local5": 21, "local6": 22, "local7": 23,
}
