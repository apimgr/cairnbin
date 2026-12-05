package graphql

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
// (NON-NEGOTIABLE - PROJECT-WIDE)"). The GraphiQL viewer posts to the same
// /server/preferences endpoint as the rest of the site so its theme stays synchronized
// with the project-wide `theme` cookie instead of keeping independent state.
// Viewer colors live in the generated graphql-theme.css stylesheet and use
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

// ThemeCSSHandler serves the generated, unlayered GraphiQL theme mapping.
func (h *Handler) ThemeCSSHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		css := graphqlThemeCSS()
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

func graphqlThemeCSS() string {
	var css strings.Builder
	writeGraphQLTheme(&css, "html.theme-dark", theme.ThemePaletteDark)
	writeGraphQLTheme(&css, "html.theme-light", theme.ThemePaletteLight)
	writeGraphQLTheme(&css, "html.theme-auto", theme.ThemePaletteDark)
	css.WriteString("@media (prefers-color-scheme: light) {\n")
	writeGraphQLTheme(&css, "html.theme-auto", theme.ThemePaletteLight)
	css.WriteString("}\n")
	return css.String()
}

func writeGraphQLTheme(css *strings.Builder, root string, palette theme.ThemePalette) {
	fmt.Fprintf(css, `%s .graphiql-container {
  --graphiql-bg: %s;
  --graphiql-surface: %s;
  --graphiql-border: %s;
  --graphiql-text: %s;
  --graphiql-muted: %s;
  --graphiql-accent: %s;
  --graphiql-success: %s;
  background: var(--graphiql-bg);
  color: var(--graphiql-text);
}
%s .graphiql-container .pane,
%s .graphiql-container .schema-panel {
  background: var(--graphiql-bg);
  border-color: var(--graphiql-border);
}
%s .graphiql-container .pane-header,
%s .graphiql-container .vars-pane {
  background: var(--graphiql-surface);
  color: var(--graphiql-text);
  border-color: var(--graphiql-border);
}
%s .graphiql-container textarea,
%s .graphiql-container .result-window,
%s .graphiql-container .schema-panel pre {
  background: var(--graphiql-surface);
  color: var(--graphiql-text);
  border-color: var(--graphiql-border);
}
%s .graphiql-container .pane-header span,
%s .graphiql-container .schema-panel h3 { color: var(--graphiql-muted); }
%s .graphiql-container .execute-button {
  background: var(--graphiql-success);
  color: var(--graphiql-bg);
}
%s .graphiql-container .toolbar-button {
  background: var(--graphiql-surface);
  color: var(--graphiql-text);
  border-color: var(--graphiql-border);
}
%s .graphiql-container :focus-visible { outline-color: var(--graphiql-accent); }
`, root, palette.Background, palette.Surface, palette.Border, palette.Foreground, palette.Muted, palette.Primary, palette.Success,
		root, root, root, root, root, root, root, root, root, root, root, root)
}
