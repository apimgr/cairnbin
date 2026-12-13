package logging

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRemoteLokiBatchUsesBoundedLabelsAndAuth(t *testing.T) {
	var payload struct {
		Streams []struct {
			Stream map[string]string `json:"stream"`
			Values [][2]string       `json:"values"`
		} `json:"streams"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/loki/api/v1/push" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer secret-token" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.Header.Get("X-Scope-OrgID"); got != "tenant-a" {
			t.Errorf("X-Scope-OrgID = %q", got)
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode payload: %v", err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	d := &remoteDispatcher{ctx: context.Background(), options: RemoteOptions{Loki: RemoteLokiOptions{
		PushURL: server.URL + "/loki/api/v1/push", TenantID: "tenant-a",
		AuthType: "bearer", BearerToken: "secret-token", Service: "cairnbin",
		Environment: "prod",
	}}}
	event := remoteEvent{time: time.Unix(1, 2), level: "info", line: "request"}
	if err := d.sendLokiBatch(server.Client(), []remoteEvent{event}); err != nil {
		t.Fatal(err)
	}
	if len(payload.Streams) != 1 || len(payload.Streams[0].Values) != 1 {
		t.Fatalf("payload = %+v", payload)
	}
	labels := payload.Streams[0].Stream
	if len(labels) != 3 || labels["service"] != "cairnbin" || labels["environment"] != "prod" || labels["level"] != "info" {
		t.Errorf("labels = %#v", labels)
	}
	if payload.Streams[0].Values[0][0] != "1000000002" {
		t.Errorf("timestamp = %q", payload.Streams[0].Values[0][0])
	}
}

func TestLokiDeliveryStatusTracksLocalQueueAndOutcome(t *testing.T) {
	d := &remoteDispatcher{
		options:   RemoteOptions{Loki: RemoteLokiOptions{Enabled: true}},
		lokiQueue: make(chan remoteEvent, 3),
	}
	d.lokiQueue <- remoteEvent{line: "private log content"}
	status := d.lokiDeliveryStatus()
	if !status.Enabled || status.State != "idle" || status.QueueDepth != 1 || status.LastSuccessAt != nil || status.LastFailureCode != nil {
		t.Fatalf("initial status = %+v", status)
	}

	d.setLokiSending()
	if got := d.lokiDeliveryStatus().State; got != "sending" {
		t.Fatalf("sending state = %q", got)
	}
	d.setLokiFailure(errors.New("push returned HTTP 503 with secret URL"))
	status = d.lokiDeliveryStatus()
	if status.State != "error" || status.LastFailureCode == nil || *status.LastFailureCode != "http_error" {
		t.Fatalf("failure status = %+v", status)
	}

	completed := time.Date(2026, 12, 12, 10, 11, 12, 0, time.FixedZone("local", -5*60*60))
	d.setLokiSuccess(completed)
	status = d.lokiDeliveryStatus()
	if status.State != "idle" || status.LastSuccessAt == nil || *status.LastSuccessAt != "2026-12-12T15:11:12Z" || status.LastFailureCode != nil {
		t.Fatalf("success status = %+v", status)
	}
	encoded, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"private log content", "secret URL", "push_url", "tenant_id", "credentials"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("status exposed %q: %s", forbidden, encoded)
		}
	}
}

func TestRemoteQueueDropsNewestAndRedactsSecrets(t *testing.T) {
	dropped := 0
	d := &remoteDispatcher{
		options:   RemoteOptions{Secrets: []string{"secret-value"}, OnDrop: func() { dropped++ }},
		lokiQueue: make(chan remoteEvent, 1),
	}
	d.lastWarn.Store(time.Now().Unix())
	d.emit("server", "info", "password=secret-value")
	d.emit("server", "info", "second")
	if got := <-d.lokiQueue; got.line != "password=xxxxx" {
		t.Errorf("queued line = %q", got.line)
	}
	if dropped != 1 {
		t.Errorf("drop count = %d, want 1", dropped)
	}
}

func TestRemoteRedactsCredentialParametersAndAuthorizationHeaders(t *testing.T) {
	for _, input := range []string{
		"GET /?bearer_token=credential-value HTTP/1.1",
		"Authorization: Bearer credential-value",
		"Proxy-Authorization: Basic YWJjOmRlZg==",
	} {
		got := redactRemoteLine(input, nil)
		if strings.Contains(got, "credential-value") || strings.Contains(got, "YWJjOmRlZg==") {
			t.Errorf("redactRemoteLine(%q) = %q, retained credentials", input, got)
		}
		if !strings.Contains(got, "[redacted]") {
			t.Errorf("redactRemoteLine(%q) = %q, want redaction marker", input, got)
		}
	}
}

func TestRemoteSyslogRFC5424AndOctetCounting(t *testing.T) {
	line := formatRFC5424(remoteEvent{
		time: time.Date(2026, 1, 2, 3, 4, 5, 6, time.UTC), category: "security", level: "error",
		line: "bad ] value\nnext",
	}, RemoteSyslogOptions{Facility: "user", AppName: "cairnbin"})
	if !strings.HasPrefix(line, "<11>1 2026-01-02T03:04:05.000000006Z ") || !strings.Contains(line, `category="security"`) || strings.ContainsAny(line, "\r\n") {
		t.Errorf("RFC5424 line = %q", line)
	}
	var framed strings.Builder
	if err := writeSyslogFrame(&framed, []byte("5 hello")); err != nil {
		t.Fatal(err)
	}
	if framed.String() != "5 hello" {
		t.Errorf("frame = %q", framed.String())
	}
}

func TestRemoteDebugIsOptIn(t *testing.T) {
	for _, tc := range []struct {
		global bool
		loki   bool
		want   int
	}{{false, false, 0}, {true, false, 0}, {false, true, 0}, {true, true, 1}} {
		queue := make(chan remoteEvent, 1)
		d := &remoteDispatcher{
			options:   RemoteOptions{IncludeDebug: tc.global, Loki: RemoteLokiOptions{IncludeDebug: tc.loki}},
			lokiQueue: queue,
		}
		d.emit("debug", "debug", "diagnostic")
		if got := len(queue); got != tc.want {
			t.Errorf("global=%t loki=%t queued %d events, want %d", tc.global, tc.loki, got, tc.want)
		}
	}
}
