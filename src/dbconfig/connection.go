package dbconfig

import (
	"net/url"
	"strings"
)

// RemoteTLSFiles names optional database CA and client certificate files.
type RemoteTLSFiles struct {
	CA   string
	Cert string
	Key  string
}

// EncodeRawURLUserInfo safely percent-encodes raw user information before URL parsing.
func EncodeRawURLUserInfo(raw string) (string, error) {
	separator := strings.Index(raw, "://")
	if separator < 0 {
		return raw, nil
	}
	if parsed, err := url.Parse(raw); err == nil && parsed.User == nil {
		return raw, nil
	}
	start := separator + 3
	at := rawUserInfoEnd(raw, start)
	if at < 0 {
		return raw, nil
	}
	userinfo := raw[start:at]
	colon := strings.IndexByte(userinfo, ':')
	username, password := userinfo, ""
	hasPassword := colon >= 0
	if hasPassword {
		username, password = userinfo[:colon], userinfo[colon+1:]
	}
	username = decodeValidPercentEscapes(username)
	password = decodeValidPercentEscapes(password)
	var credentials string
	if hasPassword {
		credentials = url.UserPassword(username, password).String()
	} else {
		credentials = url.User(username).String()
	}
	return raw[:start] + credentials + raw[at:], nil
}

func rawUserInfoEnd(raw string, start int) int {
	for search := start; search < len(raw); {
		offset := strings.IndexByte(raw[search:], '@')
		if offset < 0 {
			break
		}
		at := search + offset
		search = at + 1
		hostStart := at + 1
		hostEnd := hostStart
		for hostEnd < len(raw) && !strings.ContainsRune("/?#@", rune(raw[hostEnd])) {
			hostEnd++
		}
		if hostEnd < len(raw) && raw[hostEnd] == '@' {
			continue
		}
		candidate := raw[hostStart:hostEnd]
		if candidate != "" && validURLHostPort(candidate) {
			return at
		}
	}
	return -1
}

func validURLHostPort(value string) bool {
	if strings.HasSuffix(value, ":") {
		return false
	}
	parsed, err := url.Parse("//" + value)
	return err == nil && parsed.Hostname() != ""
}

// HasURLPassword recognizes a URL password containing raw reserved characters.
func HasURLPassword(raw string) bool {
	encoded, err := EncodeRawURLUserInfo(raw)
	if err != nil {
		return false
	}
	parsed, err := url.Parse(encoded)
	if err != nil || parsed.User == nil {
		return false
	}
	_, ok := parsed.User.Password()
	return ok
}

func decodeValidPercentEscapes(value string) string {
	var out strings.Builder
	out.Grow(len(value))
	for i := 0; i < len(value); i++ {
		if value[i] == '%' && i+2 < len(value) && isHex(value[i+1]) && isHex(value[i+2]) {
			out.WriteByte(unhex(value[i+1])<<4 | unhex(value[i+2]))
			i += 2
			continue
		}
		out.WriteByte(value[i])
	}
	return out.String()
}

func isHex(value byte) bool {
	return value >= '0' && value <= '9' || value >= 'a' && value <= 'f' || value >= 'A' && value <= 'F'
}

func unhex(value byte) byte {
	switch {
	case value >= '0' && value <= '9':
		return value - '0'
	case value >= 'a' && value <= 'f':
		return value - 'a' + 10
	default:
		return value - 'A' + 10
	}
}
