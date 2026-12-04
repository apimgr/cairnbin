package server

import (
	"bytes"
	"strings"
	"testing"

	"github.com/apimgr/cairnbin/src/common/theme"
)

func TestCommonCSSMirrorsUnifiedThemePalette(t *testing.T) {
	tmpl, err := cssParsed("common")
	if err != nil {
		t.Fatalf("parse common CSS: %v", err)
	}
	var rendered bytes.Buffer
	if err := tmpl.Execute(&rendered, cssTemplateData{
		Dark:  theme.ThemePaletteDark,
		Light: theme.ThemePaletteLight,
	}); err != nil {
		t.Fatalf("render common CSS: %v", err)
	}

	roles := []struct {
		token string
		dark  string
		light string
	}{
		{"--color-bg-primary", theme.ThemePaletteDark.Background, theme.ThemePaletteLight.Background},
		{"--color-text-primary", theme.ThemePaletteDark.Foreground, theme.ThemePaletteLight.Foreground},
		{"--color-primary", theme.ThemePaletteDark.Primary, theme.ThemePaletteLight.Primary},
		{"--color-secondary", theme.ThemePaletteDark.Secondary, theme.ThemePaletteLight.Secondary},
		{"--color-accent", theme.ThemePaletteDark.Accent, theme.ThemePaletteLight.Accent},
		{"--color-success", theme.ThemePaletteDark.Success, theme.ThemePaletteLight.Success},
		{"--color-warning", theme.ThemePaletteDark.Warning, theme.ThemePaletteLight.Warning},
		{"--color-error", theme.ThemePaletteDark.Error, theme.ThemePaletteLight.Error},
		{"--color-info", theme.ThemePaletteDark.Info, theme.ThemePaletteLight.Info},
		{"--color-bg-elevated", theme.ThemePaletteDark.Surface, theme.ThemePaletteLight.Surface},
		{"--color-bg-secondary", theme.ThemePaletteDark.SurfaceAlt, theme.ThemePaletteLight.SurfaceAlt},
		{"--color-border", theme.ThemePaletteDark.Border, theme.ThemePaletteLight.Border},
		{"--color-muted", theme.ThemePaletteDark.Muted, theme.ThemePaletteLight.Muted},
	}
	css := rendered.String()
	for _, role := range roles {
		t.Run(strings.TrimPrefix(role.token, "--"), func(t *testing.T) {
			for _, value := range []string{role.dark, role.light} {
				declaration := role.token + ": " + value + ";"
				if !strings.Contains(css, declaration) {
					t.Errorf("common CSS is missing palette declaration %q", declaration)
				}
			}
		})
	}
}
