package swagger

import "strings"

// Route describes a single API operation for the generated OpenAPI spec.
type Route struct {
	Method      string
	Path        string
	OperationID string
	GraphQLExclude string
	Tag         string
	Summary     string
	Description string
	Params      []Param
	Body        *BodySpec
	Responses   map[int]ResponseSpec
}

// Param describes an operation parameter (path, query, header).
type Param struct {
	Name string
	// "path", "query", "header"
	In          string
	Required    bool
	Description string
	Schema      map[string]interface{}
}

// BodySpec describes a request body.
type BodySpec struct {
	Required    bool
	Description string
	ContentType string
	Schema      map[string]interface{}
}

// ResponseSpec describes an HTTP response.
type ResponseSpec struct {
	Description string
	ContentType string
	Schema      map[string]interface{}
}

// Routes returns canonical API annotations for the OpenAPI and MCP documents.
// Third-party compatibility routes remain in IDEA's compatibility inventories
// and are excluded from these generated documents (AI.md PART 14).
func Routes(apiVersion string) []Route {
	apiBase := "/api/" + apiVersion

	pasteSchema := map[string]interface{}{
		"type": "object",
		"required": []string{"id", "title", "content", "language", "is_link", "is_public", "created_at", "burn_after_read", "view_count"},
		"properties": map[string]interface{}{
			"id":              map[string]interface{}{"type": "string", "example": "AbCdEfGh"},
			"title":           map[string]interface{}{"type": "string", "example": "My Paste"},
			"content":         map[string]interface{}{"type": "string", "example": "hello world"},
			"language":        map[string]interface{}{"type": "string", "example": "go"},
			"is_link":         map[string]interface{}{"type": "boolean", "example": false, "description": "If true, content is a redirect target URL, not paste text"},
			"is_public":       map[string]interface{}{"type": "boolean", "example": true},
			"created_at":      map[string]interface{}{"type": "string", "format": "date-time"},
			"expires_at":      map[string]interface{}{"type": "string", "format": "date-time", "nullable": true},
			"burn_after_read": map[string]interface{}{"type": "integer", "example": 0},
			"view_count":      map[string]interface{}{"type": "integer", "example": 42},
		},
	}

	pasteListItemSchema := map[string]interface{}{
		"type": "object", "required": []string{"id", "title", "language", "views", "burn_after", "created_at"},
		"properties": map[string]interface{}{
			"id": map[string]interface{}{"type": "string"}, "title": map[string]interface{}{"type": "string"},
			"language": map[string]interface{}{"type": "string"}, "content_type": map[string]interface{}{"type": "string"},
			"views": map[string]interface{}{"type": "integer"}, "burn_after": map[string]interface{}{"type": "integer"},
			"expires_at": map[string]interface{}{"type": "string", "format": "date-time", "nullable": true},
			"created_at": map[string]interface{}{"type": "string", "format": "date-time"},
		},
	}
	pasteListSchema := map[string]interface{}{
		"type": "object", "required": []string{"ok", "data", "pagination"},
		"properties": map[string]interface{}{
			"ok": map[string]interface{}{"type": "boolean"},
			"data": map[string]interface{}{"type": "array", "items": pasteListItemSchema},
			"pagination": map[string]interface{}{"type": "object", "required": []string{"page", "limit", "total", "pages"}, "properties": map[string]interface{}{
				"page": map[string]interface{}{"type": "integer"}, "limit": map[string]interface{}{"type": "integer"},
				"total": map[string]interface{}{"type": "integer"}, "pages": map[string]interface{}{"type": "integer"},
			}},
		},
	}

	createSchema := map[string]interface{}{
		"type":     "object",
		"required": []string{"content"},
		"properties": map[string]interface{}{
			"content":    map[string]interface{}{"type": "string", "description": "Paste body text. If the entire trimmed content is exactly one http:// or https:// URL and nothing else, the paste is auto-detected as a link (is_link=true in the response) — there is no request field to set this explicitly"},
			"title":      map[string]interface{}{"type": "string", "description": "Optional title"},
			"language":   map[string]interface{}{"type": "string", "description": "Chroma language identifier; omit for auto-detect; ignored when content is auto-detected as a link"},
			"visibility": map[string]interface{}{"type": "string", "enum": []string{"public", "unlisted"}, "default": "public", "description": "Public pastes are listed; unlisted pastes are accessible by URL only"},
			"expires_in": map[string]interface{}{"type": "string", "example": "1d", "description": "Duration: 1h 1d 1w 1m 3m 6m 1y 18m 2y never"},
			"burn_after": map[string]interface{}{"type": "integer", "default": 0, "description": "Delete after N views (0 = disabled; max 9999)"},
		},
	}

	errSchema := map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"error": map[string]interface{}{"type": "string"},
		},
	}

	homepageSchema := map[string]interface{}{
		"type":     "object",
		"required": []string{"ok", "data"},
		"properties": map[string]interface{}{
			"ok": map[string]interface{}{"type": "boolean", "enum": []bool{true}},
			"data": map[string]interface{}{
				"type":     "object",
				"required": []string{"title", "description", "actions", "stats", "sections"},
				"properties": map[string]interface{}{
					"title":       map[string]interface{}{"type": "string"},
					"description": map[string]interface{}{"type": "string"},
					"badge": map[string]interface{}{"type": "object", "nullable": true, "properties": map[string]interface{}{"label": map[string]interface{}{"type": "string"}, "status": map[string]interface{}{"type": "string"}}},
					"lead_component": map[string]interface{}{"type": "string", "nullable": true},
					"actions": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "object", "required": []string{"id", "label", "url", "primary"}, "properties": map[string]interface{}{"id": map[string]interface{}{"type": "string"}, "label": map[string]interface{}{"type": "string"}, "url": map[string]interface{}{"type": "string", "format": "uri-reference"}, "primary": map[string]interface{}{"type": "boolean"}}}},
					"stats": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "object", "required": []string{"id", "label", "value"}, "properties": map[string]interface{}{"id": map[string]interface{}{"type": "string"}, "label": map[string]interface{}{"type": "string"}, "value": map[string]interface{}{"type": "string"}}}},
					"sections": map[string]interface{}{
						"type": "array",
						"items": map[string]interface{}{
							"type":     "object",
							"required": []string{"id", "title", "description", "items"},
							"properties": map[string]interface{}{
								"id":          map[string]interface{}{"type": "string"},
								"title":       map[string]interface{}{"type": "string"},
								"description": map[string]interface{}{"type": "string"},
								"items": map[string]interface{}{
									"type": "array",
									"items": map[string]interface{}{
										"type":     "object",
								"required": []string{"id", "label", "description"},
										"properties": map[string]interface{}{
											"id":          map[string]interface{}{"type": "string"},
											"label":       map[string]interface{}{"type": "string"},
											"url":         map[string]interface{}{"type": "string", "format": "uri-reference", "nullable": true},
											"description": map[string]interface{}{"type": "string"},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	stringMap := map[string]interface{}{"type": "object", "additionalProperties": map[string]interface{}{"type": "string"}}
	apiInfoSchema := map[string]interface{}{
		"type": "object", "required": []string{"ok", "data"},
		"properties": map[string]interface{}{
			"ok": map[string]interface{}{"type": "boolean"},
			"data": map[string]interface{}{"type": "object", "properties": map[string]interface{}{
				"name": map[string]interface{}{"type": "string"}, "version": map[string]interface{}{"type": "string"},
				"endpoints": map[string]interface{}{"type": "object", "additionalProperties": stringMap}, "examples": stringMap,
			}},
		},
	}
	autodiscoverSchema := map[string]interface{}{
		"type": "object", "required": []string{"ok", "data"},
		"properties": map[string]interface{}{
			"ok": map[string]interface{}{"type": "boolean"},
			"data": map[string]interface{}{"type": "object", "properties": map[string]interface{}{
				"name": map[string]interface{}{"type": "string"}, "version": map[string]interface{}{"type": "string"},
				"api": map[string]interface{}{"type": "object", "properties": map[string]interface{}{"current_version": map[string]interface{}{"type": "string"}}},
				"urls": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
				"cli_versions": map[string]interface{}{"type": "object", "additionalProperties": map[string]interface{}{"type": "object", "properties": map[string]interface{}{"version": map[string]interface{}{"type": "string"}, "sha256": map[string]interface{}{"type": "string"}}}},
				"cli_min_version": map[string]interface{}{"type": "string"}, "onion": map[string]interface{}{"type": "string"}, "i2p": map[string]interface{}{"type": "string"},
			}},
		},
	}
	healthChecksSchema := map[string]interface{}{"type": "object", "x-graphql-health-checks": true, "additionalProperties": map[string]interface{}{"type": "string"}}
	healthStatsSchema := map[string]interface{}{"type": "object", "x-graphql-health-stats": true, "additionalProperties": map[string]interface{}{"type": "integer", "format": "int64"}}
	healthSchema := map[string]interface{}{"type": "object", "required": []string{"project", "status", "version", "go_version", "build", "uptime", "mode", "db_type", "db_locality", "timestamp", "features", "checks", "stats"}, "properties": map[string]interface{}{
		"project": map[string]interface{}{"type": "object", "required": []string{"name", "tagline", "description"}, "properties": map[string]interface{}{"name": map[string]interface{}{"type": "string"}, "tagline": map[string]interface{}{"type": "string"}, "description": map[string]interface{}{"type": "string"}}},
		"status": map[string]interface{}{"type": "string"}, "degraded_reasons": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}}, "pending_restart": map[string]interface{}{"type": "boolean"}, "restart_reason": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
		"version": map[string]interface{}{"type": "string"}, "go_version": map[string]interface{}{"type": "string"}, "build": map[string]interface{}{"type": "object", "required": []string{"commit", "date"}, "properties": map[string]interface{}{"commit": map[string]interface{}{"type": "string"}, "date": map[string]interface{}{"type": "string"}}},
		"uptime": map[string]interface{}{"type": "string"}, "mode": map[string]interface{}{"type": "string"}, "db_type": map[string]interface{}{"type": "string"}, "db_locality": map[string]interface{}{"type": "string"}, "timestamp": map[string]interface{}{"type": "string", "format": "date-time"},
		"features": map[string]interface{}{"type": "object", "required": []string{"tor", "i2p", "geoip", "cache"}, "properties": map[string]interface{}{
			"tor": map[string]interface{}{"type": "object", "required": []string{"enabled", "running", "state", "status", "hostname"}, "properties": map[string]interface{}{"enabled": map[string]interface{}{"type": "boolean"}, "running": map[string]interface{}{"type": "boolean"}, "state": map[string]interface{}{"type": "string"}, "status": map[string]interface{}{"type": "string"}, "hostname": map[string]interface{}{"type": "string"}}},
			"i2p": map[string]interface{}{"type": "object", "required": []string{"enabled", "running", "state", "status", "hostname", "provider"}, "properties": map[string]interface{}{"enabled": map[string]interface{}{"type": "boolean"}, "running": map[string]interface{}{"type": "boolean"}, "state": map[string]interface{}{"type": "string"}, "status": map[string]interface{}{"type": "string"}, "hostname": map[string]interface{}{"type": "string"}, "provider": map[string]interface{}{"type": "string"}}},
			"geoip": map[string]interface{}{"type": "string"}, "cache": map[string]interface{}{"type": "object", "required": []string{"fallback"}, "properties": map[string]interface{}{"fallback": map[string]interface{}{"type": "boolean"}}},
			"database": map[string]interface{}{"type": "object", "required": []string{"fallback"}, "properties": map[string]interface{}{"fallback": map[string]interface{}{"type": "boolean"}}},
		}},
		"checks": healthChecksSchema, "stats": healthStatsSchema,
		"maintenance": map[string]interface{}{"type": "object", "required": []string{"reason", "message", "since", "self_healing"}, "properties": map[string]interface{}{"reason": map[string]interface{}{"type": "string"}, "message": map[string]interface{}{"type": "string"}, "since": map[string]interface{}{"type": "string", "format": "date-time"}, "self_healing": map[string]interface{}{"type": "object", "required": []string{"enabled", "exhausted", "attempts"}, "properties": map[string]interface{}{"enabled": map[string]interface{}{"type": "boolean"}, "exhausted": map[string]interface{}{"type": "boolean"}, "attempts": map[string]interface{}{"type": "integer"}, "last_attempt": map[string]interface{}{"type": "string", "format": "date-time", "nullable": true}, "next_attempt": map[string]interface{}{"type": "string", "format": "date-time", "nullable": true}}}}},
	}}

	routes := []Route{
		{Method: "GET", Path: "/api", OperationID: "getApi", Tag: "server", Summary: "API discovery", Description: "Returns API service metadata and endpoint examples.", Responses: map[int]ResponseSpec{200: {Description: "API discovery information", ContentType: "application/json", Schema: apiInfoSchema}}},
		{Method: "GET", Path: apiBase, OperationID: "getApiV1", Tag: "server", Summary: "Versioned API discovery", Description: "Returns API service metadata and endpoint examples for this API version.", Responses: map[int]ResponseSpec{200: {Description: "Versioned API discovery information", ContentType: "application/json", Schema: apiInfoSchema}}},
		{Method: "GET", Path: "/api/autodiscover", OperationID: "getAutodiscover", Tag: "server", Summary: "Client discovery", Description: "Returns service URLs, optional overlay addresses, and client update metadata.", Responses: map[int]ResponseSpec{200: {Description: "Client discovery information", ContentType: "application/json", Schema: autodiscoverSchema}}},
		{
			Method:      "GET",
			Path:        apiBase + "/homepage",
			OperationID: "getHomepage",
			Tag:         "server",
			Summary:     "Homepage data",
			Description: "Returns the validated homepage content rendered by the HTML homepage.",
			Responses: map[int]ResponseSpec{
				200: {Description: "Homepage data", ContentType: "application/json", Schema: homepageSchema},
			},
		},
		{
			Method:      "GET",
			Path:        apiBase + "/pastes",
			OperationID: "listPastes",
			Tag:         "pastes",
			Summary:     "List public pastes",
			Description: "Returns recent public pastes by default. Use scope=owned with a valid owner Bearer token to list all of that owner's non-expired pastes, including unlisted pastes.",
			Params: []Param{
				{Name: "page", In: "query", Required: false, Description: "Page number (default 1)", Schema: map[string]interface{}{"type": "integer", "default": 1}},
				{Name: "limit", In: "query", Required: false, Description: "Items per page (1–250, default 250)", Schema: map[string]interface{}{"type": "integer", "minimum": 1, "maximum": 250, "default": 250}},
				{Name: "scope", In: "query", Required: false, Description: "public (default) or owned; owned requires an owner Bearer token", Schema: map[string]interface{}{"type": "string", "enum": []string{"public", "owned"}, "default": "public"}},
				{Name: "search", In: "query", Required: false, Description: "Search paste content and metadata", Schema: map[string]interface{}{"type": "string"}},
				{Name: "type", In: "query", Required: false, Description: "Filter by content type", Schema: map[string]interface{}{"type": "string"}},
				{Name: "sort", In: "query", Required: false, Description: "Sort field", Schema: map[string]interface{}{"type": "string"}},
				{Name: "order", In: "query", Required: false, Description: "Sort direction", Schema: map[string]interface{}{"type": "string"}},
			},
			Responses: map[int]ResponseSpec{
				200: {Description: "OK", ContentType: "application/json", Schema: pasteListSchema},
				400: {Description: "Invalid scope", ContentType: "application/json", Schema: errSchema},
				401: {Description: "Owner token required for scope=owned", ContentType: "application/json", Schema: errSchema},
				500: {Description: "Internal server error", ContentType: "application/json", Schema: errSchema},
			},
		},
		{
			Method:      "POST",
			Path:        apiBase + "/pastes",
			Tag:         "pastes",
			Summary:     "Create paste",
			Description: "Creates a new paste. Accepts JSON or multipart/form-data.",
			Body: &BodySpec{
				Required:    true,
				Description: "Paste creation request",
				ContentType: "application/json",
				Schema:      createSchema,
			},
			Responses: map[int]ResponseSpec{
				201: {Description: "Paste created", ContentType: "application/json", Schema: pasteSchema},
				400: {Description: "Bad request", ContentType: "application/json", Schema: errSchema},
				429: {Description: "Rate limit exceeded", ContentType: "application/json", Schema: errSchema},
			},
		},
		{
			Method:      "GET",
			Path:        apiBase + "/pastes/{id}",
			OperationID: "getPaste",
			Tag:         "pastes",
			Summary:     "Get paste",
			Description: "Returns paste metadata and content by ID. If the paste is a link (is_link=true), responds with a 302 redirect to the target URL instead of a JSON body — use the /raw endpoint to retrieve the target URL as text without redirecting.",
			Params: []Param{
				{Name: "id", In: "path", Required: true, Description: "Paste identifier", Schema: map[string]interface{}{"type": "string"}},
			},
			Responses: map[int]ResponseSpec{
				200: {Description: "OK", ContentType: "application/json", Schema: pasteSchema},
				302: {Description: "Paste is a link; redirects to the target URL"},
				404: {Description: "Paste not found", ContentType: "application/json", Schema: errSchema},
			},
		},
		{
			Method:      "DELETE",
			Path:        apiBase + "/pastes/{id}",
			Tag:         "pastes",
			Summary:     "Delete paste",
			Description: "Deletes a paste. Requires `Authorization: Bearer <token>` header (the delete token returned at creation time).",
			Params: []Param{
				{Name: "id", In: "path", Required: true, Description: "Paste identifier", Schema: map[string]interface{}{"type": "string"}},
			},
			Responses: map[int]ResponseSpec{
				204: {Description: "Deleted"},
				401: {Description: "Unauthorized", ContentType: "application/json", Schema: errSchema},
				404: {Description: "Paste not found", ContentType: "application/json", Schema: errSchema},
			},
		},
		{
			Method:      "GET",
			Path:        apiBase + "/pastes/{id}/raw",
			OperationID: "getPasteRaw",
			Tag:         "pastes",
			Summary:     "Get raw paste content",
			Description: "Returns the raw paste text as plain text. For links (is_link=true), returns the target URL as plain text without redirecting.",
			Params: []Param{
				{Name: "id", In: "path", Required: true, Description: "Paste identifier", Schema: map[string]interface{}{"type": "string"}},
			},
			Responses: map[int]ResponseSpec{
				200: {Description: "Raw paste text", ContentType: "text/plain"},
				404: {Description: "Paste not found", ContentType: "text/plain"},
			},
		},
		{
			Method:      "GET",
			Path:        apiBase + "/server/healthz",
			OperationID: "getHealth",
			Tag:         "server",
			Summary:     "Health check",
			Description: "Returns server health status and basic metrics.",
			Responses: map[int]ResponseSpec{
				200: {
					Description: "OK",
					ContentType: "application/json",
					Schema: healthSchema,
				},
			},
		},
		{
			Method:      "GET",
			Path:        apiBase + "/server/healthz.txt",
			GraphQLExclude: "Health response uses the single health field",
			Tag:         "server",
			Summary:     "Health check as plain text",
			Description: "Returns the server health document as flat key: value lines.",
			Responses: map[int]ResponseSpec{
				200: {Description: "Health status text", ContentType: "text/plain"},
			},
		},
		{
			Method:      "GET",
			Path:        apiBase + "/server/version",
			OperationID: "getServerVersion",
			Tag:         "server",
			Summary:     "Version info",
			Description: "Returns the server version, commit ID, and build date.",
			Responses: map[int]ResponseSpec{
				200: {
					Description: "OK",
					ContentType: "application/json",
					Schema: map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"version": map[string]interface{}{"type": "string"},
							"go_version": map[string]interface{}{"type": "string"},
							"build": map[string]interface{}{"type": "object", "properties": map[string]interface{}{"commit": map[string]interface{}{"type": "string"}, "date": map[string]interface{}{"type": "string"}}},
						},
					},
				},
			},
		},
		{
			Method:      "GET",
			Path:        apiBase + "/server/swagger",
			OperationID: "getServerSwagger",
			GraphQLExclude: "Document",
			Tag:         "server",
			Summary:     "OpenAPI specification",
			Description: "Returns the OpenAPI 3.0.3 JSON specification for this API.",
			Responses: map[int]ResponseSpec{
				200: {Description: "OpenAPI JSON spec", ContentType: "application/json"},
			},
		},
		{
			Method:      "POST",
			Path:        apiBase + "/server/graphql",
			Tag:         "server",
			Summary:     "GraphQL endpoint",
			Description: "Executes a GraphQL query or mutation. The interactive GraphiQL explorer is available at /server/docs/graphql.",
			Body: &BodySpec{
				Required:    true,
				ContentType: "application/json",
				Description: "GraphQL request with query and optional variables.",
				Schema: map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"query":     map[string]interface{}{"type": "string"},
						"variables": map[string]interface{}{"type": "object"},
					},
					"required": []string{"query"},
				},
			},
			Responses: map[int]ResponseSpec{
				200: {
					Description: "GraphQL response",
					ContentType: "application/json",
					Schema: map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"data":   map[string]interface{}{"type": "object"},
							"errors": map[string]interface{}{"type": "array"},
						},
					},
				},
			},
		},

		// ─── pastebin.com compatibility ─────────────────────────────────────────
		{
			Method:      "POST",
			Path:        "/api/api_post.php",
			Tag:         "compatibility",
			Summary:     "pastebin.com — create / list / delete",
			Description: "Wire-compatible with the pastebin.com API (https://pastebin.com/doc_api). Dispatches on `api_option`: `paste` (default) creates a paste; `list` returns recent public pastes as XML; `delete` removes a paste; `userdetails` returns a stub XML user record. `api_dev_key` and `api_user_key` are silently ignored.",
			Body: &BodySpec{
				Required:    true,
				ContentType: "application/x-www-form-urlencoded",
				Description: "pastebin.com form fields",
				Schema: map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"api_option":            map[string]interface{}{"type": "string", "enum": []string{"paste", "list", "delete", "userdetails"}, "default": "paste"},
						"api_paste_code":        map[string]interface{}{"type": "string", "description": "Paste content (required for paste)"},
						"api_paste_name":        map[string]interface{}{"type": "string", "description": "Optional title"},
						"api_paste_format":      map[string]interface{}{"type": "string", "description": "Language/format identifier"},
						"api_paste_private":     map[string]interface{}{"type": "string", "enum": []string{"0", "1", "2"}, "description": "0=public 1=unlisted 2=private (treated as unlisted)"},
						"api_paste_expire_date": map[string]interface{}{"type": "string", "description": "N/A 10M 1H 1D 1W 2W 1M 6M 1Y"},
						"api_dev_key":           map[string]interface{}{"type": "string", "description": "Ignored — any value accepted"},
					},
				},
			},
			Responses: map[int]ResponseSpec{
				200: {Description: "Paste URL (plain text) or XML response depending on api_option", ContentType: "text/plain"},
				400: {Description: "Bad request", ContentType: "text/plain"},
			},
		},
		{
			Method:      "GET",
			Path:        "/api/api_raw.php",
			Tag:         "compatibility",
			Summary:     "pastebin.com — get raw paste",
			Description: "Wire-compatible with pastebin.com raw content endpoint. Returns the paste body as plain text.",
			Params: []Param{
				{Name: "i", In: "query", Required: true, Description: "Paste ID", Schema: map[string]interface{}{"type": "string"}},
			},
			Responses: map[int]ResponseSpec{
				200: {Description: "Raw paste content", ContentType: "text/plain"},
				404: {Description: "Paste not found", ContentType: "text/plain"},
			},
		},
		{
			Method:      "POST",
			Path:        "/api/api_login.php",
			Tag:         "compatibility",
			Summary:     "pastebin.com — login (stub)",
			Description: "Wire-compatible stub. Always returns ANONYMOUS. Required by tools that call this endpoint before creating pastes.",
			Responses: map[int]ResponseSpec{
				200: {Description: "Always returns ANONYMOUS", ContentType: "text/plain"},
			},
		},

		// ─── microbin compatibility ──────────────────────────────────────────────
		{
			Method:      "POST",
			Path:        apiBase + "/pasta",
			Tag:         "compatibility",
			Summary:     "microbin — create paste",
			Description: "Implements the selected MicroBin create route. Accepts `content`, `title`, `language`, `visibility`, `expiry`, and `burn_after` fields.",
			Body: &BodySpec{
				Required:    true,
				ContentType: "application/x-www-form-urlencoded",
				Description: "microbin paste fields",
				Schema: map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"content":          map[string]interface{}{"type": "string"},
						"title":            map[string]interface{}{"type": "string"},
						"language":   map[string]interface{}{"type": "string"},
						"visibility": map[string]interface{}{"type": "string"},
						"expiry":     map[string]interface{}{"type": "string"},
						"burn_after": map[string]interface{}{"type": "integer"},
					},
				},
			},
			Responses: map[int]ResponseSpec{
				200: {Description: "Created paste as JSON", ContentType: "application/json"},
				400: {Description: "Bad request", ContentType: "application/json"},
			},
		},
		{
			Method:      "GET",
			Path:        apiBase + "/pasta",
			Tag:         "compatibility",
			Summary:     "microbin — list pastes",
			Description: "Returns a list of pastes in microbin JSON format.",
			Responses: map[int]ResponseSpec{
				200: {Description: "Paste list as JSON", ContentType: "application/json"},
			},
		},
		{
			Method:      "GET",
			Path:        apiBase + "/pasta/{id}",
			Tag:         "compatibility",
			Summary:     "microbin — get paste",
			Description: "Returns a single paste by ID in microbin JSON format.",
			Params: []Param{
				{Name: "id", In: "path", Required: true, Description: "Paste ID", Schema: map[string]interface{}{"type": "string"}},
			},
			Responses: map[int]ResponseSpec{
				200: {Description: "Paste as JSON", ContentType: "application/json"},
				404: {Description: "Not found", ContentType: "application/json"},
			},
		},
		{
			Method:      "DELETE",
			Path:        apiBase + "/pasta/{id}",
			Tag:         "compatibility",
			Summary:     "microbin — delete paste",
			Description: "Deletes a paste by ID.",
			Params: []Param{
				{Name: "id", In: "path", Required: true, Description: "Paste ID", Schema: map[string]interface{}{"type": "string"}},
			},
			Responses: map[int]ResponseSpec{
				204: {Description: "Deleted"},
				404: {Description: "Not found", ContentType: "application/json"},
			},
		},

		// ─── lenpaste compatibility ──────────────────────────────────────────────
		{
			Method:      "POST",
			Path:        "/api/new",
			Tag:         "compatibility",
			Summary:     "lenpaste — create paste",
			Description: "Compatible with Lenpaste (https://github.com/forkmgr/lcomrade-lenpaste). The web form uses `body`, `title`, `syntax`, `expiration` (seconds), `oneUse`, `lineEnd`, `author`, `authorEmail`, and `authorURL`; the API route is `/api/v1/new`.",
			Body: &BodySpec{
				Required:    true,
				ContentType: "application/x-www-form-urlencoded",
				Description: "lenpaste paste fields",
				Schema: map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"text":   map[string]interface{}{"type": "string"},
						"title":  map[string]interface{}{"type": "string"},
						"syntax": map[string]interface{}{"type": "string"},
						"ttl":    map[string]interface{}{"type": "integer", "description": "Lifetime in seconds (0 = never)"},
						"oneUse": map[string]interface{}{"type": "boolean", "description": "Delete after first read"},
					},
				},
			},
			Responses: map[int]ResponseSpec{
				200: {Description: "Created paste as JSON", ContentType: "application/json"},
				400: {Description: "Bad request", ContentType: "application/json"},
			},
		},
		{
			Method:      "GET",
			Path:        "/api/get",
			Tag:         "compatibility",
			Summary:     "lenpaste — get paste",
			Description: "Returns a paste by ID in lenpaste JSON format. Also available at `/api/v1/get`.",
			Params: []Param{
				{Name: "id", In: "query", Required: true, Description: "Paste ID", Schema: map[string]interface{}{"type": "string"}},
			},
			Responses: map[int]ResponseSpec{
				200: {Description: "Paste as JSON", ContentType: "application/json"},
				404: {Description: "Not found", ContentType: "application/json"},
			},
		},
		{
			Method:      "DELETE",
			Path:        "/api/remove",
			Tag:         "compatibility",
			Summary:     "lenpaste — delete paste",
			Description: "Deletes a paste. Also available at `/api/v1/remove` and via GET for legacy clients.",
			Params: []Param{
				{Name: "id", In: "query", Required: true, Description: "Paste ID", Schema: map[string]interface{}{"type": "string"}},
				{Name: "deleteToken", In: "query", Required: true, Description: "Delete token returned at creation", Schema: map[string]interface{}{"type": "string"}},
			},
			Responses: map[int]ResponseSpec{
				204: {Description: "Deleted"},
				403: {Description: "Invalid token", ContentType: "application/json"},
				404: {Description: "Not found", ContentType: "application/json"},
			},
		},
		{
			Method:      "GET",
			Path:        "/api/list",
			Tag:         "compatibility",
			Summary:     "lenpaste — list pastes",
			Description: "Returns a paginated list of pastes in lenpaste JSON format. Also available at `/api/v1/list`.",
			Params: []Param{
				{Name: "pageNum", In: "query", Required: false, Description: "Page number (default 1)", Schema: map[string]interface{}{"type": "integer"}},
				{Name: "pageLen", In: "query", Required: false, Description: "Items per page (default 20)", Schema: map[string]interface{}{"type": "integer"}},
			},
			Responses: map[int]ResponseSpec{
				200: {Description: "Paste list as JSON", ContentType: "application/json"},
			},
		},
		{
			Method:      "GET",
			Path:        apiBase + "/getServerInfo",
			Tag:         "compatibility",
			Summary:     "lenpaste — server info",
			Description: "Returns server metadata in lenpaste JSON format: title, description, admin contact, limits, and syntax list.",
			Responses: map[int]ResponseSpec{
				200: {Description: "Server info as JSON", ContentType: "application/json"},
			},
		},

		// ─── stikked compatibility ───────────────────────────────────────────────
		{
			Method:      "POST",
			Path:        "/api/create",
			Tag:         "compatibility",
			Summary:     "stikked — create paste",
			Description: "Implements the selected Stikked create route. Returns the new paste URL with the target's JSON content type and newline-terminated body.",
			Body: &BodySpec{
				Required:    true,
				ContentType: "application/x-www-form-urlencoded",
				Description: "stikked paste fields",
				Schema: map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"text":    map[string]interface{}{"type": "string"},
						"title":   map[string]interface{}{"type": "string"},
						"lang":    map[string]interface{}{"type": "string"},
						"private": map[string]interface{}{"type": "string", "enum": []string{"0", "1"}},
						"expire":  map[string]interface{}{"type": "integer", "description": "Seconds until expiry (0 = never)"},
					},
				},
			},
			Responses: map[int]ResponseSpec{
				200: {Description: "Paste URL as text", ContentType: "application/json; charset=utf-8"},
				400: {Description: "Bad request", ContentType: "application/json; charset=utf-8"},
			},
		},
		// ─── hastebin / haste-server compatibility ───────────────────────────────
		{
			Method:      "POST",
			Path:        "/documents",
			Tag:         "compatibility",
			Summary:     "hastebin — create document",
			Description: "Wire-compatible with the haste-server API (https://github.com/toptal/haste-server). Accepts raw body or `application/x-www-form-urlencoded` with `data` field. Returns `{\"key\":\"<id>\"}` as JSON.",
			Body: &BodySpec{
				Required:    true,
				ContentType: "text/plain",
				Description: "Raw paste content",
				Schema:      map[string]interface{}{"type": "string"},
			},
			Responses: map[int]ResponseSpec{
				200: {
					Description: "Key assigned to the document",
					ContentType: "application/json",
					Schema: map[string]interface{}{
						"type":       "object",
						"properties": map[string]interface{}{"key": map[string]interface{}{"type": "string"}},
					},
				},
				400: {Description: "Bad request", ContentType: "application/json"},
			},
		},
		{
			Method:      "GET",
			Path:        "/documents/{key}",
			Tag:         "compatibility",
			Summary:     "hastebin — get document",
			Description: "Returns document content in hastebin JSON format: `{\"key\":\"…\",\"data\":\"…\"}`.",
			Params: []Param{
				{Name: "key", In: "path", Required: true, Description: "Document key returned by POST /documents", Schema: map[string]interface{}{"type": "string"}},
			},
			Responses: map[int]ResponseSpec{
				200: {
					Description: "Document content",
					ContentType: "application/json",
					Schema: map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"key":  map[string]interface{}{"type": "string"},
							"data": map[string]interface{}{"type": "string"},
						},
					},
				},
				404: {Description: "Not found", ContentType: "application/json"},
			},
		},

		// ─── dpaste compatibility ────────────────────────────────────────────────
		{
			Method:      "POST",
			Path:        "/api/v2/",
			Tag:         "compatibility",
			Summary:     "dpaste — create paste",
			Description: "Implements the selected dpaste API v2 create route with `content` and optional `syntax`, `title`, and `expiry_days` fields. Public item metadata is available at `/api/item_detail/{id}`. Account routes outside the supported subset use Cairnbin's normal API not-found response.",
			Body: &BodySpec{
				Required:    true,
				ContentType: "application/x-www-form-urlencoded",
				Description: "dpaste paste fields",
				Schema: map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"content": map[string]interface{}{"type": "string"},
						"syntax":     map[string]interface{}{"type": "string", "default": "text"},
						"expiry_days": map[string]interface{}{"type": "integer", "description": "Lifetime in days"},
						"title":      map[string]interface{}{"type": "string"},
					},
				},
			},
			Responses: map[int]ResponseSpec{
				201: {Description: "Created item URL in the response body and Location header", ContentType: "text/plain"},
				400: {Description: "Bad request", ContentType: "application/json"},
			},
		},

		// ─── curl-upload family (0x0.st / sprunge / ix.io) ──────────────────────
		{
			Method:      "POST",
			Path:        "/",
			Tag:         "compatibility",
			Summary:     "curl-upload — create paste (0x0.st / sprunge / ix.io)",
			Description: "Wire-compatible with the curl-upload one-liner family: 0x0.st (`-F file=@…`), sprunge (`-F sprunge=<-`), and ix.io (`-F f:1=<-`). Also accepts a raw request body. Returns the paste URL as plain text. When called with `Accept: application/json` or `?json`, returns `{\"ok\":true,\"url\":\"…\",\"delete_token\":\"…\"}`.",
			Body: &BodySpec{
				Required:    false,
				ContentType: "multipart/form-data",
				Description: "Upload via file field, sprunge field, f:1 field, or raw body",
				Schema: map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"file":    map[string]interface{}{"type": "string", "format": "binary", "description": "0x0.st style — binary file field"},
						"sprunge": map[string]interface{}{"type": "string", "description": "sprunge.us style — text field"},
						"f:1":     map[string]interface{}{"type": "string", "description": "ix.io style — text field"},
					},
				},
			},
			Responses: map[int]ResponseSpec{
				200: {Description: "Paste URL as plain text (or JSON when requested)", ContentType: "text/plain"},
				400: {Description: "Empty content", ContentType: "text/plain"},
				413: {Description: "Payload too large", ContentType: "text/plain"},
				429: {Description: "Rate limit exceeded", ContentType: "text/plain"},
			},
		},
	}
	allRoutes := mergeRouteAnnotations(routes, projectRouteAnnotations(apiVersion))
	canonicalRoutes := allRoutes[:0]
	for _, route := range allRoutes {
		if route.Tag == "compatibility" {
			continue
		}
		canonicalRoutes = append(canonicalRoutes, route)
	}
	return canonicalRoutes
}

// LocalizedRoutes returns route metadata with translated summaries,
// descriptions, parameters, and response schemas.
func LocalizedRoutes(apiVersion, lang string) []Route {
	return localizeRoutes(Routes(apiVersion), lang)
}

func projectRouteAnnotations(apiVersion string) []Route {
	apiBase := "/api/" + apiVersion
	definitions := []struct {
		method, path, summary, description string
	}{
		{"GET", "/api", "API discovery", "Returns the service name, version, and current API base URL."},
		{"GET", apiBase, "Versioned API discovery", "Returns service metadata for this API version."},
		{"GET", apiBase + "/cli/binaries/{filename}", "Download CLI binary", "Streams a published CLI binary; public unless CLI binary download authentication is enabled."},
		{"GET", apiBase + "/server/auth/check", "Check token", "Identifies the presented operator or owner token without returning it or updating its activity."},
		{"GET", apiBase + "/server/contact", "Contact metadata", "Returns public contact-form metadata and available verification options."},
		{"POST", apiBase + "/server/contact", "Submit contact message", "Submits a contact message after configured anti-spam verification."},
		{"POST", apiBase + "/server/reports/{name}", "Receive browser security reports", "Accepts CSP reports using application/csp-report and NEL or Reporting API reports using application/reports+json. Valid or malformed reports with a supported media type return an empty 204; unsupported media types return 415, and rate-limited requests return an empty 429 with Retry-After."},
		{"GET", apiBase + "/server/about", "About page data", "Returns public project and operator-supplied about-page data."},
		{"GET", apiBase + "/server/dpo", "Data protection contact", "Returns the public data-protection contact details."},
		{"GET", apiBase + "/server/help", "Help content", "Returns public help content."},
		{"GET", apiBase + "/server/help/mcp", "MCP help", "Returns MCP connection and usage help."},
		{"GET", apiBase + "/server/privacy", "Privacy information", "Returns the public privacy statement."},
		{"GET", apiBase + "/server/security", "Security information", "Returns public security contact and disclosure information."},
		{"GET", apiBase + "/server/security/policy", "Security policy", "Returns the public security policy."},
		{"GET", apiBase + "/server/security/thanks", "Security acknowledgements", "Returns public security acknowledgements."},
		{"GET", apiBase + "/server/terms", "Terms of service", "Returns the public terms of service."},
		{"GET", apiBase + "/server/graphql", "GraphQL query", "Executes a read-only GraphQL query; POST is available for queries with variables."},
		{"POST", apiBase + "/server/mcp", "MCP endpoint", "Accepts a Streamable HTTP MCP request authenticated with a bearer token."},
		{"GET", apiBase + "/server/preferences", "Read preferences", "Returns the visitor's current preferences."},
		{"POST", apiBase + "/server/preferences", "Update preferences", "Applies a partial JSON update to visitor preferences."},
		{"GET", apiBase + "/server/preferences/sync", "Export preferences", "Returns preferences and cross-device import link data."},
		{"GET", apiBase + "/server/preferences/sync/import", "Import preferences", "Applies preferences encoded in the supplied import code."},
		{"GET", apiBase + "/server/preferences/tokens", "List owner tokens", "Returns the owner's token list with token values masked."},
		{"POST", apiBase + "/server/preferences/tokens", "Create linked token", "Creates a linked owner token."},
		{"POST", apiBase + "/server/preferences/tokens/primary", "Issue primary token", "Creates a new owner and returns its primary token. A valid presented token causes a conflict."},
		{"DELETE", apiBase + "/server/preferences/tokens/primary", "Revoke primary token", "Deletes the owner, its linked tokens, and its resources after last-four-character confirmation."},
		{"POST", apiBase + "/server/preferences/tokens/primary/reveal", "Reveal primary token", "Reveals the primary owner token after the one-time confirmation flow."},
		{"POST", apiBase + "/server/preferences/tokens/primary/rotate", "Rotate primary token", "Rotates the primary owner token."},
		{"PATCH", apiBase + "/server/preferences/tokens/{id}", "Update linked token", "Updates linked-token metadata and permissions."},
		{"DELETE", apiBase + "/server/preferences/tokens/{id}", "Revoke linked token", "Revokes a linked owner token."},
		{"POST", apiBase + "/server/preferences/tokens/{id}/reveal", "Reveal linked token", "Reveals a linked owner token after the one-time confirmation flow."},
		{"POST", apiBase + "/server/preferences/tokens/{id}/rotate", "Rotate linked token", "Rotates a linked owner token."},
		{"GET", "/api/autodiscover", "Client discovery", "Returns service URLs, optional overlay addresses, and client update metadata."},
		{"GET", "/api/swagger", "OpenAPI specification alias", "Returns the current version's OpenAPI JSON specification."},
		{"POST", "/api/graphql", "GraphQL alias", "Executes a GraphQL request against the current API version."},
		{"POST", "/api/mcp", "MCP alias", "Accepts an MCP request using the current API version and bearer-token authentication."},
		{"POST", "/mcp", "MCP root alias", "Accepts an MCP request using the current API version and bearer-token authentication."},
		{"GET", "/api/healthz", "Health check alias", "Returns the current server health document."},
		{"POST", "/api/api_post.php", "Pastebin-compatible create", "Creates a paste using the pastebin.com public API form protocol."},
		{"GET", "/api/api_raw.php", "Pastebin-compatible raw paste", "Returns raw paste content using the pastebin.com API query protocol."},
		{"POST", "/api/api_login.php", "Pastebin-compatible login stub", "Returns the anonymous login response for pastebin.com protocol clients."},
		{"POST", "/api/new", "Lenpaste-compatible create", "Creates a paste using the lenpaste-compatible form protocol."},
		{"GET", "/api/get", "Lenpaste-compatible retrieve", "Returns a paste using the lenpaste-compatible JSON response."},
		{"GET", "/api/remove", "Lenpaste-compatible remove", "Removes a paste using its compat delete token."},
		{"DELETE", "/api/remove", "Lenpaste-compatible remove", "Removes a paste using its compat delete token."},
		{"GET", "/api/list", "Lenpaste-compatible list", "Lists pastes using the lenpaste-compatible response format."},
		{"POST", apiBase + "/new", "Versioned lenpaste-compatible create", "Creates a paste using the versioned lenpaste-compatible form protocol."},
		{"GET", apiBase + "/get", "Versioned lenpaste-compatible retrieve", "Returns a paste using the versioned lenpaste-compatible JSON response."},
		{"GET", apiBase + "/getServerInfo", "Lenpaste-compatible server info", "Returns server metadata using the lenpaste-compatible response format."},
		{"POST", apiBase + "/pasta", "Microbin-compatible create", "Creates a paste using the microbin-compatible request protocol."},
		{"GET", apiBase + "/pasta", "Microbin-compatible list", "Lists pastes using the microbin-compatible response format."},
		{"GET", apiBase + "/pasta/{id}", "Microbin-compatible retrieve", "Returns a paste using the microbin-compatible response format."},
		{"DELETE", apiBase + "/pasta/{id}", "Microbin-compatible delete", "Deletes a paste using the microbin-compatible delete token."},
		{"POST", "/upload", "Microbin-compatible upload", "Creates a paste using the microbin-compatible upload form."},
		{"GET", "/upload/{id}", "Microbin-compatible view", "Renders a microbin-compatible paste page."},
		{"POST", "/api/create", "Stikked-compatible create", "Creates a paste using the stikked-compatible form protocol."},
		{"GET", "/api/paste/{id}", "Stikked-compatible retrieve", "Returns a paste using the stikked-compatible JSON response."},
		{"GET", "/view/{id}", "Stikked-compatible view", "Renders a stikked-compatible paste page."},
		{"GET", "/view/raw/{id}", "Stikked-compatible raw paste", "Returns the literal paste content."},
		{"POST", "/documents", "Hastebin-compatible create", "Creates a paste from the raw request body and returns its key."},
		{"GET", "/documents/{id}", "Hastebin-compatible retrieve", "Returns paste content and key using the hastebin-compatible JSON response."},
		{"GET", "/raw/{id}", "Hastebin-compatible raw paste", "Returns the literal paste content."},
		{"POST", "/api", "Dpaste-compatible create", "Creates a paste using the dpaste-compatible form protocol."},
		{"POST", "/api/", "Dpaste-compatible trailing-slash create", "Creates a paste using the dpaste-compatible form protocol."},
		{"POST", "/api/v2", "Dpaste v2-compatible create", "Creates a paste using the dpaste v2-compatible form protocol."},
		{"POST", "/api/v2/", "Dpaste v2-compatible trailing-slash create", "Creates a paste using the dpaste v2-compatible form protocol."},
		{"POST", "/", "Curl-upload create", "Creates a paste using multipart file, sprunge, ix.io, or raw-body input."},
	}
	routes := make([]Route, 0, len(definitions))
	for _, definition := range definitions {
		tag := "server"
		lowerSummary := strings.ToLower(definition.summary)
		if strings.Contains(lowerSummary, "compatible") || strings.Contains(lowerSummary, "curl-upload") {
			tag = "compatibility"
		}
		route := Route{
			Method:      definition.method,
			Path:        definition.path,
			Tag:         tag,
			Summary:     definition.summary,
			Description: definition.description,
			Responses: map[int]ResponseSpec{
				200: {Description: "Successful response"},
				400: {Description: "Invalid request"},
				404: {Description: "Resource not found"},
			},
		}
		if route.Tag != "compatibility" && (strings.Contains(definition.path, "/server/") || strings.HasPrefix(definition.path, "/api/") || strings.HasPrefix(definition.path, apiBase)) {
			route.Tag = "server"
		}
		for _, part := range strings.Split(definition.path, "/") {
			if len(part) > 2 && part[0] == '{' && part[len(part)-1] == '}' {
				name := part[1 : len(part)-1]
				route.Params = append(route.Params, Param{
					Name: name, In: "path", Required: true,
					Description: name + " path parameter",
					Schema:      map[string]interface{}{"type": "string"},
				})
			}
		}
		if definition.method == "GET" {
			if schema := projectReadSchema(definition.path, apiBase); schema != nil {
				route.Responses[200] = ResponseSpec{
					Description: "Successful response",
					ContentType: "application/json",
					Schema:      schema,
				}
			}
		}
		if definition.path == apiBase+"/server/preferences/tokens/primary" {
			switch definition.method {
			case "POST":
				route.Responses = map[int]ResponseSpec{
					201: {Description: "Primary token issued", ContentType: "application/json"},
					409: {Description: "A valid token was already presented", ContentType: "application/json"},
					429: {Description: "Strict rate limit exceeded", ContentType: "application/json"},
				}
			case "DELETE":
				route.Body = &BodySpec{
					Required:    true,
					Description: "Type the last four characters of the primary token to delete the owner and its resources.",
					ContentType: "application/json",
					Schema: map[string]interface{}{
						"type":     "object",
						"required": []string{"confirm"},
						"properties": map[string]interface{}{
							"confirm": map[string]interface{}{"type": "string", "minLength": 4, "maxLength": 4},
						},
					},
				}
				route.Responses = map[int]ResponseSpec{
					200: {Description: "Owner and resources deleted; includes deletion counts", ContentType: "application/json"},
					400: {Description: "Confirmation is missing or invalid", ContentType: "application/json"},
					401: {Description: "Primary owner token required", ContentType: "application/json"},
					403: {Description: "Primary owner token required", ContentType: "application/json"},
					429: {Description: "Strict rate limit exceeded", ContentType: "application/json"},
				}
			}
		}
		if definition.path == apiBase+"/server/reports/{name}" {
			for i := range route.Params {
				if route.Params[i].Name == "name" {
					route.Params[i].Description = "Browser report type"
					route.Params[i].Schema = map[string]interface{}{"type": "string", "enum": []string{"csp", "nel", "default"}}
				}
			}
			route.Responses = map[int]ResponseSpec{
				204: {Description: "Report accepted or discarded; empty response"},
				404: {Description: "Unknown report type"},
				405: {Description: "Method not allowed"},
				415: {Description: "Unsupported media type", ContentType: "application/json"},
				429: {Description: "Rate limit exceeded; empty response with Retry-After"},
			}
		}
		routes = append(routes, route)
	}
	return routes
}

func projectReadSchema(path, apiBase string) map[string]interface{} {
	stringType := func() map[string]interface{} { return map[string]interface{}{"type": "string"} }
	booleanType := func() map[string]interface{} { return map[string]interface{}{"type": "boolean"} }
	stringArray := func() map[string]interface{} {
		return map[string]interface{}{"type": "array", "items": stringType()}
	}
	object := func(required []string, properties map[string]interface{}) map[string]interface{} {
		return map[string]interface{}{"type": "object", "required": required, "properties": properties}
	}
	array := func(item map[string]interface{}) map[string]interface{} {
		return map[string]interface{}{"type": "array", "items": item}
	}
	var data map[string]interface{}
	switch path {
	case apiBase + "/server/about":
		data = object([]string{"title", "content", "format"}, map[string]interface{}{
			"title": stringType(), "content": stringType(), "format": stringType(),
		})
	case apiBase + "/server/dpo":
		data = object([]string{"name", "email", "privacy_url"}, map[string]interface{}{
			"name": stringType(), "email": stringType(), "privacy_url": stringType(),
		})
	case apiBase + "/server/help":
		data = object([]string{"title", "content", "format", "url", "pages", "docs"}, map[string]interface{}{
			"title": stringType(), "content": stringType(), "format": stringType(), "url": stringType(),
			"pages": array(object([]string{"title", "path"}, map[string]interface{}{"title": stringType(), "path": stringType()})),
			"docs": object([]string{"swagger", "graphql"}, map[string]interface{}{"swagger": stringType(), "graphql": stringType()}),
		})
	case apiBase + "/server/help/mcp":
		data = object([]string{"enabled", "url", "aliases", "auth", "tools", "project"}, map[string]interface{}{
			"enabled": booleanType(), "url": stringType(), "aliases": stringArray(),
			"auth": object([]string{"scheme"}, map[string]interface{}{"scheme": stringType()}),
			"tools": array(object([]string{"name", "description"}, map[string]interface{}{"name": stringType(), "description": stringType()})),
			"project": stringType(),
		})
	case apiBase + "/server/privacy":
		data = object([]string{"data_sold", "stored_on_server", "retention", "export_available", "deletion_available", "analytics", "third_parties", "url"}, map[string]interface{}{
			"data_sold": booleanType(), "stored_on_server": booleanType(), "retention": stringType(),
			"export_available": booleanType(), "deletion_available": booleanType(), "analytics": booleanType(),
			"third_parties": array(object([]string{"name", "purpose", "data_sent", "policy_url"}, map[string]interface{}{
				"name": stringType(), "purpose": stringType(), "data_sent": stringType(), "policy_url": stringType(),
			})),
			"url": stringType(),
		})
	case apiBase + "/server/security":
		data = object([]string{"contacts", "expires", "pgp", "policy_url", "thanks_url"}, map[string]interface{}{
			"contacts": array(object([]string{"type", "value"}, map[string]interface{}{"type": stringType(), "value": stringType()})),
			"expires": stringType(),
			"pgp": object([]string{"available"}, map[string]interface{}{
				"available": booleanType(), "url": stringType(), "fingerprint": stringType(),
			}),
			"policy_url": stringType(), "thanks_url": stringType(), "report_url": stringType(),
		})
	case apiBase + "/server/security/policy":
		data = object([]string{"policy"}, map[string]interface{}{"policy": stringType()})
	case apiBase + "/server/security/thanks":
		data = object([]string{"entries"}, map[string]interface{}{
			"entries": array(object([]string{"credit", "date", "severity"}, map[string]interface{}{
				"credit": stringType(), "date": stringType(), "severity": stringType(),
			})),
		})
	case apiBase + "/server/terms":
		data = object([]string{"title", "content", "format", "url"}, map[string]interface{}{
			"title": stringType(), "content": stringType(), "format": stringType(), "url": stringType(),
		})
	default:
		return nil
	}
	return map[string]interface{}{
		"type":     "object",
		"required": []string{"ok", "data"},
		"properties": map[string]interface{}{
			"ok":   booleanType(),
			"data": data,
		},
	}
}

func mergeRouteAnnotations(existing, generated []Route) []Route {
	seen := make(map[string]struct{}, len(existing))
	for _, route := range existing {
		seen[route.Method+" "+route.Path] = struct{}{}
	}
	for _, route := range generated {
		key := route.Method + " " + route.Path
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		existing = append(existing, route)
	}
	return existing
}
