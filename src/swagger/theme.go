package swagger

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"

	"github.com/apimgr/cairnbin/src/common/theme"
)

// nextTheme returns the following mode in the dark → light → auto → dark
// cycle used by the site-wide no-JS theme toggle (AI.md "Themes
// (NON-NEGOTIABLE - PROJECT-WIDE)"). The Swagger UI viewer posts to the same
// /server/preferences endpoint as the rest of the site so its theme stays synchronized
// with the project-wide `theme` cookie instead of keeping independent state.
// Viewer colors live in the generated swagger-theme.css stylesheet and use
// the canonical palette shared by the web, TUI, Swagger, and GraphQL views.
func nextTheme(cur string) string {
	switch cur {
	case "dark":
		return "light"
	case "light":
		return "auto"
	default:
		return "dark"
	}
}

// ThemeCSSHandler serves the generated, unlayered Swagger theme mapping.
func (h *Handler) ThemeCSSHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		css := swaggerThemeCSS()
		digest := sha256.Sum256([]byte(css))
		etag := `"` + hex.EncodeToString(digest[:]) + `"`
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("ETag", etag)
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(css))
	})
}

func swaggerThemeCSS() string {
	var css strings.Builder
	writeSwaggerTheme(&css, "html.theme-dark", theme.ThemePaletteDark)
	writeSwaggerTheme(&css, "html.theme-light", theme.ThemePaletteLight)
	writeSwaggerTheme(&css, "html.theme-auto", theme.ThemePaletteDark)
	css.WriteString("@media (prefers-color-scheme: light) {\n")
	writeSwaggerTheme(&css, "html.theme-auto", theme.ThemePaletteLight)
	css.WriteString("}\n")
	return css.String()
}

func writeSwaggerTheme(css *strings.Builder, root string, palette theme.ThemePalette) {
	fmt.Fprintf(css, `%s .swagger-ui {
  --swagger-bg: %s;
  --swagger-surface: %s;
  --swagger-border: %s;
  --swagger-text: %s;
  --swagger-muted: %s;
  --swagger-link: %s;
  --swagger-get: %s;
  --swagger-post: %s;
  --swagger-put: %s;
  --swagger-delete: %s;
  background: var(--swagger-bg);
  color: var(--swagger-text);
}
%s .swagger-ui .opblock {
  background: var(--swagger-surface);
  border-color: var(--swagger-border);
}
%s .swagger-ui .opblock-summary:hover,
%s .swagger-ui .param-table tr:hover {
  background: color-mix(in srgb, var(--swagger-link) 12%%, var(--swagger-bg));
}
%s .swagger-ui .method-get { color: var(--swagger-get); border-color: var(--swagger-get); }
%s .swagger-ui .method-post { color: var(--swagger-post); border-color: var(--swagger-post); }
%s .swagger-ui .method-put { color: var(--swagger-put); border-color: var(--swagger-put); }
%s .swagger-ui .method-delete { color: var(--swagger-delete); border-color: var(--swagger-delete); }
%s .swagger-ui .opblock-path,
%s .swagger-ui .param-type,
%s .swagger-ui .body-schema { color: var(--swagger-text); }
%s .swagger-ui .opblock-summary-desc,
%s .swagger-ui .param-in,
%s .swagger-ui .body-desc { color: var(--swagger-muted); }
%s .swagger-ui input,
%s .swagger-ui textarea,
%s .swagger-ui select {
  background: var(--swagger-surface);
  color: var(--swagger-text);
  border-color: var(--swagger-border);
}
`, root, palette.Background, palette.Surface, palette.Border, palette.Foreground, palette.Muted, palette.Primary, palette.Info, palette.Success, palette.Warning, palette.Error,
		root, root, root, root, root, root, root, root, root, root, root, root, root, root, root, root)
}
