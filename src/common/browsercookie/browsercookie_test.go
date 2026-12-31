package browsercookie

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOwnerTokenCookiesReadsCurrentName(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.AddCookie(&http.Cookie{Name: OwnerTokenName, Value: "current"})

	cookies := OwnerTokenCookies(request)
	if len(cookies) != 1 || cookies[0].Name != OwnerTokenName || cookies[0].Value != "current" {
		t.Fatalf("owner-token cookies = %#v", cookies)
	}
	if value := OwnerTokenValue(request); value != "current" {
		t.Fatalf("OwnerTokenValue = %q, want current", value)
	}
}
