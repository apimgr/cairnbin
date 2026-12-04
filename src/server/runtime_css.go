package server

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/apimgr/cairnbin/src/common/buildinfo"
	"github.com/apimgr/cairnbin/src/config"
)

func (s *Server) handleRuntimeCSS(w http.ResponseWriter, r *http.Request) {
	css := runtimeCSS(s.liveCfg())
	stamp := runtimeCSSHash(css)
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("ETag", `"`+stamp+`"`)
	if r.URL.Query().Get("v") == runtimeCSSAssetStamp(css) {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	if r.Header.Get("If-None-Match") == `"`+stamp+`"` {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = w.Write([]byte(css))
}

func runtimeCSS(cfg *config.Config) string {
	toast := cfg.Server.Notifications.WebUI
	defaults := config.DefaultConfig().Server.Notifications.WebUI
	accent := strings.TrimSpace(cfg.Web.UI.Accent)
	if _, ok := parseAccent(accent); !ok {
		accent = ""
	}
	if accent == "" && toast.Duration == defaults.Duration && toast.WarningDuration == defaults.WarningDuration {
		return ""
	}
	var css strings.Builder
	css.WriteString("@layer tokens {\n")
	if toast.Duration != defaults.Duration || toast.WarningDuration != defaults.WarningDuration {
		css.WriteString("  :root {\n")
		if toast.Duration != defaults.Duration {
			fmt.Fprintf(&css, "    --toast-duration: %dms;\n", max(toast.Duration, 0)*1000)
		}
		if toast.WarningDuration != defaults.WarningDuration {
			fmt.Fprintf(&css, "    --toast-duration-warning: %dms;\n", max(toast.WarningDuration, 0)*1000)
		}
		css.WriteString("  }\n")
	}
	if rgb, ok := parseAccent(accent); ok {
		dark := accessibleAccent(rgb, [3]float64{40, 42, 54}, true)
		light := accessibleAccent(rgb, [3]float64{255, 255, 255}, false)
		writeAccentTokens(&css, ":root, html.theme-dark", dark, 0.15)
		writeAccentTokens(&css, "html.theme-light", light, 0.12)
		writeAccentTokens(&css, "html.theme-auto", dark, 0.15)
		css.WriteString("  @media (prefers-color-scheme: light) {\n")
		writeAccentTokens(&css, "html.theme-auto", light, 0.12)
		css.WriteString("  }\n")
	}
	css.WriteString("}\n")
	return css.String()
}

func runtimeCSSRequired(cfg *config.Config) bool {
	return runtimeCSS(cfg) != ""
}

func runtimeCSSAssetStamp(css string) string {
	return buildinfo.AssetStamp() + "-" + runtimeCSSHash(css)
}

func (s *Server) runtimeCSSAssetURL(prefix, path string) string {
	css := runtimeCSS(s.liveCfg())
	return buildinfo.AssetURL(prefix, path) + "-" + runtimeCSSHash(css)
}

func runtimeCSSHash(css string) string {
	digest := sha256.Sum256([]byte(css))
	return hex.EncodeToString(digest[:])
}

type rgbColor [3]float64

func parseAccent(value string) (rgbColor, bool) {
	value = strings.TrimPrefix(strings.TrimSpace(value), "#")
	if len(value) != 6 {
		return rgbColor{}, false
	}
	var color rgbColor
	for idx := range color {
		component, err := strconv.ParseUint(value[idx*2:idx*2+2], 16, 8)
		if err != nil {
			return rgbColor{}, false
		}
		color[idx] = float64(component)
	}
	return color, true
}

func accessibleAccent(color, background rgbColor, lighten bool) rgbColor {
	if contrastRatio(color, background) >= 4.5 {
		return color
	}
	h, s, l := rgbToHSL(color)
	for step := 0; step < 100; step++ {
		if lighten {
			l += 0.01
		} else {
			l -= 0.01
		}
		l = math.Max(0, math.Min(1, l))
		adjusted := hslToRGB(h, s, l)
		if contrastRatio(adjusted, background) >= 4.5 || l == 0 || l == 1 {
			return adjusted
		}
	}
	return color
}

func writeAccentTokens(css *strings.Builder, selector string, color rgbColor, alpha float64) {
	red, green, blue := int(math.Round(color[0])), int(math.Round(color[1])), int(math.Round(color[2]))
	fmt.Fprintf(css, "  %s {\n    --color-primary: #%02x%02x%02x;\n    --color-primary-bg: rgba(%d, %d, %d, %.2f);\n    --color-accent-primary: var(--color-primary);\n    --color-accent-hover: var(--color-primary);\n    --accent: var(--color-primary);\n    --color-accent-gradient: linear-gradient(135deg, var(--color-primary) 0%%, var(--color-accent-secondary) 100%%);\n  }\n", selector, red, green, blue, red, green, blue, alpha)
}

func contrastRatio(left, right rgbColor) float64 {
	linear := func(value float64) float64 {
		value /= 255
		if value <= 0.04045 {
			return value / 12.92
		}
		return math.Pow((value+0.055)/1.055, 2.4)
	}
	luminance := func(color rgbColor) float64 {
		return 0.2126*linear(color[0]) + 0.7152*linear(color[1]) + 0.0722*linear(color[2])
	}
	a, b := luminance(left), luminance(right)
	if a < b {
		a, b = b, a
	}
	return (a + 0.05) / (b + 0.05)
}

func rgbToHSL(color rgbColor) (float64, float64, float64) {
	r, g, b := color[0]/255, color[1]/255, color[2]/255
	maximum, minimum := math.Max(r, math.Max(g, b)), math.Min(r, math.Min(g, b))
	delta := maximum - minimum
	h, l := 0.0, (maximum+minimum)/2
	if delta == 0 {
		return h, 0, l
	}
	s := delta / (1 - math.Abs(2*l-1))
	switch maximum {
	case r:
		h = math.Mod((g-b)/delta, 6)
	case g:
		h = (b-r)/delta + 2
	default:
		h = (r-g)/delta + 4
	}
	h *= 60
	if h < 0 {
		h += 360
	}
	return h, s, l
}

func hslToRGB(h, s, l float64) rgbColor {
	c := (1 - math.Abs(2*l-1)) * s
	x := c * (1 - math.Abs(math.Mod(h/60, 2)-1))
	m := l - c/2
	var r, g, b float64
	switch {
	case h < 60:
		r, g = c, x
	case h < 120:
		r, g = x, c
	case h < 180:
		g, b = c, x
	case h < 240:
		g, b = x, c
	case h < 300:
		r, b = x, c
	default:
		r, b = c, x
	}
	return rgbColor{math.Round((r + m) * 255), math.Round((g + m) * 255), math.Round((b + m) * 255)}
}
