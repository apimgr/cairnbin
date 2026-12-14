package compat

// Tests for Handler — pastebin.com, microbin, and lenpaste compat routes.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apimgr/cairnbin/src/database"
	"github.com/apimgr/cairnbin/src/handler"
	"github.com/apimgr/cairnbin/src/model"
	"github.com/go-chi/chi/v5"
)

// ─── Test helpers ─────────────────────────────────────────────────────────────

func newCompatTestDB(t *testing.T) database.DB {
	t.Helper()
	base := filepath.Join(os.TempDir(), "apimgr")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(base, "compat-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	db, err := database.NewDatabase("sqlite", filepath.Join(dir, "compat.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func newCompatHandler(t *testing.T) (*Handler, database.DB) {
	t.Helper()
	db := newCompatTestDB(t)
	ph := handler.NewPasteHandler(db, "", [32]byte{})
	ph.SetTokenEncryptionKey([]byte(strings.Repeat("x", 32)))
	return New(ph, db, "test-version"), db
}

type barrierPasteReadDB struct {
	database.DB
	id      string
	ready   chan struct{}
	release chan struct{}
}

func (db *barrierPasteReadDB) GetPasteByID(id string) (*model.Paste, error) {
	paste, err := db.DB.GetPasteByID(id)
	if id == db.id {
		db.ready <- struct{}{}
		<-db.release
	}
	return paste, err
}

// withID injects a chi URL parameter named "id" into the request context.
func withID(r *http.Request, id string) *http.Request {
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", id)
	return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
}

// seedPaste creates a paste via the internal helper and returns its ID and raw
// delete token.
func seedPaste(t *testing.T, ph *handler.PasteHandler, content string) (id, token string) {
	t.Helper()
	var err error
	id, token, err = ph.CreatePasteInternal("test", content, "text", 0, 0, nil)
	if err != nil {
		t.Fatalf("seedPaste: %v", err)
	}
	return id, token
}

// ─── parsePastebinExpiry ──────────────────────────────────────────────────────

func TestParsePastebinExpiry(t *testing.T) {
	cases := []struct {
		code     string
		wantNil  bool
		minDelta time.Duration
		maxDelta time.Duration
	}{
		{"10M", false, 9*time.Minute + 59*time.Second, 10*time.Minute + 1*time.Second},
		{"1H", false, time.Hour - time.Minute, time.Hour + time.Minute},
		{"1D", false, 24*time.Hour - time.Minute, 24*time.Hour + time.Minute},
		{"1W", false, 7*24*time.Hour - time.Minute, 7*24*time.Hour + time.Minute},
		{"2W", false, 14*24*time.Hour - time.Minute, 14*24*time.Hour + time.Minute},
		{"1M", false, 30*24*time.Hour - time.Minute, 30*24*time.Hour + time.Minute},
		{"6M", false, 180*24*time.Hour - time.Minute, 180*24*time.Hour + time.Minute},
		{"1Y", false, 365*24*time.Hour - time.Minute, 365*24*time.Hour + time.Minute},
		{"N", true, 0, 0},
		{"", true, 0, 0},
		{"unknown", true, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			now := time.Now()
			got := parsePastebinExpiry(tc.code)

			if tc.wantNil {
				if got != nil {
					t.Errorf("parsePastebinExpiry(%q): got %v, want nil", tc.code, got)
				}
				return
			}

			if got == nil {
				t.Fatalf("parsePastebinExpiry(%q): got nil, want non-nil", tc.code)
			}

			delta := got.Sub(now)
			if delta < tc.minDelta {
				t.Errorf("parsePastebinExpiry(%q): delta %v < min %v", tc.code, delta, tc.minDelta)
			}
			if delta > tc.maxDelta {
				t.Errorf("parsePastebinExpiry(%q): delta %v > max %v", tc.code, delta, tc.maxDelta)
			}
		})
	}
}

// ─── xmlEscape ────────────────────────────────────────────────────────────────

func TestXMLEscape(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"&", "&amp;"},
		{"<", "&lt;"},
		{">", "&gt;"},
		{`"`, "&quot;"},
		{"'", "&#39;"},
		{"hello", "hello"},
		{"<script>&", "&lt;script&gt;&amp;"},
		{"a<b>c&d\"e'f", "a&lt;b&gt;c&amp;d&quot;e&#39;f"},
		{"", ""},
	}
	for _, tc := range cases {
		t.Run(tc.input, func(t *testing.T) {
			got := xmlEscape(tc.input)
			if got != tc.want {
				t.Errorf("xmlEscape(%q): got %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

// ─── PastebinPost: create ─────────────────────────────────────────────────────

func TestPastebinPost_CreatePaste(t *testing.T) {
	ch, _ := newCompatHandler(t)

	form := url.Values{
		"api_option":     {"paste"},
		"api_paste_code": {"hello world"},
	}
	req := httptest.NewRequest(http.MethodPost, "/api/api_post.php",
		strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	rr := httptest.NewRecorder()
	ch.PastebinPost(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status: got %d, want 200\nbody: %s", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want text/plain; charset=utf-8", got)
	}
	id := strings.TrimPrefix(rr.Body.String(), "http://example.com/")
	if id == rr.Body.String() || id == "" {
		t.Fatalf("response body %q does not match the target URL fixture", rr.Body.String())
	}
	if want := pastebinFixture(t, "pastebin_create_success.txt", "{id}", id); !bytes.Equal(rr.Body.Bytes(), want) {
		t.Fatalf("create body = %q, want fixture %q", rr.Body.Bytes(), want)
	}
}

// ─── PastebinPost: empty content ──────────────────────────────────────────────

func TestPastebinPost_EmptyContent(t *testing.T) {
	ch, _ := newCompatHandler(t)

	form := url.Values{
		"api_option":     {"paste"},
		"api_paste_code": {""},
	}
	req := httptest.NewRequest(http.MethodPost, "/api/api_post.php",
		strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	rr := httptest.NewRecorder()
	ch.PastebinPost(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: got %d, want 400", rr.Code)
	}
}

// ─── PastebinPost: list ───────────────────────────────────────────────────────

func TestPastebinPost_List(t *testing.T) {
	ch, _ := newCompatHandler(t)

	form := url.Values{"api_option": {"list"}}
	req := httptest.NewRequest(http.MethodPost, "/api/api_post.php",
		strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	rr := httptest.NewRecorder()
	ch.PastebinPost(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status: got %d, want 200\nbody: %s", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("Content-Type"); got != "text/xml; charset=utf-8" {
		t.Fatalf("Content-Type: got %q, want text/xml; charset=utf-8", got)
	}
	if want := pastebinFixture(t, "pastebin_list_empty.xml", "", ""); !bytes.Equal(rr.Body.Bytes(), want) {
		t.Fatalf("list body = %q, want fixture %q", rr.Body.Bytes(), want)
	}
}

// ─── PastebinPost: delete — no ID ─────────────────────────────────────────────

func TestPastebinPost_Delete_NoID(t *testing.T) {
	ch, _ := newCompatHandler(t)

	form := url.Values{
		"api_option":   {"delete"},
		"api_user_key": {"sometoken"},
	}
	req := httptest.NewRequest(http.MethodPost, "/api/api_post.php",
		strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	rr := httptest.NewRecorder()
	ch.PastebinPost(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: got %d, want 400", rr.Code)
	}
}

// ─── PastebinPost: delete — no token ─────────────────────────────────────────

func TestPastebinPost_Delete_NoToken(t *testing.T) {
	ch, _ := newCompatHandler(t)

	form := url.Values{
		"api_option":    {"delete"},
		"api_paste_key": {"somepasteid"},
	}
	req := httptest.NewRequest(http.MethodPost, "/api/api_post.php",
		strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	rr := httptest.NewRecorder()
	ch.PastebinPost(rr, req)

	if rr.Code != http.StatusForbidden {
		t.Fatalf("status: got %d, want 403", rr.Code)
	}
}

// ─── PastebinPost: userdetails ────────────────────────────────────────────────

func TestPastebinPost_UserDetails(t *testing.T) {
	ch, _ := newCompatHandler(t)

	form := url.Values{"api_option": {"userdetails"}}
	req := httptest.NewRequest(http.MethodPost, "/api/api_post.php",
		strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	rr := httptest.NewRecorder()
	ch.PastebinPost(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status: got %d, want 200\nbody: %s", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("Content-Type"); got != "text/xml; charset=utf-8" {
		t.Fatalf("Content-Type: got %q, want text/xml; charset=utf-8", got)
	}
	if want := pastebinFixture(t, "pastebin_userdetails.xml", "", ""); !bytes.Equal(rr.Body.Bytes(), want) {
		t.Fatalf("user details body = %q, want fixture %q", rr.Body.Bytes(), want)
	}
}

// ─── PastebinRaw ──────────────────────────────────────────────────────────────

func TestPastebinRaw_NoID(t *testing.T) {
	ch, _ := newCompatHandler(t)

	req := httptest.NewRequest(http.MethodGet, "/api/api_raw.php", nil)

	rr := httptest.NewRecorder()
	ch.PastebinRaw(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: got %d, want 400", rr.Code)
	}
}

func TestPastebinRaw_NotFound(t *testing.T) {
	ch, _ := newCompatHandler(t)

	req := httptest.NewRequest(http.MethodGet, "/api/api_raw.php?i=doesnotexist", nil)

	rr := httptest.NewRecorder()
	ch.PastebinRaw(rr, req)

	if rr.Code != http.StatusNotFound {
		t.Fatalf("status: got %d, want 404", rr.Code)
	}
}

func TestPastebinRaw_Found(t *testing.T) {
	ch, db := newCompatHandler(t)
	_ = db

	id, _ := seedPaste(t, ch.ph, "raw compat content")

	req := httptest.NewRequest(http.MethodGet, "/api/api_raw.php?i="+id, nil)

	rr := httptest.NewRecorder()
	ch.PastebinRaw(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status: got %d, want 200\nbody: %s", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want text/plain; charset=utf-8", got)
	}
	if want := pastebinFixture(t, "pastebin_raw.txt", "", ""); !bytes.Equal(rr.Body.Bytes(), want) {
		t.Fatalf("raw body = %q, want fixture %q", rr.Body.Bytes(), want)
	}
}

// ─── PastebinLogin ────────────────────────────────────────────────────────────

func TestPastebinLogin(t *testing.T) {
	ch, _ := newCompatHandler(t)

	req := httptest.NewRequest(http.MethodPost, "/api/api_login.php", nil)

	rr := httptest.NewRecorder()
	ch.PastebinLogin(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status: got %d, want 200", rr.Code)
	}
	if got := rr.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want text/plain; charset=utf-8", got)
	}
	if want := pastebinFixture(t, "pastebin_login.txt", "", ""); !bytes.Equal(rr.Body.Bytes(), want) {
		t.Fatalf("login body = %q, want fixture %q", rr.Body.Bytes(), want)
	}
}

func pastebinFixture(t *testing.T, name, placeholder, value string) []byte {
	t.Helper()
	fixture, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read Pastebin fixture %s: %v", name, err)
	}
	if placeholder != "" {
		fixture = bytes.ReplaceAll(fixture, []byte(placeholder), []byte(value))
	}
	return bytes.TrimSuffix(fixture, []byte("\n"))
}

// Lenpaste fixtures are based on the pinned API and storage response structs
// documented in IDEA.md.
// ─── LenCreate ────────────────────────────────────────────────────────────────

func TestLenCreate_Success(t *testing.T) {
	ch, db := newCompatHandler(t)

	form := url.Values{
		"title":       {"my title"},
		"body":        {"len paste content"},
		"syntax":      {"go"},
		"author":      {"Jane"},
		"authorEmail": {"jane@example.com"},
		"authorURL":   {"https://example.com"},
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/new",
		strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	rr := httptest.NewRecorder()
	ch.LenCreate(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status: got %d, want 200\nbody: %s", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	body := append([]byte(nil), rr.Body.Bytes()...)
	var resp struct {
		ID         string `json:"id"`
		CreateTime int64  `json:"createTime"`
		DeleteTime int64  `json:"deleteTime"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.ID == "" {
		t.Error("id field missing in LenCreate response")
	}
	paste, err := db.GetPasteByID(resp.ID)
	if err != nil || paste == nil {
		t.Fatalf("lookup created Lenpaste paste: paste=%v err=%v", paste, err)
	}
	if paste.Author != "Jane" || paste.AuthorEmail != "jane@example.com" || paste.AuthorURL != "https://example.com" {
		t.Fatalf("Lenpaste author fields = (%q, %q, %q), want submitted metadata", paste.Author, paste.AuthorEmail, paste.AuthorURL)
	}
	getRequest := httptest.NewRequest(http.MethodGet, "/api/v1/get?id="+resp.ID, nil)
	getResponse := httptest.NewRecorder()
	ch.LenGet(getResponse, getRequest)
	var getPaste map[string]interface{}
	if err := json.Unmarshal(getResponse.Body.Bytes(), &getPaste); err != nil {
		t.Fatalf("decode Lenpaste get response: %v", err)
	}
	if getPaste["author"] != "Jane" || getPaste["authorEmail"] != "jane@example.com" || getPaste["authorURL"] != "https://example.com" {
		t.Fatalf("Lenpaste get author fields = (%v, %v, %v), want submitted metadata", getPaste["author"], getPaste["authorEmail"], getPaste["authorURL"])
	}
	want := lenpasteFixture(t, "lenpaste_create_success.json", "{id}", resp.ID)
	want = bytes.ReplaceAll(want, []byte("{createTime}"), []byte(fmt.Sprint(resp.CreateTime)))
	want = bytes.ReplaceAll(want, []byte("{deleteTime}"), []byte(fmt.Sprint(resp.DeleteTime)))
	if !bytes.Equal(body, want) {
		t.Fatalf("create body = %q, want target fixture %q", body, want)
	}
}

func TestLenCreate_EmptyBody(t *testing.T) {
	ch, _ := newCompatHandler(t)

	form := url.Values{"body": {""}}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/new",
		strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	rr := httptest.NewRecorder()
	ch.LenCreate(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: got %d, want 400", rr.Code)
	}
	if got := rr.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	if want := lenpasteFixture(t, "lenpaste_bad_request.json", "", ""); !bytes.Equal(rr.Body.Bytes(), want) {
		t.Fatalf("body = %q, want target fixture %q", rr.Body.Bytes(), want)
	}
}

// ─── LenGet ───────────────────────────────────────────────────────────────────

func TestLenGet_NotFound(t *testing.T) {
	ch, _ := newCompatHandler(t)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/get?id=notexist", nil)

	rr := httptest.NewRecorder()
	ch.LenGet(rr, req)

	if rr.Code != http.StatusNotFound {
		t.Fatalf("status: got %d, want 404", rr.Code)
	}
	if got := rr.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	if want := lenpasteFixture(t, "lenpaste_not_found.json", "", ""); !bytes.Equal(rr.Body.Bytes(), want) {
		t.Fatalf("body = %q, want target fixture %q", rr.Body.Bytes(), want)
	}
}

func TestLenGet_NoID(t *testing.T) {
	ch, _ := newCompatHandler(t)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/get", nil)

	rr := httptest.NewRecorder()
	ch.LenGet(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status: got %d, want 400", rr.Code)
	}
	if got := rr.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	if want := lenpasteFixture(t, "lenpaste_bad_request.json", "", ""); !bytes.Equal(rr.Body.Bytes(), want) {
		t.Fatalf("body = %q, want target fixture %q", rr.Body.Bytes(), want)
	}
}

func TestLenGet_Found(t *testing.T) {
	ch, _ := newCompatHandler(t)
	id, _ := seedPaste(t, ch.ph, "lenpaste body")

	req := httptest.NewRequest(http.MethodGet, "/api/v1/get?id="+id, nil)

	rr := httptest.NewRecorder()
	ch.LenGet(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status: got %d, want 200\nbody: %s", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	body := append([]byte(nil), rr.Body.Bytes()...)
	var resp map[string]interface{}
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp["body"] != "lenpaste body" {
		t.Errorf("body field: got %v, want %q", resp["body"], "lenpaste body")
	}
	paste, err := ch.db.GetPasteByID(id)
	if err != nil || paste == nil {
		t.Fatalf("lookup seeded Lenpaste paste: paste=%v err=%v", paste, err)
	}
	want := lenpasteFixture(t, "lenpaste_paste.json", "{id}", id)
	want = bytes.ReplaceAll(want, []byte("{createTime}"), []byte(fmt.Sprint(paste.CreatedAt.Unix())))
	if !bytes.Equal(body, want) {
		t.Fatalf("get body = %q, want target fixture %q", body, want)
	}
}

func TestLenGet_OneUseRequiresExplicitOpenAndThenDeletes(t *testing.T) {
	ch, _ := newCompatHandler(t)
	id, _, err := ch.ph.CreatePasteInternal("single", "one use body", "text", 0, 1, nil)
	if err != nil {
		t.Fatalf("CreatePasteInternal: %v", err)
	}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/get?id="+id, nil)
	ch.LenGet(response, request)
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("one-use preview = (%d, %q), want 200 application/json", response.Code, response.Header().Get("Content-Type"))
	}
	fixture := lenpasteFixture(t, "lenpaste_oneuse_hidden.json", "{id}", id)
	if !bytes.Equal(response.Body.Bytes(), fixture) {
		t.Fatalf("one-use preview body = %q, want fixture %q", response.Body.Bytes(), fixture)
	}
	paste, err := ch.db.GetPasteByID(id)
	if err != nil || paste == nil {
		t.Fatalf("one-use preview consumed paste: paste=%v err=%v", paste, err)
	}
	createTime := paste.CreatedAt.Unix()

	response = httptest.NewRecorder()
	request = httptest.NewRequest(http.MethodGet, "/api/v1/get?id="+id+"&openOneUse=true", nil)
	ch.LenGet(response, request)
	paste, err = ch.db.GetPasteByID(id)
	if err != nil || paste != nil {
		t.Fatalf("openOneUse did not delete paste: paste=%v err=%v", paste, err)
	}
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("one-use open = (%d, %q), want 200 application/json", response.Code, response.Header().Get("Content-Type"))
	}
	fixture = lenpasteFixture(t, "lenpaste_oneuse_open.json", "{id}", id)
	fixture = bytes.ReplaceAll(fixture, []byte("{createTime}"), []byte(fmt.Sprint(createTime)))
	if !bytes.Equal(response.Body.Bytes(), fixture) {
		t.Fatalf("one-use open body = %q, want fixture %q", response.Body.Bytes(), fixture)
	}
}

func TestLenGet_OneUseOpenIsAtomicAcrossConcurrentRequests(t *testing.T) {
	ch, db := newCompatHandler(t)
	id, _, err := ch.ph.CreatePasteInternal("single", "one use body", "text", 0, 1, nil)
	if err != nil {
		t.Fatalf("CreatePasteInternal: %v", err)
	}
	barrier := &barrierPasteReadDB{
		DB:      db,
		id:      id,
		ready:   make(chan struct{}, 2),
		release: make(chan struct{}),
	}
	ch.db = barrier

	responses := make(chan *httptest.ResponseRecorder, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			response := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, "/api/v1/get?id="+id+"&openOneUse=true", nil)
			ch.LenGet(response, request)
			responses <- response
		}()
	}
	<-barrier.ready
	<-barrier.ready
	close(barrier.release)
	wg.Wait()
	close(responses)

	var opened, missing int
	for response := range responses {
		switch response.Code {
		case http.StatusOK:
			opened++
			if !strings.Contains(response.Body.String(), "one use body") {
				t.Errorf("successful open body = %q, want paste content", response.Body.String())
			}
		case http.StatusNotFound:
			missing++
		default:
			t.Errorf("concurrent open status = %d, want one 200 and one 404", response.Code)
		}
	}
	if opened != 1 || missing != 1 {
		t.Fatalf("concurrent opens: successful=%d not-found=%d, want one of each", opened, missing)
	}
}

func lenpasteFixture(t *testing.T, name, placeholder, value string) []byte {
	t.Helper()
	fixture, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read pinned Lenpaste fixture %s: %v", name, err)
	}
	if placeholder != "" {
		fixture = bytes.ReplaceAll(fixture, []byte(placeholder), []byte(value))
	}
	return fixture
}

// ─── LenList ──────────────────────────────────────────────────────────────────

// ─── LenRemove ────────────────────────────────────────────────────────────────

// ─── LenServerInfo ────────────────────────────────────────────────────────────

func TestLenServerInfo(t *testing.T) {
	ch, _ := newCompatHandler(t)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/getServerInfo", nil)

	rr := httptest.NewRecorder()
	ch.LenServerInfo(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status: got %d, want 200\nbody: %s", rr.Code, rr.Body.String())
	}
	var resp map[string]interface{}
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp["version"] != "test-version" {
		t.Errorf("version: got %v, want %q", resp["version"], "test-version")
	}
}

// ─── Microbin compatibility ───────────────────────────────────────────────────

func TestMicrobinCreate_Success(t *testing.T) {
	ch, _ := newCompatHandler(t)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/pasta", strings.NewReader(`{"content":"microbin paste content","title":"microbin title"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	rr := httptest.NewRecorder()

	ch.MicrobinCreate(rr, req)

	if rr.Code != http.StatusCreated {
		t.Errorf("MicrobinCreate: got status %d, want 201\nbody: %s",
			rr.Code, rr.Body.String())
	}
	var got map[string]string
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got["id"] == "" || got["url"] == "" || got["deleteToken"] == "" {
		t.Fatalf("missing compat response fields: %#v", got)
	}
	if got["ok"] != "" {
		t.Fatalf("compat response unexpectedly uses native envelope: %#v", got)
	}
	if got := rr.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	want := microbinFixture(t, "microbin_create.json", map[string]string{
		"{id}":    got["id"],
		"{token}": got["deleteToken"],
	})
	if !bytes.Equal(rr.Body.Bytes(), want) {
		t.Fatalf("create body = %q, want fixture %q", rr.Body.Bytes(), want)
	}
}

func TestMicrobinList_Empty(t *testing.T) {
	ch, _ := newCompatHandler(t)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/pasta", nil)
	req.Header.Set("Accept", "application/json")
	rr := httptest.NewRecorder()

	ch.MicrobinList(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("MicrobinList: got status %d, want 200\nbody: %s", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	if want := microbinFixture(t, "microbin_list_empty.json", nil); !bytes.Equal(rr.Body.Bytes(), want) {
		t.Fatalf("list body = %q, want fixture %q", rr.Body.Bytes(), want)
	}
}

func TestMicrobinDelete_UsesCompatibilityToken(t *testing.T) {
	ch, _ := newCompatHandler(t)

	// Seed a paste so the handler has something to delete.
	id, token := seedPaste(t, ch.ph, "to delete via microbin")

	req := httptest.NewRequest(http.MethodDelete,
		"/api/v1/pasta/"+id+"?deleteToken="+token, nil)
	req.Header.Set("Accept", "application/json")
	req = withID(req, id)
	rr := httptest.NewRecorder()

	ch.MicrobinDelete(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("MicrobinDelete: got status %d, want 200\nbody: %s",
			rr.Code, rr.Body.String())
	}
	if paste, err := ch.db.GetPasteByID(id); err != nil || paste != nil {
		t.Fatalf("compat delete left paste in storage: paste=%v err=%v", paste, err)
	}
	if got := rr.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	if want := microbinFixture(t, "microbin_delete_success.json", nil); !bytes.Equal(rr.Body.Bytes(), want) {
		t.Fatalf("delete body = %q, want fixture %q", rr.Body.Bytes(), want)
	}
}

func TestMicrobinGet_Delegates(t *testing.T) {
	ch, _ := newCompatHandler(t)

	id, _ := seedPaste(t, ch.ph, "microbin get test")

	req := httptest.NewRequest(http.MethodGet, "/api/v1/pasta/"+id, nil)
	req = withID(req, id)
	rr := httptest.NewRecorder()

	ch.MicrobinGet(rr, req)

	if rr.Code != http.StatusOK || rr.Body.String() != "microbin get test" {
		t.Errorf("MicrobinGet: got status %d, want 200\nbody: %s", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want text/plain; charset=utf-8", got)
	}
	if want := bytes.TrimSuffix(microbinFixture(t, "microbin_get.txt", nil), []byte("\n")); !bytes.Equal(rr.Body.Bytes(), want) {
		t.Fatalf("get body = %q, want fixture %q", rr.Body.Bytes(), want)
	}
}

func microbinFixture(t *testing.T, name string, replacements map[string]string) []byte {
	t.Helper()
	fixture, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read pinned MicroBin fixture %s: %v", name, err)
	}
	for placeholder, value := range replacements {
		fixture = bytes.ReplaceAll(fixture, []byte(placeholder), []byte(value))
	}
	return fixture
}

func TestMicrobinUploadRedirectsToCreatedPaste(t *testing.T) {
	ch, _ := newCompatHandler(t)
	request := httptest.NewRequest(http.MethodPost, "/upload", strings.NewReader("content=upload+through+MicroBin"))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := httptest.NewRecorder()

	ch.MicrobinUpload(response, request)

	if response.Code != http.StatusFound {
		t.Fatalf("MicrobinUpload status = %d, want 302", response.Code)
	}
	location := response.Header().Get("Location")
	if !strings.Contains(location, "/upload/") {
		t.Fatalf("MicrobinUpload Location = %q, want target /upload/{id} view path", location)
	}
	parts := strings.Split(strings.TrimSuffix(location, "/"), "/")
	id := parts[len(parts)-1]
	if paste, err := ch.db.GetPasteByID(id); err != nil || paste == nil || paste.Content != "upload through MicroBin" {
		t.Fatalf("MicrobinUpload created paste = %v, err %v", paste, err)
	}
}

func TestMicrobinGetReturnsBinaryBytes(t *testing.T) {
	ch, _ := newCompatHandler(t)
	want := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F'}
	id, _, err := ch.ph.CreatePasteInternal("microbin.jpg", string(want), "", 0, 0, nil)
	if err != nil {
		t.Fatalf("CreatePasteInternal: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/pasta/"+id, nil)
	req = withID(req, id)
	rec := httptest.NewRecorder()
	ch.MicrobinGet(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("MicrobinGet status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "image/jpeg" {
		t.Errorf("Content-Type = %q, want image/jpeg", got)
	}
	if !bytes.Equal(rec.Body.Bytes(), want) {
		t.Errorf("MicrobinGet returned %v, want raw binary bytes %v", rec.Body.Bytes(), want)
	}
}

func TestMicrobinRawTargetFixtures(t *testing.T) {
	ch, _ := newCompatHandler(t)
	t.Run("not_found", func(t *testing.T) {
		req := withID(httptest.NewRequest(http.MethodGet, "/raw/missing", nil), "missing")
		response := httptest.NewRecorder()
		ch.MicrobinRaw(response, req)
		fixture := bytes.TrimSuffix(microbinFixture(t, "microbin_raw_not_found.txt", nil), []byte("\n"))
		if response.Code != http.StatusNotFound || response.Header().Get("Content-Type") != "text/html; charset=utf-8" || !bytes.Equal(response.Body.Bytes(), fixture) {
			t.Fatalf("raw missing response = (%d, %q, %q), want target fixture", response.Code, response.Header().Get("Content-Type"), response.Body.String())
		}
	})
	t.Run("found", func(t *testing.T) {
		id, _, err := ch.ph.CreatePasteInternal("", "microbin raw fixture", "text", 0, 0, nil)
		if err != nil {
			t.Fatalf("CreatePasteInternal: %v", err)
		}
		req := withID(httptest.NewRequest(http.MethodGet, "/raw/"+id, nil), id)
		response := httptest.NewRecorder()
		ch.MicrobinRaw(response, req)
		fixture := bytes.TrimSuffix(microbinFixture(t, "microbin_raw_found.txt", nil), []byte("\n"))
		if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "text/plain; charset=utf-8" || !bytes.Equal(response.Body.Bytes(), fixture) {
			t.Fatalf("raw found response = (%d, %q, %q), want target fixture", response.Code, response.Header().Get("Content-Type"), response.Body.String())
		}
	})
}
