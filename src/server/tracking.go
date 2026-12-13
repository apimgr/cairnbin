package server

import (
	"encoding/json"
	"html"
	"html/template"
	"net/url"
	"strings"

	"github.com/apimgr/cairnbin/src/config"
)

type tracker struct {
	tags string
	body string
}

func jsString(value string) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func trackerFor(cfg config.TrackingConfig) (tracker, bool) {
	id := html.EscapeString(cfg.ID)
	base := strings.TrimSuffix(cfg.URL, "/")
	switch cfg.Type {
	case "google":
		if strings.HasPrefix(cfg.ID, "G-") {
			return tracker{
				tags: `<script async src="https://www.googletagmanager.com/gtag/js?id=` + url.QueryEscape(cfg.ID) + `"></script>`,
				body: "window.dataLayer=window.dataLayer||[];function gtag(){dataLayer.push(arguments);}" +
					"gtag('js',new Date());gtag('config'," + jsString(cfg.ID) + ");",
			}, true
		}
		return tracker{
			tags: `<script async src="https://www.google-analytics.com/analytics.js"></script>`,
			body: "window.ga=window.ga||function(){(ga.q=ga.q||[]).push(arguments)};ga.l=+new Date;" +
				"ga('create'," + jsString(cfg.ID) + ",'auto');ga('send','pageview');",
		}, true
	case "matomo", "piwik":
		return tracker{body: "var _paq=window._paq=window._paq||[];_paq.push(['trackPageView']);" +
			"_paq.push(['enableLinkTracking']);_paq.push(['setTrackerUrl'," + jsString(base+"/matomo.php") + "]);" +
			"_paq.push(['setSiteId'," + jsString(cfg.ID) + "]);var g=document.createElement('script');" +
			"g.async=true;g.src=" + jsString(base+"/matomo.js") + ";document.head.appendChild(g);"}, true
	case "owa":
		return tracker{body: "var owa_baseUrl=" + jsString(base+"/") + ";var owa_cmds=window.owa_cmds=window.owa_cmds||[];" +
			"owa_cmds.push(['setSiteId'," + jsString(cfg.ID) + "]);owa_cmds.push(['trackPageView']);owa_cmds.push(['trackClicks']);" +
			"var o=document.createElement('script');o.async=true;o.src=owa_baseUrl+'modules/base/js/owa.tracker-combined-min.js';" +
			"document.head.appendChild(o);"}, true
	case "fathom":
		src := "https://cdn.usefathom.com/script.js"
		if cfg.URL != "" {
			src = base + "/tracker.js"
		}
		return tracker{tags: `<script src="` + html.EscapeString(src) + `" data-site="` + id + `" defer></script>`}, true
	case "plausible":
		src := "https://plausible.io/js/script.js"
		if cfg.URL != "" {
			src = base + "/js/script.js"
		}
		return tracker{tags: `<script defer data-domain="` + id + `" src="` + html.EscapeString(src) + `"></script>`}, true
	case "umami":
		return tracker{tags: `<script defer src="` + html.EscapeString(base) + `/script.js" data-website-id="` + id + `"></script>`}, true
	case "simple":
		return tracker{tags: `<script async defer src="https://scripts.simpleanalyticscdn.com/latest.js"></script>`}, true
	case "cloudflare":
		value, _ := json.Marshal(map[string]string{"token": cfg.ID})
		return tracker{tags: `<script defer src="https://static.cloudflareinsights.com/beacon.min.js" data-cf-beacon="` + html.EscapeString(string(value)) + `"></script>`}, true
	case "", "none":
		return tracker{}, false
	default:
		return tracker{}, false
	}
}

func renderTrackingScript(cfg config.TrackingConfig, prefix string) template.HTML {
	tracking, ok := trackerFor(cfg)
	if !ok {
		return ""
	}
	out := tracking.tags
	if tracking.body != "" {
		out += `<script async src="` + html.EscapeString(strings.TrimRight(prefix, "/")) + `/server/tracking.js"></script>`
	}
	return template.HTML(out)
}

func trackingScriptBody(cfg config.TrackingConfig) string {
	tracking, ok := trackerFor(cfg)
	if !ok {
		return ""
	}
	return tracking.body
}

func renderTrackingNoscript(cfg config.TrackingConfig) template.HTML {
	if cfg.Type != "simple" {
		return ""
	}
	return template.HTML(`<noscript><img src="https://queue.simpleanalyticscdn.com/noscript.gif" alt="" referrerpolicy="no-referrer-when-downgrade"></noscript>`)
}

func trackingCSPHosts(cfg config.TrackingConfig) (script, connect, image string) {
	origin := func(raw string) string {
		parsed, err := url.Parse(raw)
		if err != nil || parsed.Host == "" {
			return ""
		}
		return parsed.Scheme + "://" + parsed.Host
	}
	base := strings.TrimSuffix(cfg.URL, "/")
	switch cfg.Type {
	case "google":
		if strings.HasPrefix(cfg.ID, "G-") {
			return "https://www.googletagmanager.com", "https://www.google-analytics.com https://analytics.google.com", ""
		}
		return "https://www.google-analytics.com", "https://www.google-analytics.com", ""
	case "matomo", "piwik", "owa", "umami":
		host := origin(base)
		return host, host, ""
	case "fathom":
		if cfg.URL != "" {
			return origin(base), origin(base), ""
		}
		return "https://cdn.usefathom.com", "https://cdn.usefathom.com", ""
	case "plausible":
		if cfg.URL != "" {
			return origin(base), origin(base), ""
		}
		return "https://plausible.io", "https://plausible.io", ""
	case "simple":
		return "https://scripts.simpleanalyticscdn.com", "", "https://queue.simpleanalyticscdn.com"
	case "cloudflare":
		return "https://static.cloudflareinsights.com", "https://cloudflareinsights.com", ""
	default:
		return "", "", ""
	}
}
