package model

import (
	"mime"
	"strings"
	"time"
)

// IsTextualContentType reports whether a media type contains readable text data.
func IsTextualContentType(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	mediaType = strings.ToLower(mediaType)
	if strings.HasPrefix(mediaType, "text/") {
		return true
	}
	return mediaType == "application/json" || strings.HasSuffix(mediaType, "+json") ||
		mediaType == "application/xml" || strings.HasSuffix(mediaType, "+xml") ||
		mediaType == "application/javascript" || mediaType == "application/x-javascript" ||
		mediaType == "application/xhtml+xml" || mediaType == "image/svg+xml"
}

// Visibility constants for Paste
const (
	// listed in /recent, accessible to all
	VisibilityPublic = 0
	// accessible via direct link only
	VisibilityUnlisted = 1
)

// BlockType identifies whether an IP block comes from configuration or abuse detection.
type BlockType string

const (
	BlockTypeTemporary BlockType = "temporary"
	BlockTypePermanent BlockType = "permanent"
)

// IPBlock is the IP block model defined by AI.md PART 11.
type IPBlock struct {
	IP           string     `json:"ip"`
	CIDR         string     `json:"cidr,omitempty"`
	Type         BlockType  `json:"type"`
	Reason       string     `json:"reason"`
	BlockedAt    time.Time  `json:"blocked_at"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	OffenseCount int        `json:"offense_count"`
	AutoBlocked  bool       `json:"auto_blocked"`
}

// Paste represents a stored paste/snippet.
type Paste struct {
	ID          string `json:"id"`
	OwnerID     string `json:"-"`
	Title       string `json:"title"`
	Author      string `json:"-"`
	AuthorEmail string `json:"-"`
	AuthorURL   string `json:"-"`
	// omitted in list views; redirect target URL when IsLink
	Content string `json:"content,omitempty"`
	// detected MIME type; empty = plain text
	ContentType string `json:"content_type,omitempty"`
	Language    string `json:"language"`
	// 0=public, 1=unlisted
	Visibility int `json:"visibility"`
	// true = content is a redirect target (http/https only); GET /{id} issues 302 instead of rendering
	IsLink    bool       `json:"is_link"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	// 0=disabled, 1-9999 views then delete
	BurnAfter int `json:"burn_after"`
	// SHA-256(delete_token), never in JSON
	DeleteTokenHash string    `json:"-"`
	Views           int       `json:"views"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// PasteListItem is a minimal paste for list and recent views.
type PasteListItem struct {
	ID          string     `json:"id"`
	Title       string     `json:"title"`
	Language    string     `json:"language"`
	ContentType string     `json:"content_type,omitempty"`
	Views       int        `json:"views"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	BurnAfter   int        `json:"burn_after"`
	CreatedAt   time.Time  `json:"created_at"`
	Owned       bool       `json:"-"`
}

// CreateResponse includes a plaintext owner token only when creation issued a new owner identity.
type CreateResponse struct {
	ID         string     `json:"id"`
	Title      string     `json:"title"`
	Language   string     `json:"language"`
	Visibility int        `json:"visibility"`
	IsLink     bool       `json:"is_link"`
	BurnAfter  int        `json:"burn_after"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	Views      int        `json:"views"`
	CreatedAt  time.Time  `json:"created_at"`
	Link       string     `json:"link"`
	// Plaintext own_... returned only when a new owner identity is issued.
	OwnerToken string `json:"owner_token,omitempty"`
}

// ToListItem converts a Paste to its minimal list representation.
func (p *Paste) ToListItem() PasteListItem {
	return PasteListItem{
		ID:          p.ID,
		Title:       p.Title,
		Language:    p.Language,
		ContentType: p.ContentType,
		Views:       p.Views,
		ExpiresAt:   p.ExpiresAt,
		BurnAfter:   p.BurnAfter,
		CreatedAt:   p.CreatedAt,
	}
}
