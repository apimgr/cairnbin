package audit

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type classActivity struct {
	class, activity int
	name, object    string
}

var eventClasses = buildEventClasses()

func buildEventClasses() map[string]classActivity {
	out := make(map[string]classActivity)
	add := func(class, activity int, name, object, events string) {
		for _, event := range strings.Fields(events) {
			out[event] = classActivity{class: class, activity: activity, name: name, object: object}
		}
	}
	add(3002, 1, "Authentication", "user", "admin.login user.login oidc.login ldap.login saml.login admin.login_failed user.login_failed oidc.login_failed ldap.login_failed saml.login_failed")
	add(3002, 2, "Authentication", "user", "admin.logout user.logout oidc.logout oidc.backchannel_logout saml.slo_completed admin.session_expired admin.session_revoked oidc.session_revoked ldap.session_revoked saml.session_revoked")
	add(3002, 99, "Authentication", "user", "saml.slo_initiated oidc.token_refreshed admin.profile_token_adopted")
	add(3001, 1, "Account Change", "user", "admin.created user.registered user.created oidc.user_created ldap.user_created saml.user_created")
	add(3001, 2, "Account Change", "user", "admin.enabled user.unsuspended")
	add(3001, 3, "Account Change", "user", "admin.password_changed user.password_changed")
	add(3001, 4, "Account Change", "user", "user.password_reset_requested user.password_reset_completed user.password_reset_sent")
	add(3001, 5, "Account Change", "user", "admin.disabled user.suspended")
	add(3001, 6, "Account Change", "user", "admin.deleted user.deleted compliance.data_deletion_completed")
	add(3001, 9, "Account Change", "user", "ldap.bind_locked")
	add(3001, 10, "Account Change", "user", "admin.mfa_enabled user.mfa_enabled")
	add(3001, 11, "Account Change", "user", "admin.mfa_disabled user.mfa_disabled")
	add(3001, 99, "Account Change", "user", "admin.demoted admin.restore_verified admin.credentials_recovered admin.mfa_recovered admin.passkey_renamed user.email_verified user.external_username_conflict user.external_id_migrated user.recovery_key_used compliance.data_deletion_requested")
	add(3008, 1, "Role Management", "iam_role", "org.role_created")
	add(3008, 2, "Role Management", "iam_role", "org.role_updated")
	add(3008, 3, "Role Management", "iam_role", "org.role_deleted")
	add(3006, 6, "Group Management", "group", "org.created")
	add(3006, 5, "Group Management", "group", "org.deleted")
	add(3006, 3, "Group Management", "group", "org.member_joined")
	add(3006, 4, "Group Management", "group", "org.member_removed org.member_left")
	add(3006, 9, "Group Management", "group", "org.settings_updated org.enabled org.disabled org.ownership_transferred org.email_changed org.email_preferences_changed org.billing_updated")
	add(3006, 99, "Group Management", "group", "org.member_invited org.creation_code_issued org.creation_code_revoked")
	add(3005, 1, "User Access Management", "user", "oidc.admin_granted ldap.admin_granted saml.admin_granted")
	add(3005, 2, "User Access Management", "user", "oidc.admin_revoked ldap.admin_revoked saml.admin_revoked")
	add(3005, 3, "User Access Management", "user", "user.role_changed org.role_changed")
	add(3004, 1, "Entity Management", "entity", "token.created org.token_created agent.task_created security.ip_blocked security.ip_allowlisted security.report_received config.oidc_provider_added config.ldap_provider_added config.saml_provider_added cluster.token_generated cluster.api_key_set config.secret_generated")
	add(3004, 2, "Entity Management", "entity", "token.used security.report_viewed")
	add(3004, 3, "Entity Management", "entity", "config.updated config.secret_migrated config.secret_changed config.secret_replaced config.headers_auto_tightened config.smtp_updated config.ssl_updated config.tor_address_regenerated config.branding_updated config.oidc_provider_updated config.ldap_provider_updated config.saml_provider_updated config.saml_sp_cert_regenerated config.admin_groups_updated token.rotated admin.token_regenerated agent.signing_key_rotated security.installation_secret_rotated security.cookie_signing_key_rotated security.encryption_key_rotated security.operator_token_regenerated security.ip_block_extended security.report_updated cluster.mode_changed compliance.consent_updated compliance.gpc_honored")
	add(3004, 4, "Entity Management", "entity", "security.ip_unblocked security.ip_allowlist_removed config.oidc_provider_removed config.ldap_provider_removed config.saml_provider_removed cluster.api_key_removed")
	add(3004, 6, "Entity Management", "entity", "cluster.node_joined")
	add(3004, 7, "Entity Management", "entity", "cluster.node_removed cluster.node_pruned cluster.removed_self_cleanup")
	add(3004, 8, "Entity Management", "entity", "compliance.standard_enabled")
	add(3004, 9, "Entity Management", "entity", "compliance.standard_disabled")
	add(3004, 10, "Entity Management", "entity", "agent.shell_opened")
	add(3004, 11, "Entity Management", "entity", "agent.shell_closed token.revoked token.expired org.token_revoked agent.signing_key_revoked agent.task_cancelled cluster.node_failed")
	add(3004, 99, "Entity Management", "entity", "agent.task_finished email.template_test")
	add(6002, 3, "Application Lifecycle", "app", "server.started")
	add(6002, 4, "Application Lifecycle", "app", "server.stopped")
	add(6002, 5, "Application Lifecycle", "app", "server.restart_requested")
	add(6002, 8, "Application Lifecycle", "app", "server.updated update.installed")
	add(6002, 99, "Application Lifecycle", "app", "db.recovered server.ready server.restarted server.maintenance_entered server.maintenance_exited update.staged update.install_skipped update.rollback_started update.rolled_back")
	add(2004, 1, "Detection Finding", "finding_info", "security.rate_limit_exceeded security.country_blocked security.csrf_failure security.audit_chain_broken security.invalid_token security.brute_force_detected security.suspicious_activity security.csp_violation security.browser_report security.security_id_invalid webhook.inbound_rejected config.ssl_expired")
	add(6001, 1, "Web Resources Activity", "web_resources", "compliance.report_generated compliance.breach_report_generated")
	add(6001, 7, "Web Resources Activity", "web_resources", "log.exported security.private_key_exported security.report_exported compliance.data_export_requested compliance.data_export_completed")
	add(1006, 6, "Scheduled Job Activity", "job", "scheduler.task_run scheduler.task_manual_run scheduler.task_failed")
	add(1001, 1, "File System Activity", "file", "backup.created backup.failed backup.daily_updated backup.skipped_disk_full")
	add(1001, 3, "File System Activity", "file", "backup.restored config.file_changed")
	add(1001, 4, "File System Activity", "file", "backup.deleted backup.delete_rejected backup.retention_cleanup")
	add(1001, 2, "File System Activity", "file", "backup.verification_failed")
	add(6008, 1, "Application Error", "", "db.degraded db.sync_conflict server.self_healing_exhausted update.rollback_failed security.decrypt_failed config.reload_rejected cluster.secret_version_drift audit.mirror_failed")
	return out
}

func classify(e Entry) classActivity {
	if c, ok := eventClasses[e.Event]; ok {
		return c
	}
	if e.Result == ResultFailure {
		return classActivity{class: 6008, activity: 1, name: "Application Error"}
	}
	return classActivity{class: 3004, activity: 99, name: "Entity Management", object: "entity"}
}

func marshalEntry(e Entry, cfg Config) ([]byte, error) {
	if strings.EqualFold(cfg.Format, "cef") {
		return []byte(formatCEF(e, cfg)), nil
	}
	return json.Marshal(formatOCSF(e, cfg))
}

func formatOCSF(e Entry, cfg Config) map[string]any {
	c := classify(e)
	when, _ := time.Parse(time.RFC3339Nano, e.Time)
	severity := map[string]int{SeverityInfo: 1, SeverityWarn: 3, SeverityError: 4, SeverityCritical: 5}[e.Severity]
	status := 1
	if e.Result == ResultFailure {
		status = 2
	}
	project, vendor, version := productValues(cfg)
	actor := map[string]any{"type": e.Actor.Type}
	if e.Actor.ID != "" && e.Actor.Type != "system" && e.Actor.Type != "anonymous" {
		actor["uid"] = e.Actor.ID
	}
	if name, ok := e.Details["attempted_name"].(string); ok && name != "" {
		actor["name"] = name
	}
	user := map[string]any{"type": e.Actor.Type}
	if uid, ok := actor["uid"]; ok {
		user["uid"] = uid
	}
	if e.Target != nil && e.Target.ID != "" && (e.Target.Type == "user" || c.object == "user") {
		user["uid"] = e.Target.ID
		user["type"] = "user"
	}
	unmapped := map[string]any{"category": e.Category, "source": e.Source, "prev": e.Prev}
	if e.Actor.Source != "" {
		unmapped["actor_source"] = e.Actor.Source
	}
	if len(e.Details) > 0 {
		unmapped["details"] = e.Details
	}
	if e.Reason != "" {
		unmapped["reason"] = e.Reason
	}
	if e.Target != nil {
		unmapped["target"] = map[string]string{"type": e.Target.Type, "id": e.Target.ID}
	}
	if node, ok := e.Details["node_id"]; ok {
		unmapped["node_id"] = node
	}
	out := map[string]any{
		"class_uid": c.class, "class_name": c.name, "category_uid": c.class / 1000,
		"activity_id": c.activity, "type_uid": c.class*100 + c.activity,
		"time": when.UnixMilli(), "time_dt": when.UTC().Format(time.RFC3339Nano),
		"severity_id": severity, "status_id": status,
		"metadata": map[string]any{"uid": e.ID, "event_code": e.Event, "version": "1.10.0", "product": map[string]string{"name": project, "vendor_name": vendor, "version": version}},
		"actor":    map[string]any{"user": actor}, "service": map[string]string{"name": project}, "unmapped": unmapped,
	}
	if c.object == "user" || len(user) > 1 {
		out["user"] = user
	}
	if e.Actor.UserAgent != "" && e.Actor.Type != "system" {
		out["http_request"] = map[string]string{"user_agent": sanitizeUserAgent(e.Actor.UserAgent)}
	}
	if e.Actor.IP != "" {
		out["src_endpoint"] = map[string]string{"ip": e.Actor.IP}
	}
	if c.activity == 99 {
		out["activity_name"] = e.Event
	}
	if c.object != "" && c.object != "user" {
		object := map[string]any{"name": e.Event}
		if e.Target != nil {
			if e.Target.ID != "" {
				object["uid"] = e.Target.ID
				object["name"] = e.Target.ID
			}
			if e.Target.Type != "" {
				object["type"] = e.Target.Type
			}
		}
		if c.object == "app" {
			object["name"] = project
		}
		out[c.object] = object
	}
	if c.object == "file" || c.object == "job" {
		out["device"] = map[string]string{"type": "server", "name": project}
	}
	return out
}

func formatCEF(e Entry, cfg Config) string {
	project, vendor, version := productValues(cfg)
	sev := map[string]int{SeverityInfo: 3, SeverityWarn: 6, SeverityError: 8, SeverityCritical: 10}[e.Severity]
	outcome := "success"
	if e.Result == ResultFailure {
		outcome = "failure"
	}
	parts := []string{"rt=" + strconv.FormatInt(mustParseTime(e.Time).UnixMilli(), 10), "externalId=" + cefExt(e.ID), "cat=" + cefExt(e.Category), "outcome=" + outcome, "cs3Label=actorType", "cs3=" + cefExt(e.Actor.Type)}
	if e.Actor.ID != "" {
		parts = append(parts, "suid="+cefExt(e.Actor.ID))
	}
	if e.Actor.Source != "" {
		parts = append(parts, "cs4Label=actorSource", "cs4="+cefExt(e.Actor.Source))
	}
	if e.Target != nil && e.Target.ID != "" {
		parts = append(parts, "duid="+cefExt(e.Target.ID))
	}
	if e.Reason != "" {
		parts = append(parts, "msg="+cefExt(e.Reason))
	}
	if e.Prev != "" {
		parts = append(parts, "cs1Label=prev", "cs1="+cefExt(e.Prev))
	}
	if e.Actor.IP != "" {
		parts = append(parts, "src="+cefExt(e.Actor.IP))
	}
	details, _ := json.Marshal(e.Details)
	parts = append(parts, "cs2Label=details", "cs2="+cefExt(string(details)))
	return "CEF:0|" + cefHeader(vendor) + "|" + cefHeader(project) + "|" + cefHeader(version) + "|" + cefHeader(e.Event) + "|" + cefHeader(e.Event) + "|" + strconv.Itoa(sev) + "|" + strings.Join(parts, " ")
}

func cefHeader(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	return strings.ReplaceAll(s, "|", "\\|")
}
func cefExt(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "=", "\\=")
	s = strings.ReplaceAll(s, "\r", "\\r")
	return strings.ReplaceAll(s, "\n", "\\n")
}
func productValues(c Config) (string, string, string) {
	project, vendor, version := c.ProjectName, c.VendorName, c.ProductVersion
	if project == "" {
		project = "cairnbin"
	}
	if vendor == "" {
		vendor = "apimgr"
	}
	if version == "" {
		version = "1.0.0"
	}
	return project, vendor, version
}
func mustParseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Unix(0, 0).UTC()
	}
	return t
}
func isNetworkEvent(event string) bool {
	return strings.HasPrefix(event, "security.") || strings.HasPrefix(event, "webhook.") || strings.HasPrefix(event, "admin.login") || strings.HasPrefix(event, "user.login")
}

func sanitizeUserAgent(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	if len(s) <= 256 {
		return s
	}
	s = s[:256]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

func decodeAuditLine(line []byte) (Entry, error) {
	if len(line) > 4 && string(line[:4]) == "CEF:" {
		return decodeCEF(line)
	}
	var probe struct {
		Event    string `json:"event"`
		Metadata struct {
			EventCode string `json:"event_code"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(line, &probe); err != nil {
		return Entry{}, err
	}
	if probe.Event != "" {
		var legacy Entry
		if err := json.Unmarshal(line, &legacy); err != nil {
			return Entry{}, err
		}
		return legacy, nil
	}
	if probe.Metadata.EventCode == "" {
		return Entry{}, fmt.Errorf("audit event_code missing")
	}
	var o struct {
		Metadata struct {
			UID       string `json:"uid"`
			EventCode string `json:"event_code"`
		} `json:"metadata"`
		TimeDT     string `json:"time_dt"`
		SeverityID int    `json:"severity_id"`
		StatusID   int    `json:"status_id"`
		Actor      struct {
			User struct {
				UID  string `json:"uid"`
				Type string `json:"type"`
			} `json:"user"`
		} `json:"actor"`
		HTTP struct {
			UserAgent string `json:"user_agent"`
		} `json:"http_request"`
		Src struct {
			IP string `json:"ip"`
		} `json:"src_endpoint"`
		Unmapped struct {
			Category, Source, Prev, Reason string
			ActorSource                    string `json:"actor_source"`
			Details                        map[string]any
			Target                         *Target
		} `json:"unmapped"`
	}
	if err := json.Unmarshal(line, &o); err != nil {
		return Entry{}, err
	}
	if o.Metadata.EventCode == "" {
		return Entry{}, fmt.Errorf("audit event_code missing")
	}
	severity := map[int]string{1: SeverityInfo, 3: SeverityWarn, 4: SeverityError, 5: SeverityCritical}[o.SeverityID]
	result := ResultSuccess
	if o.StatusID == 2 {
		result = ResultFailure
	}
	return Entry{ID: o.Metadata.UID, Time: o.TimeDT, Event: o.Metadata.EventCode, Category: o.Unmapped.Category, Severity: severity, Result: result, Actor: Actor{Type: o.Actor.User.Type, ID: o.Actor.User.UID, UserAgent: o.HTTP.UserAgent, IP: o.Src.IP, Source: o.Unmapped.ActorSource}, Source: o.Unmapped.Source, Target: o.Unmapped.Target, Details: o.Unmapped.Details, Reason: o.Unmapped.Reason, Prev: o.Unmapped.Prev}, nil
}

func decodeCEF(line []byte) (Entry, error) {
	fields := splitCEFHeader(string(line))
	if len(fields) != 8 || !strings.HasPrefix(fields[0], "CEF:0") {
		return Entry{}, fmt.Errorf("invalid CEF header")
	}
	e := Entry{Event: unescapeCEF(fields[4]), Severity: SeverityInfo, Result: ResultSuccess}
	severityID, _ := strconv.Atoi(fields[6])
	e.Severity = map[int]string{3: SeverityInfo, 6: SeverityWarn, 8: SeverityError, 10: SeverityCritical}[severityID]
	if e.Severity == "" {
		e.Severity = SeverityInfo
	}
	for _, token := range strings.Fields(fields[7]) {
		key, value, ok := strings.Cut(token, "=")
		if !ok {
			continue
		}
		value = unescapeCEF(value)
		switch key {
		case "rt":
			if millis, err := strconv.ParseInt(value, 10, 64); err == nil {
				e.Time = time.UnixMilli(millis).UTC().Format(time.RFC3339Nano)
			}
		case "externalId":
			e.ID = value
		case "cat":
			e.Category = value
		case "outcome":
			e.Result = value
		case "suid":
			e.Actor.ID = value
		case "cs3":
			e.Actor.Type = value
		case "cs4":
			e.Actor.Source = value
		case "cs1":
			e.Prev = value
		case "msg":
			e.Reason = value
		case "src":
			e.Actor.IP = value
		case "duid":
			e.Target = &Target{ID: value}
		}
	}
	if i := strings.Index(string(line), " cs2="); i >= 0 {
		raw := unescapeCEF(strings.TrimSpace(string(line)[i+5:]))
		_ = json.Unmarshal([]byte(raw), &e.Details)
	}
	if e.Actor.Type == "" {
		e.Actor.Type = "system"
	}
	return e, nil
}

func splitCEFHeader(line string) []string {
	fields := make([]string, 0, 8)
	var current strings.Builder
	escaped := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if ch == '|' && !escaped && len(fields) < 7 {
			fields = append(fields, current.String())
			current.Reset()
			continue
		}
		current.WriteByte(ch)
		if ch == '\\' && !escaped {
			escaped = true
		} else {
			escaped = false
		}
	}
	fields = append(fields, current.String())
	return fields
}

func unescapeCEF(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			default:
				b.WriteByte(s[i])
			}
		} else {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}
