package server

import (
	"fmt"
	"io"
	"strings"
	"time"

	commonformat "github.com/apimgr/cairnbin/src/common/format"
	"github.com/apimgr/cairnbin/src/common/i18n"
)

func writeHealthFrontendText(w io.Writer, hr HealthResponse, lang string) {
	_, _ = fmt.Fprintf(w, "%s - %s\n\n", hr.Project.Name, hr.Project.Tagline)
	_, _ = fmt.Fprintf(w, "%s: %s\n", i18n.Translate(lang, "health.status"), healthStatusLabel(lang, hr.Status))
	_, _ = fmt.Fprintf(w, "%s: %s\n", i18n.Translate(lang, "health.version"), hr.Version)
	if parsed, ok := parseHealthTime(hr.Build.Date); ok {
		_, _ = fmt.Fprintf(w, "%s: %s (%s)\n", i18n.Translate(lang, "health.build"), hr.Build.Commit, i18n.FormatTimeInZone(parsed, lang, "UTC"))
	} else {
		_, _ = fmt.Fprintf(w, "%s: %s\n", i18n.Translate(lang, "health.build_commit"), hr.Build.Commit)
	}
	_, _ = fmt.Fprintf(w, "%s: %s\n", i18n.Translate(lang, "health.go_version"), hr.GoVersion)
	_, _ = fmt.Fprintf(w, "%s: %s\n", i18n.Translate(lang, "health.uptime"), commonformat.Duration(lang, compactUptimeDuration(hr.Uptime)))
	_, _ = fmt.Fprintf(w, "%s: %s\n", i18n.Translate(lang, "health.mode"), healthModeLabel(lang, hr.Mode))
	_, _ = fmt.Fprintf(w, "%s: %s\n", i18n.Translate(lang, "health.database"), healthDatabaseDisplay(lang, hr.DBType, hr.DBLocality))
	_, _ = fmt.Fprintf(w, "%s %s\n", i18n.Translate(lang, "health.last_checked"), i18n.FormatTimeInZone(hr.Timestamp, lang, "UTC"))
	writeHealthFrontendGuidance(w, hr, lang)
	_, _ = fmt.Fprintln(w)

	_, _ = fmt.Fprintln(w, i18n.Translate(lang, "health.features"))
	writeOverlayFrontendText(w, lang, "Tor", "health.tor_hidden", hr.Features.Tor.Status, hr.Features.Tor.Hostname)
	writeOverlayFrontendText(w, lang, "I2P", "health.i2p_eepsite", hr.Features.I2P.Status, hr.Features.I2P.Hostname)
	_, _ = fmt.Fprintf(w, "  %s: %s\n\n", i18n.Translate(lang, "health.geoip"), i18n.Translate(lang, "health.feature_active"))

	_, _ = fmt.Fprintln(w, i18n.Translate(lang, "health.checks"))
	checks := []struct{ label, status string }{
		{"health.database", hr.Checks.Database},
		{"health.cache", hr.Checks.Cache},
		{"health.disk", hr.Checks.Disk},
		{"health.scheduler", hr.Checks.Scheduler},
	}
	for _, check := range checks {
		if check.status != "" {
			_, _ = fmt.Fprintf(w, "  %-20s %s\n", i18n.Translate(lang, check.label), healthCheckStatusLabel(lang, check.status))
		}
	}
	if hr.Checks.Tor != "" {
		_, _ = fmt.Fprintf(w, "  %-20s %s\n", i18n.Translate(lang, "health.tor_hidden"), healthCheckStatusLabel(lang, hr.Checks.Tor))
	}
	if hr.Checks.I2P != "" {
		_, _ = fmt.Fprintf(w, "  %-20s %s\n", i18n.Translate(lang, "health.i2p_eepsite"), healthCheckStatusLabel(lang, hr.Checks.I2P))
	}
	if hr.Checks.Config != "" {
		_, _ = fmt.Fprintf(w, "  %-20s %s\n", i18n.Translate(lang, "health.configuration"), healthCheckStatusLabel(lang, hr.Checks.Config))
	}
	for _, check := range hr.Checks.Datasets {
		_, _ = fmt.Fprintf(w, "  %-20s %s\n", healthCheckLabel(lang, check.Key), healthCheckStatusLabel(lang, check.Status))
	}
	_, _ = fmt.Fprintln(w)

	_, _ = fmt.Fprintln(w, i18n.Translate(lang, "health.server_statistics"))
	_, _ = fmt.Fprintf(w, "  %-24s %s\n", i18n.Translate(lang, "health.total_requests"), commonformat.Count(lang, int64(hr.Stats.RequestsTotal)))
	_, _ = fmt.Fprintf(w, "  %-24s %s\n", i18n.Translate(lang, "health.requests_24h"), commonformat.Count(lang, int64(hr.Stats.Requests24h)))
	_, _ = fmt.Fprintf(w, "  %-24s %s\n", i18n.Translate(lang, "health.active_connections"), commonformat.Count(lang, int64(hr.Stats.ActiveConns)))
}

func writeHealthFrontendGuidance(w io.Writer, hr HealthResponse, lang string) {
	if hr.Maintenance != nil {
		maintenance := hr.Maintenance
		_, _ = fmt.Fprintf(w, "%s: %s\n", i18n.Translate(lang, "health.maintenance"), maintenance.Message)
		_, _ = fmt.Fprintf(w, "%s: %s\n", i18n.Translate(lang, "health.reason"), maintenanceReasonLabel(lang, maintenance.Reason))
		_, _ = fmt.Fprintf(w, "%s: %s\n", i18n.Translate(lang, "health.since"), i18n.FormatTimeInZone(maintenance.Since, lang, "UTC"))
		recovery := i18n.Translate(lang, "health.disabled")
		if maintenance.SelfHealing.Enabled {
			recovery = i18n.Translate(lang, "health.enabled")
		}
		if maintenance.SelfHealing.Exhausted {
			recovery = i18n.Translate(lang, "health.recovery_exhausted")
		}
		_, _ = fmt.Fprintf(w, "%s: %s (%s: %s)\n", i18n.Translate(lang, "health.recovery"), recovery, i18n.Translate(lang, "health.self_healing_attempts"), commonformat.Count(lang, int64(maintenance.SelfHealing.Attempts)))
		if maintenance.SelfHealing.NextAttempt != nil {
			_, _ = fmt.Fprintf(w, "%s: %s\n", i18n.Translate(lang, "health.next_attempt"), i18n.FormatTimeInZone(*maintenance.SelfHealing.NextAttempt, lang, "UTC"))
		}
	}
	if hr.PendingRestart {
		_, _ = fmt.Fprintln(w, i18n.Translate(lang, "health.restart_required"))
		for _, reason := range hr.RestartReason {
			label := i18n.Translate(lang, "health.restart_setting."+reason)
			if label == "health.restart_setting."+reason {
				label = i18n.Translate(lang, "health.configuration")
			}
			_, _ = fmt.Fprintf(w, "  %s: %s\n", i18n.Translate(lang, "health.restart_reason"), label)
		}
	}
}

func maintenanceReasonLabel(lang, reason string) string {
	key := "health.maintenance_reason." + reason
	if label := i18n.Translate(lang, key); label != key {
		return label
	}
	return i18n.Translate(lang, "errors.maintenance_mode")
}

func restartReasonLabel(lang, reason string) string {
	key := "health.restart_setting." + reason
	if label := i18n.Translate(lang, key); label != key {
		return label
	}
	return i18n.Translate(lang, "health.configuration")
}

func healthFormatTimestamp(lang string, value time.Time) string {
	return i18n.FormatTimeInZone(value, lang, "UTC")
}

func healthFormatOptionalTimestamp(lang string, value *time.Time) string {
	if value == nil {
		return ""
	}
	return healthFormatTimestamp(lang, *value)
}

func healthFormatBuildDate(lang, value string) string {
	parsed, ok := parseHealthTime(value)
	if !ok {
		return ""
	}
	return healthFormatTimestamp(lang, parsed)
}

func healthFormatCount(lang string, value interface{}) string {
	switch number := value.(type) {
	case int:
		return commonformat.Count(lang, int64(number))
	case int64:
		return commonformat.Count(lang, number)
	default:
		return commonformat.Count(lang, 0)
	}
}

func ownerTokenTime(lang, zone, value string) string {
	parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(value))
	if err != nil {
		return ""
	}
	return i18n.FormatTimeInZone(parsed, lang, zone)
}

func writeOverlayFrontendText(w io.Writer, lang, fallback, key, status, hostname string) {
	label := i18n.Translate(lang, key)
	if label == key {
		label = fallback
	}
	_, _ = fmt.Fprintf(w, "  %-8s %s", label+":", healthOverlayFrontendTextStatus(status))
	if hostname != "" {
		_, _ = fmt.Fprintf(w, " - %s", hostname)
	}
	_, _ = fmt.Fprintln(w)
}

func healthOverlayFrontendTextStatus(status string) string {
	switch status {
	case "healthy", "starting", "disabled", "unavailable":
		return status
	default:
		return "unavailable"
	}
}

func healthStatusLabel(lang, status string) string {
	key := "health." + status
	if label := i18n.Translate(lang, key); label != key {
		return label
	}
	return i18n.Translate(lang, "health.unhealthy")
}

func healthModeLabel(lang, mode string) string {
	if mode == "production" {
		return i18n.Translate(lang, "health.production")
	}
	return i18n.Translate(lang, "health.development")
}

func healthCheckStatusLabel(lang, status string) string {
	switch status {
	case "ok", "healthy":
		return i18n.Translate(lang, "health.ok")
	case "degraded", "warning":
		return i18n.Translate(lang, "health.degraded")
	default:
		return i18n.Translate(lang, "health.error")
	}
}

func parseHealthTime(value string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05 MST"} {
		if parsed, err := time.Parse(layout, strings.TrimSpace(value)); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

func compactUptimeDuration(value string) time.Duration {
	var duration time.Duration
	for _, part := range strings.Fields(value) {
		if strings.HasSuffix(part, "d") {
			var count int64
			_, _ = fmt.Sscanf(part, "%dd", &count)
			duration += time.Duration(count) * 24 * time.Hour
		} else if strings.HasSuffix(part, "h") {
			var count int64
			_, _ = fmt.Sscanf(part, "%dh", &count)
			duration += time.Duration(count) * time.Hour
		} else if strings.HasSuffix(part, "m") {
			var count int64
			_, _ = fmt.Sscanf(part, "%dm", &count)
			duration += time.Duration(count) * time.Minute
		} else if strings.HasSuffix(part, "s") {
			var count int64
			_, _ = fmt.Sscanf(part, "%ds", &count)
			duration += time.Duration(count) * time.Second
		}
	}
	return duration
}
