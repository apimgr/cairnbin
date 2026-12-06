package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/apimgr/cairnbin/src/common/i18n"
	"github.com/apimgr/cairnbin/src/common/secretbox"
	"github.com/apimgr/cairnbin/src/config"
)

type securityResearcherContact struct {
	Email string `json:"email"`
	GPG   string `json:"gpg,omitempty"`
}

func encryptSecurityResearcherContact(key []byte, email, gpg string) ([]byte, error) {
	plain, err := json.Marshal(securityResearcherContact{Email: email, GPG: gpg})
	if err != nil {
		return nil, fmt.Errorf("encode researcher contact: %w", err)
	}
	sealed, err := secretbox.Seal(key, plain)
	if err != nil {
		return nil, fmt.Errorf("encrypt researcher contact: %w", err)
	}
	return sealed, nil
}

func decryptSecurityResearcherContact(key, sealed []byte) (securityResearcherContact, error) {
	plain, err := secretbox.Open(key, sealed)
	if err != nil {
		return securityResearcherContact{}, fmt.Errorf("decrypt researcher contact: %w", err)
	}
	var contact securityResearcherContact
	if err := json.Unmarshal(plain, &contact); err != nil {
		return securityResearcherContact{}, fmt.Errorf("decode researcher contact: %w", err)
	}
	return contact, nil
}

func securityReportLanguage(r *http.Request, cfg *config.Config) string {
	request := r.Clone(r.Context())
	urlCopy := *r.URL
	query := urlCopy.Query()
	query.Del("lang")
	urlCopy.RawQuery = query.Encode()
	request.URL = &urlCopy
	if language := i18n.LangFromRequest(request); i18n.IsAvailable(language) {
		return strings.ToLower(strings.TrimSpace(language))
	}
	return i18n.GetLanguage("", cfg.Server.I18n.DefaultLanguage)
}
