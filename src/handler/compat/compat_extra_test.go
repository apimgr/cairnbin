package compat

// Tests for the stikked, hastebin/haste-server, dpaste, and curl-upload
// (sprunge/0x0/ix.io) compatibility handlers.

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apimgr/cairnbin/src/model"
)

// ─── stikked ────────────────────────────────────────────────────────────────
// Stikked fixtures follow the pinned API controller and default API view in IDEA.md.

func TestStikkedCreate_Success(t *testing.T) {
	h, _ := newCompatHandler(t)

	form := url.Values{"text": {"hello stikked"}, "title": {"t"}, "lang": {"go"}, "expire": {"60"}, "private": {"1"}}
	req := httptest.NewRequest(http.MethodPost, "/api/create", strings.NewReader(form.Encode()))
	req.Host = "compat.example"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	h.StikkedCreate(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	if got := rr.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want application/json; charset=utf-8", got)
	}
	id := strings.TrimSpace(strings.TrimPrefix(rr.Body.String(), "http://compat.example/view/"))
	if id == rr.Body.String() || id == "" {
		t.Fatalf("body = %q, want the target view URL", rr.Body.String())
	}
	if want := stikkedFixture(t, "stikked_create_success.txt", "{id}", id); !bytes.Equal(rr.Body.Bytes(), want) {
		t.Fatalf("body = %q, want fixture %q", rr.Body.Bytes(), want)
	}
}

func TestStikkedCreate_EmptyText(t *testing.T) {
	h, _ := newCompatHandler(t)

	req := httptest.NewRequest(http.MethodPost, "/api/create", strings.NewReader("text="))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	h.StikkedCreate(rr, req)

	if rr.Code != http.StatusOK || rr.Header().Get("Content-Type") != "application/json; charset=utf-8" {
		t.Fatalf("status/content type = %d %q, want 200 application/json; charset=utf-8", rr.Code, rr.Header().Get("Content-Type"))
	}
	if want := "Error: Missing paste text\n"; rr.Body.String() != want {
		t.Fatalf("body = %q, want target error fixture %q", rr.Body.String(), want)
	}
}

func stikkedFixture(t *testing.T, name, placeholder, value string) []byte {
	t.Helper()
	fixture, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read pinned Stikked fixture %s: %v", name, err)
	}
	if placeholder != "" {
		fixture = bytes.ReplaceAll(fixture, []byte(placeholder), []byte(value))
	}
	return fixture
}

// Haste fixtures follow lib/document_handler.js at
// https://github.com/jirutka/haste-server/tree/24856669317db088a150d2a227fc717262753d9e.
// ─── hastebin / haste-server ──────────────────────────────────────────────────

func TestHastebinCreateAndGet(t *testing.T) {
	h, _ := newCompatHandler(t)

	req := httptest.NewRequest(http.MethodPost, "/documents", strings.NewReader("raw haste content"))
	rr := httptest.NewRecorder()
	h.HastebinCreate(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("create status = %d, want 200", rr.Code)
	}
	if got := rr.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("create Content-Type = %q, want application/json", got)
	}
	var created map[string]string
	if err := json.Unmarshal(rr.Body.Bytes(), &created); err != nil {
		t.Fatalf("invalid create json: %v", err)
	}
	key := created["key"]
	if key == "" {
		t.Fatal("create returned empty key")
	}
	if len(key) != 10 {
		t.Fatalf("create key length = %d, want target default 10", len(key))
	}
	if want := hasteFixture(t, "haste_document_created.json", "{key}", key); !bytes.Equal(rr.Body.Bytes(), want) {
		t.Fatalf("create body = %q, want fixture %q", rr.Body.Bytes(), want)
	}

	req = withID(httptest.NewRequest(http.MethodGet, "/documents/"+key, nil), key)
	rr = httptest.NewRecorder()
	h.HastebinGet(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("get status = %d, want 200", rr.Code)
	}
	if got := rr.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("get Content-Type = %q, want application/json", got)
	}
	if want := hasteFixture(t, "haste_document_found.json", "{key}", key); !bytes.Equal(rr.Body.Bytes(), want) {
		t.Fatalf("get body = %q, want fixture %q", rr.Body.Bytes(), want)
	}
	var fetched map[string]string
	if err := json.Unmarshal(rr.Body.Bytes(), &fetched); err != nil {
		t.Fatalf("invalid get json: %v", err)
	}
	if fetched["data"] != "raw haste content" || fetched["key"] != key {
		t.Fatalf("unexpected get payload: %v", fetched)
	}
}

func TestHastebinCreateMultipartDataFixture(t *testing.T) {
	h, _ := newCompatHandler(t)
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("data", "multipart haste content"); err != nil {
		t.Fatalf("write multipart data field: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart form: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/documents", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	response := httptest.NewRecorder()
	h.HastebinCreate(response, req)
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("status/content type = %d %q, want 200 application/json", response.Code, response.Header().Get("Content-Type"))
	}
	var created map[string]string
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if len(created["key"]) != 10 {
		t.Fatalf("multipart create key length = %d, want 10", len(created["key"]))
	}
	paste, err := h.db.GetPasteByID(created["key"])
	if err != nil || paste == nil || paste.Content != "multipart haste content" {
		t.Fatalf("multipart field was not stored: paste=%v err=%v", paste, err)
	}
}

func TestHastebinCreate_Empty(t *testing.T) {
	h, _ := newCompatHandler(t)
	req := httptest.NewRequest(http.MethodPost, "/documents", strings.NewReader("   "))
	rr := httptest.NewRecorder()
	h.HastebinCreate(rr, req)
	if rr.Code != http.StatusOK || rr.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("status/content type = %d %q, want 200 application/json", rr.Code, rr.Header().Get("Content-Type"))
	}
	var created map[string]string
	if err := json.Unmarshal(rr.Body.Bytes(), &created); err != nil || len(created["key"]) != 10 {
		t.Fatalf("empty document response = %q, want a 10-character key", rr.Body.String())
	}
}

func TestHastebinGet_Missing(t *testing.T) {
	h, _ := newCompatHandler(t)
	req := withID(httptest.NewRequest(http.MethodGet, "/documents/nope", nil), "nope")
	rr := httptest.NewRecorder()
	h.HastebinGet(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rr.Code)
	}
	if got := rr.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	if want := hasteFixture(t, "haste_document_not_found.json", "", ""); !bytes.Equal(rr.Body.Bytes(), want) {
		t.Fatalf("body = %q, want Haste fixture %q", rr.Body.Bytes(), want)
	}
}

func hasteFixture(t *testing.T, name, placeholder, value string) []byte {
	t.Helper()
	fixture, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read pinned Haste fixture %s: %v", name, err)
	}
	if placeholder != "" {
		fixture = bytes.ReplaceAll(fixture, []byte(placeholder), []byte(value))
	}
	return bytes.TrimSuffix(fixture, []byte("\n"))
}

func TestHastebinRawTargetFixtures(t *testing.T) {
	h, _ := newCompatHandler(t)

	t.Run("missing_document", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/raw/missing", nil)
		req = withID(req, "missing")
		response := httptest.NewRecorder()
		h.HastebinRaw(response, req)
		fixture, err := os.ReadFile("testdata/haste_raw_not_found.json")
		if err != nil {
			t.Fatalf("read pinned Haste raw not-found fixture: %v", err)
		}
		fixture = bytes.TrimSuffix(fixture, []byte("\n"))
		if response.Code != http.StatusNotFound || response.Header().Get("Content-Type") != "application/json" || !bytes.Equal(response.Body.Bytes(), fixture) {
			t.Fatalf("Haste raw missing response = (%d, %q, %q), want target fixture", response.Code, response.Header().Get("Content-Type"), response.Body.String())
		}
	})

	t.Run("raw_content", func(t *testing.T) {
		id, _, err := h.ph.CreatePasteInternal("", "raw haste fixture", "text", model.VisibilityPublic, 0, nil)
		if err != nil {
			t.Fatalf("CreatePasteInternal: %v", err)
		}
		req := httptest.NewRequest(http.MethodGet, "/raw/"+id, nil)
		req = withID(req, id)
		response := httptest.NewRecorder()
		h.HastebinRaw(response, req)
		if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "text/plain" || !bytes.Equal(response.Body.Bytes(), hasteFixture(t, "haste_raw_found.txt", "", "")) {
			t.Fatalf("Haste raw response = (%d, %q, %q), want target fixture", response.Code, response.Header().Get("Content-Type"), response.Body.String())
		}
	})
}

// ─── dpaste ───────────────────────────────────────────────────────────────────

func dpastePost(t *testing.T, h *Handler, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v2/", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	h.DpasteCreate(rr, req)
	return rr
}

func TestDpasteCreate_CurrentDocumentedResponseFixture(t *testing.T) {
	h, _ := newCompatHandler(t)
	rr := dpastePost(t, h, url.Values{"content": {"hello dpaste"}, "title": {"Fixture title"}, "syntax": {"go"}})
	if rr.Code != http.StatusCreated || rr.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("create response = (%d, %q), want 201 text/plain; charset=utf-8", rr.Code, rr.Header().Get("Content-Type"))
	}
	id := strings.TrimPrefix(rr.Body.String(), "http://example.com/")
	if id == rr.Body.String() || id == "" || rr.Header().Get("Location") != rr.Body.String() {
		t.Fatalf("create response URL = %q, Location = %q", rr.Body.String(), rr.Header().Get("Location"))
	}
	if want := bytes.TrimSuffix(dpasteFixture(t, "dpaste_create_url.txt", id), []byte("\n")); !bytes.Equal(rr.Body.Bytes(), want) {
		t.Fatalf("create body = %q, want fixture %q", rr.Body.Bytes(), want)
	}
	paste, err := h.db.GetPasteByID(id)
	if err != nil || paste == nil || paste.Title != "Fixture title" || paste.Language != "go" || paste.Content != "hello dpaste" {
		t.Fatalf("created paste = %#v, error = %v", paste, err)
	}
}

func dpasteFixture(t *testing.T, name, id string) []byte {
	t.Helper()
	fixture, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read dpaste fixture %s: %v", name, err)
	}
	fixture = bytes.ReplaceAll(fixture, []byte("{id}"), []byte(id))
	return fixture
}

func TestDpasteCreate_Empty(t *testing.T) {
	h, _ := newCompatHandler(t)
	rr := dpastePost(t, h, url.Values{"content": {""}})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rr.Code)
	}
	if rr.Header().Get("Content-Type") != "text/plain; charset=utf-8" || rr.Body.String() == "" {
		t.Fatalf("empty response = (%d, %q, %q), want a plain-text validation error", rr.Code, rr.Header().Get("Content-Type"), rr.Body.String())
	}
}

func TestDpasteItemDetailMissingUsesTargetNotFoundFixture(t *testing.T) {
	h, _ := newCompatHandler(t)
	req := withID(httptest.NewRequest(http.MethodGet, "/api/item_detail/missing", nil), "missing")
	response := httptest.NewRecorder()
	h.DpasteItemDetail(response, req)
	if response.Code != http.StatusNotFound || response.Header().Get("Content-Type") != "text/html; charset=UTF-8" || !bytes.Equal(response.Body.Bytes(), dpasteFixture(t, "dpaste_not_found.html", "")) {
		t.Fatalf("missing item detail = (%d, %q, %q), want target not-found fixture", response.Code, response.Header().Get("Content-Type"), response.Body.String())
	}
}

func TestDpasteItemDetailUsesDocumentedFixture(t *testing.T) {
	h, _ := newCompatHandler(t)
	id, _, err := h.ph.CreatePasteInternal("Fixture title", "data", "go", 0, 0, nil)
	if err != nil {
		t.Fatalf("CreatePasteInternal: %v", err)
	}
	req := withID(httptest.NewRequest(http.MethodGet, "/api/item_detail/"+id, nil), id)
	response := httptest.NewRecorder()
	h.DpasteItemDetail(response, req)
	want := dpasteFixture(t, "dpaste_item_detail.json", id)
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/json" || !bytes.Equal(response.Body.Bytes(), want) {
		t.Fatalf("item detail response = (%d, %q, %q), want target fixture %q", response.Code, response.Header().Get("Content-Type"), response.Body.String(), want)
	}
}

// ─── curl-upload family ───────────────────────────────────────────────────────

func TestRootUpload_Sprunge(t *testing.T) {
	h, _ := newCompatHandler(t)
	form := url.Values{"sprunge": {"sprunge body"}}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	h.RootUpload(rr, req)

	if rr.Code != http.StatusOK || rr.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("sprunge response = (%d, %q), want 200 text/plain; charset=utf-8", rr.Code, rr.Header().Get("Content-Type"))
	}
	id := strings.TrimPrefix(strings.TrimSpace(rr.Body.String()), "http://example.com/raw/")
	if id == rr.Body.String() || id == "" {
		t.Fatalf("sprunge body = %q, want raw URL", rr.Body.String())
	}
	if want := dpasteFixture(t, "sprunge_upload.txt", id); !bytes.Equal(rr.Body.Bytes(), want) {
		t.Fatalf("sprunge body = %q, want fixture %q", rr.Body.Bytes(), want)
	}
}

func TestRootUpload_IxIo(t *testing.T) {
	h, _ := newCompatHandler(t)
	form := url.Values{"f:1": {"ixio body"}}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	h.RootUpload(rr, req)

	if rr.Code != http.StatusOK || rr.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("ix.io response = (%d, %q), want 200 text/plain; charset=utf-8", rr.Code, rr.Header().Get("Content-Type"))
	}
	id := strings.TrimPrefix(strings.TrimSpace(rr.Body.String()), "http://example.com/raw/")
	if id == rr.Body.String() || id == "" {
		t.Fatalf("ix.io body = %q, want raw URL", rr.Body.String())
	}
	if want := dpasteFixture(t, "ixio_upload.txt", id); !bytes.Equal(rr.Body.Bytes(), want) {
		t.Fatalf("ix.io body = %q, want fixture %q", rr.Body.Bytes(), want)
	}
}

func TestRootUpload_ZeroXMultipartFile(t *testing.T) {
	h, _ := newCompatHandler(t)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "paste.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte("0x0 file content"))
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rr := httptest.NewRecorder()
	h.RootUpload(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("0x0 status = %d, want 200", rr.Code)
	}
	if got := rr.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Fatalf("0x0 Content-Type = %q, want text/plain; charset=utf-8", got)
	}
	if token := rr.Header().Get("X-Token"); token == "" {
		t.Fatal("0x0 response missing X-Token header")
	} else {
		id := strings.TrimPrefix(strings.TrimSpace(rr.Body.String()), "http://example.com/raw/")
		if id == rr.Body.String() || id == "" {
			t.Fatalf("0x0 body = %q, want raw URL", rr.Body.String())
		}
		if want := dpasteFixture(t, "zerox_upload.txt", id); !bytes.Equal(rr.Body.Bytes(), want) {
			t.Fatalf("0x0 body = %q, want fixture %q", rr.Body.Bytes(), want)
		}
	}
}

func TestRootUpload_ExceedsConfiguredMaxSize(t *testing.T) {
	h, _ := newCompatHandler(t)
	h.ph.SetMaxSize(8)

	form := url.Values{"sprunge": {"this body is way over eight bytes"}}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	h.RootUpload(rr, req)

	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", rr.Code)
	}
}

// ─── curl-upload family — subdomain-forced dispatch ────────────────────────────
//
// On tb./termbin./ix./sprunge./0x0./st. subdomains, the server's compatModeGate
// threads the resolved target into the request context via WithTarget; when no
// distinguishing form field is present, RootUpload must treat the whole body as
// that target's content instead of falling through to the native create handler.

func TestRootUpload_SubdomainForced_Termbin(t *testing.T) {
	h, _ := newCompatHandler(t)
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("termbin subdomain body"))
	req = WithTarget(req, "termbin")
	rr := httptest.NewRecorder()
	h.RootUpload(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	if got := rr.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want text/plain; charset=utf-8", got)
	}
	id := strings.TrimPrefix(strings.TrimSpace(rr.Body.String()), "http://example.com/")
	if id == rr.Body.String() || id == "" {
		t.Fatalf("body = %q, want bare ID URL", rr.Body.String())
	}
	if want := dpasteFixture(t, "termbin_http.txt", id); !bytes.Equal(rr.Body.Bytes(), want) {
		t.Fatalf("body = %q, want fixture %q", rr.Body.Bytes(), want)
	}
}

// curl sends --data-binary bodies as application/x-www-form-urlencoded, which
// ParseForm would consume; the raw body must still reach the target.
func TestRootUpload_SubdomainForced_Termbin_URLEncodedRawBody(t *testing.T) {
	h, _ := newCompatHandler(t)
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("hello from curl --data-binary"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req = WithTarget(req, "termbin")
	rr := httptest.NewRecorder()
	h.RootUpload(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body = %q, want 200", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "://") {
		t.Fatalf("body = %q, want a paste URL", rr.Body.String())
	}
}

func TestRootUpload_SubdomainForced_IxIo(t *testing.T) {
	h, _ := newCompatHandler(t)
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("ix.io subdomain body"))
	req = WithTarget(req, "ixio")
	rr := httptest.NewRecorder()
	h.RootUpload(rr, req)

	if rr.Code != http.StatusOK || rr.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("response = (%d, %q), want 200 text/plain; charset=utf-8", rr.Code, rr.Header().Get("Content-Type"))
	}
	id := strings.TrimPrefix(strings.TrimSpace(rr.Body.String()), "http://example.com/raw/")
	if id == rr.Body.String() || id == "" {
		t.Fatalf("body = %q, want raw URL", rr.Body.String())
	}
	if want := dpasteFixture(t, "ixio_upload.txt", id); !bytes.Equal(rr.Body.Bytes(), want) {
		t.Fatalf("body = %q, want fixture %q", rr.Body.Bytes(), want)
	}
}

func TestRootUpload_SubdomainForced_Sprunge(t *testing.T) {
	h, _ := newCompatHandler(t)
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("sprunge subdomain body"))
	req = WithTarget(req, "sprunge")
	rr := httptest.NewRecorder()
	h.RootUpload(rr, req)

	if rr.Code != http.StatusOK || rr.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("response = (%d, %q), want 200 text/plain; charset=utf-8", rr.Code, rr.Header().Get("Content-Type"))
	}
	id := strings.TrimPrefix(strings.TrimSpace(rr.Body.String()), "http://example.com/raw/")
	if id == rr.Body.String() || id == "" {
		t.Fatalf("body = %q, want raw URL", rr.Body.String())
	}
	if want := dpasteFixture(t, "sprunge_upload.txt", id); !bytes.Equal(rr.Body.Bytes(), want) {
		t.Fatalf("body = %q, want fixture %q", rr.Body.Bytes(), want)
	}
}

func TestRootUpload_SubdomainForced_ZeroX0(t *testing.T) {
	h, _ := newCompatHandler(t)
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("0x0 subdomain body"))
	req = WithTarget(req, "zerox0")
	rr := httptest.NewRecorder()
	h.RootUpload(rr, req)

	if rr.Code != http.StatusOK || rr.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("response = (%d, %q), want 200 text/plain; charset=utf-8", rr.Code, rr.Header().Get("Content-Type"))
	}
	id := strings.TrimPrefix(strings.TrimSpace(rr.Body.String()), "http://example.com/raw/")
	if id == rr.Body.String() || id == "" {
		t.Fatalf("body = %q, want raw URL", rr.Body.String())
	}
	if want := dpasteFixture(t, "zerox_upload.txt", id); !bytes.Equal(rr.Body.Bytes(), want) {
		t.Fatalf("body = %q, want fixture %q", rr.Body.Bytes(), want)
	}
}

func TestRootUpload_SubdomainForced_ExceedsConfiguredMaxSize(t *testing.T) {
	h, _ := newCompatHandler(t)
	h.ph.SetMaxSize(8)
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("this body is way over eight bytes"))
	req = WithTarget(req, "sprunge")
	rr := httptest.NewRecorder()
	h.RootUpload(rr, req)

	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", rr.Code)
	}
}

func TestRootUpload_SubdomainForced_EmptyBodyFallsThroughToCreate(t *testing.T) {
	h, _ := newCompatHandler(t)
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(""))
	req = WithTarget(req, "termbin")
	rr := httptest.NewRecorder()
	h.RootUpload(rr, req)

	// termbinHTTPRespond rejects empty content with 400 rather than falling
	// through — the target dispatch always wins once a subdomain is set.
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (empty termbin subdomain body)", rr.Code)
	}
}

func TestRootUpload_EmptyDocumentedFieldUsesItsProtocolError(t *testing.T) {
	for _, field := range []string{"sprunge", "f:1"} {
		t.Run(field, func(t *testing.T) {
			h, _ := newCompatHandler(t)
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(field+"="))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			rr := httptest.NewRecorder()
			h.RootUpload(rr, req)

			if rr.Code != http.StatusBadRequest || rr.Body.String() != "no content\n" {
				t.Fatalf("response = (%d, %q), want protocol-specific no-content error", rr.Code, rr.Body.String())
			}
		})
	}
}

func TestRootUpload_MultipartCompatibilityFieldsUseDistinctIDs(t *testing.T) {
	h, _ := newCompatHandler(t)
	ids := make(map[string]string, 2)
	for _, tc := range []struct {
		name, field, content string
	}{
		{name: "sprunge", field: "sprunge", content: "multipart sprunge body"},
		{name: "ixio", field: "f:1", content: "multipart ixio body"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			if err := writer.WriteField(tc.field, tc.content); err != nil {
				t.Fatalf("write %s field: %v", tc.name, err)
			}
			if err := writer.Close(); err != nil {
				t.Fatalf("close %s form: %v", tc.name, err)
			}
			req := httptest.NewRequest(http.MethodPost, "/", &body)
			req.Host = "compat.example"
			req.Header.Set("Content-Type", writer.FormDataContentType())
			rr := httptest.NewRecorder()
			h.RootUpload(rr, req)
			if rr.Code != http.StatusOK {
				t.Fatalf("%s multipart response = (%d, %q), want 200", tc.name, rr.Code, rr.Body.String())
			}
			id := strings.TrimPrefix(strings.TrimSpace(rr.Body.String()), "http://compat.example/raw/")
			if id == rr.Body.String() || id == "" {
				t.Fatalf("%s multipart response = %q, want raw URL", tc.name, rr.Body.String())
			}
			if previous, exists := ids[id]; exists {
				t.Fatalf("%s reused multipart paste ID %q from %s", tc.name, id, previous)
			}
			ids[id] = tc.name
			paste, err := h.db.GetPasteByID(id)
			if err != nil || paste == nil || paste.Content != tc.content {
				t.Fatalf("%s multipart paste = (%+v, %v), want content %q", tc.name, paste, err, tc.content)
			}
		})
	}
}

// ─── termbinHTTPRespond (tb./termbin. subdomain HTTP alias) ───────────────────

func TestTermbinHTTPRespond_Success(t *testing.T) {
	h, _ := newCompatHandler(t)
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	rr := httptest.NewRecorder()
	h.termbinHTTPRespond(rr, req, "termbin http content")

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rr.Code)
	}
	body := strings.TrimSpace(rr.Body.String())
	if strings.Contains(body, "/raw/") {
		t.Fatalf("body = %q, want a bare id URL (no /raw/)", body)
	}
	if !strings.HasPrefix(body, "http") {
		t.Fatalf("body = %q, want a URL", body)
	}
}

func TestTermbinHTTPRespond_EmptyContent(t *testing.T) {
	h, _ := newCompatHandler(t)
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	rr := httptest.NewRecorder()
	h.termbinHTTPRespond(rr, req, "   \n")

	if rr.Code != http.StatusBadRequest || rr.Header().Get("Content-Type") != "text/plain; charset=utf-8" || rr.Body.String() != "no content\n" {
		t.Fatalf("response = (%d, %q, %q), want target empty-content response", rr.Code, rr.Header().Get("Content-Type"), rr.Body.String())
	}
}

// ─── compat create endpoints honor paste.max_size ──────────────────────────────
//
// createFromRequest (the native create path) enforces server.yml's
// paste.max_size via SetMaxSize/maxSize(), subject to the 10 MiB compatibility
// body cap, rather than falling back to Go's stdlib ParseForm default.

func TestEffectiveReadLimitCombinesConfiguredAndCompatibilityCaps(t *testing.T) {
	h, _ := newCompatHandler(t)
	tests := []struct {
		name string
		set  int64
		want int64
	}{
		{name: "smaller configured limit", set: 8, want: 8},
		{name: "compatibility cap", set: maxCompatBodySize, want: maxCompatBodySize},
		{name: "larger configured limit", set: 20 << 20, want: maxCompatBodySize},
		{name: "unlimited native limit", set: 0, want: maxCompatBodySize},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h.ph.SetMaxSize(tt.set)
			if got := h.effectiveReadLimit(); got != tt.want {
				t.Fatalf("effectiveReadLimit() = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestHastebinCreateRejectsBodyAboveCompatibilityCap(t *testing.T) {
	h, _ := newCompatHandler(t)
	h.ph.SetMaxSize(20 << 20)
	req := httptest.NewRequest(http.MethodPost, "/documents", strings.NewReader(strings.Repeat("x", int(maxCompatBodySize+1))))
	req.Header.Set("Content-Type", "text/plain")
	rr := httptest.NewRecorder()
	h.HastebinCreate(rr, req)
	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", rr.Code)
	}
}

func TestPastebinPost_ExceedsConfiguredMaxSize(t *testing.T) {
	ch, _ := newCompatHandler(t)
	ch.ph.SetMaxSize(8)

	form := url.Values{
		"api_option":     {"paste"},
		"api_paste_code": {"this content is definitely over eight bytes"},
	}
	req := httptest.NewRequest(http.MethodPost, "/api/api_post.php",
		strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	rr := httptest.NewRecorder()
	ch.PastebinPost(rr, req)

	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413\nbody: %s", rr.Code, rr.Body.String())
	}
}

func TestLenCreate_ExceedsConfiguredMaxSize(t *testing.T) {
	h, _ := newCompatHandler(t)
	h.ph.SetMaxSize(8)

	form := url.Values{"body": {"this content is definitely over eight bytes"}}
	req := httptest.NewRequest(http.MethodPost, "/api/new", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	h.LenCreate(rr, req)

	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413\nbody: %s", rr.Code, rr.Body.String())
	}
}

func TestStikkedCreate_ExceedsConfiguredMaxSize(t *testing.T) {
	h, _ := newCompatHandler(t)
	h.ph.SetMaxSize(8)

	form := url.Values{"text": {"this content is definitely over eight bytes"}}
	req := httptest.NewRequest(http.MethodPost, "/api/create", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	h.StikkedCreate(rr, req)

	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413\nbody: %s", rr.Code, rr.Body.String())
	}
}

func TestDpasteCreate_ExceedsConfiguredMaxSize(t *testing.T) {
	h, _ := newCompatHandler(t)
	h.ph.SetMaxSize(8)

	form := url.Values{"content": {"this content is definitely over eight bytes"}}
	req := httptest.NewRequest(http.MethodPost, "/api/", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	h.DpasteCreate(rr, req)

	if rr.Code != http.StatusRequestEntityTooLarge || rr.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("response = (%d, %q), want 413 text/plain response", rr.Code, rr.Header().Get("Content-Type"))
	}
}

// ─── termbin / fiche (raw TCP) ────────────────────────────────────────────────

// termbinRoundTrip drives TermbinServe over an in-memory socket pair: it writes
// content, half-closes, and returns the server's response line.
func termbinRoundTrip(t *testing.T, h *Handler, content string, maxSize int64) string {
	t.Helper()
	srvConn, cliConn := net.Pipe()
	// net.Pipe has no half-close, so the server's read ends on the deadline; a
	// short timeout keeps the test fast.
	go h.TermbinServe(srvConn, "http://paste.example", maxSize, 250*time.Millisecond)

	_ = cliConn.SetDeadline(time.Now().Add(3 * time.Second))
	// Write in a goroutine: when the server reads less than the full input
	// (over-limit case) the remaining write blocks until the server closes, so
	// the write error here is expected and ignored.
	go func() {
		_, _ = cliConn.Write([]byte(content))
	}()
	resp, _ := io.ReadAll(cliConn)
	_ = cliConn.Close()
	return string(resp)
}

func TestTermbinServe_Success(t *testing.T) {
	h, _ := newCompatHandler(t)
	resp := termbinRoundTrip(t, h, "termbin content\n", 32768)
	id := strings.TrimSuffix(strings.TrimPrefix(resp, "http://paste.example/"), "\n")
	if id == resp || id == "" {
		t.Fatalf("response = %q, want a base URL line", resp)
	}
	want := strings.ReplaceAll(string(dpasteFixture(t, "termbin_tcp.txt", id)), "{base}", "paste.example")
	if resp != want {
		t.Fatalf("response = %q, want target fixture %q", resp, want)
	}
}

func TestTermbinServe_Empty(t *testing.T) {
	h, _ := newCompatHandler(t)
	resp := termbinRoundTrip(t, h, "   \n", 32768)
	if !strings.HasPrefix(resp, "Error:") {
		t.Fatalf("response = %q, want an Error: line", resp)
	}
}

func TestTermbinServe_TooLarge(t *testing.T) {
	h, _ := newCompatHandler(t)
	resp := termbinRoundTrip(t, h, strings.Repeat("x", 64), 16)
	if !strings.Contains(resp, "too large") {
		t.Fatalf("response = %q, want a too-large error", resp)
	}
}

func TestRootUpload_FallthroughToCreate(t *testing.T) {
	h, _ := newCompatHandler(t)

	// No curl-upload field present → delegate to the native create handler.
	form := url.Values{"content": {"native create"}}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	h.RootUpload(rr, req)

	// The native create handler responds (redirect or success), never a 404.
	if rr.Code == http.StatusNotFound {
		t.Fatalf("fallthrough status = %d, native create did not run", rr.Code)
	}
}

// ─── CreatePasteInternal — binary content ────────────────────────────────────

// TestCreatePasteInternal_BinaryStoredBase64 verifies the compat/termbin
// creation path detects binary content, stores it base64-encoded, and sets
// ContentType so viewers render it correctly.
func TestCreatePasteInternal_BinaryStoredBase64(t *testing.T) {
	h, db := newCompatHandler(t)

	raw := string([]byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x01})
	id, _, err := h.ph.CreatePasteInternal("img", raw, "text", 0, 0, nil)
	if err != nil {
		t.Fatalf("CreatePasteInternal: %v", err)
	}

	paste, err := db.GetPasteByID(id)
	if err != nil || paste == nil {
		t.Fatalf("GetPasteByID(%q): %v", id, err)
	}
	if paste.ContentType != "image/png" {
		t.Errorf("ContentType: got %q, want image/png", paste.ContentType)
	}
	decoded, err := base64.StdEncoding.DecodeString(paste.Content)
	if err != nil {
		t.Fatalf("stored content is not base64: %v", err)
	}
	if string(decoded) != raw {
		t.Errorf("decoded content does not match original bytes")
	}
}

// TestCreatePasteInternal_TextKeepsEmptyContentType verifies plain text is
// stored unmodified with an empty ContentType.
func TestCreatePasteInternal_TextKeepsEmptyContentType(t *testing.T) {
	h, db := newCompatHandler(t)

	id, _, err := h.ph.CreatePasteInternal("t", "plain text content", "text", 0, 0, nil)
	if err != nil {
		t.Fatalf("CreatePasteInternal: %v", err)
	}

	paste, err := db.GetPasteByID(id)
	if err != nil || paste == nil {
		t.Fatalf("GetPasteByID(%q): %v", id, err)
	}
	if paste.ContentType != "" {
		t.Errorf("ContentType: got %q, want empty", paste.ContentType)
	}
	if paste.Content != "plain text content" {
		t.Errorf("Content: got %q, want unmodified text", paste.Content)
	}
}
