package browsercookie

import "net/http"

const OwnerTokenName = "cairnbin_owner_token_karmassz"

func OwnerTokenCookies(r *http.Request) []*http.Cookie {
	if r == nil {
		return nil
	}
	cookie, err := r.Cookie(OwnerTokenName)
	if err != nil || cookie.Value == "" {
		return nil
	}
	return []*http.Cookie{cookie}
}

func OwnerTokenValue(r *http.Request) string {
	cookies := OwnerTokenCookies(r)
	if len(cookies) == 0 {
		return ""
	}
	return cookies[0].Value
}
