//go:build e2e

// Package e2e contains browser/end-to-end tests for cairnbin (AI.md PART 28).
// This file is compiled only with the e2e build tag and targets the live test
// stack started by tests/e2e.sh.
package e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"golang.org/x/net/html"
)

const e2eOperatorToken = "adm_e2eabcdefghijklmnopqrstuvwxyzABC"

var (
	e2eDoubleHits   sync.Map
	e2eSMTPMessages = make(chan string, 8)
)

func TestMain(m *testing.M) {
	listener, err := net.Listen("tcp", ":64980")
	if err != nil {
		fmt.Fprintln(os.Stderr, "start E2E integration doubles:", err)
		os.Exit(2)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e2eDoubleHits.Store(r.URL.Path, true)
		if r.URL.Path == "/update/latest" {
			http.Error(w, "local update fixture failure", http.StatusInternalServerError)
			return
		}
		if r.URL.Path == "/cve" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"totalResults":1,"resultsPerPage":2000,"startIndex":0,"vulnerabilities":[{"cve":{"id":"CVE-2099-0001","descriptions":[]}}]}`)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "127.0.0.1/32 # local e2e fixture\n")
	})}
	go func() { _ = server.Serve(listener) }()
	smtpListener, err := net.Listen("tcp", ":64981")
	if err != nil {
		fmt.Fprintln(os.Stderr, "start E2E SMTP double:", err)
		_ = server.Close()
		os.Exit(2)
	}
	go serveE2ESMTP(smtpListener)
	if readyFile := os.Getenv("E2E_READY_FILE"); readyFile != "" {
		if err := os.WriteFile(readyFile, []byte("ready\n"), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, "signal E2E integration doubles ready:", err)
			_ = smtpListener.Close()
			_ = server.Close()
			os.Exit(2)
		}
	}
	waitForServer(os.Getenv("E2E_BASE_URL"))
	waitForBrowser(os.Getenv("E2E_BROWSER_URL"))
	code := m.Run()
	_ = smtpListener.Close()
	_ = server.Close()
	os.Exit(code)
}

func waitForBrowser(endpoint string) {
	if endpoint == "" {
		return
	}
	deadline := time.Now().Add(2 * time.Minute)
	var lastErr error
	for time.Now().Before(deadline) {
		resp, err := (&http.Client{Timeout: 2 * time.Second}).Get(strings.TrimRight(endpoint, "/") + "/json/version")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
			lastErr = fmt.Errorf("browser endpoint returned %s", resp.Status)
		} else {
			lastErr = err
		}
		time.Sleep(500 * time.Millisecond)
	}
	fmt.Fprintf(os.Stderr, "E2E browser %s did not become ready before the startup deadline: %v\n", endpoint, lastErr)
	os.Exit(2)
}

func waitForServer(base string) {
	serverIPFile := os.Getenv("E2E_SERVER_IP_FILE")
	deadline := time.Now().Add(2 * time.Minute)
	var lastErr error
	for time.Now().Before(deadline) {
		if serverIPFile != "" {
			if data, err := os.ReadFile(serverIPFile); err == nil {
				if ip := strings.TrimSpace(string(data)); ip != "" {
					base = "http://" + ip
					_ = os.Setenv("E2E_BASE_URL", base)
					_ = os.Setenv("E2E_BROWSER_URL", "http://"+ip+":9222")
				}
			}
		}
		if base != "" {
			resp, err := (&http.Client{Timeout: 2 * time.Second}).Get(strings.TrimRight(base, "/") + "/server/healthz")
			if err == nil {
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					return
				}
				lastErr = fmt.Errorf("health endpoint returned %s", resp.Status)
			} else {
				lastErr = err
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	fmt.Fprintf(os.Stderr, "E2E server %s did not become healthy before the startup deadline: %v\n", base, lastErr)
	os.Exit(2)
}

func serveE2ESMTP(listener net.Listener) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		go handleE2ESMTP(conn)
	}
}

func handleE2ESMTP(conn net.Conn) {
	defer conn.Close()
	_, _ = io.WriteString(conn, "220 cairnbin-e2e ESMTP\r\n")
	scanner := bufio.NewScanner(conn)
	var message strings.Builder
	data := false
	for scanner.Scan() {
		line := scanner.Text()
		if data {
			if line == "." {
				data = false
				e2eSMTPMessages <- message.String()
				message.Reset()
				_, _ = io.WriteString(conn, "250 message accepted\r\n")
				continue
			}
			message.WriteString(line)
			message.WriteByte('\n')
			continue
		}
		switch {
		case strings.HasPrefix(strings.ToUpper(line), "EHLO"), strings.HasPrefix(strings.ToUpper(line), "HELO"):
			_, _ = io.WriteString(conn, "250-cairnbin-e2e\r\n250 OK\r\n")
		case strings.HasPrefix(strings.ToUpper(line), "MAIL FROM:"), strings.HasPrefix(strings.ToUpper(line), "RCPT TO:"):
			_, _ = io.WriteString(conn, "250 OK\r\n")
		case strings.EqualFold(line, "DATA"):
			data = true
			_, _ = io.WriteString(conn, "354 end with dot\r\n")
		case strings.EqualFold(line, "QUIT"):
			_, _ = io.WriteString(conn, "221 Bye\r\n")
			return
		default:
			_, _ = io.WriteString(conn, "250 OK\r\n")
		}
	}
}

// baseURL returns the E2E_BASE_URL the running stack is reachable at,
// set by tests/e2e.sh before invoking `go test -tags e2e`.
func baseURL(t *testing.T) string {
	t.Helper()
	u := os.Getenv("E2E_BASE_URL")
	if u == "" {
		t.Skip("E2E_BASE_URL not set — run via tests/e2e.sh against a live stack")
	}
	return strings.TrimRight(u, "/")
}

func client() *http.Client {
	return &http.Client{Timeout: 15 * time.Second}
}

func hasSelectedOption(page, field, value string) bool {
	doc, err := html.Parse(strings.NewReader(page))
	if err != nil {
		return false
	}
	var selectedIn func(*html.Node) bool
	selectedIn = func(node *html.Node) bool {
		if node.Type == html.ElementNode && node.Data == "option" {
			selected, optionValue := false, ""
			for _, attr := range node.Attr {
				selected = selected || attr.Key == "selected"
				if attr.Key == "value" {
					optionValue = attr.Val
				}
			}
			if selected && optionValue == value {
				return true
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if selectedIn(child) {
				return true
			}
		}
		return false
	}
	var findSelect func(*html.Node) bool
	findSelect = func(node *html.Node) bool {
		if node.Type == html.ElementNode && node.Data == "select" {
			for _, attr := range node.Attr {
				if attr.Key == "name" && attr.Val == field {
					return selectedIn(node)
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if findSelect(child) {
				return true
			}
		}
		return false
	}
	return findSelect(doc)
}

func csrfClient(t *testing.T, base string, ownerToken ...string) (*http.Client, string) {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	c := &http.Client{Timeout: 15 * time.Second, Jar: jar}
	if len(ownerToken) > 0 && ownerToken[0] != "" {
		baseURL, err := url.Parse(base)
		if err != nil {
			t.Fatalf("parse base URL for owner cookie: %v", err)
		}
		jar.SetCookies(baseURL, []*http.Cookie{{Name: "cairnbin_owner_token_karmassz", Value: ownerToken[0], Path: "/"}})
	}
	resp, err := getHTML(c, base+"/create")
	if err != nil {
		t.Fatalf("GET /create for CSRF token: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /create for CSRF token returned %d", resp.StatusCode)
	}
	doc, err := html.Parse(resp.Body)
	if err != nil {
		t.Fatalf("parse create form: %v", err)
	}
	var token string
	var find func(*html.Node)
	find = func(node *html.Node) {
		if node.Type == html.ElementNode && node.Data == "input" {
			name, value := "", ""
			for _, attr := range node.Attr {
				if attr.Key == "name" {
					name = attr.Val
				}
				if attr.Key == "value" {
					value = attr.Val
				}
			}
			if name == "csrf_token" {
				token = value
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			find(child)
		}
	}
	find(doc)
	if token == "" {
		t.Fatal("create form omitted CSRF token")
	}
	return c, token
}

func addCSRFToken(req *http.Request, token string) {
	req.Header.Set("X-CSRF-Token", token)
}

func getHTML(c *http.Client, endpoint string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "text/html")
	return c.Do(req)
}

func createPaste(t *testing.T, base string, payload map[string]interface{}) (string, string) {
	t.Helper()
	c, csrfToken := csrfClient(t, base)
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, base+"/api/v1/pastes", bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Mozilla/5.0 cairnbin-e2e")
	addCSRFToken(req, csrfToken)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("create paste: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		t.Fatalf("create paste status = %d, body=%s", resp.StatusCode, body)
	}
	var result struct {
		Data struct {
			ID         string `json:"id"`
			OwnerToken string `json:"owner_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &result); err != nil || result.Data.ID == "" {
		t.Fatalf("create response lacks paste id: %s (%v)", body, err)
	}
	return result.Data.ID, result.Data.OwnerToken
}

func TestTier1OwnerAndLinkedTokenLifecycleAPI(t *testing.T) {
	base := baseURL(t)
	pasteID, primary := createPaste(t, base, map[string]interface{}{"content": "owner lifecycle seed"})
	if primary == "" {
		t.Fatal("new owner response omitted primary token")
	}
	preferencesReq, err := http.NewRequest(http.MethodGet, base+"/server/preferences/tokens?lang=es", nil)
	if err != nil {
		t.Fatal(err)
	}
	preferencesReq.Header.Set("User-Agent", "Mozilla/5.0 cairnbin-e2e")
	preferencesReq.AddCookie(&http.Cookie{Name: "cairnbin_owner_token_karmassz", Value: primary})
	preferencesResp, err := client().Do(preferencesReq)
	if err != nil {
		t.Fatalf("render localized owner-token preferences: %v", err)
	}
	preferencesHTML, err := io.ReadAll(preferencesResp.Body)
	preferencesResp.Body.Close()
	if err != nil {
		t.Fatalf("read localized owner-token preferences: %v", err)
	}
	if preferencesResp.StatusCode != http.StatusOK || !strings.Contains(string(preferencesHTML), "Tokens de propietario") || !strings.Contains(string(preferencesHTML), "Crear token vinculado") || !strings.Contains(string(preferencesHTML), "Rotar") {
		t.Fatalf("localized owner-token preferences status=%d missing expected controls", preferencesResp.StatusCode)
	}
	request := func(method, path, token string, body io.Reader) (*http.Response, []byte) {
		t.Helper()
		req, err := http.NewRequest(method, base+path, body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/json")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp, data
	}
	resp, body := request(http.MethodGet, "/api/v1/server/preferences/tokens", primary, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("primary token list status=%d body=%s", resp.StatusCode, body)
	}
	var list struct {
		Data struct {
			Primary struct {
				ID          string `json:"id"`
				Kind        string `json:"kind"`
				TokenMasked string `json:"token_masked"`
			} `json:"primary"`
			Linked []struct {
				ID string `json:"id"`
			} `json:"linked"`
			MaxLinked int `json:"max_linked"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &list); err != nil || !validPublicTokenID(list.Data.Primary.ID) || list.Data.Primary.Kind != "primary" || list.Data.Primary.TokenMasked == "" || len(list.Data.Linked) != 0 || list.Data.MaxLinked <= 0 {
		t.Fatalf("invalid masked token list: %s (%v)", body, err)
	}
	if strings.Contains(string(body), primary) {
		t.Fatalf("token list exposed the primary secret: %s", body)
	}
	resp, body = request(http.MethodPost, "/api/v1/server/preferences/tokens/primary/reveal", primary, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), primary) {
		t.Fatalf("primary reveal status=%d body=%s", resp.StatusCode, body)
	}
	linkedBody := strings.NewReader(`{"name":"automation","expires":"7d"}`)
	resp, body = request(http.MethodPost, "/api/v1/server/preferences/tokens", primary, linkedBody)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("linked token creation status=%d body=%s", resp.StatusCode, body)
	}
	var linked struct {
		Data struct {
			ID          string `json:"id"`
			LinkedToken string `json:"linked_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &linked); err != nil || !validPublicTokenID(linked.Data.ID) || linked.Data.LinkedToken == "" {
		t.Fatalf("invalid linked token response: %s (%v)", body, err)
	}
	linkedID := linked.Data.ID
	resp, body = request(http.MethodGet, "/api/v1/server/preferences/tokens", linked.Data.LinkedToken, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("linked token management status=%d body=%s, want 403", resp.StatusCode, body)
	}
	resp, body = request(http.MethodGet, "/api/v1/server/preferences/tokens", primary, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "automation") || strings.Contains(string(body), linked.Data.LinkedToken) {
		t.Fatalf("updated token list status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = request(http.MethodPost, fmt.Sprintf("/api/v1/server/preferences/tokens/%s/reveal", linkedID), primary, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), linked.Data.LinkedToken) {
		t.Fatalf("linked reveal status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = request(http.MethodPost, fmt.Sprintf("/api/v1/server/preferences/tokens/%s/rotate", linkedID), primary, nil)
	var rotatedLinked struct {
		Data struct {
			Token string `json:"linked_token"`
		} `json:"data"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &rotatedLinked) != nil || rotatedLinked.Data.Token == "" || rotatedLinked.Data.Token == linked.Data.LinkedToken {
		t.Fatalf("linked rotation failed: status=%d", resp.StatusCode)
	}
	createdOwned, ownedBody := request(http.MethodPost, "/api/v1/pastes", primary, strings.NewReader(`{"content":"linked token rotation authorization"}`))
	var ownedPaste struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if createdOwned.StatusCode != http.StatusCreated || json.Unmarshal(ownedBody, &ownedPaste) != nil || ownedPaste.Data.ID == "" {
		t.Fatalf("create paste for linked-token rotation: status=%d", createdOwned.StatusCode)
	}
	resp, body = request(http.MethodDelete, "/api/v1/pastes/"+ownedPaste.Data.ID, linked.Data.LinkedToken, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("rotated-away linked token still authorized deletion: status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = request(http.MethodDelete, "/api/v1/pastes/"+ownedPaste.Data.ID, rotatedLinked.Data.Token, nil)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		t.Fatalf("rotated linked token delete status=%d body=%s", resp.StatusCode, body)
	}
	updateBody := strings.NewReader(`{"name":"automation-updated","expires":"30d"}`)
	resp, body = request(http.MethodPatch, fmt.Sprintf("/api/v1/server/preferences/tokens/%s", linkedID), primary, updateBody)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "automation-updated") {
		t.Fatalf("linked token update status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = request(http.MethodDelete, fmt.Sprintf("/api/v1/server/preferences/tokens/%s", linkedID), primary, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("linked token revoke status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = request(http.MethodPost, "/api/v1/server/preferences/tokens/primary/rotate", primary, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("primary rotation status=%d body=%s", resp.StatusCode, body)
	}
	var rotated struct {
		Data struct {
			Token string `json:"owner_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &rotated); err != nil || rotated.Data.Token == "" || rotated.Data.Token == primary {
		t.Fatalf("invalid rotated primary response: %s (%v)", body, err)
	}
	resp, body = request(http.MethodGet, "/api/v1/server/preferences/tokens", primary, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old primary remained valid after rotation: %d %s", resp.StatusCode, body)
	}
	resp, body = request(http.MethodGet, "/api/v1/server/preferences/tokens", rotated.Data.Token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rotated primary did not restore access: %d %s", resp.StatusCode, body)
	}
	formClient, csrf := csrfClient(t, base)
	form := url.Values{"owner_token": {rotated.Data.Token}, "csrf_token": {csrf}}
	restoreReq, err := http.NewRequest(http.MethodPost, base+"/server/preferences/token/restore", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	restoreReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	addCSRFToken(restoreReq, csrf)
	restoreClient := *formClient
	restoreClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	restoreResp, err := restoreClient.Do(restoreReq)
	if err != nil {
		t.Fatalf("restore owner identity: %v", err)
	}
	restoreResp.Body.Close()
	if restoreResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("owner restore status=%d", restoreResp.StatusCode)
	}
	ownerCookieSet := strings.Join(restoreResp.Header.Values("Set-Cookie"), "\n")
	if !strings.Contains(ownerCookieSet, "cairnbin_owner_token_karmassz=") || !strings.Contains(ownerCookieSet, "HttpOnly") || !strings.Contains(ownerCookieSet, "Secure") {
		t.Fatalf("restore did not issue a protected owner cookie: %s", ownerCookieSet)
	}
	resp, body = request(http.MethodDelete, "/api/v1/pastes/"+pasteID, rotated.Data.Token, nil)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		t.Fatalf("linked owner delete status=%d body=%s", resp.StatusCode, body)
	}
}

// TestTier1Healthz verifies /server/healthz responds and is not redirected.
func TestTier1Healthz(t *testing.T) {
	base := baseURL(t)
	resp, err := getHTML(client(), base+"/server/healthz")
	if err != nil {
		t.Fatalf("GET /server/healthz: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
}

func TestTier1OptionalTorUnavailable(t *testing.T) {
	req, err := http.NewRequest(http.MethodGet, baseURL(t)+"/server/healthz", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client().Do(req)
	if err != nil {
		t.Fatalf("GET health JSON: %v", err)
	}
	defer resp.Body.Close()
	var health struct {
		Status   string `json:"status"`
		Features struct {
			Tor struct {
				Enabled bool   `json:"enabled"`
				Status  string `json:"status"`
			} `json:"tor"`
			GeoIP string `json:"geoip"`
		} `json:"features"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil {
		t.Fatalf("decode health JSON: %v", err)
	}
	if resp.StatusCode != http.StatusOK || (health.Status != "healthy" && health.Status != "degraded") || health.Features.Tor.Enabled || health.Features.Tor.Status != "disabled" || health.Features.GeoIP != "active" {
		t.Fatalf("optional network features did not fail open: HTTP %d, status=%q, tor=%+v, geoip=%q", resp.StatusCode, health.Status, health.Features.Tor, health.Features.GeoIP)
	}
}

func TestTier1RecentSearchAndSavedSort(t *testing.T) {
	base := baseURL(t)
	createPaste(t, base, map[string]interface{}{"content": "recent target", "title": "e2e-recent-target", "expires_in": "never"})
	createPaste(t, base, map[string]interface{}{"content": "other recent", "title": "e2e-recent-other", "expires_in": "never"})
	createPaste(t, base, map[string]interface{}{"content": "hidden recent", "title": "e2e-recent-hidden", "visibility": "unlisted", "expires_in": "never"})
	req, err := http.NewRequest(http.MethodGet, base+"/recent?search=e2e-recent-target&sort=name&order=asc&limit=50", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "text/html")
	addPreferenceConsent(req)
	resp, err := client().Do(req)
	if err != nil {
		t.Fatalf("GET filtered recent page: %v", err)
	}
	body, readErr := io.ReadAll(resp.Body)
	resp.Body.Close()
	if readErr != nil {
		t.Fatal(readErr)
	}
	page := string(body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(page, "e2e-recent-target") || strings.Contains(page, "e2e-recent-other") || strings.Contains(page, "e2e-recent-hidden") {
		t.Fatalf("recent filtering/visibility returned %d with unexpected results", resp.StatusCode)
	}
	if !hasSelectedOption(page, "sort", "name") || !hasSelectedOption(page, "order", "asc") {
		t.Fatal("recent page did not render selected sort and order controls")
	}
	setCookies := strings.Join(resp.Header.Values("Set-Cookie"), "\n")
	for _, preference := range []string{"cairnbin_pref_sort=name", "cairnbin_pref_order=asc", "cairnbin_pref_per_page=50"} {
		if !strings.Contains(setCookies, preference) {
			t.Errorf("recent request did not save %q preference: %s", preference, setCookies)
		}
	}
}

func addPreferenceConsent(req *http.Request) {
	req.AddCookie(&http.Cookie{
		Name:  "cookie_consent",
		Value: url.PathEscape(`{"essential":true,"preferences":true,"analytics":false,"timestamp":1}`),
	})
}

func TestSchedulerHasNoAPIEndpoint(t *testing.T) {
	resp, err := client().Get(baseURL(t) + "/api/v1/schedulers")
	if err != nil {
		t.Fatalf("request scheduler API path: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("scheduler API status = %d, want 404", resp.StatusCode)
	}
}

func TestTier1HomeSSR(t *testing.T) {
	base := baseURL(t)
	resp, err := getHTML(client(), base+"/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
	html := string(body)
	if !strings.Contains(html, `href="/create"`) {
		t.Error("home page has no server-rendered create link")
	}
	for _, marker := range []string{"<title>", `name="description"`, `name="viewport"`, `lang="en"`} {
		if !strings.Contains(html, marker) {
			t.Errorf("home page is missing required SSR metadata %q", marker)
		}
	}
	if strings.Contains(html, "<script") && !strings.Contains(html, "static/js/app.js") {
		t.Error("home page references JS other than the single app.js bundle")
	}
}

func TestTier1BrowserCacheRefresh(t *testing.T) {
	base := baseURL(t)
	request, _ := http.NewRequest(http.MethodGet, base+"/", nil)
	request.Header.Set("Accept", "text/html")
	request.Header.Set("Cookie", "cairnbin_build=stale-build")
	resp, err := client().Do(request)
	if err != nil {
		t.Fatalf("GET / with stale build cookie: %v", err)
	}
	resp.Body.Close()
	if got := resp.Header.Get("Clear-Site-Data"); got != `"cache", "storage"` {
		t.Errorf("stale build Clear-Site-Data = %q", got)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("HTML Cache-Control = %q, want no-store", got)
	}
	if !strings.Contains(strings.Join(resp.Header.Values("Set-Cookie"), "\n"), "cairnbin_build=") {
		t.Error("HTML response did not refresh the build stamp cookie")
	}

	assetResp, err := client().Get(base + "/static/js/app.js")
	if err != nil {
		t.Fatalf("GET unversioned static asset: %v", err)
	}
	assetResp.Body.Close()
	stamp := strings.Trim(assetResp.Header.Get("ETag"), `"`)
	if assetResp.StatusCode != http.StatusOK || stamp == "" || assetResp.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("unversioned asset response = %d, cache=%q, etag=%q", assetResp.StatusCode, assetResp.Header.Get("Cache-Control"), assetResp.Header.Get("ETag"))
	}
	versionedResp, err := client().Get(base + "/static/js/app.js?v=" + url.QueryEscape(stamp))
	if err != nil {
		t.Fatalf("GET versioned static asset: %v", err)
	}
	versionedResp.Body.Close()
	if versionedResp.StatusCode != http.StatusOK || versionedResp.Header.Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Errorf("versioned asset response = %d, cache=%q", versionedResp.StatusCode, versionedResp.Header.Get("Cache-Control"))
	}
}

// TestTier1InternalLinkCrawl follows same-origin links and rejects broken
// routes, server errors, and blank HTML pages.
func TestTier1InternalLinkCrawl(t *testing.T) {
	base := baseURL(t)
	baseURL, err := url.Parse(base)
	if err != nil {
		t.Fatalf("parse base URL: %v", err)
	}
	queue := []string{"/"}
	visited := make(map[string]bool)
	assets := make(map[string]bool)
	for len(queue) > 0 {
		path := queue[0]
		queue = queue[1:]
		if visited[path] {
			continue
		}
		visited[path] = true
		if len(visited) > 200 {
			t.Fatal("internal link crawl exceeded 200 pages")
		}
		resp, err := getHTML(client(), base+path)
		if err != nil {
			t.Errorf("GET %s: %v", path, err)
			continue
		}
		body, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			t.Errorf("read %s: %v", path, readErr)
			continue
		}
		if resp.StatusCode >= http.StatusInternalServerError {
			t.Errorf("GET %s returned %d", path, resp.StatusCode)
			continue
		}
		if !strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
			continue
		}
		if len(strings.TrimSpace(string(body))) == 0 {
			t.Errorf("GET %s returned blank HTML", path)
			continue
		}
		doc, err := html.Parse(strings.NewReader(string(body)))
		if err != nil {
			t.Errorf("parse HTML at %s: %v", path, err)
			continue
		}
		if err := validatePageMetadata(doc); err != nil {
			t.Errorf("GET %s: %v", path, err)
		}
		var visit func(*html.Node)
		visit = func(node *html.Node) {
			if node.Type == html.ElementNode {
				for _, attr := range node.Attr {
					isLink := node.Data == "a" && attr.Key == "href"
					isAsset := (node.Data == "script" && attr.Key == "src") || (node.Data == "img" && attr.Key == "src") || (node.Data == "link" && attr.Key == "href")
					if (!isLink && !isAsset) || attr.Val == "" || strings.HasPrefix(attr.Val, "#") {
						continue
					}
					ref, parseErr := url.Parse(attr.Val)
					if parseErr != nil {
						continue
					}
					dest := baseURL.ResolveReference(ref)
					if dest.Scheme == baseURL.Scheme && dest.Host == baseURL.Host {
						if isAsset {
							assetPath := dest.RequestURI()
							if !assets[assetPath] {
								assets[assetPath] = true
								assetResp, assetErr := client().Get(base + assetPath)
								if assetErr != nil {
									t.Errorf("load referenced asset %s: %v", assetPath, assetErr)
								} else {
									assetResp.Body.Close()
									if assetResp.StatusCode != http.StatusOK {
										t.Errorf("referenced asset %s returned %d", assetPath, assetResp.StatusCode)
									}
								}
							}
						} else {
							queue = append(queue, dest.RequestURI())
						}
					}
				}
			}
			for child := node.FirstChild; child != nil; child = child.NextSibling {
				visit(child)
			}
		}
		visit(doc)
	}
}

func TestTier1RegisteredGETRoutes(t *testing.T) {
	base := baseURL(t)
	req, err := http.NewRequest(http.MethodGet, base+"/debug/routes", nil)
	if err != nil {
		t.Fatalf("build authenticated debug route request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+e2eOperatorToken)
	resp, err := client().Do(req)
	if err != nil {
		t.Fatalf("GET authenticated debug route inventory: %v", err)
	}
	var inventory struct {
		Data struct {
			Routes []struct {
				Method string `json:"method"`
				Route  string `json:"route"`
			} `json:"routes"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&inventory); err != nil {
		resp.Body.Close()
		t.Fatalf("decode debug route inventory: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(inventory.Data.Routes) == 0 {
		t.Fatalf("debug route inventory status/count = %d/%d", resp.StatusCode, len(inventory.Data.Routes))
	}
	seen := make(map[string]bool)
	for _, route := range inventory.Data.Routes {
		if route.Method != http.MethodGet || strings.Contains(route.Route, "*") {
			continue
		}
		path := route.Route
		for {
			start := strings.IndexByte(path, '{')
			if start < 0 {
				break
			}
			end := strings.IndexByte(path[start:], '}')
			if end < 0 {
				t.Fatalf("malformed route pattern %q", route.Route)
			}
			path = path[:start] + "e2e-unknown" + path[start+end+1:]
		}
		if seen[path] || path == "/__e2e__/panic" {
			continue
		}
		seen[path] = true
		response, err := client().Get(base + path)
		if err != nil {
			t.Errorf("GET registered route %s: %v", path, err)
			continue
		}
		_, _ = io.Copy(io.Discard, response.Body)
		response.Body.Close()
		if response.StatusCode >= http.StatusInternalServerError {
			t.Errorf("GET registered route %s returned %d", path, response.StatusCode)
		}
	}
}

func TestTier1ThemeAndLocaleRendering(t *testing.T) {
	base := baseURL(t)
	for _, tc := range []struct {
		lang  string
		class string
	}{
		{"en", "theme-dark"},
		{"es", "theme-light"},
		{"fr", "theme-auto"},
	} {
		req, _ := http.NewRequest(http.MethodGet, base+"/?lang="+tc.lang, nil)
		req.Host = "cairnbin"
		req.AddCookie(&http.Cookie{Name: "theme", Value: strings.TrimPrefix(tc.class, "theme-")})
		req.AddCookie(&http.Cookie{Name: "cookie_consent", Value: url.PathEscape(`{"essential":true,"preferences":true,"analytics":false,"timestamp":1}`)})
		req.Header.Set("Accept", "text/html")
		resp, err := client().Do(req)
		if err != nil {
			t.Errorf("GET home for %s/%s: %v", tc.class, tc.lang, err)
			continue
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), tc.class) || !strings.Contains(string(body), `lang="`+tc.lang+`"`) {
			t.Errorf("home page did not render %s and lang %s (status=%d, theme=%t, lang=%t)", tc.class, tc.lang, resp.StatusCode, strings.Contains(string(body), tc.class), strings.Contains(string(body), `lang="`+tc.lang+`"`))
		}
	}
}

func validatePageMetadata(doc *html.Node) error {
	var title, language, charset, viewport string
	var inspect func(*html.Node)
	inspect = func(node *html.Node) {
		if node.Type == html.ElementNode {
			switch node.Data {
			case "html":
				for _, attr := range node.Attr {
					if attr.Key == "lang" {
						language = strings.TrimSpace(attr.Val)
					}
				}
			case "title":
				if node.FirstChild != nil {
					title = strings.TrimSpace(node.FirstChild.Data)
				}
			case "meta":
				name, content := "", ""
				for _, attr := range node.Attr {
					switch attr.Key {
					case "name":
						name = strings.ToLower(attr.Val)
					case "content":
						content = attr.Val
					case "charset":
						charset = strings.ToLower(attr.Val)
					}
				}
				if name == "viewport" {
					viewport = content
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			inspect(child)
		}
	}
	inspect(doc)
	var missing []string
	if title == "" {
		missing = append(missing, "non-empty <title>")
	}
	if language == "" {
		missing = append(missing, "<html lang>")
	}
	if charset != "utf-8" && charset != "utf8" {
		missing = append(missing, "UTF-8 charset meta")
	}
	if viewport == "" {
		missing = append(missing, "viewport meta")
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing %s", strings.Join(missing, ", "))
	}
	return nil
}

// TestTier1PasteLifecycle exercises create -> view -> raw -> delete via the
// native JSON API end to end (AI.md IDEA.md API Endpoints table).
func TestTier1PasteLifecycle(t *testing.T) {
	base := baseURL(t)
	c, csrfToken := csrfClient(t, base)

	createBody := strings.NewReader(`{"content":"e2e tier1 content","title":"e2e","language":"text","expiry":"1h"}`)
	req, err := http.NewRequest(http.MethodPost, base+"/api/v1/pastes", createBody)
	if err != nil {
		t.Fatalf("build create request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Mozilla/5.0 cairnbin-e2e")
	addCSRFToken(req, csrfToken)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("POST /api/v1/pastes: %v", err)
	}
	defer resp.Body.Close()
	rawBody, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read create response: %v", err)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d, want 200/201, body=%s", resp.StatusCode, rawBody)
	}

	var created struct {
		OK   bool `json:"ok"`
		Data struct {
			ID         string `json:"id"`
			OwnerToken string `json:"owner_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rawBody, &created); err != nil {
		t.Fatalf("decode create response: %v (body=%s)", err, rawBody)
	}
	if created.Data.ID == "" {
		t.Fatalf("create response missing id: %s", rawBody)
	}
	id := created.Data.ID

	// View metadata + content.
	viewResp, err := c.Get(base + "/api/v1/pastes/" + id)
	if err != nil {
		t.Fatalf("GET /api/v1/pastes/%s: %v", id, err)
	}
	defer viewResp.Body.Close()
	if viewResp.StatusCode != http.StatusOK {
		t.Errorf("view status = %d, want 200", viewResp.StatusCode)
	}

	// Raw content never redirects.
	rawResp, err := c.Get(base + "/" + id + "/raw")
	if err != nil {
		t.Fatalf("GET /%s/raw: %v", id, err)
	}
	defer rawResp.Body.Close()
	if rawResp.StatusCode != http.StatusOK {
		t.Errorf("raw status = %d, want 200", rawResp.StatusCode)
	}
	rawText, _ := io.ReadAll(rawResp.Body)
	if !strings.Contains(string(rawText), "e2e tier1 content") {
		t.Errorf("raw content mismatch: %s", rawText)
	}

	// Owner-token delete, if the API returned one.
	if created.Data.OwnerToken != "" {
		delReq, err := http.NewRequest(http.MethodDelete, base+"/api/v1/pastes/"+id, nil)
		if err != nil {
			t.Fatalf("build delete request: %v", err)
		}
		delReq.Header.Set("Authorization", "Bearer "+created.Data.OwnerToken)
		delResp, err := c.Do(delReq)
		if err != nil {
			t.Fatalf("DELETE /api/v1/pastes/%s: %v", id, err)
		}
		defer delResp.Body.Close()
		if delResp.StatusCode != http.StatusOK && delResp.StatusCode != http.StatusNoContent {
			t.Errorf("delete status = %d, want 200/204", delResp.StatusCode)
		}
	}
}

func TestTier1PasteVisibilitySyntaxDownloadEmbedAndQR(t *testing.T) {
	base := baseURL(t)
	id, ownerToken := createPaste(t, base, map[string]interface{}{
		"content": "package main\nfunc main() {}", "title": "e2e-go.go",
		"language": "go", "visibility": "unlisted", "expires_in": "never",
	})
	if ownerToken == "" {
		t.Fatal("create response omitted owner_token")
	}
	c := client()
	listResp, err := c.Get(base + "/api/v1/pastes?limit=250")
	if err != nil {
		t.Fatal(err)
	}
	listBody, _ := io.ReadAll(listResp.Body)
	listResp.Body.Close()
	if listResp.StatusCode != http.StatusOK || strings.Contains(string(listBody), id) {
		t.Fatalf("unlisted paste appeared in recent listing (status %d): %s", listResp.StatusCode, listBody)
	}
	viewResp, err := getHTML(c, base+"/"+id)
	if err != nil {
		t.Fatal(err)
	}
	viewBody, _ := io.ReadAll(viewResp.Body)
	viewResp.Body.Close()
	if viewResp.StatusCode != http.StatusOK || !strings.Contains(string(viewBody), "e2e-go.go") || !strings.Contains(string(viewBody), "<span") {
		t.Fatalf("paste view did not render title and server syntax highlighting (status %d)", viewResp.StatusCode)
	}
	for _, endpoint := range []struct {
		path string
		want string
	}{{"/dl/" + id, "application/octet-stream"}, {"/emb/" + id, "text/html"}, {"/qr/" + id + "/image", "image/png"}} {
		resp, err := c.Get(base + endpoint.path)
		if err != nil {
			t.Errorf("GET %s: %v", endpoint.path, err)
			continue
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), endpoint.want) {
			t.Errorf("GET %s status/content-type = %d/%q; want 200/%q", endpoint.path, resp.StatusCode, resp.Header.Get("Content-Type"), endpoint.want)
		}
	}
	delReq, _ := http.NewRequest(http.MethodDelete, base+"/api/v1/pastes/"+id, nil)
	delReq.Header.Set("Authorization", "Bearer "+ownerToken)
	delResp, err := c.Do(delReq)
	if err != nil {
		t.Fatal(err)
	}
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK && delResp.StatusCode != http.StatusNoContent {
		t.Errorf("owner-token delete status = %d", delResp.StatusCode)
	}
}

func TestTier1LinkPasteRedirectsOnlyFromShortURL(t *testing.T) {
	base := baseURL(t)
	const target = "https://example.invalid/path?q=paste"
	id, _ := createPaste(t, base, map[string]interface{}{"content": "  " + target + "  ", "expires_in": "never"})

	shortClient := *client()
	shortClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	shortResp, err := shortClient.Get(base + "/" + id)
	if err != nil {
		t.Fatalf("GET short link: %v", err)
	}
	shortResp.Body.Close()
	if shortResp.StatusCode != http.StatusFound || shortResp.Header.Get("Location") != target {
		t.Fatalf("short link response = %d, Location=%q; want 302 to %q", shortResp.StatusCode, shortResp.Header.Get("Location"), target)
	}

	for _, path := range []string{"/raw/" + id, "/dl/" + id} {
		resp, err := client().Get(base + path)
		if err != nil {
			t.Errorf("GET %s: %v", path, err)
			continue
		}
		body, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(body), target) {
			t.Errorf("GET %s returned %d with body %q (%v), want stored target text", path, resp.StatusCode, body, readErr)
		}
	}
}

func TestTier1BurnAfterReadDeletesAtThreshold(t *testing.T) {
	base := baseURL(t)
	id, _ := createPaste(t, base, map[string]interface{}{"content": "burn once", "burn_after": 1, "expires_in": "never"})
	first, err := client().Get(base + "/raw/" + id)
	if err != nil {
		t.Fatal(err)
	}
	first.Body.Close()
	if first.StatusCode != http.StatusOK {
		t.Fatalf("first read status = %d, want 200", first.StatusCode)
	}
	second, err := client().Get(base + "/raw/" + id)
	if err != nil {
		t.Fatal(err)
	}
	second.Body.Close()
	if second.StatusCode != http.StatusNotFound && second.StatusCode != http.StatusGone {
		t.Fatalf("second read status = %d, want 404/410", second.StatusCode)
	}
}

func TestTier1ExpiredPasteReturnsNotFound(t *testing.T) {
	base := baseURL(t)
	id, _ := createPaste(t, base, map[string]interface{}{"content": "expire soon", "expires_in": "1"})
	time.Sleep(2 * time.Second)
	resp, err := client().Get(base + "/raw/" + id)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusGone {
		t.Fatalf("expired paste status = %d, want 404/410", resp.StatusCode)
	}
}

func TestTier1CSRFAndThemedErrorPage(t *testing.T) {
	base := baseURL(t)
	req, _ := http.NewRequest(http.MethodPost, base+"/create", strings.NewReader("content=csrf+probe"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://attacker.invalid")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, err := client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site form submission status = %d, want 403", resp.StatusCode)
	}
	errorResp, err := getHTML(client(), base+"/missing-e2e-route")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(errorResp.Body)
	errorResp.Body.Close()
	if errorResp.StatusCode != http.StatusNotFound || !strings.Contains(string(body), "theme-") || strings.Contains(strings.ToLower(string(body)), "goroutine ") {
		t.Errorf("404 page did not render as a themed error page (status %d)", errorResp.StatusCode)
	}
}

func TestTier1ThemedInternalServerError(t *testing.T) {
	base := baseURL(t)
	resp, err := getHTML(client(), base+"/__e2e__/panic")
	if err != nil {
		t.Fatalf("GET E2E panic route: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusInternalServerError || !strings.Contains(string(body), "500") || !strings.Contains(string(body), "theme-") || strings.Contains(strings.ToLower(string(body)), "goroutine ") {
		t.Errorf("500 response was not a themed error page (status %d)", resp.StatusCode)
	}
}

func TestTier1FormValidationErrorsRenderOnServer(t *testing.T) {
	base := baseURL(t)
	c, csrfToken := csrfClient(t, base)
	form := url.Values{"content": {""}, "csrf_token": {csrfToken}}
	req, err := http.NewRequest(http.MethodPost, base+"/create", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "text/html")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "Mozilla/5.0 cairnbin-e2e")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("POST invalid create form: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("invalid create form response = %d/%q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if !strings.Contains(strings.ToLower(string(body)), "content") {
		t.Errorf("server-rendered validation response omitted the content error: %s", body)
	}
}

func TestTier1InvalidOwnerTokenDoesNotRevealPasteExistence(t *testing.T) {
	base := baseURL(t)
	id, _ := createPaste(t, base, map[string]interface{}{"content": "protected owner-token paste"})
	req, err := http.NewRequest(http.MethodDelete, base+"/api/v1/pastes/"+id, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer tok_invalid-owner-token")
	resp, err := client().Do(req)
	if err != nil {
		t.Fatalf("DELETE with invalid owner token: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("invalid owner-token delete status = %d, want 404", resp.StatusCode)
	}
	if strings.Contains(string(body), "protected owner-token paste") || strings.Contains(string(body), id) {
		t.Errorf("invalid owner-token response revealed paste data: %s", body)
	}
}

func TestTier1CompatibilityAndDocsRoutes(t *testing.T) {
	base := baseURL(t)
	c, csrfToken := csrfClient(t, base)
	compatReq, _ := http.NewRequest(http.MethodPost, base+"/documents", strings.NewReader("hastebin compatible content"))
	addCSRFToken(compatReq, csrfToken)
	compatResp, err := c.Do(compatReq)
	if err != nil {
		t.Fatal(err)
	}
	compatBody, _ := io.ReadAll(compatResp.Body)
	compatResp.Body.Close()
	var doc struct {
		Key string `json:"key"`
	}
	if compatResp.StatusCode != http.StatusOK || json.Unmarshal(compatBody, &doc) != nil || doc.Key == "" {
		t.Fatalf("hastebin compatibility response = %d %s", compatResp.StatusCode, compatBody)
	}
	documentResp, err := client().Get(base + "/documents/" + url.PathEscape(doc.Key))
	if err != nil {
		t.Fatalf("GET hastebin document: %v", err)
	}
	var document struct {
		Key  string `json:"key"`
		Data string `json:"data"`
	}
	documentBody, err := io.ReadAll(documentResp.Body)
	documentResp.Body.Close()
	if err != nil || documentResp.StatusCode != http.StatusOK || json.Unmarshal(documentBody, &document) != nil || document.Key != doc.Key || document.Data != "hastebin compatible content" {
		t.Fatalf("hastebin retrieval = %d %s (%v)", documentResp.StatusCode, documentBody, err)
	}
	for _, route := range []string{"/server/docs/swagger", "/server/docs/graphql"} {
		resp, err := getHTML(client(), base+route)
		if err != nil {
			t.Errorf("GET %s: %v", route, err)
			continue
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET %s status = %d, want 200", route, resp.StatusCode)
		}
	}
}

func TestTier1MicrobinRoundTrip(t *testing.T) {
	base := baseURL(t)
	c, csrfToken := csrfClient(t, base)
	const content = "microbin protocol content"
	payload, _ := json.Marshal(map[string]string{"content": content, "syntax": "text"})
	req, err := http.NewRequest(http.MethodPost, base+"/api/v1/pasta", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Mozilla/5.0 cairnbin-e2e")
	addCSRFToken(req, csrfToken)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("create microbin paste: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var created struct {
		ID          string `json:"id"`
		DeleteToken string `json:"deleteToken"`
	}
	if resp.StatusCode != http.StatusCreated || json.Unmarshal(body, &created) != nil || created.ID == "" || created.DeleteToken == "" {
		t.Fatalf("microbin create response = %d %s", resp.StatusCode, body)
	}
	getReq, err := http.NewRequest(http.MethodGet, base+"/api/v1/pasta/"+url.PathEscape(created.ID), nil)
	if err != nil {
		t.Fatal(err)
	}
	getReq.Header.Set("Accept", "application/json")
	getReq.Header.Set("User-Agent", "Mozilla/5.0 cairnbin-e2e")
	getResp, err := client().Do(getReq)
	if err != nil {
		t.Fatalf("get microbin paste: %v", err)
	}
	var result struct {
		Content string `json:"content"`
	}
	getBody, err := io.ReadAll(getResp.Body)
	getResp.Body.Close()
	if err != nil || getResp.StatusCode != http.StatusOK || json.Unmarshal(getBody, &result) != nil || result.Content != content {
		t.Fatalf("microbin get response = %d %s (%v)", getResp.StatusCode, getBody, err)
	}
	delReq, _ := http.NewRequest(http.MethodDelete, base+"/api/v1/pasta/"+url.PathEscape(created.ID)+"?deleteToken="+url.QueryEscape(created.DeleteToken), nil)
	delResp, err := client().Do(delReq)
	if err != nil {
		t.Fatalf("delete microbin paste: %v", err)
	}
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK && delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("microbin delete status = %d", delResp.StatusCode)
	}
}

func TestTier1ZeroXUploadProtocol(t *testing.T) {
	base := baseURL(t)
	c, csrfToken := csrfClient(t, base)
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "e2e.txt")
	if err != nil {
		t.Fatal(err)
	}
	const content = "0x0.st protocol content"
	if _, err := io.WriteString(part, content); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, base+"/", &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	addCSRFToken(req, csrfToken)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("upload 0x0 file: %v", err)
	}
	responseBody, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(resp.Header.Get("X-Token")) == "" {
		t.Fatalf("0x0 create response = %d %s", resp.StatusCode, responseBody)
	}
	parsed, err := url.Parse(strings.TrimSpace(string(responseBody)))
	if err != nil || parsed == nil {
		t.Fatalf("parse 0x0 raw URL %q: %v", responseBody, err)
	}
	rawResp, err := client().Get(base + parsed.Path)
	if err != nil {
		t.Fatalf("get 0x0 raw paste: %v", err)
	}
	raw, _ := io.ReadAll(rawResp.Body)
	rawResp.Body.Close()
	if rawResp.StatusCode != http.StatusOK || string(raw) != content {
		t.Fatalf("0x0 raw response = %d %q, want %q", rawResp.StatusCode, raw, content)
	}
}

func TestTier1TermbinTCPProtocol(t *testing.T) {
	base := baseURL(t)
	baseURL, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(baseURL.Hostname(), "9999"), 5*time.Second)
	if err != nil {
		t.Fatalf("connect to termbin listener: %v", err)
	}
	defer conn.Close()
	const content = "termbin raw TCP protocol content"
	if _, err := io.WriteString(conn, content); err != nil {
		t.Fatalf("write termbin paste: %v", err)
	}
	if tcpConn, ok := conn.(*net.TCPConn); ok {
		if err := tcpConn.CloseWrite(); err != nil {
			t.Fatalf("finish termbin upload: %v", err)
		}
	}
	if err := conn.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	response, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("read termbin URL: %v", err)
	}
	pasteURL, err := url.Parse(strings.TrimSpace(string(response)))
	if err != nil || pasteURL.Scheme != "http" || pasteURL.Host == "" || pasteURL.Path == "" ||
		!strings.HasSuffix(string(response), "\n") {
		t.Fatalf("parse termbin response %q: %v", response, err)
	}
	rawResp, err := client().Get(base + "/raw" + pasteURL.Path)
	if err != nil {
		t.Fatalf("get termbin paste: %v", err)
	}
	raw, _ := io.ReadAll(rawResp.Body)
	rawResp.Body.Close()
	if rawResp.StatusCode != http.StatusOK || string(raw) != content {
		t.Fatalf("termbin raw response = %d %q, want %q", rawResp.StatusCode, raw, content)
	}
}

// TestTier1CompatibilityCreateProtocols covers the form and raw-body protocols
// that expose distinct wire formats instead of the native JSON API.
func TestTier1CompatibilityCreateProtocols(t *testing.T) {
	base := baseURL(t)
	c, csrfToken := csrfClient(t, base)
	tests := []struct {
		name           string
		endpoint       string
		form           url.Values
		want           string
		status         int
		responseIDJSON bool
	}{
		{name: "pastebin", endpoint: "/api/api_post.php", form: url.Values{"api_paste_code": {"pastebin protocol content"}}, want: "pastebin protocol content", status: http.StatusOK},
		{name: "lenpaste", endpoint: "/api/v1/new", form: url.Values{"body": {"lenpaste protocol content"}}, want: "lenpaste protocol content", status: http.StatusOK, responseIDJSON: true},
		{name: "stikked", endpoint: "/api/create", form: url.Values{"text": {"stikked protocol content"}}, want: "stikked protocol content", status: http.StatusOK},
		{name: "dpaste", endpoint: "/api/v2/", form: url.Values{"content": {"dpaste protocol content"}}, want: "dpaste protocol content", status: http.StatusCreated},
		{name: "sprunge", endpoint: "/", form: url.Values{"sprunge": {"sprunge protocol content"}}, want: "sprunge protocol content", status: http.StatusOK},
		{name: "ixio", endpoint: "/", form: url.Values{"f:1": {"ixio protocol content"}}, want: "ixio protocol content", status: http.StatusOK},
	}
	created := make(map[string]string, len(tests))
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodPost, base+tc.endpoint, strings.NewReader(tc.form.Encode()))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			addCSRFToken(req, csrfToken)
			resp, err := c.Do(req)
			if err != nil {
				t.Fatalf("POST %s: %v", tc.endpoint, err)
			}
			body, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != tc.status {
				t.Fatalf("POST %s status = %d, body=%s", tc.endpoint, resp.StatusCode, body)
			}
			var pasteURL string
			if tc.responseIDJSON {
				var result struct {
					ID string `json:"id"`
				}
				if err := json.Unmarshal(body, &result); err != nil {
					t.Fatalf("parse lenpaste response: %v; body=%s", err, body)
				}
				pasteURL = base + "/raw/" + result.ID
			} else {
				pasteURL = strings.TrimSpace(string(body))
			}
			parsed, err := url.Parse(pasteURL)
			if err != nil || parsed == nil || parsed.Path == "" {
				t.Fatalf("invalid create response URL %q from body %s: %v", pasteURL, body, err)
			}
			parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
			id := parts[len(parts)-1]
			if previous, exists := created[id]; exists {
				t.Fatalf("%s reused paste ID %q from %s", tc.name, id, previous)
			}
			created[id] = tc.name
			rawResp, err := client().Get(base + "/raw/" + id)
			if err != nil {
				t.Fatalf("GET raw paste: %v", err)
			}
			raw, err := io.ReadAll(rawResp.Body)
			rawResp.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			if rawResp.StatusCode != http.StatusOK || string(raw) != tc.want {
				t.Fatalf("raw response from %q = %d %q, want %q", pasteURL, rawResp.StatusCode, raw, tc.want)
			}
		})
	}
}

func TestTier2CompatibilityCreateProtocolsWithoutJavaScript(t *testing.T) {
	base := baseURL(t)
	c, csrf := csrfClient(t, base)
	assertCompatibilityProtocols(t, base, c, csrf, false)
}

func TestTier3CompatibilityCreateProtocolsWithJavaScript(t *testing.T) {
	base := baseURL(t)
	assertCompatibilityProtocols(t, base, nil, "", true)
}

func assertCompatibilityProtocols(t *testing.T, base string, c *http.Client, csrf string, javascript bool) {
	t.Helper()
	tests := []struct {
		name, endpoint, field, value string
		status                       int
		responseIDJSON               bool
	}{
		{"pastebin", "/api/api_post.php", "api_paste_code", "Tier compatibility pastebin", http.StatusOK, false},
		{"lenpaste", "/api/v1/new", "body", "Tier compatibility lenpaste", http.StatusOK, true},
		{"stikked", "/api/create", "text", "Tier compatibility stikked", http.StatusOK, false},
		{"dpaste", "/api/v2/", "content", "Tier compatibility dpaste", http.StatusCreated, false},
		{"sprunge", "/", "sprunge", "Tier compatibility sprunge", http.StatusOK, false},
		{"ixio", "/", "f:1", "Tier compatibility ixio", http.StatusOK, false},
	}
	created := make(map[string]string, len(tests))
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var body []byte
			if javascript {
				ctx, cancel := browserContext(t)
				defer cancel()
				if err := chromedp.Run(ctx, chromedp.Navigate(base+"/create"), chromedp.WaitVisible(`#paste-form`, chromedp.ByQuery)); err != nil {
					t.Fatalf("load CSRF form in browser: %v", err)
				}
				fields, _ := json.Marshal(map[string]string{tc.field: tc.value})
				expression := fmt.Sprintf(`(async()=>{const f=%s;const form=await fetch('/create').then(r=>r.text());const d=new DOMParser().parseFromString(form,'text/html');const csrf=d.querySelector('[name="csrf_token"]').value;const headers={'X-CSRF-Token':csrf};let body;if(%q==='/'){body=new FormData();for(const [key,value] of Object.entries(f))body.append(key,value)}else{headers['Content-Type']='application/x-www-form-urlencoded';body=new URLSearchParams(f)}const response=await fetch(%q,{method:'POST',credentials:'same-origin',headers,body});return JSON.stringify({status:response.status,body:await response.text()})})()`, string(fields), tc.endpoint, tc.endpoint)
				var result string
				if err := chromedp.Run(ctx, chromedp.Evaluate(expression, &result, func(params *runtime.EvaluateParams) *runtime.EvaluateParams {
					return params.WithAwaitPromise(true)
				})); err != nil {
					t.Fatalf("JavaScript POST %s: %v", tc.endpoint, err)
				}
				var response struct {
					Status int    `json:"status"`
					Body   string `json:"body"`
				}
				if err := json.Unmarshal([]byte(result), &response); err != nil {
					t.Fatalf("decode JavaScript response %s: %v; response=%s", tc.name, err, result)
				}
				if response.Status != tc.status {
					t.Fatalf("JavaScript POST %s status = %d, body=%s", tc.endpoint, response.Status, response.Body)
				}
				body = []byte(response.Body)
			} else {
				values := url.Values{tc.field: {tc.value}}
				req, err := http.NewRequest(http.MethodPost, base+tc.endpoint, strings.NewReader(values.Encode()))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				addCSRFToken(req, csrf)
				resp, err := c.Do(req)
				if err != nil {
					t.Fatalf("POST %s: %v", tc.endpoint, err)
				}
				body, err = io.ReadAll(resp.Body)
				resp.Body.Close()
				if err != nil || resp.StatusCode != tc.status {
					t.Fatalf("POST %s: status=%d err=%v body=%s", tc.endpoint, resp.StatusCode, err, body)
				}
			}
			pasteURL := strings.TrimSpace(string(body))
			if tc.responseIDJSON {
				var result struct {
					ID string `json:"id"`
				}
				if err := json.Unmarshal(body, &result); err != nil {
					t.Fatalf("decode compatibility response %s: %v; body=%s", tc.name, err, body)
				}
				pasteURL = base + "/raw/" + result.ID
			}
			parsed, err := url.Parse(pasteURL)
			if err != nil || parsed == nil || parsed.Path == "" {
				t.Fatalf("invalid compatibility URL %q: %v", pasteURL, err)
			}
			id := parsed.Path[strings.LastIndex(parsed.Path, "/")+1:]
			resp, err := client().Get(base + "/raw/" + id)
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK || string(raw) != tc.value {
				t.Fatalf("compatibility paste raw from %q = %d %q, want %q", pasteURL, resp.StatusCode, raw, tc.value)
			}
			if previous, exists := created[id]; exists {
				t.Fatalf("%s reused paste ID %q from %s; response=%q", tc.name, id, previous, body)
			}
			created[id] = tc.name
		})
	}
}

// TestTier1UnknownID verifies an unknown paste ID returns 404 via both the
// web route and the API route, never a 500 or a redirect to a login page
// that doesn't exist in this project.
func TestTier1UnknownID(t *testing.T) {
	base := baseURL(t)
	c := client()

	const bogus = "0000000000000000000000000000zz"

	webResp, err := c.Get(base + "/" + bogus)
	if err != nil {
		t.Fatalf("GET /%s: %v", bogus, err)
	}
	defer webResp.Body.Close()
	if webResp.StatusCode != http.StatusNotFound {
		t.Errorf("web unknown-id status = %d, want 404", webResp.StatusCode)
	}

	apiResp, err := c.Get(base + "/api/v1/pastes/" + bogus)
	if err != nil {
		t.Fatalf("GET /api/v1/pastes/%s: %v", bogus, err)
	}
	defer apiResp.Body.Close()
	if apiResp.StatusCode != http.StatusNotFound {
		t.Errorf("api unknown-id status = %d, want 404", apiResp.StatusCode)
	}
}

func browserBaseURL(base string) string {
	parsed, err := url.Parse(base)
	if err != nil {
		return base
	}
	parsed.Host = "localhost"
	return parsed.String()
}

func browserContext(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	endpoint := os.Getenv("E2E_BROWSER_URL")
	if endpoint == "" {
		t.Skip("E2E_BROWSER_URL not set — run via tests/e2e.sh")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 240*time.Second)
	allocCtx, allocCancel := chromedp.NewRemoteAllocator(ctx, endpoint)
	browserCtx, browserCancel := chromedp.NewContext(allocCtx, chromedp.WithNewBrowserContext())
	cleanup := func() {
		if t.Failed() {
			captureFailureArtifacts(t, browserCtx)
		}
		browserCancel()
		allocCancel()
		cancel()
	}
	if err := chromedp.Run(browserCtx); err != nil {
		cleanup()
		t.Fatalf("connect to headless browser: %v", err)
	}
	return browserCtx, cleanup
}

func dismissCookieConsent(ctx context.Context) error {
	var present bool
	if err := chromedp.Run(ctx, chromedp.Evaluate(`!!document.querySelector('#cookie-consent')`, &present)); err != nil {
		return err
	}
	if !present {
		return nil
	}
	return chromedp.Run(ctx,
		chromedp.Click(`#cookie-consent input[name="choice"][value="decline"] + button[type="submit"]`, chromedp.ByQuery),
		chromedp.WaitNotPresent(`#cookie-consent`, chromedp.ByQuery),
	)
}

func acceptCookieConsent(ctx context.Context) error {
	var present bool
	if err := chromedp.Run(ctx, chromedp.Evaluate(`!!document.querySelector('#cookie-consent')`, &present)); err != nil {
		return err
	}
	if !present {
		return nil
	}
	return chromedp.Run(ctx,
		chromedp.Click(`#cookie-consent input[name="choice"][value="accept"] + button[type="submit"]`, chromedp.ByQuery),
		chromedp.WaitNotPresent(`#cookie-consent`, chromedp.ByQuery),
	)
}

func captureFailureArtifacts(t *testing.T, ctx context.Context) {
	t.Helper()
	dir := os.Getenv("E2E_ARTIFACT_DIR")
	if dir == "" {
		org := os.Getenv("E2E_PROJECT_ORG")
		internalName := os.Getenv("E2E_INTERNAL_NAME")
		if org == "" || internalName == "" {
			buildInfo, ok := debug.ReadBuildInfo()
			if !ok {
				return
			}
			moduleParts := strings.Split(buildInfo.Main.Path, "/")
			if len(moduleParts) < 2 {
				return
			}
			org, internalName = moduleParts[len(moduleParts)-2], moduleParts[len(moduleParts)-1]
		}
		if org == "" || internalName == "" || filepath.Base(org) != org || filepath.Base(internalName) != internalName || org == "." || org == ".." || internalName == "." || internalName == ".." {
			return
		}
		tmpRoot := os.Getenv("TMPDIR")
		if tmpRoot == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return
			}
			tmpRoot = filepath.Join(home, ".local", "tmp")
		}
		runsDir := filepath.Join(tmpRoot, org, internalName, "runs")
		if os.MkdirAll(runsDir, 0o700) != nil {
			return
		}
		var err error
		dir, err = os.MkdirTemp(runsDir, internalName+"-")
		if err != nil {
			return
		}
	}
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	if os.Chmod(dir, 0o700) != nil {
		return
	}
	name := strings.NewReplacer("/", "_", "\\", "_").Replace(t.Name())
	var screenshot []byte
	var pageHTML string
	if chromedp.Run(ctx, chromedp.CaptureScreenshot(&screenshot), chromedp.OuterHTML("html", &pageHTML)) != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, name+".png"), screenshot, 0o600)
	_ = os.WriteFile(filepath.Join(dir, name+".html"), []byte(pageHTML), 0o600)
}

// TestTier2NoJS verifies that the server-rendered paste creation form is usable
// in a real browser with script execution disabled.
func TestTier2NoJS(t *testing.T) {
	base := baseURL(t)
	browserBase := browserBaseURL(base)
	ctx, cancel := browserContext(t)
	defer cancel()
	var html string
	err := chromedp.Run(ctx,
		emulation.SetScriptExecutionDisabled(true),
		chromedp.Navigate(browserBase+"/create"),
		chromedp.OuterHTML("html", &html),
	)
	if err != nil {
		t.Fatalf("load create page without JavaScript: %v", err)
	}
	if !strings.Contains(html, `id="paste-form"`) || !strings.Contains(html, `name="content"`) {
		t.Fatalf("no-JS page is missing the server-rendered paste form")
	}
	if err := dismissCookieConsent(ctx); err != nil {
		t.Fatalf("decline cookie consent without JavaScript: %v", err)
	}
	content := "e2e browser no javascript paste"
	title := "e2e-nojs-unlisted"
	var viewLink, renderedMarkup string
	var ownerToken string
	err = chromedp.Run(ctx,
		chromedp.SetValue(`#title`, title, chromedp.ByQuery),
		chromedp.SetValue(`#language`, "go", chromedp.ByQuery),
		chromedp.SetValue(`#expires`, "1h", chromedp.ByQuery),
		chromedp.SetValue(`#visibility`, "1", chromedp.ByQuery),
		chromedp.SetValue(`#burn_after`, "2", chromedp.ByQuery),
		chromedp.SendKeys(`#content`, content),
		chromedp.Click(`#paste-form button[data-js-action="submit-loading"]`),
	)
	if err != nil {
		t.Fatalf("submit create form without JavaScript: %v", err)
	}
	waitCtx, waitCancel := context.WithTimeout(ctx, 20*time.Second)
	err = chromedp.Run(waitCtx,
		chromedp.WaitVisible(`#paste-code`, chromedp.ByQuery),
		chromedp.WaitVisible(`#created-owner-token-value`, chromedp.ByQuery),
	)
	waitCancel()
	if err != nil {
		_ = chromedp.Run(ctx, chromedp.OuterHTML("html", &html))
		t.Fatalf("create paste without JavaScript: %v; page=%s", err, html)
	}
	if err := chromedp.Run(ctx,
		chromedp.Location(&viewLink),
		chromedp.Text(`#paste-code`, &html, chromedp.ByQuery),
		chromedp.OuterHTML(`#paste-code`, &renderedMarkup, chromedp.ByQuery),
		chromedp.Text(`#created-owner-token-value`, &ownerToken, chromedp.ByQuery),
	); err != nil {
		t.Fatalf("read no-JS created paste page: %v", err)
	}
	viewURL, err := url.Parse(viewLink)
	if err != nil {
		t.Fatalf("parse created paste URL: %v", err)
	}
	if !strings.HasPrefix(viewURL.Path, "/pastes/") || strings.TrimPrefix(viewURL.Path, "/pastes/") == "" {
		t.Fatalf("no-JS creation redirected to %q, want /pastes/{id}", viewURL.Path)
	}
	if !strings.Contains(html, content) {
		t.Fatalf("no-JS paste view is missing created content: %s", html)
	}
	if !strings.Contains(renderedMarkup, "<span") {
		t.Errorf("no-JS paste view did not render server-side syntax highlighting: %s", html)
	}
	pasteID := viewURL.Path[strings.LastIndex(viewURL.Path, "/")+1:]
	recentResp, err := client().Get(base + "/recent?search=" + url.QueryEscape(title))
	if err != nil {
		t.Fatalf("search recent pastes for unlisted title: %v", err)
	}
	recentHTML, readErr := io.ReadAll(recentResp.Body)
	recentResp.Body.Close()
	if readErr != nil {
		t.Fatalf("read recent paste results: %v", readErr)
	}
	if recentResp.StatusCode != http.StatusOK || strings.Contains(string(recentHTML), pasteID) {
		t.Errorf("unlisted paste appeared in recent results: status=%d", recentResp.StatusCode)
	}
	if strings.TrimSpace(ownerToken) == "" {
		t.Fatal("no-JS create flow did not display the newly issued primary token")
	}

	if err := chromedp.Run(ctx,
		chromedp.Navigate(browserBase+viewURL.Path+"/delete"),
		chromedp.WaitReady("body", chromedp.ByQuery),
		chromedp.OuterHTML("html", &html),
	); err != nil {
		t.Fatalf("open owner-token management form without JavaScript: %v", err)
	}
	if !strings.Contains(html, `action="/pastes/`) || !strings.Contains(html, `name="csrf_token"`) {
		t.Fatal("no-JS delete form omitted its route or CSRF field")
	}
}

func TestTier2OwnerTokenManagementFormsWithoutJavaScript(t *testing.T) {
	base := baseURL(t)
	_, primary := createPaste(t, base, map[string]interface{}{"content": "tier 2 owner token forms"})
	formClient, csrf := csrfClient(t, base, primary)
	formClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	postForm := func(path string, values url.Values, token string) (*http.Response, []byte) {
		t.Helper()
		values.Set("csrf_token", csrf)
		req, err := http.NewRequest(http.MethodPost, base+path, strings.NewReader(values.Encode()))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "text/html")
		req.Header.Set("User-Agent", "Mozilla/5.0 cairnbin-e2e")
		addCSRFToken(req, csrf)
		req.AddCookie(&http.Cookie{Name: "cairnbin_owner_token_karmassz", Value: token})
		resp, err := formClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp, body
	}
	consumeView := func(resp *http.Response, owner string) (*http.Response, []byte) {
		t.Helper()
		if resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("token action status=%d, want 303", resp.StatusCode)
		}
		var viewCookie *http.Cookie
		for _, cookie := range resp.Cookies() {
			if cookie.Name == "cairnbin_token_view" {
				viewCookie = cookie
			} else if cookie.Name == "cairnbin_owner_token_karmassz" {
				owner = cookie.Value
			}
		}
		if viewCookie == nil || !viewCookie.Secure || !viewCookie.HttpOnly || viewCookie.SameSite != http.SameSiteStrictMode || viewCookie.MaxAge != 60 {
			t.Fatalf("token view cookie does not meet one-use requirements: %#v", viewCookie)
		}
		req, err := http.NewRequest(http.MethodGet, base+"/server/preferences/tokens", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Accept", "text/html")
		req.AddCookie(&http.Cookie{Name: "cairnbin_owner_token_karmassz", Value: owner})
		req.AddCookie(viewCookie)
		view, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer view.Body.Close()
		page, err := io.ReadAll(view.Body)
		if err != nil {
			t.Fatal(err)
		}
		return view, page
	}
	revealed, body := postForm("/server/preferences/token/reveal", url.Values{}, primary)
	revealedPage, body := consumeView(revealed, primary)
	if revealedPage.StatusCode != http.StatusOK || revealedPage.Header.Get("Cache-Control") != "no-store" || extractRawOwnerToken(body) != primary {
		t.Fatalf("no-JS primary reveal failed: status=%d", revealedPage.StatusCode)
	}
	created, body := postForm("/server/preferences/tokens", url.Values{"name": {"tier2-automation"}, "expires": {"7d"}}, primary)
	createdPage, body := consumeView(created, primary)
	linked := extractRawOwnerToken(body)
	linkedID := extractLinkedTokenID(body)
	if createdPage.StatusCode != http.StatusOK || linked == "" || linked == primary || linkedID == "" {
		t.Fatalf("no-JS linked-token creation failed: status=%d path=%q fragment=%q token_present=%t is_primary=%t token_id=%q token_card=%t reveal_form=%t body_bytes=%d", createdPage.StatusCode, createdPage.Request.URL.Path, createdPage.Request.URL.Fragment, linked != "", linked == primary, linkedID, strings.Contains(string(body), `id="token-`), strings.Contains(string(body), `/reveal`), len(body))
	}
	revealedLinked, body := postForm("/server/preferences/tokens/"+linkedID+"/reveal", url.Values{}, primary)
	revealedLinkedPage, body := consumeView(revealedLinked, primary)
	if revealedLinkedPage.StatusCode != http.StatusOK || extractRawOwnerToken(body) != linked {
		t.Fatalf("no-JS linked-token reveal failed: status=%d", revealedLinkedPage.StatusCode)
	}
	rotatedLinked, body := postForm("/server/preferences/tokens/"+linkedID+"/rotate", url.Values{}, primary)
	rotatedLinkedPage, body := consumeView(rotatedLinked, primary)
	newLinked := extractRawOwnerToken(body)
	if rotatedLinkedPage.StatusCode != http.StatusOK || newLinked == "" || newLinked == linked {
		t.Fatalf("no-JS linked-token rotation failed: status=%d", rotatedLinkedPage.StatusCode)
	}
	rotated, body := postForm("/server/preferences/token/rotate", url.Values{}, primary)
	rotatedPage, body := consumeView(rotated, primary)
	newPrimary := extractRawOwnerToken(body)
	if rotatedPage.StatusCode != http.StatusOK || newPrimary == "" || newPrimary == primary {
		t.Fatalf("no-JS primary rotation failed: status=%d", rotatedPage.StatusCode)
	}
}

func TestTier3OwnerTokenManagementWithJavaScript(t *testing.T) {
	base := baseURL(t)
	id, primary := createPaste(t, base, map[string]interface{}{"content": "tier 3 owner token browser flow"})
	ctx, cancel := browserContext(t)
	defer cancel()
	if err := chromedp.Run(ctx,
		network.Enable(),
		chromedp.Navigate(base+"/remove/"+id),
		chromedp.WaitReady("body", chromedp.ByQuery),
	); err != nil {
		t.Fatalf("open owner-token page in browser: %v", err)
	}
	setOwnerCookie := func() {
		t.Helper()
		if err := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
			return network.SetCookie("cairnbin_owner_token_karmassz", primary).WithURL(base).WithSecure(false).Do(ctx)
		})); err != nil {
			t.Fatalf("set browser owner cookie: %v", err)
		}
		if err := chromedp.Run(ctx,
			chromedp.Navigate(base+"/server/preferences/tokens"),
			chromedp.WaitReady("body", chromedp.ByQuery),
		); err != nil {
			t.Fatalf("refresh owner-token page after setting cookie: %v", err)
		}
	}
	post := func(path string, values map[string]string) (int, []byte) {
		t.Helper()
		setOwnerCookie()
		pathJSON, _ := json.Marshal(path)
		valuesJSON, _ := json.Marshal(values)
		expression := fmt.Sprintf(`(async()=>{const csrf=document.querySelector('[name="csrf_token"]')?.value;if(!csrf)throw new Error('CSRF token missing');const r=await fetch(%s,{method:'POST',redirect:'manual',credentials:'same-origin',headers:{'Content-Type':'application/x-www-form-urlencoded','X-CSRF-Token':csrf},body:new URLSearchParams(%s)});return JSON.stringify({status:r.status,body:await r.text()})})()`, pathJSON, valuesJSON)
		var encoded string
		if err := chromedp.Run(ctx, chromedp.Evaluate(expression, &encoded, func(params *runtime.EvaluateParams) *runtime.EvaluateParams {
			return params.WithAwaitPromise(true)
		})); err != nil {
			t.Fatalf("JavaScript POST %s: %v", path, err)
		}
		var result struct {
			Status int    `json:"status"`
			Body   string `json:"body"`
		}
		if err := json.Unmarshal([]byte(encoded), &result); err != nil {
			t.Fatalf("decode JavaScript POST %s response: %v", path, err)
		}
		return result.Status, []byte(result.Body)
	}
	status, _ := post("/server/preferences/token/reveal", map[string]string{})
	if status != 0 {
		t.Fatalf("browser primary reveal failed: status=%d", status)
	}
	status, _ = post("/server/preferences/tokens", map[string]string{"name": "tier3-browser", "expires": "7d"})
	if status != 0 {
		t.Fatalf("browser linked-token creation failed: status=%d", status)
	}
	var tokenForms string
	setOwnerCookie()
	if err := chromedp.Run(ctx,
		chromedp.Navigate(base+"/server/preferences/tokens"),
		chromedp.WaitReady("body", chromedp.ByQuery),
		chromedp.Evaluate(`Array.from(document.querySelectorAll('form')).map(form=>form.action).join("\n")`, &tokenForms),
	); err != nil {
		t.Fatalf("read browser token management forms: %v", err)
	}
	linkedID := extractLinkedTokenID([]byte(tokenForms))
	if linkedID == "" {
		t.Fatalf("browser linked-token creation failed: status=%d", status)
	}
	status, _ = post("/server/preferences/tokens/"+linkedID+"/rotate", map[string]string{})
	if status != 0 {
		t.Fatalf("browser linked-token rotation failed: status=%d", status)
	}
}

func extractLinkedTokenID(body []byte) string {
	const marker = "/server/preferences/tokens/"
	value := string(body)
	for offset := 0; offset < len(value); {
		index := strings.Index(value[offset:], marker)
		if index < 0 {
			return ""
		}
		start := offset + index + len(marker)
		endOffset := strings.IndexByte(value[start:], '/')
		if endOffset > 0 {
			id := value[start : start+endOffset]
			if validPublicTokenID(id) {
				return id
			}
		}
		offset = start
	}
	return ""
}

func validPublicTokenID(id string) bool {
	if len(id) != 36 || id[8] != '-' || id[13] != '-' || id[18] != '-' || id[23] != '-' || id[14] != '4' {
		return false
	}
	if !strings.ContainsRune("89ab", rune(id[19])) {
		return false
	}
	for i, char := range id {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			continue
		}
		if !(char >= '0' && char <= '9' || char >= 'a' && char <= 'f') {
			return false
		}
	}
	return true
}

func extractRawOwnerToken(body []byte) string {
	const prefix = "own_"
	for offset := 0; ; {
		index := strings.Index(string(body[offset:]), prefix)
		if index < 0 {
			return ""
		}
		start := offset + index
		end := start + len(prefix) + 32
		if end <= len(body) {
			candidate := string(body[start:end])
			valid := true
			for _, char := range candidate[len(prefix):] {
				if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9') {
					valid = false
					break
				}
			}
			if valid {
				return candidate
			}
		}
		offset = start + len(prefix)
		if offset >= len(body) {
			return ""
		}
	}
}

func TestTier2PasteViewsWithoutJavaScript(t *testing.T) {
	base := baseURL(t)
	id, _ := createPaste(t, base, map[string]interface{}{"content": "tier 2 paste views without JavaScript", "expires_in": "never"})
	ctx, cancel := browserContext(t)
	defer cancel()
	var rendered string
	for _, path := range []string{"/" + id, "/emb/" + id, "/qr/" + id} {
		if err := chromedp.Run(ctx,
			emulation.SetScriptExecutionDisabled(true),
			chromedp.Navigate(base+path),
			chromedp.WaitReady("body", chromedp.ByQuery),
			chromedp.OuterHTML("html", &rendered),
		); err != nil {
			t.Fatalf("render %s without JavaScript: %v", path, err)
		}
		want := "tier 2 paste views without JavaScript"
		if strings.HasPrefix(path, "/qr/") {
			want = "/qr/" + id + "/image"
		}
		if !strings.Contains(rendered, want) {
			t.Errorf("%s omitted expected server-rendered content %q", path, want)
		}
	}
	for _, path := range []string{"/raw/" + id, "/dl/" + id, "/qr/" + id + "/image"} {
		resp, err := client().Get(base + path)
		if err != nil {
			t.Errorf("GET %s without JavaScript: %v", path, err)
			continue
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || len(body) == 0 {
			t.Errorf("GET %s without JavaScript status/body = %d/%d", path, resp.StatusCode, len(body))
		}
	}
}

func TestTier2PasteExpiryAndBurnWithoutJavaScript(t *testing.T) {
	base := baseURL(t)
	burnID, _ := createPaste(t, base, map[string]interface{}{"content": "tier 2 burn after one read", "burn_after": 1, "expires_in": "never"})
	expiredID, _ := createPaste(t, base, map[string]interface{}{"content": "tier 2 expired paste", "expires_in": "1"})
	time.Sleep(2 * time.Second)
	ctx, cancel := browserContext(t)
	defer cancel()
	var rendered string
	if err := chromedp.Run(ctx,
		emulation.SetScriptExecutionDisabled(true),
		chromedp.Navigate(base+"/"+burnID),
		chromedp.WaitVisible(`#paste-code`, chromedp.ByQuery),
		chromedp.Text(`#paste-code`, &rendered, chromedp.ByQuery),
	); err != nil || !strings.Contains(rendered, "tier 2 burn after one read") {
		t.Fatalf("first no-JS burn paste read = %q, err=%v", rendered, err)
	}
	if err := chromedp.Run(ctx,
		chromedp.Navigate(base+"/"+burnID),
		chromedp.WaitReady("body", chromedp.ByQuery),
		chromedp.OuterHTML("html", &rendered),
	); err != nil || !strings.Contains(rendered, "404") {
		t.Fatalf("second no-JS burn paste read did not show 404, err=%v", err)
	}
	expiredResp, err := client().Get(base + "/raw/" + expiredID)
	if err != nil {
		t.Fatal(err)
	}
	expiredResp.Body.Close()
	if expiredResp.StatusCode != http.StatusNotFound && expiredResp.StatusCode != http.StatusGone {
		t.Errorf("expired no-JS paste status = %d, want 404/410", expiredResp.StatusCode)
	}
}

func TestTier2OptionalTorUnavailable(t *testing.T) {
	base := baseURL(t)
	ctx, cancel := browserContext(t)
	defer cancel()
	var featureHTML string
	if err := chromedp.Run(ctx,
		emulation.SetScriptExecutionDisabled(true),
		chromedp.Navigate(base+"/server/healthz"),
		chromedp.OuterHTML(".feature-list", &featureHTML, chromedp.ByQuery),
	); err != nil {
		t.Fatalf("load health page without JavaScript: %v", err)
	}
	if !strings.Contains(featureHTML, "Tor") || !strings.Contains(featureHTML, "feature-disabled") {
		t.Fatalf("health page did not show Tor as unavailable without JavaScript: %s", featureHTML)
	}
}

func TestTier2RecentSearchWithoutJavaScript(t *testing.T) {
	base := baseURL(t)
	targetID, _ := createPaste(t, base, map[string]interface{}{"content": "no-js recent fixture", "title": "e2e-nojs-recent-target", "expires_in": "never"})
	ctx, cancel := browserContext(t)
	defer cancel()
	var pageHTML string
	if err := chromedp.Run(ctx,
		emulation.SetScriptExecutionDisabled(true),
		chromedp.Navigate(base+"/recent"),
		chromedp.SetValue(`#recent-search`, "e2e-nojs-recent-target", chromedp.ByQuery),
		chromedp.SetValue(`#recent-sort`, "name", chromedp.ByQuery),
		chromedp.SetValue(`#recent-order`, "asc", chromedp.ByQuery),
		chromedp.Click(`.search-form-row button[type="submit"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`a[href="/pastes/`+targetID+`"]`, chromedp.ByQuery),
		chromedp.OuterHTML("html", &pageHTML),
	); err != nil {
		t.Fatalf("submit recent search without JavaScript: %v", err)
	}
	if !strings.Contains(pageHTML, "e2e-nojs-recent-target") || !hasSelectedOption(pageHTML, "sort", "name") || !hasSelectedOption(pageHTML, "order", "asc") {
		t.Fatal("no-JS recent search did not render its result and selected filters")
	}
}

// TestTier3FullBrowser checks the home page and all resources it loads for
// browser console errors and failed network requests.
func TestTier3FullBrowser(t *testing.T) {
	base := baseURL(t)
	browserBase := browserBaseURL(base)
	ctx, cancel := browserContext(t)
	defer cancel()
	var failures []string
	var failuresMu sync.Mutex
	requestURLs := make(map[network.RequestID]string)
	manualThemeRedirects := make(map[network.RequestID]bool)
	chromedp.ListenTarget(ctx, func(event any) {
		var failure string
		switch e := event.(type) {
		case *runtime.EventExceptionThrown:
			failure = e.ExceptionDetails.Text
		case *runtime.EventConsoleAPICalled:
			if e.Type == runtime.APITypeError {
				for _, arg := range e.Args {
					failure += " " + arg.Value.String()
				}
			}
		case *network.EventRequestWillBeSent:
			failuresMu.Lock()
			if e.RedirectResponse != nil && e.RedirectResponse.Status == http.StatusSeeOther && strings.HasSuffix(requestURLs[e.RequestID], "/server/preferences") {
				manualThemeRedirects[e.RequestID] = true
			}
			requestURLs[e.RequestID] = e.Request.URL
			failuresMu.Unlock()
		case *network.EventLoadingFailed:
			failuresMu.Lock()
			requestURL := requestURLs[e.RequestID]
			manualThemeRedirect := manualThemeRedirects[e.RequestID]
			delete(manualThemeRedirects, e.RequestID)
			failuresMu.Unlock()
			if !(manualThemeRedirect && e.ErrorText == "net::ERR_ABORTED" && requestURL == browserBase+"/") && !strings.Contains(requestURL, "example.invalid/") {
				failure = fmt.Sprintf("%s (%s)", e.ErrorText, requestURL)
			}
		case *network.EventResponseReceived:
			if e.Type != network.ResourceTypeDocument && e.Response.Status >= 400 {
				failure = fmt.Sprintf("%s returned %v", e.Response.URL, e.Response.Status)
			}
		}
		if failure != "" {
			failuresMu.Lock()
			failures = append(failures, failure)
			failuresMu.Unlock()
		}
	})
	var html string
	err := chromedp.Run(ctx,
		network.Enable(),
		chromedp.Navigate(browserBase+"/"),
		chromedp.WaitReady("body", chromedp.ByQuery),
		chromedp.Sleep(500*time.Millisecond),
		chromedp.OuterHTML("html", &html),
	)
	if err != nil {
		t.Fatalf("load home page in browser: %v", err)
	}
	if !strings.Contains(html, `href="/create"`) {
		t.Fatal("home page is missing the server-rendered create link")
	}
	if err := acceptCookieConsent(ctx); err != nil {
		t.Fatalf("accept cookie preferences in browser: %v", err)
	}
	if err := chromedp.Run(ctx,
		chromedp.Navigate(browserBase+"/create"),
		chromedp.WaitVisible(`#paste-form`, chromedp.ByQuery),
		chromedp.OuterHTML("html", &html),
	); err != nil {
		t.Fatalf("load create page in browser: %v", err)
	}
	if !strings.Contains(html, `name="content"`) {
		t.Fatal("create page is missing the server-rendered paste content field")
	}
	var englishTitle, spanishTitle, localeHTML string
	if err := chromedp.Run(ctx,
		chromedp.Navigate(browserBase+"/create?lang=en"),
		chromedp.Evaluate(`document.querySelector(".page-title").textContent.trim()`, &englishTitle),
		chromedp.Navigate(browserBase+"/create?lang=es"),
		chromedp.Evaluate(`document.querySelector(".page-title").textContent.trim()`, &spanishTitle),
		chromedp.OuterHTML("html", &localeHTML),
	); err != nil {
		t.Errorf("switch browser locale: %v", err)
	} else if englishTitle == "" || spanishTitle == "" || englishTitle == spanishTitle || !strings.Contains(localeHTML, `lang="es"`) {
		t.Errorf("browser locale did not change a rendered string: en=%q es=%q", englishTitle, spanishTitle)
	}
	var darkBackground, lightBackground, autoBackground string
	var themeURLBefore, themeURLAfter string
	var lightThemeApplied, autoThemeApplied, darkThemeApplied bool
	if err := chromedp.Run(ctx,
		chromedp.Navigate(browserBase+"/"),
		chromedp.Location(&themeURLBefore),
		chromedp.Evaluate(`getComputedStyle(document.documentElement).getPropertyValue("--color-bg").trim()`, &darkBackground),
		chromedp.Click(`[data-theme-toggle]`, chromedp.ByQuery),
		chromedp.Poll(`document.documentElement.classList.contains('theme-light')`, &lightThemeApplied, chromedp.WithPollingTimeout(5*time.Second)),
		chromedp.Evaluate(`getComputedStyle(document.documentElement).getPropertyValue("--color-bg").trim()`, &lightBackground),
		emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: "light"}}),
		chromedp.Click(`[data-theme-toggle]`, chromedp.ByQuery),
		chromedp.Poll(`document.documentElement.classList.contains('theme-auto')`, &autoThemeApplied, chromedp.WithPollingTimeout(5*time.Second)),
		chromedp.Evaluate(`getComputedStyle(document.documentElement).getPropertyValue("--color-bg").trim()`, &autoBackground),
		chromedp.Click(`[data-theme-toggle]`, chromedp.ByQuery),
		chromedp.Poll(`document.documentElement.classList.contains('theme-dark')`, &darkThemeApplied, chromedp.WithPollingTimeout(5*time.Second)),
		chromedp.Location(&themeURLAfter),
	); err != nil {
		t.Errorf("cycle browser themes without page navigation: %v", err)
	} else if themeURLBefore != themeURLAfter || !lightThemeApplied || !autoThemeApplied || !darkThemeApplied || darkBackground == "" || lightBackground == "" || autoBackground == "" || darkBackground == lightBackground {
		t.Errorf("browser theme cycle did not update in place: url=%q→%q dark=%q light=%q auto=%q", themeURLBefore, themeURLAfter, darkBackground, lightBackground, autoBackground)
	}
	var notFoundHTML string
	if err := chromedp.Run(ctx,
		chromedp.Navigate(browserBase+"/missing-e2e-browser-route"),
		chromedp.OuterHTML("html", &notFoundHTML),
	); err != nil {
		t.Errorf("load themed 404 page in browser: %v", err)
	} else if !strings.Contains(notFoundHTML, "404") || !strings.Contains(notFoundHTML, "theme-") || strings.Contains(strings.ToLower(notFoundHTML), "goroutine ") {
		t.Errorf("browser 404 page was not themed or exposed a stack trace")
	}
	const browserFormContent = "e2e tier 3 browser form paste"
	var formPasteLink string
	if err := chromedp.Run(ctx,
		chromedp.Navigate(browserBase+"/create"),
		chromedp.WaitVisible(`#paste-form`, chromedp.ByQuery),
		chromedp.SendKeys(`#content`, browserFormContent),
		chromedp.Click(`#paste-form button[data-js-action="submit-loading"]`),
		chromedp.WaitVisible(`#paste-code`, chromedp.ByQuery),
		chromedp.Location(&formPasteLink),
	); err != nil {
		t.Fatalf("create paste through full browser form: %v", err)
	}
	formPasteURL, err := url.Parse(formPasteLink)
	if err != nil {
		t.Fatalf("parse full browser create link %q: %v", formPasteLink, err)
	}
	if err := chromedp.Run(ctx,
		chromedp.Navigate(browserBase+formPasteURL.EscapedPath()),
		chromedp.WaitVisible(`#paste-code`, chromedp.ByQuery),
		chromedp.Text(`#paste-code`, &html, chromedp.ByQuery),
	); err != nil {
		t.Fatalf("view paste created through full browser form: %v", err)
	} else if !strings.Contains(html, browserFormContent) {
		t.Errorf("browser-created paste view omitted its content: %q", html)
	}
	formPasteID := strings.TrimPrefix(formPasteURL.Path, "/pastes/")
	if formPasteID == formPasteURL.Path || formPasteID == "" {
		t.Fatalf("browser-created paste URL has unexpected path %q", formPasteURL.Path)
	}
	deleteCtx, deleteCancel := context.WithTimeout(ctx, 20*time.Second)
	defer deleteCancel()
	if err := chromedp.Run(deleteCtx,
		chromedp.Navigate(browserBase+"/pastes/"+formPasteID+"/delete"),
		chromedp.WaitVisible(`#confirm-form`, chromedp.ByQuery),
		chromedp.Evaluate(`document.querySelector("#confirm-form").requestSubmit()`, nil),
		chromedp.WaitVisible(`#confirm-dialog[open]`, chromedp.ByQuery),
		chromedp.Click(`#confirm-dialog-confirm`, chromedp.ByQuery),
		chromedp.WaitVisible("[role=\"status\"] #deleted-title", chromedp.ByQuery),
	); err != nil {
		_ = chromedp.Run(ctx, chromedp.OuterHTML("html", &html))
		t.Fatalf("delete browser-created paste with cookie-backed authorization: %v; page=%s", err, html)
	}
	for _, page := range []string{"/recent", "/server/about", "/server/help", "/server/privacy", "/server/terms", "/server/docs/swagger", "/server/docs/graphql"} {
		if err := chromedp.Run(ctx,
			chromedp.Navigate(browserBase+page),
			chromedp.WaitReady("body", chromedp.ByQuery),
			chromedp.Evaluate(`document.title`, &html),
		); err != nil {
			t.Errorf("load %s in browser: %v", page, err)
		} else if strings.TrimSpace(html) == "" {
			t.Errorf("%s rendered without a page title", page)
		}
		if page == "/server/docs/swagger" {
			var specURL string
			if err := chromedp.Run(ctx, chromedp.Evaluate(`document.querySelector('#app')?.dataset.specUrl || ''`, &specURL)); err != nil {
				t.Errorf("read Swagger spec URL: %v", err)
			} else {
				parsedSpecURL, parseErr := url.Parse(specURL)
				if parseErr != nil || parsedSpecURL.IsAbs() || parsedSpecURL.Host != "" || parsedSpecURL.Path != "/api/swagger" {
					t.Errorf("Swagger spec URL is not a same-origin /api/swagger URL: %q", specURL)
				}
			}
		}
	}
	baseParsed, err := url.Parse(base)
	if err != nil {
		t.Fatalf("parse browser crawl base URL: %v", err)
	}
	queue := []string{"/"}
	visited := make(map[string]bool)
	for len(queue) > 0 {
		page := queue[0]
		queue = queue[1:]
		if visited[page] {
			continue
		}
		visited[page] = true
		if len(visited) > 200 {
			t.Fatal("full browser internal-link crawl exceeded 200 pages")
		}
		var links []string
		if err := chromedp.Run(ctx,
			chromedp.Navigate(browserBase+page),
			chromedp.WaitReady("body", chromedp.ByQuery),
			chromedp.Evaluate(`Array.from(document.querySelectorAll('a[href]')).map(a => a.href)`, &links),
		); err != nil {
			t.Errorf("browser crawl %s: %v", page, err)
			continue
		}
		for _, link := range links {
			ref, parseErr := url.Parse(link)
			if parseErr != nil {
				t.Errorf("parse browser link %q from %s: %v", link, page, parseErr)
				continue
			}
			dest := baseParsed.ResolveReference(ref)
			if dest.Scheme != baseParsed.Scheme || dest.Host != baseParsed.Host ||
				strings.HasPrefix(dest.Path, "/dl/") {
				continue
			}
			probe, probeErr := http.NewRequest(http.MethodGet, dest.String(), nil)
			if probeErr != nil {
				t.Errorf("build browser crawl request for %s: %v", dest, probeErr)
				continue
			}
			probe.Header.Set("Accept", "text/html")
			probeClient := *client()
			probeClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
			probeResp, probeErr := probeClient.Do(probe)
			if probeErr != nil {
				t.Errorf("probe browser crawl %s: %v", dest, probeErr)
				continue
			}
			contentType := probeResp.Header.Get("Content-Type")
			probeResp.Body.Close()
			if probeResp.StatusCode == http.StatusOK && strings.Contains(contentType, "text/html") {
				queue = append(queue, dest.RequestURI())
			}
		}
	}
	longUserAgent := "User-Agent: " + strings.Repeat("Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/130.0.0.0 Safari/537.36 ", 8)
	browserPasteContent := longUserAgent + "\nsecond browser paste line\nthird browser paste line"
	pasteID, _ := createPaste(t, base, map[string]interface{}{"content": browserPasteContent, "syntax": "text"})
	var lineNumbersJSON string
	if err := chromedp.Run(ctx,
		chromedp.Navigate(browserBase+"/"+pasteID),
		chromedp.WaitVisible(`#paste-code`, chromedp.ByQuery),
		chromedp.Text(`#paste-code`, &html, chromedp.ByQuery),
		chromedp.Evaluate(`(() => { const gutter = document.querySelector('#paste-code table tr:first-child td:first-child pre'); const code = document.querySelector('#paste-code table tr:first-child td:last-child pre'); if (!gutter || !code) return ''; const firstGlyph = root => { const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT); let node; while ((node = walker.nextNode())) { const index = node.textContent.search(/\S/); if (index >= 0) { const range = document.createRange(); range.setStart(node, index); range.setEnd(node, index + 1); return {text: node.textContent.slice(index), top: range.getBoundingClientRect().top}; } } return null; }; const number = firstGlyph(gutter); const source = firstGlyph(code); const rect = gutter.getBoundingClientRect(); return JSON.stringify({text: gutter.innerText, display: getComputedStyle(gutter).display, width: rect.width, firstLine: source?.text || '', firstLineTop: source?.top ?? -1, firstNumberTop: number?.top ?? -1}); })()`, &lineNumbersJSON),
	); err != nil {
		t.Fatalf("load created paste in full browser: %v", err)
	}
	if !strings.Contains(html, "User-Agent: Mozilla/5.0") || !strings.Contains(html, "third browser paste line") {
		t.Errorf("full browser paste content = %q, want all three lines", strings.TrimSpace(html))
	}
	var lineNumbers struct {
		Text           string  `json:"text"`
		Display        string  `json:"display"`
		Width          float64 `json:"width"`
		FirstLine      string  `json:"firstLine"`
		FirstLineTop   float64 `json:"firstLineTop"`
		FirstNumberTop float64 `json:"firstNumberTop"`
	}
	if err := json.Unmarshal([]byte(lineNumbersJSON), &lineNumbers); err != nil {
		t.Errorf("decode rendered paste line-number gutter %q: %v", lineNumbersJSON, err)
	} else if numbers := strings.Fields(lineNumbers.Text); len(numbers) != 3 || numbers[0] != "1" || numbers[1] != "2" || numbers[2] != "3" || lineNumbers.Display == "none" || lineNumbers.Width == 0 || !strings.HasPrefix(lineNumbers.FirstLine, "User-Agent:") || lineNumbers.FirstLineTop < 0 || lineNumbers.FirstNumberTop < 0 || math.Abs(lineNumbers.FirstLineTop-lineNumbers.FirstNumberTop) > 2 {
		t.Errorf("paste line-number gutter = %+v, want visible numbers 1, 2, and 3", lineNumbers)
	}
	var overflowDetails string
	var mobileNavigationState struct {
		Toggle         bool   `json:"toggle"`
		Checked        bool   `json:"checked"`
		Panel          bool   `json:"panel"`
		Visibility     string `json:"visibility"`
		BodyHas        bool   `json:"bodyHas"`
		SelectorOpen   bool   `json:"selectorOpen"`
		OverlayVisible bool   `json:"overlayVisible"`
		LinksMatch     bool   `json:"linksMatch"`
		FullHeight     bool   `json:"fullHeight"`
		Width          int    `json:"width"`
		Mobile         bool   `json:"mobile"`
	}
	if err := chromedp.Run(ctx,
		emulation.SetDeviceMetricsOverride(375, 812, 1, true),
		chromedp.Navigate(browserBase+"/"),
		chromedp.Evaluate(`JSON.stringify(Array.from(document.querySelectorAll('body *')).filter(el => !(el.closest('.nav-panel') && !document.querySelector('.nav-checkbox:checked'))).map(el => { const r = el.getBoundingClientRect(); return {tag: el.tagName, id: el.id, className: typeof el.className === 'string' ? el.className : '', left: Math.round(r.left), right: Math.round(r.right), width: Math.round(r.width), scrollWidth: el.scrollWidth, clientWidth: el.clientWidth}; }).filter(el => el.right > window.innerWidth || el.left < 0).slice(0, 20))`, &overflowDetails),
		chromedp.Click(`label[for="nav-toggle"]`, chromedp.ByQuery),
		chromedp.Evaluate(`(() => { const toggle = document.querySelector('#nav-toggle'); const panel = document.querySelector('#nav-panel'); const overlay = document.querySelector('.nav-overlay'); const desktopLinks = Array.from(document.querySelectorAll('#navigation .nav-link'), link => link.getAttribute('href')); const drawerLinks = Array.from(panel?.querySelectorAll('.nav-link') || [], link => link.getAttribute('href')); return {toggle: !!toggle, checked: !!toggle?.checked, panel: !!panel, visibility: panel ? getComputedStyle(panel).visibility : 'missing', bodyHas: document.body.matches(':has(.nav-checkbox:checked)'), selectorOpen: !!toggle?.checked && panel?.matches('.nav-checkbox:checked ~ .nav-panel') === true, overlayVisible: !!overlay && getComputedStyle(overlay).display !== 'none' && getComputedStyle(overlay).visibility === 'visible', linksMatch: JSON.stringify(desktopLinks) === JSON.stringify(drawerLinks), fullHeight: !!panel && panel.getBoundingClientRect().height >= window.innerHeight - 1, width: window.innerWidth, mobile: matchMedia('(max-width: 767px)').matches}; })()`, &mobileNavigationState),
	); err != nil {
		t.Errorf("check mobile layout: %v", err)
	} else if overflowDetails != "[]" {
		t.Errorf("home page has horizontal overflow at 375px viewport: %s", overflowDetails)
	}
	if !mobileNavigationState.Toggle || !mobileNavigationState.Checked || !mobileNavigationState.Panel || mobileNavigationState.Visibility != "visible" || !mobileNavigationState.SelectorOpen || !mobileNavigationState.OverlayVisible || !mobileNavigationState.LinksMatch || !mobileNavigationState.FullHeight || mobileNavigationState.Width != 375 || !mobileNavigationState.Mobile {
		t.Errorf("mobile navigation did not open at 375px: %+v", mobileNavigationState)
	}
	var desktopNavDisplay, desktopToggleDisplay string
	if err := chromedp.Run(ctx,
		emulation.SetDeviceMetricsOverride(1920, 1080, 1, false),
		chromedp.Navigate(browserBase+"/"),
		chromedp.WaitReady("body", chromedp.ByQuery),
		chromedp.Evaluate(`getComputedStyle(document.querySelector('#navigation')).display`, &desktopNavDisplay),
		chromedp.Evaluate(`getComputedStyle(document.querySelector('.nav-toggle')).display`, &desktopToggleDisplay),
	); err != nil {
		t.Errorf("check 1920px desktop navigation: %v", err)
	} else if desktopNavDisplay != "flex" || desktopToggleDisplay != "none" {
		t.Errorf("1920px navigation rendered as nav=%q toggle=%q, want nav=flex toggle=none", desktopNavDisplay, desktopToggleDisplay)
	}
	failuresMu.Lock()
	defer failuresMu.Unlock()
	if len(failures) > 0 {
		t.Errorf("browser reported console or network errors: %s", strings.Join(failures, "; "))
	}
}

func awaitE2EPromise(p *runtime.EvaluateParams) *runtime.EvaluateParams {
	return p.WithAwaitPromise(true)
}

func TestTier3ServiceWorkerRecoversFromStaleState(t *testing.T) {
	ctx, cancel := browserContext(t)
	defer cancel()
	base := "http://127.0.0.1"
	if err := chromedp.Run(ctx,
		network.Enable(),
		emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "display-mode", Value: "browser"}}),
		chromedp.Navigate(base+"/"),
	); err != nil {
		t.Fatalf("load E2E app origin: %v", err)
	}
	var originState struct {
		Origin string `json:"origin"`
		Secure bool   `json:"secure"`
		Caches string `json:"caches"`
	}
	if err := chromedp.Run(ctx, chromedp.Evaluate(`({origin: location.origin, secure: isSecureContext, caches: typeof caches})`, &originState)); err != nil {
		t.Fatalf("inspect E2E app origin: %v", err)
	}
	if !originState.Secure || originState.Caches != "object" {
		t.Fatalf("E2E app origin is not service-worker capable: %+v", originState)
	}
	if err := chromedp.Run(ctx,
		chromedp.Poll(`navigator.serviceWorker.getRegistrations().then(registrations => registrations.length === 0)`, nil),
		chromedp.Poll(`caches.keys().then(names => names.every(name => !name.startsWith('cairnbin-')))`, nil),
	); err != nil {
		t.Fatalf("wait for ordinary-tab cleanup before installing previous worker: %v", err)
	}
	var previousWorkerRegistered bool
	if err := chromedp.Run(ctx, chromedp.Evaluate(`navigator.serviceWorker.register('/sw.js?fixture=previous').then(() => true)`, &previousWorkerRegistered, awaitE2EPromise)); err != nil || !previousWorkerRegistered {
		t.Fatalf("install previous build worker: registered=%t error=%v", previousWorkerRegistered, err)
	}
	if err := chromedp.Run(ctx,
		chromedp.Poll(`navigator.serviceWorker.controller !== null`, nil),
		chromedp.Poll(`caches.keys().then(names => names.includes('cairnbin-cache-root-previous-build'))`, nil),
	); err != nil {
		t.Fatalf("previous build worker did not install and fill its cache: %v", err)
	}
	var installedScript page.ScriptIdentifier
	if err := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		var err error
		installedScript, err = page.AddScriptToEvaluateOnNewDocument(`Object.defineProperty(navigator, 'standalone', {value: true, configurable: true});`).Do(ctx)
		return err
	})); err != nil {
		t.Fatalf("emulate installed-app display mode: %v", err)
	}
	var firstBuild string
	if err := chromedp.Run(ctx, chromedp.Evaluate(`new URL(document.querySelector('script[src*="/static/js/app.js"]').src).searchParams.get('v')`, &firstBuild)); err != nil {
		t.Fatalf("read app build stamp after first load: %v", err)
	}
	if firstBuild == "" {
		t.Fatal("app.js has no build stamp after first load")
	}
	currentCache := "cairnbin-cache-root-" + firstBuild
	if err := chromedp.Run(ctx,
		chromedp.Reload(),
		chromedp.Poll(`(async () => { const registration = await navigator.serviceWorker.getRegistration(); return document.querySelector('[data-banner-update]') !== null || !!registration?.waiting; })()`, nil),
	); err != nil {
		t.Fatalf("current worker did not finish installing for recovery from the previous build: %v", err)
	}
	var updatePromptVisible bool
	if err := chromedp.Run(ctx, chromedp.Evaluate(`document.querySelector('[data-banner-update]') !== null`, &updatePromptVisible)); err != nil {
		t.Fatalf("check service worker update prompt: %v", err)
	}
	if updatePromptVisible {
		reloadComplete := make(chan struct{}, 1)
		chromedp.ListenTarget(ctx, func(event interface{}) {
			if _, ok := event.(*page.EventLoadEventFired); ok {
				select {
				case reloadComplete <- struct{}{}:
				default:
				}
			}
		})
		if err := chromedp.Run(ctx, chromedp.Click(`[data-banner-update]`, chromedp.ByQuery)); err != nil {
			t.Fatalf("accept current service worker update: %v", err)
		}
		select {
		case <-reloadComplete:
		case <-time.After(15 * time.Second):
			t.Fatal("accepted service worker update did not finish reloading the page")
		}
	} else if err := chromedp.Run(ctx, chromedp.Evaluate(`navigator.serviceWorker.getRegistration().then(registration => { registration.waiting?.postMessage({type: 'SKIP_WAITING'}); return true; })`, nil, awaitE2EPromise)); err != nil && !strings.Contains(err.Error(), "Cannot find context with specified id") {
		t.Fatalf("activate the accepted current worker: %v", err)
	}
	var workerState struct {
		Waiting    bool   `json:"waiting"`
		Active     string `json:"active"`
		Controller string `json:"controller"`
	}
	stateErr := chromedp.Run(ctx, chromedp.Evaluate(`navigator.serviceWorker.getRegistration().then(registration => ({waiting: registration.waiting !== null, active: registration.active?.state || '', controller: navigator.serviceWorker.controller?.state || ''}))`, &workerState, awaitE2EPromise))
	if err := chromedp.Run(ctx, chromedp.Poll(fmt.Sprintf(`(async () => { const names = await caches.keys(); return names.includes('%s') && !names.includes('cairnbin-cache-root-previous-build'); })()`, currentCache), nil)); err != nil {
		var cacheNames []string
		cacheErr := chromedp.Run(ctx, chromedp.Evaluate(`caches.keys()`, &cacheNames, awaitE2EPromise))
		t.Fatalf("wait for current worker takeover and stale-cache cleanup: %v (expected cache=%q worker=%+v cache names=%v cache error=%v state error=%v)", err, currentCache, workerState, cacheNames, cacheErr, stateErr)
	}
	var secondBuild string
	var cacheState struct {
		Names       []string `json:"names"`
		StaleExists bool     `json:"staleExists"`
	}
	if err := chromedp.Run(ctx, chromedp.Evaluate(`new URL(document.querySelector('script[src*="/static/js/app.js"]').src).searchParams.get('v')`, &secondBuild)); err != nil {
		t.Fatalf("read app build stamp after second load: %v", err)
	}
	if secondBuild != firstBuild {
		t.Fatalf("app build changed across two loads: first=%q second=%q", firstBuild, secondBuild)
	}
	if err := chromedp.Run(ctx, chromedp.Evaluate(`caches.keys().then(names => ({names, staleExists: names.includes('cairnbin-cache-root-previous-build')}))`, &cacheState, awaitE2EPromise)); err != nil {
		t.Fatalf("read service worker caches: %v", err)
	}
	if cacheState.StaleExists {
		t.Fatalf("previous build cache remains after recovery: %v", cacheState.Names)
	}
	if !slices.Contains(cacheState.Names, currentCache) {
		t.Fatalf("current build cache %q is missing: %v", currentCache, cacheState.Names)
	}

	if err := chromedp.Run(ctx, network.OverrideNetworkState(true, 0, 0, 0)); err != nil {
		t.Fatalf("disable browser network: %v", err)
	}
	time.Sleep(10 * time.Second)
	if err := chromedp.Run(ctx, network.OverrideNetworkState(false, 0, 0, 0)); err != nil {
		t.Fatalf("restore browser network after 10-second outage: %v", err)
	}
	if err := chromedp.Run(ctx, chromedp.Poll(`navigator.onLine && document.querySelector('main') !== null`, nil)); err != nil {
		t.Fatalf("page did not recover after network returned: %v", err)
	}

	if err := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		return page.RemoveScriptToEvaluateOnNewDocument(installedScript).Do(ctx)
	})); err != nil {
		t.Fatalf("restore ordinary-tab display mode: %v", err)
	}
	if err := chromedp.Run(ctx,
		chromedp.Reload(),
		chromedp.Poll(`navigator.serviceWorker.getRegistrations().then(registrations => registrations.length === 0)`, nil),
	); err != nil {
		t.Fatalf("ordinary tab did not remove its service worker: %v", err)
	}
	var appCachesRemain bool
	if err := chromedp.Run(ctx, chromedp.Evaluate(`caches.keys().then(names => names.some(name => name.startsWith('cairnbin-')))`, &appCachesRemain, awaitE2EPromise)); err != nil {
		t.Fatalf("ordinary tab did not remove app caches: %v", err)
	}
	if appCachesRemain {
		t.Fatal("ordinary tab left an app Cache API cache behind")
	}
}

func TestTier3PasteViewsWithJavaScript(t *testing.T) {
	base := baseURL(t)
	id, _ := createPaste(t, base, map[string]interface{}{"content": "tier 3 paste views with JavaScript", "expires_in": "never"})
	ctx, cancel := browserContext(t)
	defer cancel()
	var rendered string
	for _, path := range []string{"/" + id, "/emb/" + id, "/qr/" + id} {
		if err := chromedp.Run(ctx,
			chromedp.Navigate(base+path),
			chromedp.WaitReady("body", chromedp.ByQuery),
			chromedp.OuterHTML("html", &rendered),
		); err != nil {
			t.Fatalf("render %s with JavaScript: %v", path, err)
		}
		want := "tier 3 paste views with JavaScript"
		if strings.HasPrefix(path, "/qr/") {
			want = "/qr/" + id + "/image"
		}
		if !strings.Contains(rendered, want) {
			t.Errorf("%s omitted expected rendered content %q", path, want)
		}
	}
	for _, path := range []string{"/raw/" + id, "/dl/" + id, "/qr/" + id + "/image"} {
		resp, err := client().Get(base + path)
		if err != nil {
			t.Errorf("GET %s with JavaScript: %v", path, err)
			continue
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || len(body) == 0 {
			t.Errorf("GET %s with JavaScript status/body = %d/%d", path, resp.StatusCode, len(body))
		}
	}
}

func TestTier3LongLinePasteScrollsWithinViewport(t *testing.T) {
	base := baseURL(t)
	id, _ := createPaste(t, base, map[string]interface{}{
		"content": strings.Repeat("User-Agent: scanner with a long wrapped value ", 12) + "\nAccept: */*\nAccept-Encoding: gzip",
		"syntax":  "text",
	})
	ctx, cancel := browserContext(t)
	defer cancel()
	var layoutJSON string
	if err := chromedp.Run(ctx,
		emulation.SetDeviceMetricsOverride(320, 812, 1, false),
		chromedp.Navigate(base+"/"+id),
		chromedp.WaitVisible(`#paste-code`, chromedp.ByQuery),
		chromedp.Evaluate(`(() => { const block = document.querySelector('#paste-code'); const rect = block.getBoundingClientRect(); const cells = block.querySelector('table tr').querySelectorAll('td'); const gutter = cells[0].querySelector('pre'); const source = cells[1].querySelector('pre'); const lines = Array.from(source.querySelectorAll(':scope > code > span')); const nums = Array.from(gutter.querySelectorAll('span')); const line = lines[0]; const text = line && line.querySelector('span'); const wrapper = block.firstElementChild; const table = block.querySelector('table'); const offenders = Array.from(document.querySelectorAll('body *')).filter(el => !el.closest('.code-block') && !(el.closest('.nav-panel') && !document.querySelector('.nav-checkbox:checked'))).map(el => { const r = el.getBoundingClientRect(); return {tag: el.tagName, id: el.id, className: typeof el.className === 'string' ? el.className : '', left: Math.round(r.left), right: Math.round(r.right), width: Math.round(r.width)}; }).filter(el => el.right > window.innerWidth || el.left < 0).slice(0, 10); return JSON.stringify({innerWidth: window.innerWidth, documentWidth: document.documentElement.scrollWidth, left: rect.left, right: rect.right, scrollWidth: block.scrollWidth, clientWidth: block.clientWidth, overflowX: getComputedStyle(block).overflowX, sourceHeight: source.getBoundingClientRect().height, gutterHeight: gutter.getBoundingClientRect().height, lineCount: gutter.innerText.trim().split(/\s+/).length, sourceWhiteSpace: getComputedStyle(source).whiteSpace, lineWhiteSpace: line && getComputedStyle(line).whiteSpace, textWhiteSpace: text && getComputedStyle(text).whiteSpace, lineWidth: line && line.getBoundingClientRect().width, lineHeight: line && line.getBoundingClientRect().height, lineHeights: lines.map(item => item.getBoundingClientRect().height), sourceTops: lines.map(item => item.getBoundingClientRect().top), gutterTops: nums.map(item => item.getBoundingClientRect().top), textWidth: text && text.getBoundingClientRect().width, textScrollWidth: text && text.scrollWidth, sourceWidth: source.getBoundingClientRect().width, tableWidth: table.getBoundingClientRect().width, wrapperWidth: wrapper.getBoundingClientRect().width, offenders}); })()`, &layoutJSON),
	); err != nil {
		t.Fatalf("inspect long-line paste at 320px: %v", err)
	}
	var layout struct {
		InnerWidth      int       `json:"innerWidth"`
		DocumentWidth   int       `json:"documentWidth"`
		Left            float64   `json:"left"`
		Right           float64   `json:"right"`
		ScrollWidth     int       `json:"scrollWidth"`
		ClientWidth     int       `json:"clientWidth"`
		OverflowX       string    `json:"overflowX"`
		SourceHeight    float64   `json:"sourceHeight"`
		GutterHeight    float64   `json:"gutterHeight"`
		LineCount       int       `json:"lineCount"`
		SourceSpace     string    `json:"sourceWhiteSpace"`
		LineSpace       string    `json:"lineWhiteSpace"`
		TextSpace       string    `json:"textWhiteSpace"`
		LineWidth       float64   `json:"lineWidth"`
		LineHeight      float64   `json:"lineHeight"`
		LineHeights     []float64 `json:"lineHeights"`
		SourceTops      []float64 `json:"sourceTops"`
		GutterTops      []float64 `json:"gutterTops"`
		TextWidth       float64   `json:"textWidth"`
		TextScrollWidth float64   `json:"textScrollWidth"`
		SourceWidth     float64   `json:"sourceWidth"`
		TableWidth      float64   `json:"tableWidth"`
		WrapperWidth    float64   `json:"wrapperWidth"`
		Offenders       []struct {
			Tag       string `json:"tag"`
			ID        string `json:"id"`
			ClassName string `json:"className"`
			Left      int    `json:"left"`
			Right     int    `json:"right"`
			Width     int    `json:"width"`
		} `json:"offenders"`
	}
	if err := json.Unmarshal([]byte(layoutJSON), &layout); err != nil {
		t.Fatalf("decode long-line paste layout %q: %v", layoutJSON, err)
	}
	if layout.DocumentWidth > layout.InnerWidth || layout.Left < 0 || layout.Right > float64(layout.InnerWidth) {
		t.Errorf("long-line paste escapes the 320px viewport: %+v", layout)
	}
	if layout.ScrollWidth <= layout.ClientWidth || layout.OverflowX != "auto" {
		t.Errorf("long-line paste does not scroll inside its code block: %+v", layout)
	}
	if layout.LineCount != 3 || len(layout.SourceTops) != 3 || len(layout.GutterTops) != 3 || layout.SourceSpace != "pre" {
		t.Errorf("long source line shifted the line-number gutter: %+v", layout)
	} else {
		for i := range layout.SourceTops {
			if delta := layout.SourceTops[i] - layout.GutterTops[i]; delta < -2 || delta > 2 {
				t.Errorf("source line %d is vertically misaligned with its number: source=%v gutter=%v layout=%+v", i+1, layout.SourceTops[i], layout.GutterTops[i], layout)
			}
		}
	}
}

func TestTier3PasteExpiryAndBurnWithJavaScript(t *testing.T) {
	base := baseURL(t)
	burnID, _ := createPaste(t, base, map[string]interface{}{"content": "tier 3 burn after one read", "burn_after": 1, "expires_in": "never"})
	expiredID, _ := createPaste(t, base, map[string]interface{}{"content": "tier 3 expired paste", "expires_in": "1"})
	time.Sleep(2 * time.Second)
	ctx, cancel := browserContext(t)
	defer cancel()
	var rendered string
	if err := chromedp.Run(ctx,
		chromedp.Navigate(base+"/"+burnID),
		chromedp.WaitVisible(`#paste-code`, chromedp.ByQuery),
		chromedp.Text(`#paste-code`, &rendered, chromedp.ByQuery),
	); err != nil || !strings.Contains(rendered, "tier 3 burn after one read") {
		t.Fatalf("first browser burn paste read = %q, err=%v", rendered, err)
	}
	if err := chromedp.Run(ctx,
		chromedp.Navigate(base+"/"+burnID),
		chromedp.WaitReady("body", chromedp.ByQuery),
		chromedp.OuterHTML("html", &rendered),
	); err != nil || !strings.Contains(rendered, "404") {
		t.Fatalf("second browser burn paste read did not show 404, err=%v", err)
	}
	expiredResp, err := client().Get(base + "/raw/" + expiredID)
	if err != nil {
		t.Fatal(err)
	}
	expiredResp.Body.Close()
	if expiredResp.StatusCode != http.StatusNotFound && expiredResp.StatusCode != http.StatusGone {
		t.Errorf("expired browser paste status = %d, want 404/410", expiredResp.StatusCode)
	}
}

func TestTier3ThemedInternalServerError(t *testing.T) {
	base := baseURL(t)
	ctx, cancel := browserContext(t)
	defer cancel()
	var pageHTML string
	if err := chromedp.Run(ctx,
		network.Enable(),
		chromedp.Navigate(base+"/__e2e__/panic"),
		chromedp.WaitReady("body", chromedp.ByQuery),
		chromedp.OuterHTML("html", &pageHTML),
	); err != nil {
		t.Fatalf("load 500 page in browser: %v", err)
	}
	if !strings.Contains(pageHTML, "500") || !strings.Contains(pageHTML, "theme-") || strings.Contains(strings.ToLower(pageHTML), "goroutine ") {
		t.Fatal("browser 500 response was not a themed error page")
	}
}

func TestTier3OptionalTorUnavailable(t *testing.T) {
	base := baseURL(t)
	ctx, cancel := browserContext(t)
	defer cancel()
	var featureHTML string
	if err := chromedp.Run(ctx,
		network.Enable(),
		chromedp.Navigate(base+"/server/healthz"),
		chromedp.WaitReady("body", chromedp.ByQuery),
		chromedp.OuterHTML(".feature-list", &featureHTML, chromedp.ByQuery),
	); err != nil {
		t.Fatalf("load health page in browser: %v", err)
	}
	if !strings.Contains(featureHTML, "Tor") || !strings.Contains(featureHTML, "feature-disabled") {
		t.Fatalf("health page did not show Tor as unavailable: %s", featureHTML)
	}
}

func TestTier3HealthRefreshControlRespectsReducedMotion(t *testing.T) {
	base := baseURL(t)
	ctx, cancel := browserContext(t)
	defer cancel()
	var pressed, label string
	if err := chromedp.Run(ctx,
		emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "prefers-reduced-motion", Value: "reduce"}}),
		chromedp.Navigate(base+"/server/healthz"),
		chromedp.WaitVisible(".auto-refresh button", chromedp.ByQuery),
		chromedp.AttributeValue(".auto-refresh button", "aria-pressed", &pressed, nil, chromedp.ByQuery),
		chromedp.Text(".auto-refresh button", &label, chromedp.ByQuery),
	); err != nil {
		t.Fatalf("load reduced-motion health page: %v", err)
	}
	if pressed != "true" || label != "Resume" {
		t.Fatalf("reduced-motion refresh state = (%q, %q), want paused Resume", pressed, label)
	}
	if err := chromedp.Run(ctx,
		chromedp.Click(".auto-refresh button", chromedp.ByQuery),
		chromedp.Poll(`document.querySelector('.auto-refresh button')?.getAttribute('aria-pressed') === 'false'`, nil, chromedp.WithPollingTimeout(5*time.Second)),
		chromedp.AttributeValue(".auto-refresh button", "aria-pressed", &pressed, nil, chromedp.ByQuery),
		chromedp.Text(".auto-refresh button", &label, chromedp.ByQuery),
	); err != nil {
		t.Fatalf("resume health auto-refresh: %v", err)
	}
	if pressed != "false" || label != "Pause" {
		t.Fatalf("resumed refresh state = (%q, %q), want running Pause", pressed, label)
	}
}

func TestTier3HealthRefreshControlCanPause(t *testing.T) {
	base := baseURL(t)
	ctx, cancel := browserContext(t)
	defer cancel()
	var pressed, label string
	if err := chromedp.Run(ctx,
		chromedp.Navigate(base+"/server/healthz"),
		chromedp.WaitVisible(".auto-refresh button", chromedp.ByQuery),
		chromedp.AttributeValue(".auto-refresh button", "aria-pressed", &pressed, nil, chromedp.ByQuery),
		chromedp.Text(".auto-refresh button", &label, chromedp.ByQuery),
	); err != nil {
		t.Fatalf("load health page: %v", err)
	}
	if pressed != "false" || label != "Pause" {
		t.Fatalf("initial refresh state = (%q, %q), want running Pause", pressed, label)
	}
	if err := chromedp.Run(ctx,
		chromedp.Click(".auto-refresh button", chromedp.ByQuery),
		chromedp.Poll(`document.querySelector('.auto-refresh button')?.getAttribute('aria-pressed') === 'true'`, nil, chromedp.WithPollingTimeout(5*time.Second)),
		chromedp.AttributeValue(".auto-refresh button", "aria-pressed", &pressed, nil, chromedp.ByQuery),
		chromedp.Text(".auto-refresh button", &label, chromedp.ByQuery),
	); err != nil {
		t.Fatalf("pause health auto-refresh: %v", err)
	}
	if pressed != "true" || label != "Resume" {
		t.Fatalf("paused refresh state = (%q, %q), want paused Resume", pressed, label)
	}
}

func TestTier3RecentSearchAndSavedSort(t *testing.T) {
	base := baseURL(t)
	createPaste(t, base, map[string]interface{}{"content": "browser recent fixture", "title": "e2e-browser-recent-target", "expires_in": "never"})
	ctx, cancel := browserContext(t)
	defer cancel()
	var resultTitle, pageURL, savedPage string
	if err := chromedp.Run(ctx,
		network.SetCookie("cookie_consent", url.PathEscape(`{"essential":true,"preferences":true,"analytics":false,"timestamp":1}`)).WithURL(base).WithPath("/"),
		chromedp.Navigate(base+"/recent"),
		chromedp.SetValue(`#recent-search`, "e2e-browser-recent-target", chromedp.ByQuery),
		chromedp.SetValue(`#recent-sort`, "name", chromedp.ByQuery),
		chromedp.SetValue(`#recent-order`, "asc", chromedp.ByQuery),
		chromedp.SetValue(`#recent-limit`, "50", chromedp.ByQuery),
		chromedp.Click(`.search-form-row button[type="submit"]`, chromedp.ByQuery),
		chromedp.WaitVisible(`.result-item`, chromedp.ByQuery),
		chromedp.Text(`.result-title`, &resultTitle, chromedp.ByQuery),
		chromedp.Location(&pageURL),
		chromedp.Navigate(base+"/recent"),
		chromedp.OuterHTML("html", &savedPage),
	); err != nil {
		t.Fatalf("search recent pastes in browser: %v", err)
	}
	if !strings.Contains(resultTitle, "e2e-browser-recent-target") || !strings.Contains(pageURL, "sort=name") || !hasSelectedOption(savedPage, "sort", "name") || !hasSelectedOption(savedPage, "order", "asc") || !hasSelectedOption(savedPage, "limit", "50") {
		t.Fatalf("browser recent search/saved sort mismatch: title=%q URL=%q saved sort=%t order=%t limit=%t", resultTitle, pageURL, hasSelectedOption(savedPage, "sort", "name"), hasSelectedOption(savedPage, "order", "asc"), hasSelectedOption(savedPage, "limit", "50"))
	}
}

func TestTier3RegisteredPageRoutes(t *testing.T) {
	base := baseURL(t)
	req, err := http.NewRequest(http.MethodGet, base+"/debug/routes", nil)
	if err != nil {
		t.Fatalf("create debug route inventory request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+e2eOperatorToken)
	resp, err := client().Do(req)
	if err != nil {
		t.Fatalf("GET debug route inventory: %v", err)
	}
	var inventory struct {
		Data struct {
			Routes []struct {
				Method string `json:"method"`
				Route  string `json:"route"`
			} `json:"routes"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&inventory); err != nil {
		resp.Body.Close()
		t.Fatalf("decode debug route inventory: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(inventory.Data.Routes) == 0 {
		t.Fatalf("debug route inventory status/count = %d/%d", resp.StatusCode, len(inventory.Data.Routes))
	}

	ctx, cancel := browserContext(t)
	defer cancel()
	var failures []string
	var failuresMu sync.Mutex
	requestURLs := make(map[network.RequestID]string)
	chromedp.ListenTarget(ctx, func(event any) {
		var failure string
		switch e := event.(type) {
		case *runtime.EventExceptionThrown:
			failure = e.ExceptionDetails.Text
		case *runtime.EventConsoleAPICalled:
			if e.Type == runtime.APITypeError {
				for _, arg := range e.Args {
					failure += " " + arg.Value.String()
				}
			}
		case *network.EventRequestWillBeSent:
			failuresMu.Lock()
			requestURLs[e.RequestID] = e.Request.URL
			failuresMu.Unlock()
		case *network.EventLoadingFailed:
			failuresMu.Lock()
			requestURL := requestURLs[e.RequestID]
			failuresMu.Unlock()
			if !strings.Contains(requestURL, "example.invalid/") {
				failure = fmt.Sprintf("%s (%s)", e.ErrorText, requestURL)
			}
		case *network.EventResponseReceived:
			if e.Type != network.ResourceTypeDocument && e.Response.Status >= 400 {
				failure = fmt.Sprintf("%s returned %v", e.Response.URL, e.Response.Status)
			}
		}
		if failure != "" {
			failuresMu.Lock()
			failures = append(failures, failure)
			failuresMu.Unlock()
		}
	})
	if err := chromedp.Run(ctx, network.Enable()); err != nil {
		t.Fatalf("enable browser network events: %v", err)
	}

	baseParsed, err := url.Parse(base)
	if err != nil {
		t.Fatalf("parse base URL: %v", err)
	}
	visited := make(map[string]bool)
	if err := chromedp.Run(ctx, emulation.SetDeviceMetricsOverride(320, 812, 1, true)); err != nil {
		t.Fatalf("set mobile viewport for registered page conformance: %v", err)
	}
	for _, route := range inventory.Data.Routes {
		if route.Method != http.MethodGet || strings.Contains(route.Route, "*") {
			continue
		}
		path := route.Route
		for {
			start := strings.IndexByte(path, '{')
			if start < 0 {
				break
			}
			end := strings.IndexByte(path[start:], '}')
			if end < 0 {
				t.Fatalf("malformed route pattern %q", route.Route)
			}
			path = path[:start] + "e2e-unknown" + path[start+end+1:]
		}
		if visited[path] || strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/debug/") ||
			strings.HasPrefix(path, "/static/") || strings.HasPrefix(path, "/.well-known/") ||
			path == "/metrics" || strings.HasSuffix(path, ".txt") || path == "/server/healthz" ||
			path == "/__e2e__/panic" {
			continue
		}
		visited[path] = true
		if len(visited) > 200 {
			t.Fatal("registered browser-page crawl exceeded 200 routes")
		}
		pageURL := baseParsed.ResolveReference(&url.URL{Path: path})
		pageClient := *client()
		pageClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
		pageResp, err := pageClient.Get(pageURL.String())
		if err != nil {
			t.Errorf("request registered route %s: %v", path, err)
			continue
		}
		contentType := pageResp.Header.Get("Content-Type")
		statusCode := pageResp.StatusCode
		_, _ = io.Copy(io.Discard, pageResp.Body)
		pageResp.Body.Close()
		if statusCode >= http.StatusInternalServerError {
			t.Errorf("registered browser route %s returned %d", path, statusCode)
			continue
		}
		if statusCode >= http.StatusMultipleChoices || !strings.Contains(contentType, "text/html") {
			continue
		}
		var title string
		var overflowsViewport bool
		if err := chromedp.Run(ctx,
			chromedp.Navigate(pageURL.String()),
			chromedp.WaitReady("body", chromedp.ByQuery),
			chromedp.Evaluate(`document.title`, &title),
			chromedp.Evaluate(`document.documentElement.scrollWidth > window.innerWidth`, &overflowsViewport),
		); err != nil {
			t.Errorf("open registered browser page %s: %v", path, err)
			continue
		}
		if strings.TrimSpace(title) == "" {
			t.Errorf("registered browser page %s has no document title", path)
		}
		if overflowsViewport {
			t.Errorf("registered browser page %s overflows at a 320px viewport", path)
		}
	}
	var clipboardScript page.ScriptIdentifier
	if err := chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		var err error
		clipboardScript, err = page.AddScriptToEvaluateOnNewDocument(`Object.defineProperty(navigator, 'clipboard', {value: {writeText: async () => {}}, configurable: true});`).Do(ctx)
		return err
	})); err != nil {
		t.Fatalf("emulate clipboard support for the command layout check: %v", err)
	}
	defer func() {
		_ = chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
			return page.RemoveScriptToEvaluateOnNewDocument(clipboardScript).Do(ctx)
		}))
	}()
	for _, width := range []int{1024, 1200, 1440} {
		var layoutJSON string
		if err := chromedp.Run(ctx,
			emulation.SetDeviceMetricsOverride(int64(width), 900, 1, false),
			chromedp.Navigate(base+"/create"),
			chromedp.WaitVisible(".page-grid--aside", chromedp.ByQuery),
			chromedp.Evaluate(`(() => { const grid = document.querySelector('.page-grid--aside'); const main = grid?.querySelector('.page-grid-main'); const aside = grid?.querySelector('.page-grid-aside'); const mainRect = main?.getBoundingClientRect(); const asideRect = aside?.getBoundingClientRect(); const gridStyle = grid && getComputedStyle(grid); const labelErrors = Array.from(document.querySelectorAll('.form-group-label, th, dt')).filter(label => { const style = getComputedStyle(label); const rect = label.getBoundingClientRect(); const parent = label.parentElement.getBoundingClientRect(); return style.overflowWrap !== 'normal' || style.wordBreak !== 'normal' || rect.width + 1 < Math.min(128, parent.width) || rect.right > parent.right + 1; }).length; return JSON.stringify({grid: !!grid, main: !!main, aside: !!aside, columns: gridStyle?.gridTemplateColumns || '', mainRight: mainRect?.right || 0, asideLeft: asideRect?.left || 0, asideWidth: asideRect?.width || 0, asideRight: asideRect?.right || 0, gridRight: grid?.getBoundingClientRect().right || 0, labelErrors}); })()`, &layoutJSON),
		); err != nil {
			t.Errorf("measure create editor layout at %dpx: %v", width, err)
			continue
		}
		var layout struct {
			Grid        bool    `json:"grid"`
			Main        bool    `json:"main"`
			Aside       bool    `json:"aside"`
			Columns     string  `json:"columns"`
			MainRight   float64 `json:"mainRight"`
			AsideLeft   float64 `json:"asideLeft"`
			AsideWidth  float64 `json:"asideWidth"`
			AsideRight  float64 `json:"asideRight"`
			GridRight   float64 `json:"gridRight"`
			LabelErrors int     `json:"labelErrors"`
		}
		if err := json.Unmarshal([]byte(layoutJSON), &layout); err != nil {
			t.Errorf("decode create editor layout at %dpx (%s): %v", width, layoutJSON, err)
			continue
		}
		wantAsideWidth := float64(320)
		if width >= 1280 {
			wantAsideWidth = 384
		}
		if !layout.Grid || !layout.Main || !layout.Aside || layout.MainRight > layout.AsideLeft+1 ||
			math.Abs(layout.AsideWidth-wantAsideWidth) > 1 || layout.AsideRight > layout.GridRight+1 || layout.LabelErrors != 0 {
			t.Errorf("create editor layout at %dpx = %+v, want main before a %.0fpx aside inside the grid and labels that wrap only at spaces", width, layout, wantAsideWidth)
		}
		var commandJSON string
		if err := chromedp.Run(ctx,
			chromedp.Navigate(base+"/server/help/mcp"),
			chromedp.WaitVisible("#mcp-curl.code-content--wrap", chromedp.ByQuery),
			chromedp.Evaluate(`(() => { const command = document.querySelector('#mcp-curl.code-content--wrap'); const pre = command?.closest('pre'); const block = command?.closest('.code-block'); const button = block?.querySelector('.copy-btn'); const commandStyle = command && getComputedStyle(command); const preRect = pre?.getBoundingClientRect(); const buttonRect = button?.getBoundingClientRect(); const blockRect = block?.getBoundingClientRect(); return JSON.stringify({present: !!command, whiteSpace: commandStyle?.whiteSpace || '', overflowWrap: commandStyle?.overflowWrap || '', overflowX: commandStyle?.overflowX || '', sameLine: !!preRect && !!buttonRect && Math.abs(preRect.top - buttonRect.top) <= 1, ordered: !!preRect && !!buttonRect && preRect.right <= buttonRect.left + 1, insideBlock: !!preRect && !!buttonRect && preRect.left >= blockRect.left && buttonRect.right <= blockRect.right, preLeft: preRect?.left, preRight: preRect?.right, preTop: preRect?.top, buttonLeft: buttonRect?.left, buttonRight: buttonRect?.right, buttonTop: buttonRect?.top, blockLeft: blockRect?.left, blockRight: blockRect?.right, direction: block && getComputedStyle(block).direction}); })()`, &commandJSON),
		); err != nil {
			t.Errorf("measure MCP command block at %dpx: %v", width, err)
			continue
		}
		var command struct {
			Present      bool    `json:"present"`
			WhiteSpace   string  `json:"whiteSpace"`
			OverflowWrap string  `json:"overflowWrap"`
			OverflowX    string  `json:"overflowX"`
			SameLine     bool    `json:"sameLine"`
			Ordered      bool    `json:"ordered"`
			InsideBlock  bool    `json:"insideBlock"`
			PreLeft      float64 `json:"preLeft"`
			PreRight     float64 `json:"preRight"`
			PreTop       float64 `json:"preTop"`
			ButtonLeft   float64 `json:"buttonLeft"`
			ButtonRight  float64 `json:"buttonRight"`
			ButtonTop    float64 `json:"buttonTop"`
			BlockLeft    float64 `json:"blockLeft"`
			BlockRight   float64 `json:"blockRight"`
			Direction    string  `json:"direction"`
		}
		if err := json.Unmarshal([]byte(commandJSON), &command); err != nil {
			t.Errorf("decode MCP command block at %dpx (%s): %v", width, commandJSON, err)
		} else if !command.Present || command.WhiteSpace != "pre-wrap" || command.OverflowWrap != "anywhere" ||
			command.OverflowX != "visible" || !command.SameLine || !command.Ordered || !command.InsideBlock {
			t.Errorf("MCP command block at %dpx = %+v, want wrapped command with copy button aligned to its first line", width, command)
		}
	}
	for _, width := range []int{320, 768, 1280} {
		var footerJSON string
		if err := chromedp.Run(ctx,
			emulation.SetDeviceMetricsOverride(int64(width), 812, 1, true),
			chromedp.Navigate(base+"/"),
			chromedp.WaitReady("body", chromedp.ByQuery),
			chromedp.Evaluate(`(() => { let row = document.querySelector('.site-footer .footer-onion[data-e2e-fixture]'); if (!row) { const footer = document.querySelector('.site-footer'); row = document.createElement('p'); row.className = 'footer-onion'; row.dataset.e2eFixture = 'true'; const link = document.createElement('a'); link.href = '/server/help#tor-access'; link.textContent = '🧅'; link.setAttribute('aria-label', 'Tor support'); const address = document.createElement('code'); address.className = 'onion-address'; address.textContent = 'abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrstuvwxyz234567.onion'; const button = document.createElement('button'); button.type = 'button'; button.className = 'btn btn-icon copy-btn'; button.textContent = 'Copy'; row.append(link, address, button); footer.prepend(row); } const link = row.querySelector('a').getBoundingClientRect(); const address = row.querySelector('code').getBoundingClientRect(); const button = row.querySelector('button').getBoundingClientRect(); const footer = document.querySelector('.site-footer').getBoundingClientRect(); return JSON.stringify({linkCenter: link.top + link.height / 2, linkLeft: link.left, linkRight: link.right, addressCenter: address.top + address.height / 2, addressLeft: address.left, addressRight: address.right, buttonCenter: button.top + button.height / 2, buttonLeft: button.left, buttonRight: button.right, footerLeft: footer.left, footerRight: footer.right, viewportWidth: window.innerWidth, pageWidth: document.documentElement.scrollWidth}); })()`, &footerJSON),
		); err != nil {
			t.Errorf("measure footer address alignment at %dpx: %v", width, err)
			continue
		}
		var row struct {
			LinkCenter    float64 `json:"linkCenter"`
			LinkLeft      float64 `json:"linkLeft"`
			LinkRight     float64 `json:"linkRight"`
			AddressCenter float64 `json:"addressCenter"`
			AddressLeft   float64 `json:"addressLeft"`
			AddressRight  float64 `json:"addressRight"`
			ButtonCenter  float64 `json:"buttonCenter"`
			ButtonLeft    float64 `json:"buttonLeft"`
			ButtonRight   float64 `json:"buttonRight"`
			FooterLeft    float64 `json:"footerLeft"`
			FooterRight   float64 `json:"footerRight"`
			ViewportWidth float64 `json:"viewportWidth"`
			PageWidth     float64 `json:"pageWidth"`
		}
		if err := json.Unmarshal([]byte(footerJSON), &row); err != nil {
			t.Errorf("decode footer address alignment at %dpx (%s): %v", width, footerJSON, err)
			continue
		}
		if math.Abs(row.LinkCenter-row.AddressCenter) > 1 || math.Abs(row.ButtonCenter-row.AddressCenter) > 1 || row.LinkRight > row.AddressLeft+1 ||
			row.AddressRight > row.ButtonLeft+1 || row.LinkLeft < row.FooterLeft-1 || row.ButtonRight > row.FooterRight+1 ||
			row.PageWidth > row.ViewportWidth+1 {
			t.Errorf("footer address alignment at %dpx = %+v, want icon/address/copy in order on one row", width, row)
		}
	}
	failuresMu.Lock()
	defer failuresMu.Unlock()
	if len(failures) > 0 {
		t.Errorf("registered browser pages reported console or resource failures: %s", strings.Join(failures, "; "))
	}
}

func TestTier3ResponsiveHeaderAndPreferencesHub(t *testing.T) {
	base := baseURL(t)
	ctx, cancel := browserContext(t)
	defer cancel()

	for _, width := range []int{320, 375, 639, 640, 767, 768, 1023, 1024, 1279, 1280, 1366, 1920} {
		var stateJSON string
		if err := chromedp.Run(ctx,
			emulation.SetDeviceMetricsOverride(int64(width), 900, 1, false),
			chromedp.Navigate(base+"/"),
			chromedp.WaitReady("body", chromedp.ByQuery),
			chromedp.Sleep(50*time.Millisecond),
			chromedp.Evaluate(`(() => { const header = document.querySelector('.site-header'); const nav = document.querySelector('#navigation'); const toggle = document.querySelector('.nav-toggle'); const navDisplay = getComputedStyle(nav).display; const toggleDisplay = getComputedStyle(toggle).display; const collapsed = document.documentElement.classList.contains('nav-collapsed'); const rect = selector => { const element = document.querySelector(selector); if (!element) return null; const box = element.getBoundingClientRect(); return {left: box.left, right: box.right, center: (box.left + box.right) / 2}; }; let fits = true; if (window.innerWidth >= 768) { header.classList.add('nav-measure'); const needed = nav.offsetWidth; header.classList.remove('nav-measure'); const style = getComputedStyle(header); const gap = parseFloat(style.columnGap) || 0; const padding = (parseFloat(style.paddingLeft) || 0) + (parseFloat(style.paddingRight) || 0); const available = header.clientWidth - padding - header.querySelector('.site-brand').offsetWidth - header.querySelector('.site-header-actions').offsetWidth - gap * 2; fits = needed <= available; } return JSON.stringify({innerWidth: window.innerWidth, scrollWidth: document.documentElement.scrollWidth, nav: navDisplay, toggle: toggleDisplay, collapsed, fits, containerWidth: document.querySelector('main .container').getBoundingClientRect().width, heroTitle: rect('.page-header--hero .page-title'), heroLead: rect('.page-header--hero .page-lead'), heroAction: rect('.page-header--hero .btn-primary')}); })()`, &stateJSON),
		); err != nil {
			t.Errorf("inspect home layout at %dpx: %v", width, err)
			continue
		}
		var state struct {
			InnerWidth     int     `json:"innerWidth"`
			ScrollWidth    int     `json:"scrollWidth"`
			Nav            string  `json:"nav"`
			Toggle         string  `json:"toggle"`
			Collapsed      bool    `json:"collapsed"`
			Fits           bool    `json:"fits"`
			ContainerWidth float64 `json:"containerWidth"`
			HeroTitle      *struct {
				Center float64 `json:"center"`
			} `json:"heroTitle"`
			HeroLead *struct {
				Center float64 `json:"center"`
			} `json:"heroLead"`
			HeroAction *struct {
				Center float64 `json:"center"`
			} `json:"heroAction"`
		}
		if err := json.Unmarshal([]byte(stateJSON), &state); err != nil {
			t.Errorf("decode home layout at %dpx: %v", width, err)
			continue
		}
		if state.ScrollWidth > state.InnerWidth {
			t.Errorf("home page overflows at %dpx: scrollWidth=%d", width, state.ScrollWidth)
		}
		if state.HeroTitle == nil || state.HeroLead == nil || state.HeroAction == nil {
			t.Errorf("home hero at %dpx is missing its title, lead, or primary action: %+v", width, state)
		} else if titleLead := math.Abs(state.HeroTitle.Center - state.HeroLead.Center); titleLead > 1 || math.Abs(state.HeroTitle.Center-state.HeroAction.Center) > 1 {
			t.Errorf("home hero centers at %dpx differ by more than 1px: title=%.2f lead=%.2f action=%.2f", width, state.HeroTitle.Center, state.HeroLead.Center, state.HeroAction.Center)
		}
		if width < 768 {
			if state.Nav != "none" || state.Toggle == "none" || state.Collapsed {
				t.Errorf("%dpx navigation = nav:%q toggle:%q, want hamburger only", width, state.Nav, state.Toggle)
			}
		} else if state.Fits {
			if state.Nav != "flex" || state.Toggle != "none" || state.Collapsed {
				t.Errorf("%dpx navigation = nav:%q toggle:%q collapsed:%t, want inline links that fit", width, state.Nav, state.Toggle, state.Collapsed)
			}
		} else if state.Nav != "none" || state.Toggle == "none" || !state.Collapsed {
			t.Errorf("%dpx navigation = nav:%q toggle:%q collapsed:%t, want hamburger for overflowing links", width, state.Nav, state.Toggle, state.Collapsed)
		}
		minimumContainerWidth := float64(width) * 0.75
		if minimumContainerWidth > 1400 {
			minimumContainerWidth = 1400
		}
		if width >= 1024 && state.ContainerWidth < minimumContainerWidth {
			t.Errorf("%dpx main container width %.0f looks like a narrow/mobile layout", width, state.ContainerWidth)
		}

		var prefsStateJSON string
		if err := chromedp.Run(ctx,
			chromedp.Navigate(base+"/server/preferences"),
			chromedp.WaitReady("body", chromedp.ByQuery),
			chromedp.Evaluate(`JSON.stringify({innerWidth: window.innerWidth, scrollWidth: document.documentElement.scrollWidth, columns: getComputedStyle(document.querySelector('.hub-list')).gridTemplateColumns.split(' ').length})`, &prefsStateJSON),
		); err != nil {
			t.Errorf("inspect preferences layout at %dpx: %v", width, err)
			continue
		}
		var prefsState struct {
			InnerWidth  int `json:"innerWidth"`
			ScrollWidth int `json:"scrollWidth"`
			Columns     int `json:"columns"`
		}
		if err := json.Unmarshal([]byte(prefsStateJSON), &prefsState); err != nil {
			t.Errorf("decode preferences layout at %dpx: %v", width, err)
			continue
		}
		if prefsState.ScrollWidth > prefsState.InnerWidth {
			t.Errorf("preferences page overflows at %dpx: scrollWidth=%d", width, prefsState.ScrollWidth)
		}
		if width >= 1024 && prefsState.Columns < 2 {
			t.Errorf("preferences hub has %d columns at %dpx, want at least 2", prefsState.Columns, width)
		}
	}
}
