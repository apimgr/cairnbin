package config

import (
	"bytes"
	"context"
	crand "crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math/big"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"

	"github.com/apimgr/cairnbin/src/common/dnsprovider"
	"github.com/apimgr/cairnbin/src/common/i18n"
	"github.com/apimgr/cairnbin/src/common/schedule"
	"github.com/apimgr/cairnbin/src/common/secretbox"
	"github.com/apimgr/cairnbin/src/dbconfig"
	"github.com/apimgr/cairnbin/src/logging"
	"github.com/apimgr/cairnbin/src/paths"
	"github.com/apimgr/cairnbin/src/updater"
)

// Config is the top-level configuration for the cairnbin server.
type Config struct {
	Server   ServerConfig       `yaml:"server"`
	Paste    PasteConfig        `yaml:"paste"`
	Web      WebConfig          `yaml:"web"`
	Data     SecurityDataConfig `yaml:"data"`
	Tracking TrackingConfig     `yaml:"tracking"`
	// FirstRun is true when Load() created server.yml because none existed.
	// Runtime-only — never persisted (startup step 20, AI.md:10631).
	FirstRun bool `yaml:"-"`
	// ServerTokenGenerated marks an operator token created during this config load.
	ServerTokenGenerated bool `yaml:"-"`
	// ConfigDegraded marks a recoverable configuration migration failure.
	ConfigDegraded bool `yaml:"-"`
	// ServerTokenInvalid marks a preserved but malformed operator token.
	ServerTokenInvalid bool `yaml:"-"`
	// SecretsUnreadable marks a secrets file that could not be parsed or read.
	SecretsUnreadable bool                         `yaml:"-"`
	configPath        string                       `yaml:"-"`
	fieldSources      map[string]string            `yaml:"-"`
	layerFallbacks    map[string]*Config           `yaml:"-"`
	layerSources      map[string]map[string]string `yaml:"-"`
}

var (
	configDebugMu      sync.RWMutex
	configDebugEnabled bool
)

// SetDebugLoggingEnabled controls configuration-layer debug logs during load
// and reload. The application sets it after resolving CLI and environment flags.
func SetDebugLoggingEnabled(enabled bool) {
	configDebugMu.Lock()
	configDebugEnabled = enabled
	configDebugMu.Unlock()
}

func shouldLogConfigDebug() bool {
	configDebugMu.RLock()
	defer configDebugMu.RUnlock()
	return configDebugEnabled
}

// ServerConfig holds listener and runtime settings.
type ServerConfig struct {
	Command      CLIOptions `yaml:"-"`
	Version      string     `yaml:"-"`
	CommitID     string     `yaml:"-"`
	BuildEpoch   string     `yaml:"-"`
	OfficialSite string     `yaml:"-"`
	Port         string     `yaml:"port"`
	Address      string     `yaml:"address"`
	// FQDN is the host detected at first run for operator reference only.
	FQDN string `yaml:"fqdn"`
	// Domain is the runtime-only primary host resolved from DOMAIN. FQDN above
	// is persisted for operator reference and is never an URL resolution source.
	Domain  string   `yaml:"-"`
	Domains []string `yaml:"-"`
	Mode    string   `yaml:"mode"`
	// Lang is the runtime language resolved from i18n.default_language.
	Lang string `yaml:"-"`
	// APIVersion is the API route prefix segment (default v1): /api/{api_version}/.
	APIVersion string `yaml:"api_version"`
	// BaseURL is the URL path prefix used for routes, links, and assets.
	BaseURL string `yaml:"baseurl"`
	// Branding holds the site title/tagline/description (PART 12/16).
	Branding BrandingConfig `yaml:"branding"`
	// SEO holds search-engine metadata such as keywords (PART 12/16).
	SEO SEOConfig `yaml:"seo"`
	// CSRF controls double-submit cookie CSRF protection (PART 16 server.csrf).
	CSRF CSRFConfig `yaml:"csrf"`
	// PIDFile enables writing a PID file on start (PART 12).
	PIDFile bool `yaml:"pidfile"`
	// Daemonize detaches from the terminal on start (PART 12). Default false.
	Daemonize bool `yaml:"daemonize"`
	// Scheduler configures built-in background tasks (PART 12/18).
	Scheduler SchedulerConfig `yaml:"scheduler"`
	// Token is the operator token (server.token). Auto-generated on first run.
	// All operator-protected API endpoints require: Authorization: Bearer <token>
	Token  string            `yaml:"token"`
	Tokens OwnerTokensConfig `yaml:"tokens"`
	// DataDir is the runtime data directory. Resolved at startup by main from paths.GetDataDir.
	// Used by middleware (blocklist) and tasks that need access to security databases.
	DataDir       string              `yaml:"data_dir"`
	Metrics       MetricsConfig       `yaml:"metrics"`
	GeoIP         GeoIPConfig         `yaml:"geoip"`
	Tor           TorConfig           `yaml:"tor"`
	I2P           I2PConfig           `yaml:"i2p"`
	Logging       LoggingConfig       `yaml:"logs"`
	Notifications NotificationsConfig `yaml:"notifications"`
	TLS           TLSConfig           `yaml:"ssl"`
	Database      DatabaseConfig      `yaml:"database"`
	// Backup configures backup encryption, compliance, and retention (PART 21).
	Backup BackupConfig `yaml:"backup"`
	// Update controls the self-update channel and scheduling behaviour (PART 22).
	Update UpdateConfig `yaml:"update"`
	// CLI controls how this server distributes the companion CLI binaries (PART 32).
	CLI CLIDistConfig `yaml:"cli"`
	// I18n controls language availability, defaults and the language cookie (PART 30).
	I18n I18nConfig `yaml:"i18n"`
	// Cache configures the in-process or remote cache driver (PART 9/12).
	Cache CacheConfig `yaml:"cache"`
	// Limits controls HTTP server request and body limits (PART 12).
	Limits LimitsConfig `yaml:"limits"`
	// TrustedProxies lists additional proxy IPs/CIDRs beyond the private ranges
	// that are always trusted (loopback, RFC 1918, etc.) (PART 12).
	TrustedProxies TrustedProxiesConfig `yaml:"trusted_proxies"`
	// URLDetection controls the domain-learning subsystem (PART 12).
	URLDetection URLDetectionConfig `yaml:"url_detection"`
	// Termbin configures the raw-TCP termbin/fiche compatibility listener.
	Termbin TermbinConfig `yaml:"termbin"`
	// Maintenance configures the runtime self-healing maintenance mode (PART 20).
	Maintenance MaintenanceConfig `yaml:"maintenance"`
	// Contact holds the per-role notification recipients (PART 12): admin
	// (server-internal alerts, never public), security (vulnerability reports,
	// surfaced in security.txt), and general (public /server/contact form).
	Contact ContactConfig `yaml:"contact"`
	// Pages holds operator-customizable content and settings for the static
	// /server pages (about, privacy, contact, help, terms) (PART 31).
	Pages PagesConfig `yaml:"pages"`
	// Privacy holds server-wide privacy, cookie-consent, data-handling, and
	// third-party disclosure settings driving the /server/privacy page and the
	// site-wide cookie-consent banner (PART 31).
	Privacy PrivacyConfig `yaml:"privacy"`
	// Cors controls cross-origin resource sharing (PART 16). Moved from the
	// legacy web.cors / web.security.cors single-string field.
	Cors CORSConfig `yaml:"cors"`
	// Healthz controls the optional root-level /healthz alias (PART 13). Moved
	// from the legacy web.healthz location.
	Healthz HealthzConfig `yaml:"healthz"`
	// RateLimit controls per-IP request throttling (PART 12 "Rate Limiting").
	RateLimit RateLimitConfig `yaml:"rate_limit"`
	// Compression controls response compression (PART 12).
	Compression CompressionConfig `yaml:"compression"`
	// Security holds secrets, IP lists, abuse detection and security data sources
	// (PART 11 server.security.*).
	Security ServerSecurityConfig `yaml:"security"`
	// Debug holds the debug-only diagnostics settings (PART 6 "Debug
	// Configuration"). They apply only while the debug flag is on.
	Debug DebugConfig `yaml:"debug"`
	// Restore bounds restore/import archive extraction (PART 21).
	Restore RestoreConfig `yaml:"restore"`
	// Compliance toggles per-standard regulatory behavior (AI.md Compliance).
	// All standards are disabled by default; enabled individually. When more
	// than one is enabled, the strictest requirement wins on overlap.
	Compliance ComplianceConfig `yaml:"compliance"`
}

// OwnerTokensConfig controls anonymous owner credentials (AI.md PART 11).
type OwnerTokensConfig struct {
	MaxLinked     int    `yaml:"max_linked"`
	CookieMaxAge  string `yaml:"cookie_max_age"`
	IdlePurgeDays int    `yaml:"idle_purge_days"`
}

// ContactConfig is the unified notification-recipient tree (PART 12). Each role
// carries an email address plus any number of named webhook transports. Empty
// role-specific values fall back to the admin role. The only knob an operator
// must set is server.contact.admin.email; everything else is optional.
type ContactConfig struct {
	// Admin receives server-internal alerts (error spikes, cert/backup failures,
	// panics). NEVER public. Universal fallback for empty role addresses.
	Admin ContactRole `yaml:"admin"`
	// Security receives vulnerability reports. Public — surfaced in security.txt's
	// Contact: line and the PGP keypair UID. Empty → internal delivery falls back
	// to admin; public security pages omit the email rather than exposing admin.
	Security ContactRole `yaml:"security"`
	// Abuse receives abuse reports (spam, harassment, illegal content, DMCA /
	// takedown). Public — shown in the contact page "Abuse Reports" section when
	// set. Empty → delivery falls back to general, then admin; never
	// auto-advertises abuse@{fqdn} (an unprovisioned mailbox would bounce).
	Abuse ContactRole `yaml:"abuse"`
	// General receives /server/contact form submissions. Public — shown as the
	// footer "Contact us" address. Empty → falls back to admin.
	General ContactRole `yaml:"general"`
	// DPO receives privacy requests. Empty → falls back to general, then admin.
	DPO ContactRole `yaml:"dpo"`
}

// ContactRole is a single notification recipient: an email address and a map of
// named webhook transports (telegram, discord, slack, generic, ...) (PART 12).
type ContactRole struct {
	Name     string            `yaml:"name"`
	Email    string            `yaml:"email"`
	Webhooks map[string]string `yaml:"webhooks"`
}

// PagesConfig holds operator-customizable content for the static /server pages
// (PART 31). Empty content fields fall back to the built-in default templates.
type PagesConfig struct {
	About   PageContentConfig `yaml:"-"`
	Privacy PageContentConfig `yaml:"-"`
	Contact ContactPageConfig `yaml:"contact"`
	Help    PageContentConfig `yaml:"help"`
	Terms   PageContentConfig `yaml:"-"`
}

// PageContentConfig is a single static page's optional Markdown content override.
type PageContentConfig struct {
	Content interface{} `yaml:"content"`
	MCP     string      `yaml:"mcp"`
}

// ContactPageConfig configures the /server/contact form (PART 31). When Enabled
// is false the form is hidden and only static contact details are shown.
type ContactPageConfig struct {
	// Enabled turns the contact form on. Default true.
	Enabled bool `yaml:"enabled"`
	// Captcha selects the spam-prevention challenge: "simple" (built-in),
	// "recaptcha", or "hcaptcha". Default "simple".
	Captcha          string `yaml:"captcha"`
	CaptchaSiteKey   string `yaml:"captcha_site_key"`
	CaptchaSecretKey string `yaml:"captcha_secret_key"`
	// Antispam applies stateless form validation and in-memory abuse limits.
	Antispam ContactAntispamConfig `yaml:"antispam"`
	// SuccessMessage is shown after a successful submission.
	SuccessMessage string `yaml:"success_message"`
}

// ContactAntispamConfig controls the server-side contact-form layers (PART 16).
type ContactAntispamConfig struct {
	Honeypot             bool     `yaml:"honeypot"`
	MinFillSeconds       int      `yaml:"min_fill_seconds"`
	MaxAgeSeconds        int      `yaml:"max_age_seconds"`
	PerIP                int      `yaml:"per_ip"`
	PerEmail             int      `yaml:"per_email"`
	Global               int      `yaml:"global"`
	Window               string   `yaml:"window"`
	MaxLinks             int      `yaml:"max_links"`
	RejectMarkup         bool     `yaml:"reject_markup"`
	BlockedWords         []string `yaml:"blocked_words"`
	BlockedEmailDomains  []string `yaml:"blocked_email_domains"`
	BlockedLinkDomains   []string `yaml:"blocked_link_domains"`
	Strikes              int      `yaml:"strikes"`
	BanHours             int      `yaml:"ban_hours"`
	DuplicateWindowHours int      `yaml:"duplicate_window_hours"`
	ReviewMinSeconds     int      `yaml:"review_min_seconds"`
	ReviewMaxSeconds     int      `yaml:"review_max_seconds"`
}

// PrivacyConfig holds server-wide privacy, cookie-consent, and data-handling
// settings (PART 31). Messaging adapts dynamically to Data.Sold: when data is
// sold the consent banner, analytics description, and data-usage content switch
// to their "may be sold" variants and a CCPA "Do Not Sell" opt-out is surfaced.
type PrivacyConfig struct {
	Data       DataPolicy       `yaml:"data"`
	Retention  RetentionPolicy  `yaml:"retention"`
	Consent    ConsentConfig    `yaml:"consent"`
	Cookies    CookieCategories `yaml:"cookies"`
	ThirdParty ThirdPartyConfig `yaml:"third_party"`
	Content    PrivacyContent   `yaml:"-"`
}

// DataPolicy controls data-handling disclosure and CCPA applicability (PART 31).
type DataPolicy struct {
	// Sold reports whether user data is sold to third parties. Default false.
	// The MIT license permits downstream operators to set this true.
	Sold bool `yaml:"sold"`
	// StoredOnServer reports data lives on this server, not third-party cloud.
	StoredOnServer bool `yaml:"stored_on_server"`
	// Sharing enumerates the conditions under which data may be shared.
	Sharing []SharingCondition `yaml:"sharing"`
}

// SharingCondition describes one circumstance under which data may be shared.
type SharingCondition struct {
	Condition string `yaml:"condition"`
	When      string `yaml:"when"`
	Data      string `yaml:"data"`
}

// RetentionPolicy describes how long data is kept and user data rights (PART 31).
type RetentionPolicy struct {
	Period            string `yaml:"period"`
	ExportAvailable   bool   `yaml:"export_available"`
	DeletionAvailable bool   `yaml:"deletion_available"`
}

// ConsentConfig configures the site-wide cookie-consent banner (PART 31).
type ConsentConfig struct {
	// ShowUntilAcknowledged keeps the banner on every frontend page until the
	// visitor accepts or declines.
	ShowUntilAcknowledged bool `yaml:"show_until_acknowledged"`
	// Message is shown when Data.Sold is false.
	Message string `yaml:"message"`
	// MessageIfSold is shown when Data.Sold is true.
	MessageIfSold string            `yaml:"message_if_sold"`
	Policy        ConsentPolicyLink `yaml:"policy"`
	Buttons       ConsentButtons    `yaml:"buttons"`
	// Position places the banner: "bottom" (default) or "top".
	Position string `yaml:"position"`
	// ShowPreferences shows the granular "Manage Preferences" link.
	ShowPreferences bool `yaml:"show_preferences"`
	// PreferencesText is the label for the "Manage Preferences" link.
	PreferencesText string `yaml:"preferences_text"`
}

// ConsentPolicyLink is the privacy-policy link shown in the consent banner.
type ConsentPolicyLink struct {
	Text    string `yaml:"text"`
	URL     string `yaml:"url"`
	Version string `yaml:"version"`
}

// ConsentButtons holds the accept/decline button labels for the banner.
type ConsentButtons struct {
	Decline string `yaml:"decline"`
	Accept  string `yaml:"accept"`
}

// CookieCategories controls which optional cookie categories are offered.
type CookieCategories struct {
	PreferencesEnabled bool `yaml:"preferences_enabled"`
	AnalyticsEnabled   bool `yaml:"analytics_enabled"`
}

// ThirdPartyConfig lists third-party services that receive data. Analytics
// entries are auto-populated from the root tracking config; operators may add more.
type ThirdPartyConfig struct {
	Services []ThirdPartyService `yaml:"services"`
}

// ThirdPartyService is a single third-party recipient shown on the privacy page.
type ThirdPartyService struct {
	Name      string `yaml:"name"`
	Purpose   string `yaml:"purpose"`
	DataSent  string `yaml:"data_sent"`
	PolicyURL string `yaml:"policy_url"`
}

// PrivacyContent holds the Markdown body blocks rendered on the privacy page.
type PrivacyContent struct {
	DataCollection string `yaml:"data_collection"`
	// DataUsage is used when Data.Sold is false.
	DataUsage string `yaml:"data_usage"`
	// DataUsageIfSold is used when Data.Sold is true.
	DataUsageIfSold string `yaml:"data_usage_if_sold"`
	DataSecurity    string `yaml:"data_security"`
}

// TrackingConfig configures the server-wide analytics platform (PART 31).
type TrackingConfig struct {
	// Type selects the analytics platform; empty or "none" disables tracking.
	Type string `yaml:"type"`
	// ID is the platform tracking/site identifier (format depends on Type).
	ID string `yaml:"id"`
	// URL is the self-hosted instance URL (required for matomo/piwik/owa/umami).
	URL string `yaml:"url"`
}

// GetConsentMessage returns the banner message matching the data-sold setting.
func (p *PrivacyConfig) GetConsentMessage() string {
	if p.Data.Sold {
		return p.Consent.MessageIfSold
	}
	return p.Consent.Message
}

// GetDataUsageContent returns the data-usage Markdown matching the sold setting.
func (p *PrivacyConfig) GetDataUsageContent() string {
	if p.Data.Sold {
		return p.Content.DataUsageIfSold
	}
	return p.Content.DataUsage
}

// IsCCPAApplicable reports whether the CCPA "Do Not Sell" opt-out must be shown.
func (p *PrivacyConfig) IsCCPAApplicable() bool {
	return p.Data.Sold
}

// trackingTypeNames maps analytics type keys to human-friendly platform names.
var trackingTypeNames = map[string]string{
	"google":     "Google Analytics",
	"matomo":     "Matomo",
	"piwik":      "Piwik",
	"owa":        "Open Web Analytics",
	"fathom":     "Fathom Analytics",
	"plausible":  "Plausible Analytics",
	"umami":      "Umami",
	"simple":     "Simple Analytics",
	"cloudflare": "Cloudflare Web Analytics",
}

// trackingPolicyURLs maps analytics types to their public privacy-policy URLs.
var trackingPolicyURLs = map[string]string{
	"google":     "https://policies.google.com/privacy",
	"matomo":     "https://matomo.org/privacy-policy/",
	"piwik":      "https://matomo.org/privacy-policy/",
	"fathom":     "https://usefathom.com/privacy",
	"plausible":  "https://plausible.io/privacy",
	"umami":      "https://umami.is/privacy",
	"simple":     "https://simpleanalytics.com/privacy",
	"cloudflare": "https://www.cloudflare.com/privacypolicy/",
}

// Enabled reports whether an analytics platform is configured.
func (t TrackingConfig) Enabled() bool {
	return t.Type != "" && t.Type != "none"
}

// TypeName returns the human-friendly platform name for the configured type.
func (t TrackingConfig) TypeName() string {
	if n, ok := trackingTypeNames[t.Type]; ok {
		return n
	}
	return t.Type
}

// analyticsService builds the third-party service entry for the configured
// analytics platform, or false when tracking is disabled (PART 31).
func (t TrackingConfig) analyticsService() (ThirdPartyService, bool) {
	if !t.Enabled() {
		return ThirdPartyService{}, false
	}
	return ThirdPartyService{
		Name:      t.TypeName(),
		Purpose:   "Usage analytics",
		DataSent:  "Page views, browser type, country (anonymized IP)",
		PolicyURL: trackingPolicyURLs[t.Type],
	}, true
}

// EffectiveThirdParty returns the configured third-party services with the
// analytics platform auto-prepended when root tracking is enabled and not
// already present (PART 31).
func (c *Config) EffectiveThirdParty() []ThirdPartyService {
	services := append([]ThirdPartyService(nil), c.Server.Privacy.ThirdParty.Services...)
	svc, ok := c.Tracking.analyticsService()
	if !ok {
		return services
	}
	for _, s := range services {
		if s.Name == svc.Name {
			return services
		}
	}
	return append([]ThirdPartyService{svc}, services...)
}

// MaintenanceConfig configures the runtime self-healing maintenance mode (PART 20).
// On a critical error (database connection loss or file-write failure) the server
// enters maintenance mode, rejects write operations with HTTP 503, and continuously
// attempts self-healing until the issue clears.
type MaintenanceConfig struct {
	// SelfHealing controls the background retry/recovery loop.
	SelfHealing MaintenanceSelfHealingConfig `yaml:"self_healing"`
	// Cleanup controls resource reclamation attempted during disk-related healing.
	Cleanup MaintenanceCleanupConfig `yaml:"cleanup"`
	// Notify controls maintenance enter/exit email notifications.
	Notify MaintenanceNotifyConfig `yaml:"notify"`
}

// MaintenanceSelfHealingConfig controls the self-healing retry loop (PART 20).
type MaintenanceSelfHealingConfig struct {
	// Enabled gates the background retry loop. Default true.
	Enabled bool `yaml:"-"`
	// RetryInterval is the delay between self-healing attempts. Default "30s".
	RetryInterval string `yaml:"retry_interval"`
	// MaxAttempts caps retries; 0 means unlimited (keep trying forever). Default 0.
	MaxAttempts int `yaml:"max_attempts"`
}

// MaintenanceCleanupConfig controls resource reclamation during healing (PART 20).
type MaintenanceCleanupConfig struct {
	// DiskThreshold is the disk-usage percentage that triggers cleanup. Default 90.
	DiskThreshold int `yaml:"disk_threshold"`
	// LogRetentionDays is how many days of logs to keep during cleanup. Default 7.
	LogRetentionDays int `yaml:"log_retention_days"`
	// BackupKeepCount is how many recent backups to retain during cleanup. Default 5.
	BackupKeepCount int `yaml:"backup_keep_count"`
}

// MaintenanceNotifyConfig controls maintenance enter/exit notifications (PART 20).
type MaintenanceNotifyConfig struct {
	// OnEnter sends a notification when entering maintenance mode. Default true.
	OnEnter bool `yaml:"on_enter"`
	// OnExit sends a notification when exiting maintenance mode. Default true.
	OnExit bool `yaml:"on_exit"`
}

// TermbinConfig configures the raw-TCP termbin/fiche-protocol listener.
// Clients connect, stream content, half-close, and receive a single
// "{base}/{id}\n" URL line. Enabled by default; operators may disable it.
type TermbinConfig struct {
	// Enabled turns the raw-TCP listener on. Default true.
	Enabled bool `yaml:"enabled"`
	// Port is the TCP port to listen on. termbin/fiche default is 9999.
	Port int `yaml:"port"`
	// MaxSize is the maximum bytes accepted per connection. Default 32768.
	MaxSize int64 `yaml:"max_size"`
	// Timeout is the read deadline for a single upload. Default "5s".
	Timeout string `yaml:"timeout"`
}

// LimitsConfig controls HTTP concurrency, timeouts, and body size limits (PART 12).
type LimitsConfig struct {
	// MaxBodySize is the maximum request body in bytes. Accepts "10MB", "1MiB", or plain integer.
	MaxBodySize int64 `yaml:"max_body_size"`
	// MaxActiveRequests caps concurrently executing HTTP handlers. Nil selects a CPU-scaled default.
	MaxActiveRequests *int `yaml:"max_active_requests,omitempty"`
	// ReadTimeout is the request read timeout, e.g. "30s".
	ReadTimeout string `yaml:"read_timeout"`
	// WriteTimeout is the response write timeout, e.g. "30s".
	WriteTimeout string `yaml:"write_timeout"`
	// IdleTimeout is the keep-alive idle timeout, e.g. "120s".
	IdleTimeout string `yaml:"idle_timeout"`
}

// TrustedProxiesConfig lists additional proxy IPs/CIDRs beyond the
// private ranges that are always trusted (PART 12).
// Private ranges (127/8, 10/8, 172.16/12, 192.168/16, fc00::/7, etc.) are
// always trusted without config. Add public proxy IPs here only.
type TrustedProxiesConfig struct {
	Additional []string `yaml:"additional"`
	IPHeader   string   `yaml:"ip_header"`
}

// URLDetectionConfig controls the domain-learning subsystem (PART 12).
// When enabled, the server observes incoming Host headers, infers the base
// domain (eTLD+1) and wildcard domain, and uses them for CORS and URL building.
type URLDetectionConfig struct {
	// Learning enables domain learning. Default true.
	Learning bool `yaml:"learning"`
	// MinSamples is the number of observations of a hostname within SampleWindow
	// before it is promoted to baseDomain / wildcardDomain.
	MinSamples int `yaml:"min_samples"`
	// SampleWindow is the rolling time window for MinSamples observations.
	SampleWindow time.Duration `yaml:"sample_window"`
	// LogChanges emits a log line whenever baseDomain or wildcardDomain changes.
	LogChanges bool `yaml:"log_changes"`
	// LiveReload causes the CORS header to update immediately when a new domain is
	// learned, without restarting the server.
	LiveReload bool `yaml:"live_reload"`
}

// CacheConfig selects and configures the cache driver (PART 9/12).
// Defaults to "memory" (in-process, lost on restart).
// Valkey/Redis is recommended for production to persist counters across restarts.
type CacheConfig struct {
	// Type selects the driver: "none", "memory" (default), "valkey", "redis".
	Type string `yaml:"type"`
	// URL is the connection string. Takes precedence over individual fields.
	// Format: redis://user:pass@host:port/db  or  valkey://...
	URL      string `yaml:"url"`
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	Username string `yaml:"username"`
	Password string `yaml:"password"`
	DB       int    `yaml:"db"`
	// TLS enables TLS for the connection.
	TLS           bool   `yaml:"tls"`
	TLSSkipVerify bool   `yaml:"tls_skip_verify"`
	TLSCA         string `yaml:"tls_ca"`
	TLSCert       string `yaml:"tls_cert"`
	TLSKey        string `yaml:"tls_key"`
	PoolSize      int    `yaml:"pool_size"`
	MinIdle       int    `yaml:"min_idle"`
	// Timeout is the dial/read/write timeout for remote drivers.
	Timeout string `yaml:"timeout"`
	// Prefix is prepended to every key to avoid namespace collisions.
	Prefix string `yaml:"prefix"`
	// TTL is the default time-to-live. e.g. "1h", "30m".
	TTL string `yaml:"ttl"`
}

// TorConfig configures the Tor hidden service and optional outbound network.
type TorConfig struct {
	// Enabled controls whether the hidden service is started when Tor is available.
	Enabled bool `yaml:"enabled"`
	// Binary path; empty = auto-detect in PATH and common locations.
	Binary string `yaml:"binary"`
	// Expose controls whether the live onion address appears in autodiscovery.
	Expose bool `yaml:"expose"`

	// Outbound network settings.
	UseNetwork bool `yaml:"use_network"`

	// Performance.
	MaxCircuits      int `yaml:"max_circuits"`
	CircuitTimeout   int `yaml:"circuit_timeout"`
	BootstrapTimeout int `yaml:"bootstrap_timeout"`

	// Security.
	SafeLogging               bool `yaml:"safe_logging"`
	MaxStreamsPerCircuit      int  `yaml:"max_streams_per_circuit"`
	CloseCircuitOnStreamLimit bool `yaml:"close_circuit_on_stream_limit"`

	// Bandwidth.
	BandwidthRate       string `yaml:"bandwidth_rate"`
	BandwidthBurst      string `yaml:"bandwidth_burst"`
	MaxMonthlyBandwidth string `yaml:"max_monthly_bandwidth"`

	// Hidden service.
	NumIntroPoints int `yaml:"num_intro_points"`
	VirtualPort    int `yaml:"virtual_port"`

	// OnionAddress is runtime-only state read from the Tor HiddenServiceDir
	// hostname file. It is deliberately excluded from server.yml.
	OnionAddress string `yaml:"-"`

	// ContactEmail is the Tor-specific operator contact address.
	// Shown on Tor responses instead of any clearnet contact email (PART 12/31).
	// When empty, no contact email is disclosed on Tor responses.
	ContactEmail string `yaml:"contact_email"`
}

// I2PConfig configures the optional I2P eepsite (PART 31.2).
// Its built-in default is enabled in containers and disabled elsewhere.
type I2PConfig struct {
	// Enabled controls the I2P eepsite; the built-in default is true in a
	// container and false elsewhere (unlike Tor, which auto-enables whenever
	// the tor binary is found).
	Enabled bool `yaml:"enabled"`
	// Expose controls whether the live b32 address appears in autodiscovery.
	Expose bool `yaml:"expose"`

	// Binary is the i2pd binary path; empty = auto-detect. When found, the
	// app spawns/manages a dedicated i2pd process (Model A). When absent,
	// the app falls back to an external SAM bridge (Model B).
	Binary string `yaml:"binary"`

	// SAMAddress is the SAMv3 bridge address used only for Model B.
	SAMAddress string `yaml:"sam_address"`

	// VirtualPort is the port the eepsite listens on (what users connect to).
	VirtualPort int `yaml:"virtual_port"`

	// Tunnel settings (privacy vs latency trade-off).
	InboundLength    int `yaml:"inbound_length"`
	OutboundLength   int `yaml:"outbound_length"`
	InboundQuantity  int `yaml:"inbound_quantity"`
	OutboundQuantity int `yaml:"outbound_quantity"`

	// SignatureType is the SAM/destination signature type (7 = EdDSA-SHA512-Ed25519).
	SignatureType int `yaml:"signature_type"`

	// BootstrapTimeout waits for the destination + tunnels to become ready.
	// Duration string (e.g. "5m"), parsed at startup.
	BootstrapTimeout string `yaml:"bootstrap_timeout"`
}

// GeoIPConfig configures always-on GeoIP classification and operator policies.
type GeoIPConfig struct {
	// DenyCountries blocks the listed ISO 3166-1 alpha-2 codes and allows
	// all others. AllowCountries allows ONLY the listed codes and blocks all
	// others. When both are set, allow_countries wins. When both are empty
	// (the default), no country blocking happens.
	DenyCountries   []string `yaml:"deny_countries"`
	AllowCountries  []string `yaml:"allow_countries"`
	UnknownBehavior string   `yaml:"unknown_behavior"`
	TorBehavior     string   `yaml:"tor_behavior"`
	// Presets are named, operator-authored country lists for reuse
	// (AI.md PART 19, "Country Blocking Presets"). A preset is only ever a
	// name plus the codes the operator entered; it is never fetched,
	// inferred, or auto-applied, and the enforced behavior always comes from
	// DenyCountries/AllowCountries. Ships empty.
	Presets             map[string][]string `yaml:"presets"`
	ContentRestrictions map[string][]string `yaml:"content_restrictions"`
}

// MetricsServiceConfig holds the service-specific bearer token.
type MetricsServiceConfig struct {
	Token string `yaml:"token"`
}

// MetricsLokiConfig defines the outbound Loki sink and its pull-status token.
type MetricsLokiConfig struct {
	Enabled       bool              `yaml:"enabled"`
	Debug         bool              `yaml:"debug"`
	URL           string            `yaml:"url"`
	Tenant        string            `yaml:"tenant"`
	Token         MetricsLokiTokens `yaml:"token"`
	Username      string            `yaml:"username"`
	Password      string            `yaml:"password"`
	Environment   string            `yaml:"environment"`
	BatchSize     int               `yaml:"-"`
	FlushInterval string            `yaml:"-"`
	QueueCapacity int               `yaml:"-"`
}

type MetricsLokiTokens struct {
	Push string `yaml:"push"`
	Pull string `yaml:"pull"`
}

// MetricsRootConfig is the `server.metrics.root` block (AI.md PART 20). It
// gates the bare `/metrics` root alias, which Prometheus scrapers default to.
// The alias serves the same handler and is never a redirect.
type MetricsRootConfig struct {
	// Enabled mounts the bare `/metrics` alias. Defaults to true.
	Enabled bool `yaml:"enabled"`
}

// MetricsConfig configures the /metrics endpoint.
type MetricsConfig struct {
	Enabled bool `yaml:"enabled"`
	// IncludeSystem exposes system_* gauges (CPU, memory, disk) when true.
	IncludeSystem bool `yaml:"include_system"`
	// IncludeRuntime exposes cairnbin_go_* runtime gauges when true.
	IncludeRuntime       bool                 `yaml:"include_runtime"`
	AllowUnauthenticated bool                 `yaml:"allow_unauthenticated"`
	Prometheus           MetricsServiceConfig `yaml:"prometheus"`
	Grafana              MetricsServiceConfig `yaml:"grafana"`
	Loki                 MetricsLokiConfig    `yaml:"loki"`
	// Root gates the bare `/metrics` alias.
	Root MetricsRootConfig `yaml:"root"`
	// DurationBuckets overrides the http_request_duration_seconds histogram buckets.
	DurationBuckets []float64 `yaml:"duration_buckets"`
	// SizeBuckets overrides the http_request_size_bytes / http_response_size_bytes buckets.
	SizeBuckets []float64 `yaml:"size_buckets"`
}

// LoggingConfig is the `server.logs` block (AI.md "Logging"): the global log
// level plus one sub-block per server-owned log file. Every file has its own
// rotate/keep policy; formats are per-file (access: apache/nginx/json/custom,
// server/error/debug: text/json, app: logfmt/json, auth: syslog/json,
// security: fail2ban/syslog/cef/json/text, audit: json only).
type LoggingConfig struct {
	Level        string             `yaml:"level"`
	IncludeDebug bool               `yaml:"include_debug"`
	Defaults     LogDefaultsConfig  `yaml:"defaults"`
	Syslog       RemoteSyslogConfig `yaml:"syslog"`
	Access       AccessLogConfig    `yaml:"access"`
	Server       LogFileConfig      `yaml:"server"`
	Error        LogFileConfig      `yaml:"error"`
	App          LogFileConfig      `yaml:"app"`
	Auth         LogFileConfig      `yaml:"auth"`
	Audit        AuditConfig        `yaml:"audit"`
	Security     LogFileConfig      `yaml:"security"`
	Debug        DebugLogConfig     `yaml:"debug"`
}

type RemoteSyslogConfig struct {
	Enabled      bool                  `yaml:"enabled"`
	ForwardDebug bool                  `yaml:"forward_debug"`
	Address      string                `yaml:"address"`
	Transport    string                `yaml:"transport"`
	AppName      string                `yaml:"app_name"`
	Facility     string                `yaml:"facility"`
	TLS          RemoteSyslogTLSConfig `yaml:"tls"`
}

type RemoteSyslogTLSConfig struct {
	VerifyPeer     *bool  `yaml:"verify_peer"`
	CAFile         string `yaml:"ca_file"`
	ClientCertFile string `yaml:"client_cert_file"`
	ClientKeyFile  string `yaml:"client_key_file"`
}

type LogDefaultsConfig struct {
	Custom string `yaml:"custom"`
	Rotate string `yaml:"rotate"`
	Keep   string `yaml:"keep"`
}

// AccessLogConfig configures access.log (server.logs.access). LogHealthChecks
// controls whether successful (2xx) health-check requests are written to
// access.log; failures are always logged regardless of this setting, and all
// health-check requests are logged when debug mode is enabled (AI.md
// "Health-Check Log Suppression").
type AccessLogConfig struct {
	Filename        string `yaml:"filename"`
	Format          string `yaml:"format"`
	Custom          string `yaml:"custom"`
	Rotate          string `yaml:"rotate"`
	Keep            string `yaml:"keep"`
	LogHealthChecks bool   `yaml:"-"`
}

// LogFileConfig configures one server-owned log file (server.logs.*).
// Custom is only honored by files whose format may be "custom" (access,
// security); other files ignore it.
type LogFileConfig struct {
	Filename string `yaml:"filename"`
	Format   string `yaml:"format"`
	Custom   string `yaml:"custom"`
	Rotate   string `yaml:"rotate"`
	Keep     string `yaml:"keep"`
}

// DebugLogConfig configures debug.log (server.logs.debug). Lines are written
// only when Enabled is true AND the server runs with debug mode active.
type DebugLogConfig struct {
	Enabled  bool   `yaml:"enabled"`
	Filename string `yaml:"filename"`
	Format   string `yaml:"format"`
	Custom   string `yaml:"custom"`
	Rotate   string `yaml:"rotate"`
	Keep     string `yaml:"keep"`
}

// AuditConfig controls the JSON Lines audit log (AI.md `server.logs.audit`).
// The audit log records configuration, security, backup, and server-lifecycle
// events as one JSON object per line.
type AuditConfig struct {
	Enabled          bool                 `yaml:"enabled"`
	Filename         string               `yaml:"filename"`
	Format           string               `yaml:"format"`
	Rotate           string               `yaml:"rotate"`
	Keep             string               `yaml:"keep"`
	Compress         bool                 `yaml:"compress"`
	IncludeUserAgent bool                 `yaml:"include_user_agent"`
	MaskEmails       bool                 `yaml:"mask_emails"`
	TokenUsage       bool                 `yaml:"token_usage"`
	Events           AuditEventCategories `yaml:"events"`
}

// AuditEventCategories toggles which categories of events are recorded.
type AuditEventCategories struct {
	Configuration bool `yaml:"configuration"`
	Security      bool `yaml:"security"`
	Backup        bool `yaml:"backup"`
	Server        bool `yaml:"server"`
}

// DatabaseConfig selects and configures the storage backend.
type DatabaseConfig struct {
	// Type selects one of the local or remote SQL database engines.
	Type string `yaml:"driver"`
	// Path is a SQLite path or a remote database URL/native connection string.
	Path string `yaml:"url"`
	// Token is the libSQL/Turso auth token. The database URL never carries it.
	// Ignored by the sqlite driver.
	Token string `yaml:"token"`
	// Host is the server hostname, IP address, or supported Unix socket.
	Host string `yaml:"host"`
	// Port overrides the driver's default server port.
	Port int `yaml:"port"`
	// Name is the remote database name.
	Name string `yaml:"name"`
	// Username authenticates to a remote SQL database.
	Username string `yaml:"username"`
	// Password authenticates to a remote SQL database and is stored in secrets.yml.
	Password string `yaml:"password"`
	// SSLMode selects the database TLS mode.
	SSLMode string `yaml:"sslmode"`
	// TLSCA is the database server CA certificate path under config_dir/ssl.
	TLSCA string `yaml:"ssl_ca"`
	// TLSCert is the database client certificate path under config_dir/ssl.
	TLSCert string `yaml:"ssl_cert"`
	// TLSKey is the database client key path under config_dir/ssl.
	TLSKey string              `yaml:"ssl_key"`
	Cache  DatabaseCacheConfig `yaml:"cache"`
	// Pool holds the connection pool settings applied to every database handle
	// (AI.md PART 10 "Pool Configuration").
	Pool DatabasePoolConfig `yaml:"pool"`
}

// DatabaseConnectionString resolves database TLS file paths under the
// configuration directory and builds the configured driver's connection.
func (cfg *Config) DatabaseConnectionString() string {
	if cfg == nil {
		return ""
	}
	database := cfg.Server.Database
	sslDir := filepath.Join(filepath.Dir(cfg.configPath), "ssl")
	if strings.TrimSpace(database.Path) != "" {
		urlForParsing, encodeErr := dbconfig.EncodeRawURLUserInfo(database.Path)
		if encodeErr != nil {
			urlForParsing = database.Path
		}
		if parsed, err := url.Parse(urlForParsing); err == nil && parsed.Scheme != "" {
			query := parsed.Query()
			changed := false
			postgres := parsed.Scheme == "postgres" || parsed.Scheme == "postgresql"
			ca, cert, key := query.Get("ssl_ca"), query.Get("ssl_cert"), query.Get("ssl_key")
			if query.Get("sslrootcert") != "" {
				ca = query.Get("sslrootcert")
			}
			if query.Get("sslcert") != "" {
				cert = query.Get("sslcert")
			}
			if query.Get("sslkey") != "" {
				key = query.Get("sslkey")
			}
			if ca == "" && database.TLSCA != "" {
				caKey := "ssl_ca"
				if postgres {
					caKey = "sslrootcert"
				}
				query.Set(caKey, database.TLSCA)
				changed = true
			}
			if cert == "" && key == "" && (database.TLSCert != "" || database.TLSKey != "") {
				certKey, keyKey := "ssl_cert", "ssl_key"
				if postgres {
					certKey, keyKey = "sslcert", "sslkey"
				}
				query.Set(certKey, database.TLSCert)
				query.Set(keyKey, database.TLSKey)
				changed = true
			}
			keys := []string{"ssl_ca", "ssl_cert", "ssl_key"}
			if postgres {
				keys = []string{"sslrootcert", "sslcert", "sslkey", "ssl_ca", "ssl_cert", "ssl_key"}
			}
			for _, key := range keys {
				value := query.Get(key)
				if value != "" && !filepath.IsAbs(value) {
					query.Set(key, filepath.Join(sslDir, value))
					changed = true
				}
			}
			if changed {
				parsed.RawQuery = query.Encode()
				return parsed.String()
			}
		}
		return database.Path
	}
	for _, path := range []*string{&database.TLSCA, &database.TLSCert, &database.TLSKey} {
		if strings.TrimSpace(*path) != "" && !filepath.IsAbs(*path) {
			*path = filepath.Join(sslDir, *path)
		}
	}
	return database.ConnectionString()
}

// DatabaseTLSFiles resolves the configured database TLS files below config_dir/ssl.

func (cfg *Config) DatabaseTLSFiles() dbconfig.RemoteTLSFiles {
	if cfg == nil {
		return dbconfig.RemoteTLSFiles{}
	}
	sslDir := filepath.Join(filepath.Dir(cfg.configPath), "ssl")
	resolve := func(path string) string {
		if strings.TrimSpace(path) == "" || filepath.IsAbs(path) {
			return path
		}
		return filepath.Join(sslDir, path)
	}
	return dbconfig.RemoteTLSFiles{CA: resolve(cfg.Server.Database.TLSCA), Cert: resolve(cfg.Server.Database.TLSCert), Key: resolve(cfg.Server.Database.TLSKey)}
}

// ConnectionString returns the saved URL or builds the driver's connection
// string from the separate database settings.
func (c DatabaseConfig) ConnectionString() string {
	if strings.TrimSpace(c.Path) != "" {
		return c.Path
	}
	if strings.TrimSpace(c.Host) == "" || !isSQLDatabaseDriver(c.Type) {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(c.Host), "unix://") {
		socket := strings.TrimPrefix(c.Host, "unix://")
		switch strings.ToLower(c.Type) {
		case "postgres", "postgresql", "pgsql", "pgx":
			settings := []string{"host=" + quoteLibPQValue(socket), "dbname=" + quoteLibPQValue(c.Name), "user=" + quoteLibPQValue(c.Username), "password=" + quoteLibPQValue(c.Password)}
			if c.Port > 0 {
				settings = append(settings, "port="+strconv.Itoa(c.Port))
			}
			if strings.TrimSpace(c.SSLMode) != "" {
				settings = append(settings, "sslmode="+quoteLibPQValue(c.SSLMode))
			}
			if c.TLSCA != "" {
				settings = append(settings, "sslrootcert="+quoteLibPQValue(c.TLSCA))
			}
			if c.TLSCert != "" {
				settings = append(settings, "sslcert="+quoteLibPQValue(c.TLSCert), "sslkey="+quoteLibPQValue(c.TLSKey))
			}
			return strings.Join(settings, " ")
		case "mysql", "mariadb":
			u := &url.URL{Scheme: "mysql+unix", Host: "localhost", User: url.UserPassword(c.Username, c.Password), Path: "/" + c.Name}
			query := url.Values{"parseTime": {"true"}, "socket": {socket}}
			if strings.TrimSpace(c.SSLMode) != "" {
				query.Set("sslmode", c.SSLMode)
			}
			if c.TLSCA != "" {
				query.Set("ssl_ca", c.TLSCA)
			}
			if c.TLSCert != "" {
				query.Set("ssl_cert", c.TLSCert)
			}
			if c.TLSKey != "" {
				query.Set("ssl_key", c.TLSKey)
			}
			u.RawQuery = query.Encode()
			return u.String()
		}
	}
	connection := buildDatabaseURL(c.Type, c.Host, c.Port, c.Name, c.Username, c.Password, c.SSLMode)
	if strings.HasPrefix(strings.ToLower(c.Host), "unix://") || connection == "" {
		return connection
	}
	u, err := url.Parse(connection)
	if err != nil {
		return connection
	}
	query := u.Query()
	files := map[string]string{"ssl_ca": c.TLSCA, "ssl_cert": c.TLSCert, "ssl_key": c.TLSKey}
	if u.Scheme == "postgres" || u.Scheme == "postgresql" {
		files["sslrootcert"], files["sslcert"], files["sslkey"] = files["ssl_ca"], files["ssl_cert"], files["ssl_key"]
		delete(files, "ssl_ca")
		delete(files, "ssl_cert")
		delete(files, "ssl_key")
	}
	for key, value := range files {
		if strings.TrimSpace(value) != "" {
			query.Set(key, value)
		}
	}
	if c.SSLMode == "" && c.TLSCA != "" && (u.Scheme == "postgres" || u.Scheme == "postgresql") {
		query.Set("sslmode", "verify-full")
	}
	if u.Scheme == "sqlserver" && (c.TLSCA != "" || c.TLSCert != "" || c.TLSKey != "") && query.Get("encrypt") == "" {
		query.Set("encrypt", "true")
		query.Set("TrustServerCertificate", strconv.FormatBool(c.TLSCA == ""))
	}
	u.RawQuery = query.Encode()
	return u.String()
}

func quoteLibPQValue(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `'`, `\'`)
	return `'` + value + `'`
}

// DatabaseCacheConfig configures the always-on SQLite mirror for remote databases.
type DatabaseCacheConfig struct {
	Path         string `yaml:"path"`
	SyncInterval string `yaml:"sync_interval"`
	MaxAge       string `yaml:"max_age"`
}

// DatabasePoolConfig configures the sql.DB connection pool (AI.md PART 10).
// SQLite and remote SQL handles use the project defaults of 25 open and 5 idle
// connections; SQLite's write handle remains a dedicated single connection.
type DatabasePoolConfig struct {
	// MaxOpen is the maximum number of open connections (default 25).
	MaxOpen int `yaml:"max_open"`
	// MaxIdle is the maximum number of idle connections (default 5).
	MaxIdle int `yaml:"max_idle"`
	// MaxLifetime is the maximum lifetime of a connection (default 5m).
	MaxLifetime time.Duration `yaml:"max_lifetime"`
	// MaxIdleTime is how long a connection may sit idle before it is closed
	// (default 1m).
	MaxIdleTime time.Duration `yaml:"max_idle_time"`
}

// PasteConfig controls paste-specific behaviour.
type PasteConfig struct {
	// MaxSize is the max paste size as a human-readable value ("10mb",
	// "100kb", "1gb", "1tb", or a bare number defaulting to megabytes, e.g.
	// "5" == "5mb"; default "10mb") so operators never have to hand-convert a
	// size to raw bytes. Zero or negative means unlimited. Parsed via
	// ParseSize into MaxSizeBytes below by Validate() — read MaxSizeBytes for
	// the resolved byte count, never MaxSize directly.
	MaxSize string `yaml:"max_size"`
	// MaxSizeBytes is MaxSize resolved to a byte count; zero means unlimited.
	// Computed at load/validation time, never serialized to server.yml.
	MaxSizeBytes       int64 `yaml:"-"`
	maxSizeBytesEnvSet bool  `yaml:"-"`
	// DefaultExpiry is "never" or an expiry code.
	DefaultExpiry string `yaml:"default_expiry"`
	// DefaultLanguage is the fallback syntax language (default "text").
	DefaultLanguage string `yaml:"default_language"`
	// MaxBurnAfter caps burn_after (default 9999).
	MaxBurnAfter int `yaml:"max_burn_after"`
	// AllowUnlisted allows unlisted pastes (default true).
	AllowUnlisted bool `yaml:"allow_unlisted"`
}

// RateLimitEndpoint configures a sliding-window quota for one endpoint class (PART 12).
type RateLimitEndpoint struct {
	// Requests is the maximum number of requests allowed per client key within Window seconds.
	Requests int `yaml:"requests"`
	// Window is the sliding window in seconds.
	Window int `yaml:"window"`
}

// AuthFailureRateLimit adds shared per-token-prefix and server-wide budgets to
// the ordinary per-IP failed-authentication window.
type AuthFailureRateLimit struct {
	Requests       int `yaml:"requests"`
	Window         int `yaml:"window"`
	PrefixRequests int `yaml:"prefix_requests"`
	GlobalRequests int `yaml:"global_requests"`
}

// RateLimitConfig controls request throttling (PART 12).
// Endpoint classes: Read, Write, Health, Strict (token actions), AuthFailures, and GlobalBurst.
// GlobalBurst is the absolute ceiling across all classes combined.
type RateLimitConfig struct {
	Read         RateLimitEndpoint    `yaml:"read"`
	Write        RateLimitEndpoint    `yaml:"write"`
	Health       RateLimitEndpoint    `yaml:"health"`
	Strict       RateLimitEndpoint    `yaml:"strict"`
	AuthFailures AuthFailureRateLimit `yaml:"auth_failures"`
	GlobalBurst  int                  `yaml:"global_burst"`
}

// WebConfig holds web-UI settings.
type WebConfig struct {
	SiteTitle string `yaml:"-"`
	// Theme is the default site theme: "dark", "light", or "auto".
	Theme    string         `yaml:"-"`
	UI       WebUIConfig    `yaml:"ui"`
	Robots   RobotsConfig   `yaml:"robots"`
	Security SecurityConfig `yaml:"security"`
	HSTS     HSTSConfig     `yaml:"hsts"`
	CSP      CSPConfig      `yaml:"csp"`
	// Reports throttles the public reporting endpoints (PART 11).
	Reports ReportsConfig `yaml:"reports"`
	// Headers controls which advanced security headers are emitted.
	Headers HeadersConfig `yaml:"headers"`
	// LLMs controls the /.well-known/llms.txt AI-discovery file.
	LLMs LLMsConfig `yaml:"llms"`
	// Footer controls operator footer branding (PART 16).
	Footer FooterConfig `yaml:"-"`
	// Announcements controls the server-rendered site banner (PART 16 → Site
	// Banner, PART 22 → Announcements).
	Announcements AnnouncementsConfig `yaml:"announcements"`
}

type WebUIConfig struct {
	Theme  string `yaml:"theme"`
	Accent string `yaml:"accent"`
}

// AnnouncementsConfig holds operator-configured site-wide announcement
// messages (server.yml web.announcements, AI.md 26078-26121) rendered as the
// Site Banner (AI.md 22517-22605). Disabled or an empty Messages list means
// no banner is ever rendered.
type AnnouncementsConfig struct {
	Enabled  bool                  `yaml:"enabled"`
	Messages []AnnouncementMessage `yaml:"messages"`
}

// AnnouncementMessage is a single operator announcement (AI.md 26094-26109).
// Type must be one of warning, info, error, success; Start/End are ISO 8601
// UTC timestamps bounding the active window. ID is stable across edits and is
// the key stored in the visitor's dismissed_announcements cookie — changing
// the ID reshows the banner for everyone.
type AnnouncementMessage struct {
	ID          string `yaml:"id"`
	Type        string `yaml:"type"`
	Title       string `yaml:"title"`
	Message     string `yaml:"message"`
	Start       string `yaml:"start"`
	End         string `yaml:"end"`
	Dismissible bool   `yaml:"dismissible"`
}

// FooterConfig holds operator footer branding shown above the default
// application footer (PART 16 Footer Customization).
type FooterConfig struct {
	// CustomHTML is operator-supplied branding HTML rendered above the default
	// footer. It is sanitized before rendering — scripts, event handlers, and
	// dangerous elements are stripped. An empty value uses the default branding;
	// a single space (" ") disables branding and shows only the default footer.
	CustomHTML string `yaml:"custom_html"`
}

// CompressionConfig controls response compression (PART 12).
type CompressionConfig struct {
	Enabled bool `yaml:"enabled"`
	// Level is the compression level, 1-9.
	Level int `yaml:"level"`
	// Types lists the MIME types that are compressed.
	Types []string `yaml:"types"`
}

// HealthzConfig controls the optional /healthz root alias (PART 13).
// The canonical route is always /server/healthz; this alias is opt-in only.
type HealthzConfig struct {
	// Root.Enabled mounts /healthz → /server/healthz when true.
	// Default: false. Only enable for tooling that requires a root-level probe.
	Root struct {
		Enabled bool `yaml:"enabled"`
	} `yaml:"root"`
}

// ComplianceConfig toggles the 11 regulatory standards documented in AI.md's
// Compliance section (server.compliance.*). All default to false; operators
// enable only the standards that apply to their deployment. Consent state is
// stored client-side (cookies) — there is no server-side consent table.
type ComplianceConfig struct {
	// Enabled is the compliance-mode master switch (server.compliance.enabled,
	// AI.md 28945-28989): when true, backups are blocked unless an encryption
	// password is set, independent of which per-standard flags below are on.
	Enabled  bool `yaml:"enabled"`
	GDPR     bool `yaml:"gdpr"`
	CCPA     bool `yaml:"ccpa"`
	HIPAA    bool `yaml:"hipaa"`
	SOC2     bool `yaml:"soc2"`
	PCIDSS   bool `yaml:"pci_dss"`
	ISO27001 bool `yaml:"iso27001"`
	FedRAMP  bool `yaml:"fedramp"`
	LGPD     bool `yaml:"lgpd"`
	PIPEDA   bool `yaml:"pipeda"`
	APPI     bool `yaml:"appi"`
	PDPA     bool `yaml:"pdpa"`
}

// AuditRetentionYears returns the minimum audit-log retention, in years, that
// the enabled standards require (PART 11 Compliance Requirements Matrix, the
// strictest wins). It is 0 when no standard with a stated minimum is enabled.
func (c ComplianceConfig) AuditRetentionYears() int {
	years := 0
	set := func(on bool, y int) {
		if on && y > years {
			years = y
		}
	}
	set(c.GDPR, 1)
	set(c.CCPA, 1)
	set(c.HIPAA, 6)
	set(c.SOC2, 1)
	set(c.PCIDSS, 1)
	set(c.ISO27001, 3)
	return years
}

// CORSConfig controls cross-origin resource sharing (PART 16 → CORS).
// Lives at server.cors (moved from the legacy web.cors / web.security.cors
// single-string field).
type CORSConfig struct {
	// AllowedOrigins lists allowed origins. ["*"] allows all (credentials NOT
	// allowed); [""] disables CORS headers entirely (same-origin only).
	AllowedOrigins []string `yaml:"allowed_origins"`
	// AllowCredentials sets Access-Control-Allow-Credentials. Only honored
	// when AllowedOrigins is not a bare "*" wildcard.
	AllowCredentials bool `yaml:"allow_credentials"`
	// MaxAge is the Access-Control-Max-Age preflight cache duration in seconds.
	MaxAge int `yaml:"max_age"`
}

// HeadersConfig controls which advanced security headers the server emits (PART 11).
type HeadersConfig struct {
	// SecFetchValidation rejects cross-site state-changing requests when
	// Sec-Fetch-Site: cross-site is present and no Bearer token is provided.
	// Absence of the header is treated as pass-through for legacy-browser compat.
	SecFetchValidation bool `yaml:"sec_fetch_validation"`
	// COOP is the Cross-Origin-Opener-Policy value (default "unsafe-none").
	COOP string `yaml:"coop"`
	// COEP is the Cross-Origin-Embedder-Policy value (default "unsafe-none").
	COEP string `yaml:"coep"`
	// CORP is the Cross-Origin-Resource-Policy value (default "cross-origin").
	CORP string `yaml:"corp"`
	// OriginAgentCluster emits "Origin-Agent-Cluster: ?1" (default true).
	OriginAgentCluster bool `yaml:"origin_agent_cluster"`
	// CrossDomainPolicies is the X-Permitted-Cross-Domain-Policies value (default "none").
	CrossDomainPolicies string `yaml:"cross_domain_policies"`
	// DNSPrefetchControl is the X-DNS-Prefetch-Control value; "" omits the header.
	DNSPrefetchControl string `yaml:"dns_prefetch_control"`
	// HonorSecGPC treats Sec-GPC: 1 as a privacy opt-out signal (default true).
	HonorSecGPC bool `yaml:"honor_sec_gpc"`
	// HonorDNT treats DNT: 1 as a privacy opt-out signal (default false).
	HonorDNT bool `yaml:"honor_dnt"`
	// ServerTimingInDebugOnly keeps Server-Timing out of production (default true).
	ServerTimingInDebugOnly bool `yaml:"server_timing_in_debug_only"`
	// ClearSiteData controls Clear-Site-Data on token revocation / consent withdrawal.
	ClearSiteData ClearSiteDataConfig `yaml:"clear_site_data"`
	// NEL controls the Network Error Logging header.
	NEL NELConfig `yaml:"nel"`
}

// ClearSiteDataConfig controls Clear-Site-Data emission (PART 11).
type ClearSiteDataConfig struct {
	OnTokenRevocation   bool `yaml:"on_token_revocation"`
	OnConsentWithdrawal bool `yaml:"on_consent_withdrawal"`
	// ExecutionContexts also sends "executionContexts" (default false).
	ExecutionContexts bool `yaml:"execution_contexts"`
}

// NELConfig controls the NEL response header (PART 11).
type NELConfig struct {
	Enabled           bool `yaml:"enabled"`
	MaxAgeSeconds     int  `yaml:"max_age_seconds"`
	IncludeSubdomains bool `yaml:"include_subdomains"`
	// SampleRate is the failure sampling fraction, 0.0 to 1.0.
	SampleRate float64 `yaml:"sample_rate"`
}

// DefaultPermissionsPolicy returns the PART 11 spec-default Permissions-Policy
// feature map: sensors and ad-tracking proposals locked, spec-used features
// scoped to self.
func DefaultPermissionsPolicy() map[string]string {
	m := map[string]string{}
	for _, f := range []string{
		"accelerometer", "ambient-light-sensor", "battery", "camera",
		"display-capture", "geolocation", "gyroscope", "hid", "idle-detection",
		"magnetometer", "microphone", "midi", "screen-wake-lock", "serial",
		"usb", "xr-spatial-tracking", "attribution-reporting",
		"browsing-topics", "interest-cohort",
	} {
		m[f] = "()"
	}
	for _, f := range []string{
		"autoplay", "encrypted-media", "fullscreen", "payment",
		"picture-in-picture", "publickey-credentials-get", "storage-access",
		"web-share",
	} {
		m[f] = "(self)"
	}
	return m
}

// validateHeadersConfig warns and substitutes the PART 11 defaults for
// invalid header settings; startup never fails on a bad header setting.
func validateHeadersConfig(h *HeadersConfig) {
	d := DefaultConfig().Web.Headers
	if h.COOP == "" {
		h.COOP = d.COOP
	}
	if h.COEP == "" {
		h.COEP = d.COEP
	}
	if h.CORP == "" {
		h.CORP = d.CORP
	}
	if h.CrossDomainPolicies == "" {
		h.CrossDomainPolicies = d.CrossDomainPolicies
	}
	if h.DNSPrefetchControl != "" && h.DNSPrefetchControl != "off" && h.DNSPrefetchControl != "on" {
		log.Printf("[config] WARNING: invalid web.headers.dns_prefetch_control %q, omitting header", h.DNSPrefetchControl)
		h.DNSPrefetchControl = ""
	}
	if h.NEL.MaxAgeSeconds <= 0 {
		log.Printf("[config] WARNING: invalid web.headers.nel.max_age_seconds %d, using default %d", h.NEL.MaxAgeSeconds, d.NEL.MaxAgeSeconds)
		h.NEL.MaxAgeSeconds = d.NEL.MaxAgeSeconds
	}
	if h.NEL.SampleRate < 0 || h.NEL.SampleRate > 1 {
		log.Printf("[config] WARNING: invalid web.headers.nel.sample_rate %v, using default 1.0", h.NEL.SampleRate)
		h.NEL.SampleRate = 1.0
	}
}

// CSRFConfig controls CSRF double-submit cookie protection (PART 16).
// CSRF only applies to cookie-authenticated browser forms; Bearer/API-token
// requests and public endpoints are always exempt.
type CSRFConfig struct {
	Enabled bool `yaml:"enabled"`
	// TokenLength is the CSRF token size in bytes. Default: 32.
	TokenLength int    `yaml:"token_length"`
	CookieName  string `yaml:"cookie_name"`
	HeaderName  string `yaml:"header_name"`
	// Secure controls the Secure cookie flag: "auto" | "true" | "false".
	// "auto" sets Secure when the request was received over HTTPS.
	Secure string `yaml:"secure"`
	// ExemptPaths lists paths that bypass CSRF validation.
	// Glob patterns are supported (e.g., /api/v1/webhooks/*).
	ExemptPaths []string `yaml:"exempt_paths"`
}

// NotificationsConfig holds email notification settings.
type NotificationsConfig struct {
	WebUI         ToastConfig         `yaml:"webui"`
	Email         EmailConfig         `yaml:"email"`
	DiskLow       DiskLowConfig       `yaml:"disk_low"`
	DatabaseError DatabaseErrorConfig `yaml:"database_error"`
}

type DatabaseErrorConfig struct {
	Enabled       bool   `yaml:"enabled"`
	Failures      int    `yaml:"failures"`
	CheckInterval string `yaml:"check_interval"`
	Repeat        string `yaml:"repeat"`
}

// ToastConfig controls visitor-facing WebUI toast notifications.
type ToastConfig struct {
	Position        string `yaml:"position"`
	Duration        int    `yaml:"duration"`
	WarningDuration int    `yaml:"warning_duration"`
}

// DiskLowConfig controls periodic low-disk alerts for the server's data,
// log, and backup volumes.
type DiskLowConfig struct {
	// Enabled controls the disk_check scheduler task.
	Enabled bool `yaml:"enabled"`
	// ThresholdPercent triggers an alert at or above this used-space percent.
	ThresholdPercent int `yaml:"threshold_percent"`
	// CheckInterval controls disk_check cadence as a Go duration string.
	CheckInterval string `yaml:"check_interval"`
	// Repeat is the minimum interval between alerts for a volume.
	Repeat string `yaml:"repeat"`
}

// EmailConfig holds SMTP and sender settings for outbound email.
type EmailConfig struct {
	Enabled bool       `yaml:"enabled"`
	SMTP    SMTPConfig `yaml:"smtp"`
	From    EmailFrom  `yaml:"from"`
	ReplyTo string     `yaml:"reply_to"`
	// TemplateDir is a custom override dir; empty = use embedded defaults.
	TemplateDir string            `yaml:"template_dir"`
	Events      EmailEventsConfig `yaml:"events"`
}

// EmailEventsConfig controls which operator events trigger an email (AI.md:26587-26598).
// All fields default to false except the high-signal events that are true by default.
type EmailEventsConfig struct {
	Startup          bool `yaml:"startup"`
	Shutdown         bool `yaml:"shutdown"`
	BackupComplete   bool `yaml:"backup_complete"`
	BackupFailed     bool `yaml:"backup_failed"`
	SSLExpiring      bool `yaml:"ssl_expiring"`
	SSLRenewed       bool `yaml:"ssl_renewed"`
	SSLRenewalFailed bool `yaml:"ssl_renewal_failed"`
	SecurityAlert    bool `yaml:"security_alert"`
	SchedulerError   bool `yaml:"scheduler_error"`
	UpdateAvailable  bool `yaml:"update_available"`
	UpdateInstalled  bool `yaml:"update_installed"`
	UpdateFailed     bool `yaml:"update_failed"`
	UpdateStaged     bool `yaml:"update_staged"`
}

// SMTPConfig holds connection settings for the outbound SMTP server.
type SMTPConfig struct {
	// Host is the SMTP server hostname or IP. Empty = auto-detect on first run.
	Host string `yaml:"host"`
	// Port is the SMTP server port (default 587).
	Port     int    `yaml:"port"`
	Username string `yaml:"username"`
	Password string `yaml:"password"`
	// TLS controls connection security: "auto", "starttls", "tls", "none"
	TLS string `yaml:"tls"`
}

// EmailFrom holds sender identity fields.
type EmailFrom struct {
	// Name defaults to the site title when empty.
	Name string `yaml:"name"`
	// Email defaults to no-reply@{fqdn} when empty.
	Email string `yaml:"email"`
}

// RobotsConfig sets robots.txt allow/deny lists.
type RobotsConfig struct {
	Allow []string `yaml:"allow"`
	Deny  []string `yaml:"deny"`
	// AIBots controls per-AI-crawler access (default: allow all).
	AIBots AIBotsConfig `yaml:"ai_bots"`
}

// LLMsConfig controls llms.txt generation (PART 11 llms.txt).
type LLMsConfig struct {
	// Enabled serves llms.txt; false makes both paths return 404 (default true).
	Enabled bool `yaml:"enabled"`
	// IncludeEndpoints renders the auto-generated "## Endpoints" section (default true).
	IncludeEndpoints bool `yaml:"include_endpoints"`
	// IncludeSchemas renders the verbose "## Schemas" request/response section (default false).
	IncludeSchemas bool `yaml:"include_schemas"`
	// CustomSections are extra operator-authored sections appended verbatim.
	CustomSections []string `yaml:"custom_sections"`
}

// AIBotsConfig is the per-AI-crawler robots.txt policy (PART 11 robots.txt).
type AIBotsConfig struct {
	// Default applies to any recognized AI bot not listed in Bots: allow | deny.
	Default string `yaml:"default"`
	// Bots maps a crawler user-agent token to allow | deny.
	Bots map[string]string `yaml:"bots"`
}

// RecognizedAIBots lists the AI crawler user-agent tokens robots.txt knows.
var RecognizedAIBots = []string{
	"GPTBot", "ChatGPT-User", "ClaudeBot", "anthropic-ai", "Claude-Web",
	"CCBot", "Google-Extended", "Bytespider", "PerplexityBot",
	"Applebot-Extended", "Amazonbot", "Diffbot", "FacebookBot", "cohere-ai",
}

// DeniedAIBots returns the AI crawler tokens that must render their own
// "Disallow: /" stanza: explicit deny entries, plus (when default is deny)
// every recognized bot not explicitly allowed. Order is stable.
func (r RobotsConfig) DeniedAIBots() []string {
	norm := func(v string) string { return strings.ToLower(strings.TrimSpace(v)) }
	defaultDeny := norm(r.AIBots.Default) == "deny"
	var out []string
	seen := map[string]bool{}
	for _, name := range RecognizedAIBots {
		v, listed := r.AIBots.Bots[name]
		if (listed && norm(v) == "deny") || (!listed && defaultDeny) {
			out = append(out, name)
		}
		seen[name] = true
	}
	extra := make([]string, 0, len(r.AIBots.Bots))
	for name, v := range r.AIBots.Bots {
		if !seen[name] && norm(v) == "deny" && strings.TrimSpace(name) != "" {
			extra = append(extra, name)
		}
	}
	slices.Sort(extra)
	return append(out, extra...)
}

// SecurityConfig holds security.txt metadata and server-wide encryption keys.
// The security contact recipient is NOT stored here — it is the canonical
// server.contact.security.email (PART 12 → "Canonical Contact Keys Only").
type SecurityConfig struct {
	// Policy is the operator-provided coordinated-disclosure policy body in Markdown.
	// Empty uses the built-in safe-harbor text and page sections.
	Policy string `yaml:"policy"`
	// ReportURL is the primary security.txt Contact line — the repository's
	// GitHub private vulnerability reporting URL, listed FIRST per RFC 9116
	// preference order (PART 11). Empty → derived from the repo owner/name as
	// https://github.com/{org}/{name}/security/advisories/new.
	ReportURL string `yaml:"report_url"`
	// Expires is the security.txt Expires field. Empty → auto-calculated one
	// year from the time the file is served (RFC 9116 requires this field).
	Expires string `yaml:"expires"`
	// ContactEmail is the operator recipient for coordinated-disclosure security
	// reports (PART 11 → Coordinated Disclosure Pipeline). Empty → falls back to
	// the canonical server.contact.security.email.
	ContactEmail string `yaml:"contact_email"`
	// Keyservers is the list of PGP keyserver submission endpoints the project's
	// public key is published to on generate/rotate (PART 11).
	Keyservers []string `yaml:"keyservers"`
	// PublishPGPKey enables serving /.well-known/pgp-key.asc, the Encryption line
	// in security.txt, and keyserver publishing. Parsed via config.ParseBool.
	PublishPGPKey string `yaml:"publish_pgp_key"`
}

// DebugConfig is the server.debug block (AI.md PART 6). Every setting is gated
// by the debug flag (--debug, DEBUG env, MODE=debug), never by mode alone.
type DebugConfig struct {
	// Pprof mounts /debug/pprof and /debug/vars.
	Pprof bool `yaml:"pprof"`
	// LogQueries is reserved for SQL statement logging to debug.log.
	LogQueries bool `yaml:"log_queries"`
	// LogCache logs cache get/set/delete operations to debug.log.
	LogCache bool `yaml:"log_cache"`
	// LogBodies logs request and response bodies, truncated to MaxBodyLogSize.
	LogBodies bool `yaml:"log_bodies"`
	// MaxBodyLogSize caps each logged body (e.g. "10KB").
	MaxBodyLogSize string `yaml:"max_body_log_size"`
	// BlockProfileRate is the runtime block profiling rate (0 = disabled).
	BlockProfileRate int `yaml:"block_profile_rate"`
	// MutexProfileFraction is the runtime mutex profiling fraction (0 = disabled).
	MutexProfileFraction int `yaml:"mutex_profile_fraction"`
	// RuntimeEndpoints mounts /debug/{config,routes,cache,db,scheduler,memory,goroutines}.
	RuntimeEndpoints bool `yaml:"runtime_endpoints"`
}

// MaxBodyLogBytes returns MaxBodyLogSize in bytes, defaulting to 10KB.
func (d DebugConfig) MaxBodyLogBytes() int {
	n, err := ParseSize(d.MaxBodyLogSize, 10*1024)
	if err != nil || n <= 0 {
		return 10 * 1024
	}
	return int(n)
}

// ServerSecurityConfig is the server.security block (AI.md PART 11): at-rest
// encryption key, IP allow/block lists, downloaded blocklist sources, and
// security reports. CVE and Trivy database settings
// live in the top-level data section. Security.txt fields stay in web.security.
type ServerSecurityConfig struct {
	// EncryptionKey is the 32-byte AES-256-GCM key (hex-encoded) used for at-rest
	// encryption of sensitive server data (DNS credentials, security reports, etc.).
	// Auto-generated on first run; stored in secrets.yml; included in every backup.
	EncryptionKey        string `yaml:"encryption_key"`
	EncryptionKeyVersion string `yaml:"encryption_key_version"`
	// Allowlist is a list of IP addresses or CIDR ranges that bypass blocklist,
	// rate limiting, and geoip checks. Auth checks are never bypassed.
	// Single IPs are automatically expanded to /32 (IPv4) or /128 (IPv6).
	Allowlist []AllowlistEntry `yaml:"allowlist"`
	// BlockedIPs are permanent blocks (IP or CIDR): config-file entries only,
	// released manually by removing the entry (PART 11 "IP Block Management").
	BlockedIPs []string `yaml:"blocked_ips"`
	// Blocklists configures IP/domain blocklist sources downloaded daily by the
	// scheduler into {data_dir}/security/blocklists/ (PART 18/19).
	Blocklists BlocklistsConfig      `yaml:"blocklists"`
	Reports    SecurityReportsConfig `yaml:"reports"`
}

// SecurityReportsConfig controls retention of closed coordinated-disclosure reports.
type SecurityReportsConfig struct {
	RetentionDays int `yaml:"retention_days"`
}

// AllowlistEntry is one server.security.allowlist item (AI.md PART 11): an IP
// or CIDR plus a human-readable label. A bare scalar in server.yml is accepted
// as an entry with no description.
type AllowlistEntry struct {
	CIDR        string `yaml:"cidr" json:"cidr"`
	Description string `yaml:"description" json:"description"`
}

// UnmarshalYAML accepts either the `{cidr, description}` mapping or a bare
// string (older configs).
func (e *AllowlistEntry) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		e.CIDR = strings.TrimSpace(n.Value)
		return nil
	}
	type plain AllowlistEntry
	var p plain
	if err := n.Decode(&p); err != nil {
		return err
	}
	p.CIDR = strings.TrimSpace(p.CIDR)
	*e = AllowlistEntry(p)
	return nil
}

// AllowlistCIDRs returns the non-empty allowlist IP/CIDR strings.
func (c ServerSecurityConfig) AllowlistCIDRs() []string {
	out := make([]string, 0, len(c.Allowlist))
	for _, e := range c.Allowlist {
		if e.CIDR != "" {
			out = append(out, e.CIDR)
		}
	}
	return out
}

var blocklistSourceIDPattern = regexp.MustCompile(`^[a-z0-9_]+$`)

// BlocklistSource is an operator-added blocklist source.
type BlocklistSource struct {
	ID      string `yaml:"id"`
	Type    string `yaml:"type"`
	URL     string `yaml:"url"`
	Enabled *bool  `yaml:"enabled"`
}

// ValidID reports whether this source has a safe unique filename identifier.
func (s BlocklistSource) ValidID() bool {
	return s.ID != "" && s.ID != "firehol_level1" && blocklistSourceIDPattern.MatchString(s.ID)
}

// IsEnabled reports whether the source is enabled; omitted enabled defaults true.
func (s BlocklistSource) IsEnabled() bool { return s.Enabled == nil || *s.Enabled }

// BlocklistsConfig holds operator-added blocklist sources. The built-in
// firehol_level1 source is managed by the application and is not configurable.
type BlocklistsConfig struct {
	Enabled      bool              `yaml:"enabled"`
	ExtraSources []BlocklistSource `yaml:"extra_sources"`
}

// CVEConfig holds the configurable CVE database download settings.
type CVEConfig struct {
	// Source is the download URL for the CVE feed.
	Source string `yaml:"source"`
	// FilterByCPE restricts the feed to CVEs matching CPE strings derived from
	// the project's dependency manifest. NVD's CPE dictionary does not map
	// cleanly onto Go module paths and no derivation is defined, so guessing
	// wrong would silently skip a real CVE. Defaults to false (full feed).
	FilterByCPE bool `yaml:"filter_by_cpe"`
	// APIKey is the optional NVD API key and is stored in secrets.yml.
	APIKey string `yaml:"api_key"`
}

// SecurityDataConfig contains external security dataset sources from data.*.
type SecurityDataConfig struct {
	CVE   CVEConfig   `yaml:"cve"`
	Trivy TrivyConfig `yaml:"trivy"`
}

// TrivyConfig holds the Aqua Trivy vulnerability database download settings.
// trivy-db is an OCI artifact rather than a plain HTTP-downloadable file, so
// Source is an OCI repository reference and the tag is the DB schema version.
type TrivyConfig struct {
	Enabled bool `yaml:"enabled"`
	// Source is the OCI reference of the Trivy database artifact.
	Source string `yaml:"source"`
}

// TLSConfig holds SSL/TLS and Let's Encrypt settings (PART 12/15).
type TLSConfig struct {
	Enabled bool `yaml:"enabled"`
	// Cert and Key are optional manual certificate override paths.
	// Leave empty for auto-detection (certbot dirs, app-managed, self-signed).
	Cert string `yaml:"cert"`
	Key  string `yaml:"key"`
	// MinVersion is the minimum negotiated TLS version: TLS1.2 or TLS1.3.
	MinVersion string `yaml:"min_version"`
	// LetsEncrypt holds ACME settings, nested under ssl.letsencrypt per spec.
	LetsEncrypt LetsEncryptConfig `yaml:"letsencrypt"`
	// Legacy credential fields remain available to callers that migrate old configs.
	DNSProvider             string `yaml:"-"`
	DNSCredentialsEncrypted string `yaml:"-"`
}

// LetsEncryptConfig holds ACME settings nested under server.ssl.letsencrypt (PART 12/15).
type LetsEncryptConfig struct {
	Enabled bool   `yaml:"enabled"`
	Email   string `yaml:"email"`
	// Challenge selects the ACME challenge type: http-01, tls-alpn-01, dns-01.
	Challenge string `yaml:"challenge"`
	// Staging uses the LE staging CA for testing.
	Staging bool `yaml:"staging"`
	// DNSProvider selects a lego DNS-01 provider.
	DNSProvider string `yaml:"dns_provider"`
	// DNSCredentials stores lego environment variable names and encrypted values.
	DNSCredentials map[string]string `yaml:"dns_credentials"`
}

// BrandingConfig holds site branding shown in the UI and metadata (PART 12/16).
// Tagline, Description, Features, and Links source the /server/about page content
// (PART 16 page-content sourcing); each has a real default drawn from IDEA.md so
// the About page is never blank or generic.
type BrandingConfig struct {
	Title       string                     `yaml:"title"`
	Tagline     any                        `yaml:"tagline"`
	Description any                        `yaml:"description"`
	Favicon     string                     `yaml:"favicon"`
	Logo        string                     `yaml:"logo"`
	Features    []string                   `yaml:"features"`
	Links       []BrandingLink             `yaml:"links"`
	Content     map[string]BrandingContent `yaml:"content"`
}

// BrandingContent is one sanitized, optional operator-authored page fragment.
type BrandingContent struct {
	Format string      `yaml:"format"`
	Body   interface{} `yaml:"body"`
}

// BrandingLink is a single labeled hyperlink shown on the /server/about page.
type BrandingLink struct {
	Label string `yaml:"label"`
	URL   string `yaml:"url"`
}

// defaultBrandingTagline, defaultBrandingDescription, defaultBrandingFeatures, and
// defaultBrandingLinks are the real /server/about defaults sourced from IDEA.md
// (PART 16). They are used both to seed a fresh config and as the runtime fallback
// when an operator leaves a branding field empty.
const (
	defaultBrandingTagline     = "Drop-in compatibility for pastebin.com, microbin, lenpaste, stikked, hastebin/haste-server, dpaste, 0x0.st, sprunge.us, ix.io, and termbin/fiche."
	defaultBrandingDescription = "Cairnbin is a public paste sharing service for code snippets, configuration files, logs, and other text. Create and share pastes without an account, or use compatible clients for pastebin.com, microbin, lenpaste, stikked, hastebin/haste-server, dpaste, 0x0.st, sprunge.us, ix.io, and termbin/fiche."
)

// defaultBrandingFeatures is the real feature list drawn from the IDEA.md in-scope
// items (PART 16 About page sourcing).
var defaultBrandingFeatures = []string{
	"Server-side syntax highlighting and safe media previews",
	"Configurable expiry, per-owner visibility defaults, and burn-after-read deletion",
	"Owner tokens for paste deletion and token management",
	"Native REST API, OpenAPI/Swagger, GraphQL, and MCP support",
	"Compatible with pastebin.com, microbin, lenpaste, stikked, hastebin/haste-server, dpaste, 0x0.st, sprunge.us, ix.io, and termbin/fiche clients",
	"Optional Tor and I2P access",
	"No accounts or paid tiers",
}

// defaultBrandingLinks is the real link list drawn from IDEA.md (PART 16).
var defaultBrandingLinks = []BrandingLink{
	{Label: "Source", URL: "https://github.com/apimgr/cairnbin"},
	{Label: "apimgr", URL: "https://github.com/apimgr"},
}

// EffectiveTitle returns the configured branding title or the default project name.
func (b BrandingConfig) EffectiveTitle() string {
	if v := strings.TrimSpace(b.Title); v != "" {
		return v
	}
	return "Cairnbin"
}

// EffectiveTagline returns the configured tagline or the IDEA.md default.
func (b BrandingConfig) EffectiveTagline() string {
	return b.EffectiveTaglineForLanguage("en", "en")
}

// EffectiveTaglineForLanguage resolves the configured localized tagline.
func (b BrandingConfig) EffectiveTaglineForLanguage(lang, defaultLang string) string {
	return resolveBrandingText(b.Tagline, lang, defaultLang, defaultBrandingTagline)
}

// EffectiveDescription returns the configured description or the IDEA.md default.
func (b BrandingConfig) EffectiveDescription() string {
	return b.EffectiveDescriptionForLanguage("en", "en")
}

// EffectiveDescriptionForLanguage resolves the configured localized description.
func (b BrandingConfig) EffectiveDescriptionForLanguage(lang, defaultLang string) string {
	return resolveBrandingText(b.Description, lang, defaultLang, defaultBrandingDescription)
}

func resolveBrandingText(value any, lang, defaultLang, fallback string) string {
	if text, ok := value.(string); ok {
		if text = strings.TrimSpace(text); text != "" {
			return text
		}
		return fallback
	}
	entries := brandingTextMap(value)
	find := func(want string) string {
		for key, text := range entries {
			if strings.EqualFold(strings.TrimSpace(key), strings.TrimSpace(want)) {
				if text = strings.TrimSpace(text); text != "" {
					return text
				}
			}
		}
		return ""
	}
	for _, candidate := range []string{lang, defaultLang, "en"} {
		if text := find(candidate); text != "" {
			return text
		}
	}
	keys := make([]string, 0, len(entries))
	for key := range entries {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		if text := strings.TrimSpace(entries[key]); text != "" {
			return text
		}
	}
	return fallback
}

func brandingTextMap(value any) map[string]string {
	result := map[string]string{}
	switch entries := value.(type) {
	case map[string]string:
		for key, text := range entries {
			result[key] = text
		}
	case map[string]any:
		for key, item := range entries {
			if text, ok := item.(string); ok {
				result[key] = text
			}
		}
	case map[any]any:
		for key, item := range entries {
			name, nameOK := key.(string)
			text, textOK := item.(string)
			if nameOK && textOK {
				result[name] = text
			}
		}
	}
	return result
}

// EffectiveFeatures returns the configured feature list or the IDEA.md default.
func (b BrandingConfig) EffectiveFeatures() []string {
	if len(b.Features) > 0 {
		return b.Features
	}
	return defaultBrandingFeatures
}

// EffectiveLinks returns the configured link list or the IDEA.md default.
func (b BrandingConfig) EffectiveLinks() []BrandingLink {
	if len(b.Links) > 0 {
		return b.Links
	}
	return defaultBrandingLinks
}

// SEOConfig holds search-engine metadata (PART 12/16).
type SEOConfig struct {
	Keywords       []string              `yaml:"keywords"`
	Author         string                `yaml:"author"`
	OGImage        string                `yaml:"og_image"`
	TwitterHandle  string                `yaml:"twitter_handle"`
	TitleSeparator string                `yaml:"title_separator"`
	MetaTags       map[string]string     `yaml:"meta_tags"`
	Canonical      string                `yaml:"canonical"`
	NoIndex        bool                  `yaml:"noindex"`
	OpenGraph      SEOOpenGraphConfig    `yaml:"opengraph"`
	Twitter        SEOTwitterConfig      `yaml:"twitter"`
	Verification   SEOVerificationConfig `yaml:"verification"`
	Sitemap        SitemapConfig         `yaml:"sitemap"`
	Feed           FeedConfig            `yaml:"feed"`
}

type SEOOpenGraphConfig struct {
	Enabled  bool   `yaml:"enabled"`
	Type     string `yaml:"type"`
	SiteName string `yaml:"site_name"`
}

type SEOTwitterConfig struct {
	Enabled bool   `yaml:"enabled"`
	Card    string `yaml:"card"`
	Creator string `yaml:"creator"`
}

// SitemapConfig controls /sitemap.xml generation (PART 16 "Sitemap Configuration").
type SitemapConfig struct {
	// MaxURLs caps the URLs per sitemap file (protocol limit 50000).
	MaxURLs int `yaml:"max_urls"`
	// IncludeImages adds the branding OG image to the homepage entry.
	IncludeImages bool `yaml:"include_images"`
}

// FeedConfig controls the generated RSS feed.
type FeedConfig struct {
	MaxItems int    `yaml:"max_items"`
	Title    string `yaml:"title"`
}

func validateFeedConfig(c *FeedConfig) {
	if c.MaxItems < 1 || c.MaxItems > 200 {
		log.Printf("[config] WARNING: invalid seo.feed.max_items %d, using default 50", c.MaxItems)
		c.MaxItems = 50
	}
}

// validateSitemapConfig warns and substitutes the default for an out-of-range
// max_urls; startup never fails on it.
func validateSitemapConfig(c *SitemapConfig) {
	if c.MaxURLs <= 0 || c.MaxURLs > 50000 {
		log.Printf("[config] WARNING: invalid seo.sitemap.max_urls %d, using default 50000", c.MaxURLs)
		c.MaxURLs = 50000
	}
}

var seoMetaNamePattern = regexp.MustCompile(`^[a-z0-9:_.-]+$`)

func validateSEOConfig(c *SEOConfig, defaults SEOConfig) {
	if len([]rune(c.TitleSeparator)) > 8 {
		log.Printf("[config] WARNING: invalid seo.title_separator; using default")
		c.TitleSeparator = defaults.TitleSeparator
	}
	if c.TitleSeparator == "" {
		c.TitleSeparator = defaults.TitleSeparator
	}
	if len(c.MetaTags) > 20 {
		log.Printf("[config] WARNING: invalid seo.meta_tags with more than 20 entries; using default")
		c.MetaTags = defaults.MetaTags
	}
	for name := range c.MetaTags {
		if !seoMetaNamePattern.MatchString(name) || slices.Contains([]string{"description", "keywords", "author", "robots", "viewport"}, name) {
			log.Printf("[config] WARNING: invalid seo.meta_tags.%s; ignoring entry", name)
			delete(c.MetaTags, name)
		}
	}
	if c.OpenGraph.Type == "" {
		c.OpenGraph.Type = defaults.OpenGraph.Type
	}
	if c.Twitter.Card != "summary" && c.Twitter.Card != "summary_large_image" {
		log.Printf("[config] WARNING: invalid seo.twitter.card %q; using default", c.Twitter.Card)
		c.Twitter.Card = defaults.Twitter.Card
	}
	if c.Canonical != "" {
		u, err := url.Parse(c.Canonical)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			log.Printf("[config] WARNING: invalid seo.canonical; using request origin")
			c.Canonical = ""
		}
	}
}

// SEOVerificationConfig holds search-engine and social-platform site-verification
// codes rendered as <meta> tags on the homepage (PART 16 "Site Verification").
// Each provider field is optional; a tag is rendered only when its value is
// non-empty and passes the provider's format/length validation.
type SEOVerificationConfig struct {
	Google    string                     `yaml:"google"`
	Bing      string                     `yaml:"bing"`
	Yandex    string                     `yaml:"yandex"`
	Baidu     string                     `yaml:"baidu"`
	Pinterest string                     `yaml:"pinterest"`
	Facebook  string                     `yaml:"facebook"`
	Custom    []SEOCustomVerificationTag `yaml:"custom"`
}

// SEOCustomVerificationTag is an operator-supplied <meta> verification tag not
// covered by a named provider. Exactly one of Name/Property must be set; both
// map directly to the corresponding HTML attribute on the rendered <meta> tag.
type SEOCustomVerificationTag struct {
	Name     string `yaml:"name,omitempty"`
	Property string `yaml:"property,omitempty"`
	Content  string `yaml:"content"`
}

// RestoreConfig is the `server.restore` block (PART 21): hard limits applied
// to every restore/import archive so a crafted backup cannot exhaust disk or
// memory (zip-bomb, file-count and oversized-file protection).
type RestoreConfig struct {
	// MaxArchiveSize is the largest archive accepted (default "1G").
	MaxArchiveSize string `yaml:"max_archive_size"`
	// MaxExpandedSize is the largest total expanded size (default "4G").
	MaxExpandedSize string `yaml:"max_expanded_size"`
	// MaxFiles is the largest number of files in an archive (default 10000).
	MaxFiles int `yaml:"max_files"`
	// MaxFileSize is the largest single extracted file (default "512M").
	MaxFileSize string `yaml:"max_file_size"`
	// MaxRatio is the largest expanded-to-compressed ratio (default 100).
	MaxRatio int `yaml:"max_ratio"`
}

// BackupConfig holds backup, encryption, compliance, and retention settings (PART 21).
type BackupConfig struct {
	Encryption         BackupEncryptionConfig `yaml:"encryption"`
	EncryptionPassword string                 `yaml:"encryption_password"`
	Compliance         BackupComplianceConfig `yaml:"compliance"`
	Retention          BackupRetentionConfig  `yaml:"retention"`
}

// BackupEncryptionConfig controls AES-256-GCM + Argon2id backup encryption (PART 21).
type BackupEncryptionConfig struct {
	// Enabled records whether backup encryption is enabled in the configuration.
	Enabled bool `yaml:"enabled"`
}

// BackupComplianceConfig enables compliance metadata in backup manifests (PART 21).
type BackupComplianceConfig struct {
	// Enabled includes compliance metadata (retention policy, legal hold) in manifests.
	Enabled bool `yaml:"enabled"`
}

// BackupRetentionConfig controls how many backup archives are kept (PART 21).
type BackupRetentionConfig struct {
	// MaxBackups is the total maximum number of backup files to retain.
	MaxBackups  int `yaml:"max_backups"`
	KeepWeekly  int `yaml:"keep_weekly"`
	KeepMonthly int `yaml:"keep_monthly"`
	KeepYearly  int `yaml:"keep_yearly"`
	// MaxTotalSize is a hard size cap on retained backups: a percent of the
	// backup volume ("10%") or an absolute size ("50G", "500MB"); falsey
	// values ("0", "off", ...) disable the cap. Overrides the count limits.
	MaxTotalSize string `yaml:"max_total_size"`
}

// UpdateConfig controls self-update channel and scheduled check behaviour (PART 22).
type UpdateConfig struct {
	// Branch selects the release channel: "stable" (default), "beta", or "devel".
	Branch string `yaml:"branch"`
	// AutoInstall causes the daily update_check task to install eligible updates
	// automatically. Default false — the task notifies only.
	AutoInstall bool `yaml:"auto_install"`
	// DeferDays delays eligibility of a release: a release is only considered once
	// it has been public for this many days (0 = adopt immediately).
	DeferDays int `yaml:"defer_days"`
	// CLIMinVersion is the minimum CLI version the server accepts; returned
	// verbatim as cli_min_version by /api/autodiscover. Empty = no minimum.
	CLIMinVersion string `yaml:"cli_min_version"`
}

// SchedulerConfig configures the built-in task scheduler (PART 12/18).
// Tasks maps a task name to its per-task settings; absent entries use code defaults.
type SchedulerConfig struct {
	// Timezone for cron expressions (default: America/New_York, override with TZ).
	Timezone string `yaml:"timezone"`
	// CatchUpWindow re-runs missed tasks on startup if due within this duration
	// (default: 1h). Accepts Go duration strings ("1h", "30m").
	CatchUpWindow string                   `yaml:"catch_up_window"`
	Tasks         map[string]SchedulerTask `yaml:"tasks"`
}

// SchedulerTask holds the settings for a single scheduled task (PART 12/18).
type SchedulerTask struct {
	Enabled     *bool  `yaml:"enabled"`
	Schedule    string `yaml:"schedule"`
	RetryOnFail *bool  `yaml:"retry_on_fail"`
	RetryDelay  string `yaml:"retry_delay"`
	Timeout     string `yaml:"timeout"`
}

// HSTSConfig controls Strict-Transport-Security emission.
type HSTSConfig struct {
	Enabled bool `yaml:"enabled"`
	// MaxAgeSeconds is the HSTS max-age (default 63072000, 2 years).
	MaxAgeSeconds int64 `yaml:"max_age_seconds"`
	// IncludeSubdomains sets the includeSubDomains directive (default true).
	IncludeSubdomains bool `yaml:"include_subdomains"`
	// Preload sets the preload directive (default true).
	Preload bool `yaml:"preload"`
}

// CSPConfig controls Content-Security-Policy emission.
type CSPConfig struct {
	Enabled bool `yaml:"enabled"`
	// Mode is "enforce" or "report-only".
	Mode              string `yaml:"mode"`
	ScriptSrcExtra    string `yaml:"script_src_extra"`
	StyleSrcExtra     string `yaml:"style_src_extra"`
	ImgSrcExtra       string `yaml:"img_src_extra"`
	FontSrcExtra      string `yaml:"font_src_extra"`
	ConnectSrcExtra   string `yaml:"connect_src_extra"`
	FrameSrcExtra     string `yaml:"frame_src_extra"`
	FormActionExtra   string `yaml:"form_action_extra"`
	ScriptSrcOverride string `yaml:"script_src_override"`
	// Override-style fields REPLACE the directive instead of appending.
	StyleSrcOverride   string `yaml:"style_src_override"`
	ImgSrcOverride     string `yaml:"img_src_override"`
	FontSrcOverride    string `yaml:"font_src_override"`
	ConnectSrcOverride string `yaml:"connect_src_override"`
	FrameSrcOverride   string `yaml:"frame_src_override"`
	FormActionOverride string `yaml:"form_action_override"`
	// ReportsEnabled adds report-to/report-uri to the policy (default true).
	ReportsEnabled bool `yaml:"reports_enabled"`
	// ReportsSampleRate is the fraction (0.0 to 1.0) of received CSP violation
	// reports that are logged, to control volume on busy sites (default 1.0).
	ReportsSampleRate float64 `yaml:"reports_sample_rate"`
	// frame-ancestors value for the embeddable /emb/{id} endpoint only.
	// Default "*" (any site may iframe embeds); operator can restrict to
	// specific origins, e.g. "'self' https://example.com". Empty = "*".
	EmbedFrameAncestors string `yaml:"embed_frame_ancestors"`
}

// DefaultConfig returns a config with sensible defaults.
// Server.Port is intentionally empty so that Load + ResolvePort can apply
// the "random 64xxx on first run" rule described in PART 5.
func DefaultConfig() *Config {
	return &Config{
		Data: SecurityDataConfig{
			CVE:   CVEConfig{Source: "https://services.nvd.nist.gov/rest/json/cves/2.0"},
			Trivy: TrivyConfig{Enabled: false, Source: "ghcr.io/aquasecurity/trivy-db:2"},
		},
		Server: ServerConfig{
			Debug: DebugConfig{
				Pprof:                true,
				LogQueries:           true,
				LogCache:             true,
				MaxBodyLogSize:       "10KB",
				BlockProfileRate:     1,
				MutexProfileFraction: 1,
				RuntimeEndpoints:     true,
			},
			Security: ServerSecurityConfig{
				// auto-generated on first run
				EncryptionKey:        "",
				EncryptionKeyVersion: "v1",
				Blocklists: BlocklistsConfig{
					Enabled:      true,
					ExtraSources: []BlocklistSource{},
				},
				Reports: SecurityReportsConfig{RetentionDays: 365},
			},
			Port:       "",
			Address:    "[::]",
			FQDN:       "",
			Mode:       "production",
			Lang:       "en",
			APIVersion: "v1",
			Tokens:     OwnerTokensConfig{MaxLinked: 25, CookieMaxAge: "1y"},
			CLI:        CLIDistConfig{BinaryDownload: CLIBinaryDownloadConfig{Dir: "{data_dir}/cli"}},
			Branding: BrandingConfig{
				Title:       "Cairnbin",
				Tagline:     defaultBrandingTagline,
				Description: defaultBrandingDescription,
				Features:    defaultBrandingFeatures,
				Links:       defaultBrandingLinks,
			},
			CSRF: CSRFConfig{
				Enabled:     true,
				TokenLength: 32,
				CookieName:  "csrf_token",
				HeaderName:  "X-CSRF-Token",
				Secure:      "auto",
				ExemptPaths: []string{},
			},
			SEO: SEOConfig{
				Keywords:       []string{},
				TitleSeparator: " - ",
				MetaTags:       map[string]string{},
				OpenGraph:      SEOOpenGraphConfig{Enabled: true, Type: "website"},
				Twitter:        SEOTwitterConfig{Enabled: true, Card: "summary_large_image"},
				Sitemap:        SitemapConfig{MaxURLs: 50000},
				Feed:           FeedConfig{MaxItems: 50, Title: "Cairnbin"},
			},
			PIDFile:   true,
			Daemonize: false,
			TLS: TLSConfig{
				MinVersion: "TLS1.2",
				LetsEncrypt: LetsEncryptConfig{
					Challenge:      "http-01",
					DNSCredentials: map[string]string{},
				},
			},
			Scheduler: SchedulerConfig{
				Tasks: map[string]SchedulerTask{
					"cookie_key_rotation": {Schedule: "20 3 * * *"},
				},
			},
			Metrics: MetricsConfig{
				Enabled:        true,
				IncludeSystem:  true,
				IncludeRuntime: true,
				// Empty service tokens are generated into secrets.yml at startup.
				Loki: MetricsLokiConfig{
					Enabled: false, BatchSize: 1000, FlushInterval: "1s", QueueCapacity: 10000,
				},
				// Prometheus scrapers default to /metrics, so the root alias is
				// on by default.
				Root:            MetricsRootConfig{Enabled: true},
				DurationBuckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
				SizeBuckets:     []float64{100, 1000, 10000, 100000, 1000000, 10000000},
			},
			Cors: CORSConfig{
				AllowedOrigins:   []string{"*"},
				AllowCredentials: true,
				MaxAge:           86400,
			},
			Healthz: HealthzConfig{},
			RateLimit: RateLimitConfig{
				Read:         RateLimitEndpoint{Requests: 120, Window: 60},
				Write:        RateLimitEndpoint{Requests: 10, Window: 60},
				Health:       RateLimitEndpoint{Requests: 120, Window: 60},
				Strict:       RateLimitEndpoint{Requests: 10, Window: 900},
				AuthFailures: AuthFailureRateLimit{Requests: 5, Window: 900, PrefixRequests: 20, GlobalRequests: 1000},
				GlobalBurst:  240,
			},
			Compression: CompressionConfig{
				Enabled: true,
				Level:   5,
				Types:   []string{"text/html", "text/css", "text/javascript", "application/json", "application/xml", "text/plain"},
			},
			Restore: RestoreConfig{
				MaxArchiveSize:  "1G",
				MaxExpandedSize: "4G",
				MaxFiles:        10000,
				MaxFileSize:     "512M",
				MaxRatio:        100,
			},
			Compliance: ComplianceConfig{},
			GeoIP: GeoIPConfig{
				DenyCountries:       []string{},
				AllowCountries:      []string{},
				UnknownBehavior:     "allow",
				TorBehavior:         "allow",
				ContentRestrictions: map[string][]string{},
				// Operator-authored only; never bundled or auto-applied.
				Presets: map[string][]string{},
			},
			Tor: TorConfig{
				Enabled:                   true,
				Binary:                    "",
				UseNetwork:                false,
				MaxCircuits:               32,
				CircuitTimeout:            60,
				BootstrapTimeout:          180,
				SafeLogging:               true,
				MaxStreamsPerCircuit:      100,
				CloseCircuitOnStreamLimit: true,
				BandwidthRate:             "1 MB",
				BandwidthBurst:            "2 MB",
				MaxMonthlyBandwidth:       "100 GB",
				NumIntroPoints:            3,
				VirtualPort:               80,
			},
			I2P: I2PConfig{
				Enabled:          paths.IsContainer(),
				Binary:           "",
				SAMAddress:       "",
				VirtualPort:      80,
				InboundLength:    3,
				OutboundLength:   3,
				InboundQuantity:  5,
				OutboundQuantity: 5,
				SignatureType:    7,
				BootstrapTimeout: "5m",
			},
			Logging: LoggingConfig{
				Level:        "warn",
				IncludeDebug: false,
				Defaults:     LogDefaultsConfig{Rotate: "weekly,50MB", Keep: "none"},
				Syslog: RemoteSyslogConfig{
					Transport: "udp",
					AppName:   "cairnbin",
					Facility:  "user",
					TLS:       RemoteSyslogTLSConfig{VerifyPeer: boolPointer(true)},
				},
				Access: AccessLogConfig{
					Filename:        "access.log",
					Format:          "apache",
					Custom:          "",
					Rotate:          "monthly",
					Keep:            "none",
					LogHealthChecks: false,
				},
				Server: LogFileConfig{
					Filename: "server.log",
					Format:   "text",
					Rotate:   "weekly,50MB",
					Keep:     "none",
				},
				Error: LogFileConfig{
					Filename: "error.log",
					Format:   "text",
					Rotate:   "weekly,50MB",
					Keep:     "none",
				},
				App: LogFileConfig{
					Filename: "app.log",
					Format:   "logfmt",
					Rotate:   "weekly,50MB",
					Keep:     "none",
				},
				Auth: LogFileConfig{
					Filename: "auth.log",
					Format:   "syslog",
					Rotate:   "weekly,50MB",
					Keep:     "none",
				},
				Security: LogFileConfig{
					Filename: "security.log",
					Format:   "fail2ban",
					Custom:   "",
					Rotate:   "weekly,50MB",
					Keep:     "none",
				},
				Debug: DebugLogConfig{
					Enabled:  false,
					Filename: "debug.log",
					Format:   "text",
					Custom:   "",
					Rotate:   "weekly,50MB",
					Keep:     "none",
				},
				Audit: AuditConfig{
					Enabled:          true,
					Filename:         "audit.log",
					Format:           "json",
					Rotate:           "daily",
					Keep:             "none",
					Compress:         false,
					IncludeUserAgent: true,
					MaskEmails:       true,
					TokenUsage:       false,
					Events: AuditEventCategories{
						Configuration: true,
						Security:      true,
						Backup:        true,
						Server:        true,
					},
				},
			},
			Notifications: NotificationsConfig{
				WebUI: ToastConfig{Position: "top-right", Duration: 3, WarningDuration: 5},
				DiskLow: DiskLowConfig{
					Enabled:          true,
					ThresholdPercent: 85,
					CheckInterval:    "5m",
					Repeat:           "24h",
				},
				DatabaseError: DatabaseErrorConfig{
					Enabled:       true,
					Failures:      3,
					CheckInterval: "1m",
					Repeat:        "24h",
				},
				Email: EmailConfig{
					Enabled: false,
					SMTP: SMTPConfig{
						Host: "",
						Port: 587,
						TLS:  "auto",
					},
					// Per-event defaults from AI.md:26591-26597: high-signal events on, low-noise off.
					Events: EmailEventsConfig{
						Startup:          false,
						Shutdown:         false,
						BackupComplete:   false,
						BackupFailed:     true,
						SSLExpiring:      true,
						SSLRenewed:       false,
						SSLRenewalFailed: true,
						SecurityAlert:    true,
						SchedulerError:   true,
						UpdateAvailable:  false,
						UpdateInstalled:  true,
						UpdateFailed:     true,
						UpdateStaged:     true,
					},
				},
			},
			I18n: I18nConfig{
				Enabled:            true,
				DefaultLanguage:    "en",
				AvailableLanguages: i18n.SupportedCodes(),
				FallbackLanguage:   "en",
				CookieName:         "lang",
				CookieMaxAge:       "365d",
			},
			Update: UpdateConfig{
				Branch:      "stable",
				AutoInstall: false,
				DeferDays:   0,
			},
			Backup: BackupConfig{
				Encryption: BackupEncryptionConfig{Enabled: false},
				Compliance: BackupComplianceConfig{Enabled: false},
				Retention: BackupRetentionConfig{
					MaxBackups:   1,
					KeepWeekly:   0,
					KeepMonthly:  0,
					KeepYearly:   0,
					MaxTotalSize: "10%",
				},
			},
			Cache: CacheConfig{
				Type:     "memory",
				Host:     "localhost",
				Port:     6379,
				PoolSize: 10,
				MinIdle:  2,
				Timeout:  "5s",
				Prefix:   "cairnbin:",
				TTL:      "1h",
			},
			Database: DatabaseConfig{
				Type: "sqlite",
				Pool: DatabasePoolConfig{
					MaxOpen: 25, MaxIdle: 5, MaxLifetime: 5 * time.Minute, MaxIdleTime: time.Minute,
				},
				Cache: DatabaseCacheConfig{SyncInterval: "30s", MaxAge: "1h"},
			},
			Limits: LimitsConfig{
				// 10 MiB
				MaxBodySize:  10 << 20,
				ReadTimeout:  "30s",
				WriteTimeout: "30s",
				IdleTimeout:  "120s",
			},
			TrustedProxies: TrustedProxiesConfig{
				Additional: []string{},
				IPHeader:   "auto",
			},
			URLDetection: URLDetectionConfig{
				Learning:     true,
				MinSamples:   3,
				SampleWindow: 5 * time.Minute,
				LogChanges:   true,
				LiveReload:   true,
			},
			Termbin: TermbinConfig{
				Enabled: true,
				Port:    9999,
				MaxSize: 32768,
				Timeout: "5s",
			},
			Maintenance: MaintenanceConfig{
				SelfHealing: MaintenanceSelfHealingConfig{
					Enabled:       true,
					RetryInterval: "30s",
					MaxAttempts:   0,
				},
				Cleanup: MaintenanceCleanupConfig{
					DiskThreshold:    90,
					LogRetentionDays: 7,
					BackupKeepCount:  5,
				},
				Notify: MaintenanceNotifyConfig{
					OnEnter: true,
					OnExit:  true,
				},
			},
			Contact: ContactConfig{
				Admin:    ContactRole{Webhooks: map[string]string{}},
				Security: ContactRole{Email: "security@{fqdn}", Webhooks: map[string]string{}},
				Abuse:    ContactRole{Email: "", Webhooks: map[string]string{}},
				General:  ContactRole{Email: "", Webhooks: map[string]string{}},
				DPO:      ContactRole{Email: "", Webhooks: map[string]string{}},
			},
			Pages: PagesConfig{
				Help: PageContentConfig{
					Content: "",
					MCP: "## cairnbin tools\n\n" +
						"- `getApiV1Pastes`: list public pastes; `page` defaults to 1 and `limit` defaults to 20 (maximum 250).\n" +
						"- `postApiV1Pastes`: create a paste; provide `content`, and optionally `title`, `language`, `visibility` (`public` or `unlisted`), `expires_in`, and `burn_after`. " +
						"An anonymous creation returns an `owner_token`; save it to manage that paste later.\n" +
						"- `getApiV1PastesId`: retrieve a paste by ID as JSON; link pastes include their target URL, so use the raw tool to read the target as text.\n" +
						"- `getApiV1PastesIdRaw`: retrieve the raw paste content or link target as text.\n" +
						"- `deleteApiV1PastesId`: delete a paste with its owner token in the Bearer header; use a linked token from `/server/preferences/tokens` " +
						"for an assistant that needs access to existing pastes.\n" +
						"- `getApiV1ServerHealthz` and `getApiV1ServerVersion`: check service health and version.\n\n" +
						"Example prompts:\n\n- Create a paste containing this code and return its link.\n" +
						"- Find recent public pastes and summarize their titles.\n" +
						"- Check whether cairnbin is healthy and report its version.\n\n" +
						"Paste operations follow the REST API's visibility, expiry, ownership, and rate limits. " +
						"cairnbin exposes no additional MCP resources or prompts.",
				},
				Contact: ContactPageConfig{
					Enabled: true,
					Captcha: "simple",
					Antispam: ContactAntispamConfig{
						Honeypot: true, MinFillSeconds: 3, MaxAgeSeconds: 43200,
						PerIP: 5, PerEmail: 3, Global: 60, Window: "1h", MaxLinks: 10,
						RejectMarkup: true, Strikes: 3, BanHours: 24, DuplicateWindowHours: 24,
						ReviewMinSeconds: 2, ReviewMaxSeconds: 900,
					},
					SuccessMessage: "Thank you for your message. We'll respond soon.",
				},
			},
			Privacy: PrivacyConfig{
				Data: DataPolicy{
					Sold:           false,
					StoredOnServer: true,
					Sharing: []SharingCondition{
						{
							Condition: "analytics",
							When:      "Tracking configured (tracking.type set) AND user consents",
							Data:      "Anonymized: page views, browser type, country",
						},
						{
							Condition: "email",
							When:      "SMTP configured for sending emails",
							Data:      "Email address, message content",
						},
						{
							Condition: "user_initiated",
							When:      "User creates a public paste or shares the URL of a public or unlisted paste",
							Data:      "The paste content and URL are accessible according to the selected visibility; public pastes may be listed, while unlisted pastes are accessible by URL",
						},
					},
				},
				Retention: RetentionPolicy{
					Period:            "Pastes remain available until their configured expiry, burn-after-read limit, or deletion. Native pastes can be deleted with their owner token; compatibility pastes use their protocol-specific delete token. Server logs and backups follow the operator's configured retention.",
					ExportAvailable:   true,
					DeletionAvailable: true,
				},
				Consent: ConsentConfig{
					ShowUntilAcknowledged: true,
					Message:               "In accordance with the EU GDPR law this message is being displayed. We use cookies for essential site functionality and, with your consent, for preferences and analytics. Your data is stored on our servers and is never sold.",
					MessageIfSold:         "In accordance with the EU GDPR law this message is being displayed. We use cookies for essential site functionality and, with your consent, for preferences and analytics. Your data may be shared with or sold to third parties as described in our Privacy Policy.",
					Policy: ConsentPolicyLink{
						Text:    "Privacy Policy",
						URL:     "/server/privacy",
						Version: "1",
					},
					Buttons: ConsentButtons{
						Decline: "Decline",
						Accept:  "I Agree",
					},
					Position:        "bottom",
					ShowPreferences: true,
					PreferencesText: "Manage Preferences",
				},
				Cookies: CookieCategories{PreferencesEnabled: true, AnalyticsEnabled: true},
				ThirdParty: ThirdPartyConfig{
					Services: []ThirdPartyService{},
				},
				Content: PrivacyContent{
					DataCollection:  "**Information handled to provide the service:**\n\n- Paste content and the optional title, language, expiry, visibility, and burn-after-read settings you submit\n- The owner's default paste visibility, stored with the anonymous owner identity and used for future native pastes\n- IP address and request details used for rate limiting, abuse prevention, and security logs\n- Owner tokens, stored as a SHA-256 hash with an encrypted recoverable copy; compatibility protocols may use their own delete tokens\n- Theme, language, and consent preferences stored in browser cookies\n- If an operator enables analytics and a visitor consents, the configured provider receives the analytics data described in the Cookies section\n\nGeoIP country information is derived from the IP address using a downloaded database; the visitor's IP is not sent to a GeoIP lookup service.",
					DataUsage:       "**Information is used to:**\n\n- Create, display, retrieve, and delete pastes according to their settings and the applicable owner or compatibility delete token\n- Apply expiry and burn-after-read deletion\n- Apply the saved owner visibility to future native paste creation and update it after successful creates\n- Operate the service, enforce rate limits, prevent abuse, and investigate security events\n- Store visitor preferences and record consent choices\n- Provide analytics only when an operator has configured a provider and the visitor has consented\n- Deliver contact-form messages to the configured recipient when email delivery is enabled\n\nCairnbin has no user accounts, paid tiers, or targeted advertising.",
					DataUsageIfSold: "**Information is used to:**\n\n- Create, display, retrieve, and delete pastes according to their settings and the applicable owner or compatibility delete token\n- Apply expiry and burn-after-read deletion\n- Apply the saved owner visibility to future native paste creation and update it after successful creates\n- Operate the service, enforce rate limits, prevent abuse, and investigate security events\n- Store visitor preferences and record consent choices\n- Provide analytics only when an operator has configured a provider and the visitor has consented\n- Deliver contact-form messages to the configured recipient when email delivery is enabled\n\nThe operator has configured this instance to sell or share data. The categories and conditions are listed in the data-sharing section below; use the opt-out control on this page to record a device-level opt-out.",
					DataSecurity:    "**How information is protected:**\n\n- Owner and compatibility delete tokens are stored as hashes; owner tokens also have an encrypted recoverable copy\n- Paste and token data are stored in the database configured by the operator (local SQLite by default, or remote libSQL/Turso when configured)\n- Public-site connections use HTTPS/TLS; Tor and I2P addresses use their overlay network transport\n- Operator actions are subject to access controls and audit logging\n- Backups can be encrypted by the operator\n",
				},
			},
		},
		Paste: PasteConfig{
			// 10 MiB
			MaxSize:         "10mb",
			MaxSizeBytes:    10 << 20,
			DefaultExpiry:   "never",
			DefaultLanguage: "text",
			MaxBurnAfter:    9999,
			AllowUnlisted:   true,
		},
		Web: WebConfig{
			SiteTitle: "Cairnbin",
			Theme:     "dark",
			UI:        WebUIConfig{Theme: "dark"},
			Robots: RobotsConfig{
				Allow:  []string{"/", "/api"},
				Deny:   []string{},
				AIBots: AIBotsConfig{Default: "allow", Bots: map[string]string{}},
			},
			LLMs:    LLMsConfig{Enabled: true, IncludeEndpoints: true, CustomSections: []string{}},
			Reports: ReportsConfig{RateLimitPerMinute: 60, RateLimitPerIPBurst: 10},
			HSTS: HSTSConfig{
				Enabled: true,
				// 2 years (preload-list eligible)
				MaxAgeSeconds:     63072000,
				IncludeSubdomains: true,
				Preload:           true,
			},
			CSP: CSPConfig{
				Enabled:             true,
				Mode:                "enforce",
				ReportsEnabled:      true,
				ReportsSampleRate:   1.0,
				EmbedFrameAncestors: "*",
			},
			Headers: HeadersConfig{
				SecFetchValidation:      true,
				COOP:                    "unsafe-none",
				COEP:                    "unsafe-none",
				CORP:                    "cross-origin",
				OriginAgentCluster:      true,
				CrossDomainPolicies:     "none",
				HonorSecGPC:             true,
				ServerTimingInDebugOnly: true,
				ClearSiteData: ClearSiteDataConfig{
					OnTokenRevocation:   true,
					OnConsentWithdrawal: true,
				},
				NEL: NELConfig{
					Enabled: true,
					// 30 days
					MaxAgeSeconds:     2592000,
					IncludeSubdomains: true,
					SampleRate:        1.0,
				},
			},
			Announcements: AnnouncementsConfig{
				Enabled:  true,
				Messages: []AnnouncementMessage{},
			},
		},
	}
}

// CLIParseError marks a command-line usage error for the thin process entry point.
type CLIParseError struct{ Err error }

func (e *CLIParseError) Error() string { return e.Err.Error() }
func (e *CLIParseError) Unwrap() error { return e.Err }
func (e *CLIParseError) ExitCode() int { return 2 }

// CLIOptions contains parsed server command-line settings consumed by app.Run.
type CLIOptions struct {
	Port, Address, Mode, Config, Data, Log, Cache, Backup, PID, BaseURL string
	Color, Lang, Shell, Service, Maintenance, Update                    string
	ShowVersion, ShowStatus, ShowHelp                                   bool
	Daemon, Debug, DebugSet, Yes                                        bool
	ColorSet                                                            bool
	IncludeSSL, IncludeData                                             bool
	ShellArg, MaintenanceArg                                            string
	MaintenanceArgs, Positional                                         []string
}

// Load parses server CLI arguments into a runtime configuration value. File-backed
// settings are loaded by LoadFile; application-specific command execution remains
// in src/app.
func Load(args []string) (*ServerConfig, error) {
	args = append([]string(nil), args...)
	var yesFlag bool
	filteredArgs := args[:0]
	for _, arg := range args {
		if arg == "--yes" {
			yesFlag = true
			continue
		}
		filteredArgs = append(filteredArgs, arg)
	}
	args = filteredArgs
	for i, arg := range args {
		switch arg {
		case "-h":
			args[i] = "--help"
		case "-v":
			args[i] = "--version"
		}
	}
	if len(args) > 0 && args[len(args)-1] == "--update" {
		args = append(args, "yes")
	}
	var o CLIOptions
	o.Yes = yesFlag
	fs := flag.NewFlagSet(filepath.Base(os.Args[0]), flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&o.ShowHelp, "help", false, "Show help")
	fs.BoolVar(&o.ShowHelp, "h", false, "Show help")
	fs.BoolVar(&o.ShowVersion, "version", false, "Show version")
	fs.BoolVar(&o.ShowVersion, "v", false, "Show version")
	fs.BoolVar(&o.ShowStatus, "status", false, "Show server status and health")
	fs.BoolVar(&o.Daemon, "daemon", false, "Run as daemon (detach from terminal)")
	fs.BoolVar(&o.Debug, "debug", false, "Enable debug mode")
	fs.StringVar(&o.Port, "port", "", "Listen port")
	fs.StringVar(&o.Address, "address", "", "Listen address")
	fs.StringVar(&o.Mode, "mode", "", "Application mode")
	fs.StringVar(&o.Config, "config", "", "Config directory")
	fs.StringVar(&o.Data, "data", "", "Data directory")
	fs.StringVar(&o.Log, "log", "", "Log directory")
	fs.StringVar(&o.Cache, "cache", "", "Cache directory")
	fs.StringVar(&o.Backup, "backup", "", "Backup directory")
	fs.StringVar(&o.PID, "pid", "", "PID file path")
	fs.StringVar(&o.BaseURL, "baseurl", "", "URL path prefix")
	fs.StringVar(&o.Color, "color", "auto", "Color output")
	fs.StringVar(&o.Lang, "lang", "", "Language for output")
	fs.StringVar(&o.Shell, "shell", "", "Shell integration")
	fs.StringVar(&o.Service, "service", "", "Service management")
	fs.StringVar(&o.Maintenance, "maintenance", "", "Maintenance operations")
	fs.StringVar(&o.Update, "update", "", "Check/perform updates")
	fs.BoolVar(&o.IncludeSSL, "include-ssl", false, "Include config ssl directory in backup")
	fs.BoolVar(&o.IncludeData, "include-data", false, "Include data directory in backup")
	if err := fs.Parse(args); err != nil {
		return nil, &CLIParseError{Err: err}
	}
	for _, override := range []*string{&o.Config, &o.Data, &o.Cache, &o.Log, &o.Backup} {
		if *override == "" {
			continue
		}
		safe, err := paths.SafeDirPath(*override)
		if err != nil {
			return nil, &CLIParseError{Err: fmt.Errorf("invalid directory override %q: %w", *override, err)}
		}
		*override = safe
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "debug" {
			o.DebugSet = true
		}
		if f.Name == "color" {
			o.ColorSet = true
		}
	})
	o.Positional = fs.Args()
	if o.Shell != "" && len(o.Positional) > 0 {
		o.ShellArg = o.Positional[0]
	}
	if o.Maintenance != "" && len(o.Positional) > 0 {
		o.MaintenanceArg = o.Positional[0]
		switch o.Maintenance {
		case "pgp", "token", "data", "secret", "backup", "scheduler", "security", "tor", "config", "email":
			o.MaintenanceArgs = o.Positional[1:]
		}
		o.Positional = nil
	}
	if strings.HasPrefix(o.Update, "branch") && len(o.Positional) > 0 {
		o.Update += " " + o.Positional[0]
	}
	cfg := DefaultConfig().Server
	cfg.Command = o
	if o.Port != "" {
		cfg.Port = o.Port
	}
	if o.Address != "" {
		cfg.Address = o.Address
	}
	if o.Mode != "" {
		cfg.Mode = o.Mode
	}
	if o.BaseURL != "" {
		cfg.BaseURL = o.BaseURL
	}
	return &cfg, nil
}

// LoadFile reads config from path, creating it with defaults if absent.
// On first run (or when encryption_key is empty) an AES-256-GCM key is
// auto-generated and persisted to server.yml immediately.
func LoadFile(path string) (*Config, error) {
	return loadFileWithPermissionRepair(path, false, true)
}

// LoadFileReadOnly loads the effective configuration without creating files,
// migrating layouts or persisting generated values.
func LoadFileReadOnly(path string) (*Config, error) {
	return loadFileWithPermissionRepair(path, true, false)
}

func loadFileWithPermissionRepair(path string, readOnly, repairPrivatePaths bool) (*Config, error) {
	cfg := DefaultConfig()
	cfg.configPath = path
	cfg.loadEnv()
	if !repairPrivatePaths {
		if err := validateConfigPrivatePaths(path); err != nil {
			return cfg, err
		}
	}
	_, statErr := os.Stat(path)
	if statErr != nil && !os.IsNotExist(statErr) {
		return cfg, statErr
	}
	missing := os.IsNotExist(statErr)
	if missing && !readOnly {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return cfg, err
		}
		if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
			return cfg, err
		}
	}
	if !readOnly && repairPrivatePaths {
		if err := enforceConfigPrivatePaths(path); err != nil {
			return cfg, err
		}
	}
	if !readOnly {
		if err := migrateLegacyTLSFiles(path); err != nil {
			return cfg, err
		}
		if err := migrateLegacyConfigKeys(path); err != nil {
			log.Printf("[config] warning: legacy key migration could not complete: %v", err)
		}
	}
	secretsPath := filepath.Join(filepath.Dir(path), "secrets.yml")
	secretsUnreadable, secretsErr := inspectSecretsFile(secretsPath)
	if secretsUnreadable {
		cfg.SecretsUnreadable = true
		warnConfigOnce("secrets-unreadable:"+secretsPath, fmt.Sprintf("[config] ERROR: secrets file %s is unavailable: %v", secretsPath, secretsErr))
	} else if !readOnly {
		if err := migrateRuntimeSecrets(path); err != nil {
			if strings.Contains(err.Error(), secretsPath) {
				cfg.SecretsUnreadable = true
				secretsUnreadable = true
				warnConfigOnce("secrets-unreadable:"+secretsPath, fmt.Sprintf("[config] ERROR: secrets file %s is unavailable: %v", secretsPath, err))
			} else {
				return cfg, err
			}
		}
	}
	layers := configLoadLayers{}
	fieldSources, decodeErr := decodeConfigFilesWithLayers(path, cfg, &layers, !secretsUnreadable, readOnly || !repairPrivatePaths)
	if decodeErr != nil {
		var typeErr *yaml.TypeError
		if !errors.As(decodeErr, &typeErr) {
			if missing {
				_ = os.Remove(path)
			}
			return cfg, decodeErr
		}
	}
	if !readOnly {
		if migrationErr := migrateEncryptedLegacyDNS(path, cfg); migrationErr != nil {
			cfg.ConfigDegraded = true
			log.Printf("[config] ERROR: encrypted legacy DNS credentials were preserved; configuration health is degraded")
		}
	}
	cfg.fieldSources = fieldSources
	cfg.layerFallbacks = layers.configs
	cfg.layerSources = layers.sources
	for _, key := range []string{"server.port", "server.token"} {
		if source := cfg.SourceFile(key); source != "" && source != path {
			log.Printf("[config] generated setting %s is overridden by %s", key, source)
		}
	}
	cfg.loadEnv()
	if cfg.Server.Token != "" && !validOperatorToken(cfg.Server.Token) {
		cfg.ServerTokenInvalid = true
		warnConfigOnce("invalid-server-token:"+path, "[config] ERROR: invalid server.token; operator authentication is disabled until the key is repaired")
	}
	seedDatabaseEnvironment(cfg, missing && !readOnly)
	if missing && !readOnly {
		applyInitOnlyEnvironment(cfg, path)
	}
	if (strings.EqualFold(cfg.Server.Database.Type, "libsql") || strings.EqualFold(cfg.Server.Database.Type, "turso")) && strings.TrimSpace(cfg.Server.Database.TLSCA) != "" {
		log.Printf("config: db.ssl_ca is ignored for libSQL; install the CA in the host system trust store")
	}
	validateWithLayerFallback(cfg)
	if !readOnly {
		if err := ensureRandomizedTaskSchedules(path, cfg); err != nil {
			return cfg, err
		}
	}
	if err := validateLibSQLHTTPURL(cfg.Server.Database.Type, cfg.Server.Database.Path); err != nil {
		log.Printf("config: %v; database will remain unavailable until the URL is corrected", err)
	}
	if provider := cfg.Server.Pages.Contact.Captcha; provider == "recaptcha" || provider == "hcaptcha" {
		if strings.TrimSpace(cfg.Server.Pages.Contact.CaptchaSiteKey) == "" || strings.TrimSpace(cfg.Server.Pages.Contact.CaptchaSecretKey) == "" {
			return cfg, fmt.Errorf("server.pages.contact.captcha %q requires captcha_site_key and captcha_secret_key", provider)
		}
	}
	if cfg.Server.SEO.Feed.Title == "" || cfg.SourceFile("server.seo.feed.title") == "" {
		cfg.Server.SEO.Feed.Title = cfg.Server.Branding.EffectiveTitle()
	}
	if missing {
		if readOnly {
			return cfg, nil
		}
		if cfg.SecretsUnreadable {
			cfg.FirstRun = true
			return cfg, nil
		}
		if genErr := cfg.ensureEncryptionKey(); genErr != nil {
			log.Printf("config: warning: could not generate encryption key: %v", genErr)
		}
		if genErr := cfg.ensureServerToken(); genErr != nil {
			return cfg, fmt.Errorf("config: could not generate server.token: %w", genErr)
		}
		cfg.ServerTokenGenerated = true
		// Write canonical defaults to disk. Never bake runtime env-var overrides
		// (MODE, DEBUG, etc.) into the persisted config — env vars are runtime-only.
		// Copy only the generated secrets so they survive the next startup.
		saveCfg := *cfg
		saveCfg.FirstRun = true
		saveCfg.Server.FQDN = cfg.ResolveFQDN()
		if saveErr := Save(path, &saveCfg); saveErr != nil {
			return cfg, fmt.Errorf("config: could not persist generated server.token to secrets.yml: %w", saveErr)
		} else if migrationErr := migrateRuntimeSecrets(path); migrationErr != nil {
			log.Printf("[config] runtime secret migration could not complete: %v", migrationErr)
		}
		cfg.FirstRun = true
		cfg.fieldSources = fieldSources
		return cfg, nil
	}

	// A YAML type/unknown-key error (*yaml.TypeError) still fills every valid
	// field, so keep going: validate, generate any missing secret, and hand the
	// caller a usable config plus the error to warn about. Returning early would
	// leave the encryption key and operator token empty and break token
	// creation over a single typo (PART 5: never fail on invalid config —
	// warn and use the default). A real syntax error is still returned as-is.
	// Individual files are validated before merge; merged decoding already populated cfg.

	// Env always wins over file.
	// Show the operator exactly what a configured footer.custom_html will
	// render as, once it has survived Validate() (PART 16 Sanitization Preview).
	if !readOnly {
		LogFooterSanitizationPreview(cfg.Web.Footer.CustomHTML)
	}

	// Generate and persist encryption key if missing (upgrade path for older configs).
	needSave := false
	if !readOnly && cfg.Server.Security.EncryptionKey == "" && !cfg.SecretsUnreadable {
		if genErr := cfg.ensureEncryptionKey(); genErr != nil {
			log.Printf("config: warning: could not generate encryption key: %v", genErr)
		} else {
			needSave = true
		}
	}

	// Generate and persist server.token if missing (upgrade path for older configs).
	generatedServerToken := false
	if !readOnly && cfg.Server.Token == "" && !cfg.SecretsUnreadable {
		if genErr := cfg.ensureServerToken(); genErr != nil {
			return cfg, fmt.Errorf("config: could not generate server.token: %w", genErr)
		} else {
			needSave = true
			generatedServerToken = true
			cfg.ServerTokenGenerated = true
		}
	}

	// Generate and persist a per-webhook signing secret for every configured
	// webhook URL that lacks one (PART 17).
	if !readOnly && !cfg.SecretsUnreadable {
		if gen, genErr := cfg.ensureWebhookSecrets(); genErr != nil {
			log.Printf("config: warning: could not generate webhook secret: %v", genErr)
		} else if gen {
			needSave = true
		}
	}
	for name, value := range cfg.Server.TLS.LetsEncrypt.DNSCredentials {
		if cfg.SecretsUnreadable {
			break
		}
		if !strings.HasPrefix(value, "enc:v1:") {
			source := cfg.SourceFile("server.ssl.letsencrypt.dns_credentials." + name)
			if source == "" {
				source = path
			}
			if source != path {
				if info, statErr := os.Lstat(source); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
					return nil, fmt.Errorf("config: DNS credential source %s is a read-only symlink", source)
				}
			}
			sealed, sealErr := cfg.encryptDNSCredential(value)
			if sealErr != nil {
				return nil, fmt.Errorf("config: could not encrypt DNS credential %s", name)
			}
			if persistErr := persistDNSCredential(source, name, sealed); persistErr != nil {
				return nil, fmt.Errorf("config: could not persist encrypted DNS credential %s in %s", name, source)
			}
			cfg.Server.TLS.LetsEncrypt.DNSCredentials[name] = sealed
		}
	}

	// Never rewrite a file that held invalid entries: Save would silently drop
	// them, so the operator could not see what to fix.
	if !readOnly && needSave && (decodeErr == nil || generatedServerToken) {
		if saveErr := persistGeneratedSecrets(path, cfg); saveErr != nil {
			if generatedServerToken {
				return cfg, fmt.Errorf("config: could not persist generated server.token to secrets.yml: %w", saveErr)
			}
			log.Printf("config: warning: could not persist generated secrets to %s: %v", path, saveErr)
		}
	}

	return cfg, nil
}

func ensureRandomizedTaskSchedules(configPath string, cfg *Config) error {
	legacyDefaults := map[string]string{
		"geoip_update":     "0 3 * * 0",
		"blocklist_update": "0 4 * * *",
		"cve_update":       "0 5 * * *",
		"update_check":     "0 6 * * *",
	}
	if cfg.Server.Scheduler.Tasks == nil {
		cfg.Server.Scheduler.Tasks = make(map[string]SchedulerTask)
	}
	for taskID, oldDefault := range legacyDefaults {
		task := cfg.Server.Scheduler.Tasks[taskID]
		if task.Schedule != "" && task.Schedule != oldDefault {
			continue
		}
		minute, err := crand.Int(crand.Reader, big.NewInt(180))
		if err != nil {
			return fmt.Errorf("config: could not choose randomized schedule for %s: %w", taskID, err)
		}
		hour := 3 + minute.Int64()/60
		expression := fmt.Sprintf("%d %d * * *", minute.Int64()%60, hour)
		if taskID == "geoip_update" {
			expression = fmt.Sprintf("%d %d * * 0", minute.Int64()%60, hour)
		}
		task.Schedule = expression
		cfg.Server.Scheduler.Tasks[taskID] = task
		key := "scheduler." + taskID + ".schedule"
		source := cfg.SourceFile(key)
		if source == "" || source == "generated" {
			source = configPath
		}
		if source == "secrets.yml" || strings.HasSuffix(filepath.Clean(source), string(filepath.Separator)+"secrets.yml") {
			return fmt.Errorf("config: randomized schedule %s cannot be persisted to secrets.yml", taskID)
		}
		if info, statErr := os.Lstat(source); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("config: randomized schedule %s cannot be persisted to read-only symlink %s", taskID, source)
		} else if statErr != nil && !os.IsNotExist(statErr) {
			return fmt.Errorf("config: could not inspect schedule source %s: %w", source, statErr)
		}
		if err := SetConfigValue(source, key, expression); err != nil {
			return fmt.Errorf("config: could not persist randomized schedule %s to %s: %w", taskID, source, err)
		}
		if cfg.fieldSources == nil {
			cfg.fieldSources = make(map[string]string)
		}
		cfg.fieldSources[key] = source
	}
	return nil
}

// seedDatabaseEnvironment applies connection variables only while creating a
// new configuration. Existing saved connection settings remain authoritative.
func seedDatabaseEnvironment(cfg *Config, firstRun bool) {
	databaseURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	databaseType := strings.TrimSpace(os.Getenv("DB_TYPE"))
	legacyDatabaseDriver := strings.TrimSpace(os.Getenv("DATABASE_DRIVER"))
	databaseHost := strings.TrimSpace(os.Getenv("DB_HOST"))
	databaseToken := os.Getenv("DB_TOKEN")
	databasePort := strings.TrimSpace(os.Getenv("DB_PORT"))
	databaseName := strings.TrimSpace(os.Getenv("DB_NAME"))
	databaseUser := os.Getenv("DB_USER")
	databasePassword := os.Getenv("DB_PASSWORD")
	cacheURL := strings.TrimSpace(os.Getenv("CACHE_URL"))
	cacheType := strings.TrimSpace(os.Getenv("CACHE_TYPE"))
	cacheHost := strings.TrimSpace(os.Getenv("CACHE_HOST"))
	cachePort := strings.TrimSpace(os.Getenv("CACHE_PORT"))
	cacheDB := strings.TrimSpace(os.Getenv("CACHE_DB"))
	cacheUser := os.Getenv("CACHE_USER")
	cachePassword := os.Getenv("CACHE_PASSWORD")
	if databaseType != "" && legacyDatabaseDriver != "" && !strings.EqualFold(databaseType, legacyDatabaseDriver) {
		log.Printf("config: DATABASE_DRIVER is ignored because DB_TYPE takes precedence")
	}
	if databaseType == "" {
		databaseType = legacyDatabaseDriver
	}
	setDatabaseURL := databaseURL != ""
	databaseEnvNames := make([]string, 0, 8)
	for name, value := range map[string]string{
		"DB_TYPE": os.Getenv("DB_TYPE"), "DATABASE_DRIVER": legacyDatabaseDriver,
		"DB_HOST": databaseHost, "DB_TOKEN": databaseToken,
		"DB_PORT": databasePort, "DB_NAME": databaseName,
		"DB_USER": databaseUser, "DB_PASSWORD": databasePassword,
	} {
		if strings.TrimSpace(value) != "" {
			databaseEnvNames = append(databaseEnvNames, name)
		}
	}
	sort.Strings(databaseEnvNames)
	if databaseURL != "" {
		parsed, err := parseDatabaseConnectionURL(databaseURL)
		if err == nil && (strings.EqualFold(parsed.Scheme, "libsql") || strings.EqualFold(parsed.Scheme, "libsqls") || strings.EqualFold(parsed.Scheme, "turso")) {
			filtered := databaseEnvNames[:0]
			for _, name := range databaseEnvNames {
				if name != "DB_TOKEN" {
					filtered = append(filtered, name)
				}
			}
			databaseEnvNames = filtered
		}
	}
	if !firstRun {
		if databaseURL != "" && cfg.Server.Database.Path != "" && databaseURL != cfg.Server.Database.Path {
			log.Printf("config: DATABASE_URL is ignored because saved db.url is authoritative")
		}
		if !setDatabaseURL && len(databaseEnvNames) > 0 {
			log.Printf("config: %s is ignored because database environment is init-only", strings.Join(databaseEnvNames, ", "))
		}
		if cacheURL != "" && cacheURL != cfg.Server.Cache.URL {
			log.Printf("config: CACHE_URL is ignored because saved cache.url is authoritative")
		}
		ignoredCacheVars := make([]string, 0, 7)
		for name, value := range map[string]string{
			"CACHE_TYPE": cacheType, "CACHE_HOST": cacheHost, "CACHE_PORT": cachePort,
			"CACHE_DB": cacheDB, "CACHE_USER": cacheUser, "CACHE_PASSWORD": cachePassword,
		} {
			if strings.TrimSpace(value) != "" {
				ignoredCacheVars = append(ignoredCacheVars, name)
			}
		}
		sort.Strings(ignoredCacheVars)
		if len(ignoredCacheVars) > 0 {
			log.Printf("config: %s is ignored because cache environment is init-only", strings.Join(ignoredCacheVars, ", "))
		}
		return
	}
	if setDatabaseURL && len(databaseEnvNames) > 0 {
		log.Printf("config: DATABASE_URL takes precedence; ignoring %s", strings.Join(databaseEnvNames, ", "))
	}
	cacheEnvNames := make([]string, 0, 6)
	for name, value := range map[string]string{
		"CACHE_TYPE": cacheType, "CACHE_HOST": cacheHost, "CACHE_PORT": cachePort,
		"CACHE_DB": cacheDB, "CACHE_USER": cacheUser, "CACHE_PASSWORD": cachePassword,
	} {
		if strings.TrimSpace(value) != "" {
			cacheEnvNames = append(cacheEnvNames, name)
		}
	}
	sort.Strings(cacheEnvNames)
	if cacheURL != "" && len(cacheEnvNames) > 0 {
		log.Printf("config: CACHE_URL takes precedence; ignoring %s", strings.Join(cacheEnvNames, ", "))
	}
	if databaseURL != "" {
		cleanURL, urlToken := normalizeLibSQLURL(databaseURL)
		cfg.Server.Database.Path = cleanURL
		if urlToken != "" && cfg.Server.Database.Token == "" {
			cfg.Server.Database.Token = urlToken
			if cfg.fieldSources == nil {
				cfg.fieldSources = make(map[string]string)
			}
			cfg.fieldSources["server.database.token"] = "generated"
		}
		if cfg.fieldSources == nil {
			cfg.fieldSources = make(map[string]string)
		}
		cfg.fieldSources["server.database.url"] = cfg.configPath
		if urlHasCredential(cleanURL) {
			cfg.fieldSources["server.database.url"] = "secrets.yml"
		}
		if parsed, err := parseDatabaseConnectionURL(databaseURL); err == nil {
			switch strings.ToLower(parsed.Scheme) {
			case "libsql", "libsqls", "turso":
				if databaseType != "" && !strings.EqualFold(databaseType, "libsql") && !strings.EqualFold(databaseType, "turso") {
					log.Printf("config: DATABASE_URL scheme selects libSQL; DB_TYPE and DATABASE_DRIVER are ignored")
				}
				cfg.Server.Database.Type = "libsql"
				if urlToken == "" && databaseToken != "" {
					cfg.Server.Database.Token = databaseToken
					cfg.setFieldSource("server.database.token", "generated")
				}
			case "sqlite", "sqlite2", "sqlite3", "file":
				if databaseType != "" && !strings.EqualFold(databaseType, "sqlite") && !strings.EqualFold(databaseType, "sqlite2") && !strings.EqualFold(databaseType, "sqlite3") {
					log.Printf("config: DATABASE_URL scheme selects SQLite; DB_TYPE and DATABASE_DRIVER are ignored")
				}
				cfg.Server.Database.Type = "sqlite"
			case "postgres", "postgresql":
				if databaseType != "" && normalizeConfiguredDatabaseType(databaseType) != "pgx" {
					log.Printf("config: DATABASE_URL scheme selects PostgreSQL; DB_TYPE and DATABASE_DRIVER are ignored")
				}
				cfg.Server.Database.Type = "pgx"
			case "mysql", "mariadb":
				if databaseType != "" && normalizeConfiguredDatabaseType(databaseType) != "mysql" {
					log.Printf("config: DATABASE_URL scheme selects MySQL; DB_TYPE and DATABASE_DRIVER are ignored")
				}
				cfg.Server.Database.Type = "mysql"
			case "sqlserver", "mssql":
				if databaseType != "" && normalizeConfiguredDatabaseType(databaseType) != "sqlserver" {
					log.Printf("config: DATABASE_URL scheme selects SQL Server; DB_TYPE and DATABASE_DRIVER are ignored")
				}
				cfg.Server.Database.Type = "sqlserver"
			}
		}
	} else {
		seedDatabaseHost(cfg, databaseType, databaseHost)
		if isSQLDatabaseDriver(cfg.Server.Database.Type) && databaseHost != "" {
			cfg.Server.Database.Port, _ = strconv.Atoi(databasePort)
			cfg.Server.Database.Name = databaseName
			cfg.Server.Database.Username = databaseUser
			cfg.Server.Database.Password = databasePassword
			for field, source := range map[string]string{
				"host": cfg.configPath, "port": cfg.configPath, "name": cfg.configPath,
				"username": cfg.configPath,
				"password": "secrets.yml",
			} {
				if cfg.fieldSources == nil {
					cfg.fieldSources = make(map[string]string)
				}
				cfg.fieldSources["server.database."+field] = source
			}
			cfg.setFieldSource("server.database.host", cfg.configPath)
			cfg.setFieldSource("server.database.ssl_ca", cfg.configPath)
			cfg.setFieldSource("server.database.ssl_cert", cfg.configPath)
			cfg.setFieldSource("server.database.ssl_key", cfg.configPath)
		}
		if databaseToken != "" {
			if strings.EqualFold(cfg.Server.Database.Type, "libsql") || strings.EqualFold(cfg.Server.Database.Type, "turso") {
				if cfg.Server.Database.Token == "" {
					cfg.Server.Database.Token = databaseToken
					cfg.setFieldSource("server.database.token", "generated")
				}
			} else {
				log.Printf("config: DB_TOKEN is ignored because it is used only by libSQL")
			}
		}
	}
	if cacheURL != "" {
		cfg.Server.Cache.URL = cacheURL
		if cfg.fieldSources == nil {
			cfg.fieldSources = make(map[string]string)
		}
		cfg.fieldSources["server.cache.url"] = cfg.configPath
		if urlHasCredential(cacheURL) {
			cfg.fieldSources["server.cache.url"] = "secrets.yml"
		}
		if parsed, err := url.Parse(cacheURL); err == nil {
			switch strings.ToLower(parsed.Scheme) {
			case "valkey", "valkeys":
				cfg.Server.Cache.Type = "valkey"
			case "redis", "rediss":
				cfg.Server.Cache.Type = "redis"
			case "unix":
				cfg.Server.Cache.Type = "valkey"
			}
		}
	} else {
		if cacheType != "" {
			cfg.Server.Cache.Type = strings.ToLower(cacheType)
			cfg.setFieldSource("server.cache.type", cfg.configPath)
		}
		if cacheHost != "" {
			cfg.Server.Cache.Host = cacheHost
			cfg.setFieldSource("server.cache.host", cfg.configPath)
			if strings.HasPrefix(strings.ToLower(cacheHost), "unix://") && cacheType == "" {
				cfg.Server.Cache.Type = "valkey"
			}
		}
		if cachePort != "" && !strings.HasPrefix(strings.ToLower(cacheHost), "unix://") {
			if port, err := strconv.Atoi(cachePort); err == nil && port > 0 && port <= 65535 {
				cfg.Server.Cache.Port = port
				cfg.setFieldSource("server.cache.port", cfg.configPath)
			}
		}
		if cacheDB != "" {
			if db, err := strconv.Atoi(cacheDB); err == nil && db >= 0 {
				cfg.Server.Cache.DB = db
				cfg.setFieldSource("server.cache.db", cfg.configPath)
			}
		}
		if cacheUser != "" {
			cfg.Server.Cache.Username = cacheUser
			cfg.setFieldSource("server.cache.username", cfg.configPath)
		}
		if cachePassword != "" {
			cfg.Server.Cache.Password = cachePassword
			cfg.setFieldSource("server.cache.password", "secrets.yml")
		}
	}
}

func isSQLDatabaseDriver(driver string) bool {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case "postgres", "postgresql", "pgsql", "pgx", "mysql", "mariadb", "mssql", "sqlserver":
		return true
	default:
		return false
	}
}

func normalizeConfiguredDatabaseType(driver string) string {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case "sqlite", "sqlite2", "sqlite3", "":
		return "sqlite"
	case "libsql", "turso":
		return "libsql"
	case "postgres", "pgsql", "postgresql", "pgx":
		return "pgx"
	case "mysql", "mariadb":
		return "mysql"
	case "mssql", "sqlserver":
		return "sqlserver"
	default:
		return ""
	}
}

func buildDatabaseURL(driver, host string, port int, name, username, password, sslmode string) string {
	scheme := strings.ToLower(strings.TrimSpace(driver))
	switch scheme {
	case "postgres", "postgresql", "pgsql", "pgx":
		scheme = "postgresql"
	case "mysql", "mariadb":
		scheme = "mysql"
	case "mssql", "sqlserver":
		scheme = "sqlserver"
	}
	if !strings.Contains(host, "://") {
		host = scheme + "://" + host
	}
	u, err := url.Parse(host)
	if err != nil {
		return ""
	}
	if username != "" {
		u.User = url.UserPassword(username, password)
	}
	query := u.Query()
	if name != "" {
		if scheme == "sqlserver" {
			query.Set("database", name)
		} else {
			u.Path = "/" + strings.TrimPrefix(name, "/")
		}
	}
	if port > 0 && u.Port() == "" {
		u.Host = net.JoinHostPort(u.Hostname(), strconv.Itoa(port))
	}
	if sslmode != "" {
		switch scheme {
		case "mysql":
			switch strings.ToLower(sslmode) {
			case "disable":
				query.Set("tls", "false")
			case "prefer":
				query.Set("tls", "preferred")
			case "require":
				query.Set("tls", "skip-verify")
			case "verify-full", "verify-ca":
				query.Set("tls", "true")
			}
		case "sqlserver":
			switch strings.ToLower(sslmode) {
			case "disable":
				query.Set("encrypt", "disable")
			case "require":
				query.Set("encrypt", "true")
				query.Set("TrustServerCertificate", "true")
			case "verify-full", "verify-ca":
				query.Set("encrypt", "true")
				query.Set("TrustServerCertificate", "false")
			}
		default:
			query.Set("sslmode", sslmode)
		}
	}
	u.RawQuery = query.Encode()
	return u.String()
}

func seedDatabaseHost(cfg *Config, databaseType, databaseHost string) {
	databaseType = strings.ToLower(strings.TrimSpace(databaseType))
	switch databaseType {
	case "sqlite2", "sqlite3":
		databaseType = "sqlite"
	case "turso":
		databaseType = "libsql"
	}
	if databaseType != "" {
		cfg.Server.Database.Type = databaseType
	}
	if databaseHost == "" {
		if databaseType == "libsql" {
			log.Printf("config: DB_HOST is required when DB_TYPE is libsql")
			cfg.Server.Database.Path = ""
		}
		return
	}
	parsed, parseErr := url.Parse(databaseHost)
	fileURL := parseErr == nil && strings.EqualFold(parsed.Scheme, "file")
	absolutePath := filepath.IsAbs(databaseHost)
	if fileURL || absolutePath {
		if databaseType != "" && databaseType != "sqlite" {
			log.Printf("config: DB_HOST identifies SQLite; it takes precedence over DB_TYPE")
		}
		cfg.Server.Database.Type = "sqlite"
		cfg.Server.Database.Path = databaseHost
		cfg.setFieldSource("server.database.url", cfg.configPath)
		return
	}
	if databaseType == "" {
		log.Printf("config: DB_HOST needs DB_TYPE for a non-file host; database remains unavailable until corrected")
		cfg.Server.Database.Type = "libsql"
		cfg.Server.Database.Path = ""
		return
	}
	if databaseType != "libsql" && !isSQLDatabaseDriver(databaseType) {
		log.Printf("config: DB_HOST is not valid for database driver %s", databaseType)
		cfg.Server.Database.Path = ""
		return
	}
	if isSQLDatabaseDriver(databaseType) {
		cfg.Server.Database.Host = databaseHost
		return
	}
	if !strings.Contains(databaseHost, "://") {
		databaseHost = "libsql://" + databaseHost
	}
	cleanURL, _ := normalizeLibSQLURL(databaseHost)
	cfg.Server.Database.Type = "libsql"
	cfg.Server.Database.Path = cleanURL
	cfg.setFieldSource("server.database.url", cfg.configPath)
}

// ReadLanguage reads only server.lang without creating a missing config file or
// generating runtime secrets. It is used for early CLI output such as --help.
func ReadLanguage(path string) (string, error) {
	if _, err := os.Stat(path); err != nil {
		return "", err
	}
	cfg := DefaultConfig()
	if _, err := decodeConfigFiles(path, cfg, false); err != nil {
		var typeErr *yaml.TypeError
		if !errors.As(err, &typeErr) {
			return "", err
		}
	}
	return cfg.Server.I18n.DefaultLanguage, nil
}

// ensureEncryptionKey generates a 32-byte AES-256-GCM key and stores it
// hex-encoded in Server.Security.EncryptionKey. Idempotent — no-ops if already set.
func (c *Config) ensureEncryptionKey() error {
	if c.Server.Security.EncryptionKey != "" {
		return nil
	}
	var key [32]byte
	if _, err := crand.Read(key[:]); err != nil {
		return err
	}
	c.Server.Security.EncryptionKey = fmt.Sprintf("%x", key)
	c.Server.Security.EncryptionKeyVersion = "v1"
	if c.fieldSources == nil {
		c.fieldSources = make(map[string]string)
	}
	c.fieldSources["server.security.encryption_key"] = "generated"
	c.fieldSources["server.security.encryption_key_version"] = "generated"
	return nil
}

// tokenCharset is the base62 alphabet used for operator and resource-owner tokens (PART 11).
const tokenCharset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// ensureServerToken generates an "adm_" + 32 base62 char operator token and
// stores it in Server.Token. Idempotent — no-ops if already set.
func (c *Config) ensureServerToken() error {
	if c.Server.Token != "" {
		return nil
	}
	raw := make([]byte, 32)
	if _, err := crand.Read(raw); err != nil {
		return err
	}
	b := make([]byte, 32)
	for i, v := range raw {
		b[i] = tokenCharset[int(v)%len(tokenCharset)]
	}
	c.Server.Token = "adm_" + string(b)
	if c.fieldSources == nil {
		c.fieldSources = make(map[string]string)
	}
	c.fieldSources["server.token"] = "generated"
	return nil
}

func validOperatorToken(token string) bool {
	return regexp.MustCompile(`^adm_[a-zA-Z0-9]{32}$`).MatchString(token)
}

// GenerateServerToken returns a fresh operator token using the canonical
// adm_ format. It is used by restore when the target has no token to preserve.
func GenerateServerToken() (string, error) {
	cfg := &Config{}
	if err := cfg.ensureServerToken(); err != nil {
		return "", err
	}
	return cfg.Server.Token, nil
}

// EncryptionKey returns the decoded 32-byte AES-256-GCM key, or an error if
// the key is absent or malformed.
func (c *Config) EncryptionKey() ([]byte, error) {
	s := c.Server.Security.EncryptionKey
	if s == "" {
		return nil, fmt.Errorf("encryption_key not configured")
	}
	b, err := hex.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("encryption_key is not valid hex: %w", err)
	}
	if len(b) != 32 {
		return nil, fmt.Errorf("encryption_key must be 32 bytes (got %d)", len(b))
	}
	return b, nil
}

// EncryptDNSCredentials JSON-marshals creds, seals it with AES-256-GCM using
// EncryptionKey(), and returns the result base64-encoded for storage in
// server.tls.dns_credentials_encrypted (PART 15: DNS-01 provider credentials
// are never stored in plaintext).
func (c *Config) EncryptDNSCredentials(creds map[string]string) (string, error) {
	key, err := c.EncryptionKey()
	if err != nil {
		return "", fmt.Errorf("dns credentials: %w", err)
	}
	plain, err := json.Marshal(creds)
	if err != nil {
		return "", fmt.Errorf("dns credentials: marshal: %w", err)
	}
	sealed, err := secretbox.Seal(key, plain)
	if err != nil {
		return "", fmt.Errorf("dns credentials: seal: %w", err)
	}
	return base64.StdEncoding.EncodeToString(sealed), nil
}

// DecryptDNSCredentials decodes and opens
// server.tls.dns_credentials_encrypted, returning the provider credential
// map. Following the config package's warn-and-default pattern, an unset
// DNSCredentialsEncrypted is not an error — it returns an empty, non-nil
// map so callers can range over it safely.
func (c *Config) DecryptDNSCredentials() (map[string]string, error) {
	configured := c.Server.TLS.LetsEncrypt.DNSCredentials
	if len(configured) > 0 {
		creds := make(map[string]string, len(configured))
		for name, value := range configured {
			if strings.HasPrefix(value, "enc:v1:") {
				plain, err := c.decryptDNSCredential(value)
				if err != nil {
					return nil, fmt.Errorf("dns credentials: decrypt %s: %w", name, err)
				}
				creds[name] = plain
			} else {
				creds[name] = value
			}
		}
		return creds, nil
	}
	s := c.Server.TLS.DNSCredentialsEncrypted
	if s == "" {
		return map[string]string{}, nil
	}
	key, err := c.EncryptionKey()
	if err != nil {
		return nil, fmt.Errorf("dns credentials: %w", err)
	}
	sealed, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("dns credentials: decode: %w", err)
	}
	plain, err := secretbox.Open(key, sealed)
	if err != nil {
		return nil, fmt.Errorf("dns credentials: open: %w", err)
	}
	var creds map[string]string
	if err := json.Unmarshal(plain, &creds); err != nil {
		return nil, fmt.Errorf("dns credentials: unmarshal: %w", err)
	}
	if creds == nil {
		creds = map[string]string{}
	}
	return creds, nil
}

func (c *Config) encryptDNSCredential(value string) (string, error) {
	key, err := c.EncryptionKey()
	if err != nil {
		return "", err
	}
	sealed, err := secretbox.Seal(key, []byte(value))
	if err != nil {
		return "", err
	}
	return "enc:v1:" + base64.StdEncoding.EncodeToString(sealed), nil
}

func (c *Config) decryptDNSCredential(value string) (string, error) {
	key, err := c.EncryptionKey()
	if err != nil {
		return "", err
	}
	sealed, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(value, "enc:v1:"))
	if err != nil {
		return "", fmt.Errorf("invalid ciphertext")
	}
	plain, err := secretbox.Open(key, sealed)
	if err != nil {
		return "", fmt.Errorf("authentication failed")
	}
	return string(plain), nil
}

// projectName is the AI.md {project_name} placeholder (PART 12 dynamic
// project TLD, e.g. "app.cairnbin"). The config package cannot import
// package main (which owns the appName constant) without an import cycle,
// so the literal is duplicated here.
const projectName = "cairnbin"

// devModeForValidation reports whether host validation should apply
// development-mode relaxations (PART 12). It reflects config.Server.Mode as
// resolved at the time loadEnv() runs (config file default, then MODE env
// var); the final --mode CLI flag override happens later in main and is out
// of reach of the config package.
func (c *Config) devModeForValidation() bool {
	mode := strings.ToLower(strings.TrimSpace(c.Server.Mode))
	return mode == "development" || mode == "dev" || mode == "devel" || mode == "debug"
}

// fqdn returns the host used to expand {fqdn} tokens in contact addresses. It
// follows the AI.md resolution order (PART 12): DOMAIN, then os.Hostname(),
// then $HOSTNAME, then the first public IP. The persisted server.fqdn value is
// for operator reference only. It returns empty when no value resolves. Reverse-proxy
// header detection (priority 1) is request-scoped and handled at the HTTP layer,
// so it is out of scope here. The $HOSTNAME environment variable MUST pass
// host validation for the current mode; an invalid value is skipped silently
// and detection continues to the next source (PART 12).
func (c *Config) fqdn() string {
	devMode := c.devModeForValidation()
	if candidates := c.ResolveDomains(); len(candidates) > 0 {
		return candidates[0]
	}
	if h, err := os.Hostname(); err == nil {
		if h = strings.TrimSpace(h); h != "" && !strings.EqualFold(h, "localhost") {
			// A bare container/host name (e.g. Docker's auto-assigned
			// short hostname "cairnbin") is not a usable public FQDN —
			// validate it the same way the $HOSTNAME env var below is
			// validated, and fall through to the next source on failure.
			if IsValidHost(h, devMode, projectName) {
				return h
			}
		}
	}
	if h := strings.TrimSpace(os.Getenv("HOSTNAME")); h != "" && !strings.EqualFold(h, "localhost") {
		if IsValidHost(h, devMode, projectName) {
			return h
		}
	}
	if ip := PublicIP(); ip != "" {
		return ip
	}
	return ""
}

// ResolveDomains returns every valid, non-overlay DOMAIN candidate in input
// order. Overlay addresses are app-managed and are resolved separately.
func (c *Config) ResolveDomains() []string {
	if len(c.Server.Domains) > 0 {
		return append([]string(nil), c.Server.Domains...)
	}
	if domain := strings.TrimSpace(c.Server.Domain); domain != "" {
		return []string{domain}
	}
	values := strings.TrimSpace(os.Getenv("DOMAIN"))
	var domains []string
	for _, candidate := range strings.Split(values, ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate != "" && !isOverlayDomainHost(candidate) && IsValidHost(candidate, c.devModeForValidation(), projectName) {
			domains = append(domains, candidate)
		}
	}
	return domains
}

// publicIPMu guards the cached public IP refreshed by the public_ip_refresh
// scheduler task (startup step 16, AI.md:10593).
var publicIPMu sync.RWMutex

// cachedPublicIPv4 and cachedPublicIPv6 hold the last detected public
// addresses; refreshed at startup and every 12h by public_ip_refresh.
var cachedPublicIPv4, cachedPublicIPv6 string

// publicIPCached is true once RefreshPublicIP has run at least once.
var publicIPCached bool

// PublicIP returns the cached first public interface address, detecting it on
// first use when the public_ip_refresh task has not populated the cache yet.
func PublicIP() string {
	publicIPMu.RLock()
	if publicIPCached {
		ip := cachedPublicIPv6
		if ip == "" {
			ip = cachedPublicIPv4
		}
		publicIPMu.RUnlock()
		return ip
	}
	publicIPMu.RUnlock()
	return RefreshPublicIP()
}

// RefreshPublicIP obtains both public address families from external lookup
// services, with local interface detection as the IPv6 fallback.
func RefreshPublicIP() string {
	ipv4, ipv6 := "", ""
	for _, endpoint := range publicIPLookupEndpoints {
		if ipv4 == "" {
			ipv4 = lookupPublicIP(nil, endpoint, "tcp4")
		}
		if ipv6 == "" {
			ipv6 = lookupPublicIP(nil, endpoint, "tcp6")
		}
		if ipv4 != "" && ipv6 != "" {
			break
		}
	}
	if ipv6 == "" {
		ipv6 = firstPublicIPv6()
	}
	publicIPMu.Lock()
	cachedPublicIPv4 = ipv4
	cachedPublicIPv6 = ipv6
	publicIPCached = true
	publicIPMu.Unlock()
	if ipv6 != "" {
		return ipv6
	}
	return ipv4
}

var publicIPLookupEndpoints = [...]string{
	"http://ifcfg.us",
	"http://ifconfig.co/ip",
	"http://ifconfig.me/ip",
	"http://api.ipify.org",
	"http://icanhazip.com",
	"http://checkip.amazonaws.com",
}

// ResolveFQDN exposes the configuration-scoped {fqdn} resolution chain (PART 12
// priorities 2–6: configured/DOMAIN value → os.Hostname() → $HOSTNAME → first
// public IP → unresolved empty value) to the HTTP layer. The request-scoped reverse-proxy
// header step (priority 1) is applied by the caller before falling back here.
func (c *Config) ResolveFQDN() string {
	return c.fqdn()
}

// firstPublicIPv6 returns the first globally routable IPv6 address bound to a
// local interface, excluding private and link-local addresses.
func firstPublicIPv6() string {
	interfaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	sort.SliceStable(interfaces, func(i, j int) bool {
		return interfaceAddressPriority(interfaces[i].Name) < interfaceAddressPriority(interfaces[j].Name)
	})
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || skipPublicIPInterface(iface.Name) {
			continue
		}
		addresses, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, address := range addresses {
			ip, _, err := net.ParseCIDR(address.String())
			if err != nil || ip == nil || ip.To4() != nil || !isPublicIP(ip) {
				continue
			}
			return ip.String()
		}
	}
	return ""
}

func lookupPublicIPv4(client *http.Client, endpoint string) string {
	return lookupPublicIP(client, endpoint, "tcp4")
}

func lookupPublicIP(client *http.Client, endpoint, network string) string {
	if client == nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		dialer := &net.Dialer{Timeout: 3 * time.Second}
		transport.DialContext = func(ctx context.Context, _, address string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, address)
		}
		client = &http.Client{
			Transport: transport,
			Timeout:   3 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	} else {
		clientCopy := *client
		clientCopy.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		}
		client = &clientCopy
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return ""
	}
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64))
	closeErr := resp.Body.Close()
	if err != nil || closeErr != nil || resp.StatusCode != http.StatusOK {
		return ""
	}
	ip := net.ParseIP(strings.TrimSpace(string(body)))
	if !isPublicIP(ip) || (network == "tcp4" && ip.To4() == nil) || (network == "tcp6" && ip.To4() != nil) {
		return ""
	}
	return ip.String()
}

func isPublicIP(ip net.IP) bool {
	return ip != nil && ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast()
}

func interfaceAddressPriority(name string) int {
	name = strings.ToLower(name)
	if strings.HasPrefix(name, "eth") || strings.HasPrefix(name, "en") || strings.HasPrefix(name, "em") {
		return 0
	}
	if strings.HasPrefix(name, "wlan") || strings.HasPrefix(name, "wl") || strings.HasPrefix(name, "wifi") {
		return 1
	}
	return 2
}

func skipPublicIPInterface(name string) bool {
	name = strings.ToLower(name)
	for _, prefix := range []string{
		"lo", "docker", "br-", "veth", "incus", "lxc", "lxd", "virbr", "vnet",
		"tun", "tap", "wg", "tailscale", "utun", "podman", "cni", "flannel", "calico",
	} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// expandFQDN substitutes the {fqdn} placeholder in a contact value with the
// resolved server FQDN.
func (c *Config) expandFQDN(s string) string {
	s = strings.TrimSpace(s)
	if strings.Contains(s, "{fqdn}") {
		fqdn := c.fqdn()
		if fqdn == "" {
			return ""
		}
		s = strings.ReplaceAll(s, "{fqdn}", fqdn)
	}
	return s
}

// AdminEmail returns the resolved admin recipient — the universal fallback for
// every other role (PART 12). It remains empty until the operator configures it.
func (c *Config) AdminEmail() string {
	return c.expandFQDN(c.Server.Contact.Admin.Email)
}

// SecurityEmail returns the resolved internal security-report recipient (PART 12).
// Empty → falls back to the admin address.
func (c *Config) SecurityEmail() string {
	if e := c.expandFQDN(c.Server.Contact.Security.Email); e != "" {
		return e
	}
	return c.AdminEmail()
}

// SecurityEmailPublic returns only the configured public security contact.
// It never falls back to the admin address, which must remain private.
func (c *Config) SecurityEmailPublic() string {
	return c.expandFQDN(c.Server.Contact.Security.Email)
}

// SecurityReportEmail returns the operator recipient for coordinated-disclosure
// security reports (PART 11). Prefers web.security.contact_email, then falls
// back to the canonical security.txt contact (SecurityEmail).
func (c *Config) SecurityReportEmail() string {
	if e := c.expandFQDN(strings.TrimSpace(c.Web.Security.ContactEmail)); e != "" {
		return e
	}
	return c.SecurityEmail()
}

// PublishPGPKeyEnabled reports whether the project PGP key is published
// (pgp-key.asc, security.txt Encryption line, keyserver submission) (PART 11).
func (c *Config) PublishPGPKeyEnabled() bool {
	return IsTruthy(c.Web.Security.PublishPGPKey)
}

// SecurityReportURL returns the primary security.txt Contact line — the repo's
// GitHub private vulnerability reporting URL, listed first per RFC 9116 (PART
// 11). Falls back to the canonical apimgr/cairnbin advisories endpoint.
func (c *Config) SecurityReportURL() string {
	if u := strings.TrimSpace(c.Web.Security.ReportURL); u != "" {
		return u
	}
	return "https://github.com/apimgr/cairnbin/security/advisories/new"
}

// RepositoryURL returns the public source repository URL shown in the footer.
// It is derived from the security report URL (config override or default) by
// stripping the GitHub advisory suffix, so one setting drives both links.
func (c *Config) RepositoryURL() string {
	u := c.SecurityReportURL()
	if i := strings.Index(u, "/security/advisories"); i > 0 {
		return u[:i]
	}
	return strings.TrimRight(u, "/")
}

// SecurityPreferredLanguages derives the security.txt languages from the
// configured locale list. A single available language produces no field.
func (c *Config) SecurityPreferredLanguages() string {
	languages := slices.Clone(c.Server.I18n.AvailableLanguages)
	if len(languages) <= 1 {
		return ""
	}
	preferred := make([]string, 0, len(languages))
	defaultLanguage := strings.TrimSpace(c.Server.I18n.DefaultLanguage)
	for _, language := range languages {
		if strings.EqualFold(language, defaultLanguage) {
			preferred = append(preferred, language)
			break
		}
	}
	for _, language := range languages {
		if !strings.EqualFold(language, defaultLanguage) {
			preferred = append(preferred, language)
		}
	}
	return strings.Join(preferred, ", ")
}

// GeneralEmail returns the resolved /server/contact recipient (PART 12).
// Empty → falls back to the admin address. Public: footer "Contact us".
func (c *Config) GeneralEmail() string {
	if e := c.expandFQDN(c.Server.Contact.General.Email); e != "" {
		return e
	}
	return c.AdminEmail()
}

func (c *Config) DPOEmail() string {
	if e := c.expandFQDN(c.Server.Contact.DPO.Email); e != "" {
		return e
	}
	return c.GeneralEmail()
}

// DPOEmailPublic returns only explicitly configured DPO or general addresses.
func (c *Config) DPOEmailPublic() string {
	if e := c.expandFQDN(c.Server.Contact.DPO.Email); e != "" {
		return e
	}
	return c.GeneralEmailPublic()
}

// GeneralEmailPublic returns the /server/contact address ONLY when the operator
// explicitly set server.contact.general.email; otherwise it returns "" (PART 12).
// Unlike GeneralEmail it never falls back to the admin address, because the admin
// email is server-internal and MUST NEVER be exposed publicly (AI.md Privacy &
// Public Exposure: admin.email NEVER public). The contact form still delivers to
// the admin fallback via GeneralEmail; only the displayed "Contact us" address is
// suppressed when general is unset.
func (c *Config) GeneralEmailPublic() string {
	return c.expandFQDN(c.Server.Contact.General.Email)
}

// AbuseEmail returns the resolved abuse-report delivery recipient (PART 12):
// abuse.email if set → general.email if set → admin.email. Used for routing
// incoming abuse reports; never auto-advertises abuse@{fqdn}.
func (c *Config) AbuseEmail() string {
	if e := c.expandFQDN(c.Server.Contact.Abuse.Email); e != "" {
		return e
	}
	return c.GeneralEmail()
}

// AbuseEmailPublic returns the address shown in the contact page "Abuse Reports"
// section (PART 12): abuse.email if explicitly set → else the public general
// address (general.email if set, otherwise ""). It NEVER falls back to the admin
// address, which is server-internal and must not be exposed publicly.
func (c *Config) AbuseEmailPublic() string {
	if e := c.expandFQDN(c.Server.Contact.Abuse.Email); e != "" {
		return e
	}
	return c.GeneralEmailPublic()
}

// ContactWebhook returns the webhook URL for a role+transport, falling back
// through the role's documented chain to the admin transport when empty (PART
// 12). abuse → general → admin; security/general → admin.
func (c *Config) ContactWebhook(role, transport string) string {
	pick := func(r ContactRole) string {
		if r.Webhooks == nil {
			return ""
		}
		return strings.TrimSpace(r.Webhooks[transport])
	}
	var v string
	switch role {
	case "security":
		v = pick(c.Server.Contact.Security)
	case "abuse":
		if v = pick(c.Server.Contact.Abuse); v == "" {
			v = pick(c.Server.Contact.General)
		}
	case "general":
		v = pick(c.Server.Contact.General)
	case "dpo":
		if v = pick(c.Server.Contact.DPO); v == "" {
			v = pick(c.Server.Contact.General)
		}
	default:
		v = pick(c.Server.Contact.Admin)
	}
	if v != "" {
		return v
	}
	return pick(c.Server.Contact.Admin)
}

// webhookSecretSuffix is appended to a transport name to form the config key
// that stores its per-webhook signing secret (PART 17): webhooks.<name>_secret.
const webhookSecretSuffix = "_secret"

// WebhookTarget is a resolved webhook destination for dispatch: the transport
// adapter name, the destination URL, and the per-webhook signing secret.
type WebhookTarget struct {
	Transport string
	URL       string
	Secret    string
}

// contactRole returns the ContactRole for a role name
// (admin/security/abuse/general/dpo), defaulting to admin for any unknown name.
func (c *Config) contactRole(role string) ContactRole {
	switch role {
	case "security":
		return c.Server.Contact.Security
	case "abuse":
		return c.Server.Contact.Abuse
	case "general":
		return c.Server.Contact.General
	case "dpo":
		return c.Server.Contact.DPO
	default:
		return c.Server.Contact.Admin
	}
}

// WebhookSecret returns the per-webhook signing secret for a role+transport,
// paired with whichever role actually supplies the URL (role-specific value if
// set, else the admin fallback) (PART 17).
func (c *Config) WebhookSecret(role, transport string) string {
	r := c.contactRole(role)
	if r.Webhooks != nil && strings.TrimSpace(r.Webhooks[transport]) != "" {
		return strings.TrimSpace(r.Webhooks[transport+webhookSecretSuffix])
	}
	if c.Server.Contact.Admin.Webhooks != nil {
		return strings.TrimSpace(c.Server.Contact.Admin.Webhooks[transport+webhookSecretSuffix])
	}
	return ""
}

// WebhookTargets returns every configured webhook destination for a role,
// applying the admin-role fallback and pairing each URL with its signing
// secret. `_secret` companion keys are not treated as transports (PART 17).
func (c *Config) WebhookTargets(role string) []WebhookTarget {
	seen := map[string]bool{}
	var out []WebhookTarget
	add := func(r ContactRole) {
		for name := range r.Webhooks {
			if strings.HasSuffix(name, webhookSecretSuffix) {
				continue
			}
			if seen[name] {
				continue
			}
			u := c.ContactWebhook(role, name)
			if strings.TrimSpace(u) == "" {
				continue
			}
			seen[name] = true
			out = append(out, WebhookTarget{Transport: name, URL: u, Secret: c.WebhookSecret(role, name)})
		}
	}
	add(c.contactRole(role))
	// Abuse resolves abuse → general → admin, so enumerate general's transports
	// too before the shared admin fallback (PART 12).
	if role == "abuse" || role == "dpo" {
		add(c.Server.Contact.General)
	}
	add(c.Server.Contact.Admin)
	return out
}

// ensureWebhookSecrets generates a random 32-byte hex signing secret for every
// configured webhook URL that lacks one, storing it in the same webhooks map as
// `<name>_secret`. Reports whether any secret was generated (PART 17).
func (c *Config) ensureWebhookSecrets() (bool, error) {
	generated := false
	roles := []struct {
		name string
		role *ContactRole
	}{
		{"admin", &c.Server.Contact.Admin},
		{"security", &c.Server.Contact.Security},
		{"abuse", &c.Server.Contact.Abuse},
		{"general", &c.Server.Contact.General},
		{"dpo", &c.Server.Contact.DPO},
	}
	for _, item := range roles {
		r := item.role
		if r.Webhooks == nil {
			continue
		}
		for name, url := range r.Webhooks {
			if strings.HasSuffix(name, webhookSecretSuffix) {
				continue
			}
			if strings.TrimSpace(url) == "" {
				continue
			}
			key := name + webhookSecretSuffix
			if strings.TrimSpace(r.Webhooks[key]) != "" {
				continue
			}
			var b [32]byte
			if _, err := crand.Read(b[:]); err != nil {
				return generated, err
			}
			r.Webhooks[key] = fmt.Sprintf("%x", b)
			if c.fieldSources == nil {
				c.fieldSources = make(map[string]string)
			}
			c.fieldSources["server.contact."+item.name+".webhooks."+key] = "generated"
			generated = true
		}
	}
	return generated, nil
}

func (c *Config) loadEnv() {
	// MODE is a runtime variable — always overrides config file (AI.md PART 5).
	// Never baked into the persisted config; only applies at runtime. Processed
	// first so devModeForValidation() reflects it for the DOMAIN check below.
	if v := os.Getenv("MODE"); v != "" {
		c.Server.Mode = v
		c.setFieldSource("server.mode", "MODE")
	}
	if v := os.Getenv("PORT"); v != "" {
		c.Server.Port = v
		c.setFieldSource("server.port", "PORT")
	}
	if v := os.Getenv("LISTEN"); v != "" {
		c.Server.Address = v
		c.setFieldSource("server.address", "LISTEN")
	}
	// DOMAIN is the highest-priority FQDN override. Invalid entries and
	// app-managed overlay hosts are skipped while valid entries keep input order.
	if v := strings.TrimSpace(os.Getenv("DOMAIN")); v != "" {
		invalid := false
		var domains []string
		seen := make(map[string]struct{})
		for _, candidate := range strings.Split(v, ",") {
			candidate = strings.TrimSpace(candidate)
			if candidate == "" {
				continue
			}
			normalized, ok := NormalizeDomainEntry(candidate)
			if !ok {
				invalid = true
				continue
			}
			if normalized != candidate {
				log.Printf("INFO: config: normalized DOMAIN entry %q to %q", candidate, normalized)
			}
			candidate = normalized
			if isOverlayDomainHost(candidate) {
				continue
			}
			if _, exists := seen[candidate]; exists {
				continue
			}
			if IsValidHost(candidate, c.devModeForValidation(), projectName) {
				seen[candidate] = struct{}{}
				domains = append(domains, candidate)
				continue
			}
			invalid = true
		}
		c.Server.Domains = domains
		c.Server.Domain = ""
		if len(domains) > 0 {
			c.Server.Domain = domains[0]
			c.setFieldSource("server.fqdn", "DOMAIN")
		}
		if invalid {
			log.Printf("config: warning: one or more DOMAIN entries failed host validation for mode %q; ignored", c.Server.Mode)
		}
	}
}

func (c *Config) setFieldSource(key, source string) {
	if c.fieldSources == nil {
		c.fieldSources = make(map[string]string)
	}
	c.fieldSources[key] = source
}

func applyInitOnlyEnvironment(c *Config, source string) {
	if value := os.Getenv("APPLICATION_NAME"); value != "" {
		c.Server.Branding.Title = value
		c.setFieldSource("server.branding.title", source)
	}
	if value := os.Getenv("APPLICATION_TAGLINE"); value != "" {
		c.Server.Branding.Tagline = value
		c.setFieldSource("server.branding.tagline", source)
	}
	if value := os.Getenv("SMTP_HOST"); value != "" {
		c.Server.Notifications.Email.SMTP.Host = value
		c.setFieldSource("server.notifications.email.smtp.host", source)
	}
	if value := os.Getenv("SMTP_PORT"); value != "" {
		if port, err := strconv.Atoi(value); err == nil && port > 0 && port <= 65535 {
			c.Server.Notifications.Email.SMTP.Port = port
			c.setFieldSource("server.notifications.email.smtp.port", source)
		}
	}
	if value := os.Getenv("SMTP_USERNAME"); value != "" {
		c.Server.Notifications.Email.SMTP.Username = value
		c.setFieldSource("server.notifications.email.smtp.username", source)
	}
	if value := os.Getenv("SMTP_PASSWORD"); value != "" {
		c.Server.Notifications.Email.SMTP.Password = value
		c.setFieldSource("server.notifications.email.smtp.password", "secrets.yml")
	}
	if value := os.Getenv("SMTP_TLS"); value != "" {
		c.Server.Notifications.Email.SMTP.TLS = value
		c.setFieldSource("server.notifications.email.smtp.tls", source)
	}
	if value := os.Getenv("SMTP_FROM_NAME"); value != "" {
		c.Server.Notifications.Email.From.Name = value
		c.setFieldSource("server.notifications.email.from.name", source)
	}
	if value := os.Getenv("SMTP_FROM_EMAIL"); value != "" {
		c.Server.Notifications.Email.From.Email = value
		c.setFieldSource("server.notifications.email.from.email", source)
	}
	if value := os.Getenv("I2P_ENABLED"); value != "" {
		if IsTruthy(value) || IsFalsy(value) {
			c.Server.I2P.Enabled = ParseBoolOrDefault("I2P_ENABLED", value, c.Server.I2P.Enabled)
			c.setFieldSource("server.i2p.enabled", source)
		} else {
			ParseBoolOrDefault("I2P_ENABLED", value, c.Server.I2P.Enabled)
		}
	}
}

// validateLogFile normalizes one server.logs.* block in place: blank fields
// take the default, unknown formats and unparseable rotate/keep policies warn
// and default. formats lists the values valid for this file type.
func validateLogFile(name string, c *LogFileConfig, def LogFileConfig, formats ...string) {
	if strings.TrimSpace(c.Filename) == "" {
		c.Filename = def.Filename
	}
	c.Format = strings.ToLower(strings.TrimSpace(c.Format))
	if c.Format == "" {
		c.Format = def.Format
	}
	valid := false
	for _, f := range formats {
		if c.Format == f {
			valid = true
			break
		}
	}
	if !valid {
		log.Printf("[config] WARNING: invalid %s.format %q, using default %q",
			name, c.Format, def.Format)
		c.Format = def.Format
	}
	if strings.TrimSpace(c.Rotate) == "" {
		c.Rotate = def.Rotate
	}
	if _, err := logging.ParseRotate(c.Rotate); err != nil {
		log.Printf("[config] WARNING: invalid %s.rotate %q, using default %q",
			name, c.Rotate, def.Rotate)
		c.Rotate = def.Rotate
	}
	if strings.TrimSpace(c.Keep) == "" {
		c.Keep = def.Keep
	}
	if _, err := logging.ParseKeep(c.Keep); err != nil {
		log.Printf("[config] WARNING: invalid %s.keep %q, using default %q",
			name, c.Keep, def.Keep)
		c.Keep = def.Keep
	}
}

// Validate checks all config values, replaces invalid ones with defaults, and
// logs a warning for each replacement. It never returns an error; the server
// must always start with sane defaults even if the config file is malformed (PART 12).
func Validate(cfg *Config) {
	d := DefaultConfig()
	trusted := cfg.Server.TrustedProxies.Additional[:0]
	for _, entry := range cfg.Server.TrustedProxies.Additional {
		entry = strings.TrimSpace(entry)
		valid := false
		if ip := net.ParseIP(entry); ip != nil {
			valid = true
		} else if _, network, err := net.ParseCIDR(entry); err == nil && network != nil {
			valid = true
		}
		if !valid {
			log.Printf("[config] WARNING: invalid proxy.trusted entry %q; only IP addresses and CIDRs are accepted", entry)
			continue
		}
		trusted = append(trusted, entry)
	}
	cfg.Server.TrustedProxies.Additional = trusted
	if cfg.Server.URLDetection.MinSamples < 1 || cfg.Server.URLDetection.MinSamples > 1000 {
		log.Printf("[config] WARNING: invalid url_detection.min_samples %d, using default %d", cfg.Server.URLDetection.MinSamples, d.Server.URLDetection.MinSamples)
		cfg.Server.URLDetection.MinSamples = d.Server.URLDetection.MinSamples
	}
	if cfg.Server.URLDetection.SampleWindow < time.Minute || cfg.Server.URLDetection.SampleWindow > 24*time.Hour {
		log.Printf("[config] WARNING: invalid url_detection.sample_window %s, using default %s", cfg.Server.URLDetection.SampleWindow, d.Server.URLDetection.SampleWindow)
		cfg.Server.URLDetection.SampleWindow = d.Server.URLDetection.SampleWindow
	}
	ipHeader := strings.TrimSpace(cfg.Server.TrustedProxies.IPHeader)
	if !validProxyIPHeader(ipHeader) {
		log.Printf("[config] WARNING: invalid proxy.ip_header %q, using default %q", cfg.Server.TrustedProxies.IPHeader, d.Server.TrustedProxies.IPHeader)
		cfg.Server.TrustedProxies.IPHeader = d.Server.TrustedProxies.IPHeader
	} else {
		cfg.Server.TrustedProxies.IPHeader = ipHeader
	}
	validateGeoIPContentRestrictions(&cfg.Server.GeoIP)
	validateLocalizedBranding(&cfg.Server.Branding, cfg.Server.I18n)
	if accent := strings.TrimSpace(cfg.Web.UI.Accent); accent != "" && !regexp.MustCompile(`^#[0-9a-fA-F]{6}$`).MatchString(accent) {
		log.Printf("[config] WARNING: invalid web.ui.accent %q ignored", accent)
		cfg.Web.UI.Accent = ""
	}
	for id, task := range cfg.Server.Scheduler.Tasks {
		if task.Timeout == "" {
			continue
		}
		duration, err := time.ParseDuration(task.Timeout)
		if err != nil || duration <= 0 {
			log.Printf("[config] WARNING: invalid scheduler.tasks.%s.timeout %q, using default 1h", id, task.Timeout)
			task.Timeout = "1h"
			cfg.Server.Scheduler.Tasks[id] = task
		}
	}
	prefix, prefixErr := paths.SafePath(cfg.Server.BaseURL)
	if prefixErr != nil {
		log.Printf("[config] WARNING: invalid server.baseurl %q, using default %q", cfg.Server.BaseURL, d.Server.BaseURL)
		cfg.Server.BaseURL = d.Server.BaseURL
	} else if prefix == "" {
		cfg.Server.BaseURL = "/"
	} else {
		cfg.Server.BaseURL = "/" + prefix
	}
	cfg.Server.Maintenance.SelfHealing.Enabled = true
	validateToastConfig(&cfg.Server.Notifications.WebUI, d.Server.Notifications.WebUI)
	validateDatabaseErrorConfig(&cfg.Server.Notifications.DatabaseError, d.Server.Notifications.DatabaseError)
	if cfg.Server.Tokens.MaxLinked <= 0 {
		log.Printf("[config] WARNING: invalid token.max_linked %d, using default %d", cfg.Server.Tokens.MaxLinked, d.Server.Tokens.MaxLinked)
		cfg.Server.Tokens.MaxLinked = d.Server.Tokens.MaxLinked
	}
	if cfg.Server.Tokens.IdlePurgeDays < 0 {
		log.Printf("[config] WARNING: invalid token.idle_purge_days %d, using default 0", cfg.Server.Tokens.IdlePurgeDays)
		cfg.Server.Tokens.IdlePurgeDays = 0
	}
	if age, ok := ownerCookieMaxAge(cfg.Server.Tokens.CookieMaxAge); !ok || age <= 0 {
		log.Printf("[config] WARNING: invalid token.cookie_max_age %q, using default %s", cfg.Server.Tokens.CookieMaxAge, d.Server.Tokens.CookieMaxAge)
		cfg.Server.Tokens.CookieMaxAge = d.Server.Tokens.CookieMaxAge
	}

	validateRestoreLimits(&cfg.Server.Restore)
	validateDebugConfig(&cfg.Server.Debug)
	validateReportsConfig(&cfg.Web.Reports)
	validateKeyservers(&cfg.Web.Security.Keyservers)
	validateHeadersConfig(&cfg.Web.Headers)
	if cfg.Web.CSP.ReportsSampleRate < 0 || cfg.Web.CSP.ReportsSampleRate > 1 {
		log.Printf("[config] WARNING: invalid web.csp.reports_sample_rate %v, using default 1.0", cfg.Web.CSP.ReportsSampleRate)
		cfg.Web.CSP.ReportsSampleRate = 1.0
	}
	validateSitemapConfig(&cfg.Server.SEO.Sitemap)
	validateFeedConfig(&cfg.Server.SEO.Feed)
	validateSEOConfig(&cfg.Server.SEO, d.Server.SEO)
	validateUpdate(&cfg.Server.Update)
	validateI18n(&cfg.Server.I18n)
	validateBackupRetention(&cfg.Server.Backup.Retention)
	if cfg.Server.Compression.Level < 1 || cfg.Server.Compression.Level > 9 {
		log.Printf("[config] WARNING: invalid compression.level %d, using default 5", cfg.Server.Compression.Level)
		cfg.Server.Compression.Level = 5
	}
	if len(cfg.Server.Compression.Types) == 0 {
		cfg.Server.Compression.Types = d.Server.Compression.Types
	}

	if cfg.Server.Security.Reports.RetentionDays < 1 {
		log.Printf("[config] WARNING: invalid security.reports.retention_days %d, using default %d", cfg.Server.Security.Reports.RetentionDays, d.Server.Security.Reports.RetentionDays)
		cfg.Server.Security.Reports.RetentionDays = d.Server.Security.Reports.RetentionDays
	}

	// Database aliases normalize to the actual database/sql driver name.
	switch strings.ToLower(strings.TrimSpace(cfg.Server.Database.Type)) {
	case "", "sqlite", "sqlite2", "sqlite3":
		cfg.Server.Database.Type = "sqlite"
	case "libsql", "turso":
		cfg.Server.Database.Type = "libsql"
	case "postgres", "pgsql", "postgresql", "pgx":
		cfg.Server.Database.Type = "pgx"
	case "mysql", "mariadb":
		cfg.Server.Database.Type = "mysql"
	case "mssql", "sqlserver":
		cfg.Server.Database.Type = "sqlserver"
	default:
		log.Printf("[config] WARNING: invalid db.driver %q, using default %q",
			cfg.Server.Database.Type, d.Server.Database.Type)
		cfg.Server.Database.Type = d.Server.Database.Type
	}
	if isSQLDatabaseDriver(cfg.Server.Database.Type) {
		if strings.TrimSpace(cfg.Server.Database.Host) == "" {
			cfg.Server.Database.Host = "localhost"
		}
		if strings.TrimSpace(cfg.Server.Database.Name) == "" {
			cfg.Server.Database.Name = projectName
		}
		if strings.TrimSpace(cfg.Server.Database.Username) == "" {
			cfg.Server.Database.Username = projectName
		}
	}

	// Database pool: a non-positive value is invalid, so warn and substitute the
	// default rather than handing sql.DB an unbounded pool (AI.md PART 10).
	if cfg.Server.Database.Pool.MaxOpen <= 0 {
		if cfg.Server.Database.Pool.MaxOpen != 0 {
			log.Printf("[config] WARNING: invalid db.pool.max_open %d, using default %d",
				cfg.Server.Database.Pool.MaxOpen, d.Server.Database.Pool.MaxOpen)
		}
		cfg.Server.Database.Pool.MaxOpen = d.Server.Database.Pool.MaxOpen
	}
	if cfg.Server.Database.Pool.MaxIdle <= 0 {
		if cfg.Server.Database.Pool.MaxIdle != 0 {
			log.Printf("[config] WARNING: invalid db.pool.max_idle %d, using default %d",
				cfg.Server.Database.Pool.MaxIdle, d.Server.Database.Pool.MaxIdle)
		}
		cfg.Server.Database.Pool.MaxIdle = d.Server.Database.Pool.MaxIdle
	}
	if cfg.Server.Database.Pool.MaxIdle > cfg.Server.Database.Pool.MaxOpen {
		cfg.Server.Database.Pool.MaxIdle = cfg.Server.Database.Pool.MaxOpen
	}
	if cfg.Server.Database.Pool.MaxLifetime <= 0 {
		if cfg.Server.Database.Pool.MaxLifetime != 0 {
			log.Printf("[config] WARNING: invalid db.pool.max_lifetime %s, using default %s",
				cfg.Server.Database.Pool.MaxLifetime, d.Server.Database.Pool.MaxLifetime)
		}
		cfg.Server.Database.Pool.MaxLifetime = d.Server.Database.Pool.MaxLifetime
	}
	if cfg.Server.Database.Pool.MaxIdleTime <= 0 {
		if cfg.Server.Database.Pool.MaxIdleTime != 0 {
			log.Printf("[config] WARNING: invalid db.pool.max_idle_time %s, using default %s",
				cfg.Server.Database.Pool.MaxIdleTime, d.Server.Database.Pool.MaxIdleTime)
		}
		cfg.Server.Database.Pool.MaxIdleTime = d.Server.Database.Pool.MaxIdleTime
	}

	// Limits: timeouts must be parseable and positive.
	for _, pair := range []struct {
		name *string
		def  string
	}{
		{&cfg.Server.Limits.ReadTimeout, d.Server.Limits.ReadTimeout},
		{&cfg.Server.Limits.WriteTimeout, d.Server.Limits.WriteTimeout},
		{&cfg.Server.Limits.IdleTimeout, d.Server.Limits.IdleTimeout},
	} {
		if dur, err := time.ParseDuration(*pair.name); err != nil || dur <= 0 {
			log.Printf("[config] WARNING: invalid timeout %q, using default %s", *pair.name, pair.def)
			*pair.name = pair.def
		}
	}

	// Limits: max body size must be positive.
	if cfg.Server.Limits.MaxBodySize <= 0 {
		log.Printf("[config] WARNING: invalid max_body_size %d, using default %d",
			cfg.Server.Limits.MaxBodySize, d.Server.Limits.MaxBodySize)
		cfg.Server.Limits.MaxBodySize = d.Server.Limits.MaxBodySize
	}
	if limit := cfg.Server.Limits.MaxActiveRequests; limit != nil && (*limit < 1 || *limit > 65536) {
		log.Printf("[config] WARNING: invalid limit.max_active_requests %d, using the CPU-scaled default", *limit)
		cfg.Server.Limits.MaxActiveRequests = nil
	}

	// Termbin: when enabled, port/size/timeout must be sane.
	if cfg.Server.Termbin.Enabled {
		if cfg.Server.Termbin.Port <= 0 || cfg.Server.Termbin.Port > 65535 {
			log.Printf("[config] WARNING: invalid termbin.port %d, using default %d",
				cfg.Server.Termbin.Port, d.Server.Termbin.Port)
			cfg.Server.Termbin.Port = d.Server.Termbin.Port
		}
		if cfg.Server.Termbin.MaxSize <= 0 {
			log.Printf("[config] WARNING: invalid termbin.max_size %d, using default %d",
				cfg.Server.Termbin.MaxSize, d.Server.Termbin.MaxSize)
			cfg.Server.Termbin.MaxSize = d.Server.Termbin.MaxSize
		}
		if dur, err := time.ParseDuration(cfg.Server.Termbin.Timeout); err != nil || dur <= 0 {
			log.Printf("[config] WARNING: invalid termbin.timeout %q, using default %s",
				cfg.Server.Termbin.Timeout, d.Server.Termbin.Timeout)
			cfg.Server.Termbin.Timeout = d.Server.Termbin.Timeout
		}
	}

	// Contact page captcha must be one of the supported challenge types.
	switch cfg.Server.Pages.Contact.Captcha {
	case "simple", "recaptcha", "hcaptcha":
	default:
		log.Printf("[config] WARNING: invalid pages.contact.captcha %q, using default %q",
			cfg.Server.Pages.Contact.Captcha, d.Server.Pages.Contact.Captcha)
		cfg.Server.Pages.Contact.Captcha = d.Server.Pages.Contact.Captcha
	}
	if cfg.Server.Pages.Contact.SuccessMessage == "" {
		cfg.Server.Pages.Contact.SuccessMessage = d.Server.Pages.Contact.SuccessMessage
	}
	contactSpam := &cfg.Server.Pages.Contact.Antispam
	defaultContactSpam := d.Server.Pages.Contact.Antispam
	if _, err := time.ParseDuration(contactSpam.Window); contactSpam.Window != "" && err != nil {
		contactSpam.Window = defaultContactSpam.Window
	}
	if contactSpam.MinFillSeconds < 0 {
		contactSpam.MinFillSeconds = defaultContactSpam.MinFillSeconds
	}
	if contactSpam.MaxAgeSeconds < 0 || (contactSpam.MaxAgeSeconds > 0 && contactSpam.MinFillSeconds > 0 && contactSpam.MaxAgeSeconds <= contactSpam.MinFillSeconds) {
		contactSpam.MaxAgeSeconds = defaultContactSpam.MaxAgeSeconds
	}
	for _, pair := range []struct {
		value *int
		def   int
	}{
		{&contactSpam.PerIP, defaultContactSpam.PerIP},
		{&contactSpam.PerEmail, defaultContactSpam.PerEmail},
		{&contactSpam.Global, defaultContactSpam.Global},
		{&contactSpam.MaxLinks, defaultContactSpam.MaxLinks},
		{&contactSpam.Strikes, defaultContactSpam.Strikes},
		{&contactSpam.BanHours, defaultContactSpam.BanHours},
		{&contactSpam.DuplicateWindowHours, defaultContactSpam.DuplicateWindowHours},
		{&contactSpam.ReviewMinSeconds, defaultContactSpam.ReviewMinSeconds},
		{&contactSpam.ReviewMaxSeconds, defaultContactSpam.ReviewMaxSeconds},
	} {
		if *pair.value < 0 {
			*pair.value = pair.def
		}
	}
	if contactSpam.ReviewMaxSeconds > 0 && contactSpam.ReviewMinSeconds > contactSpam.ReviewMaxSeconds {
		contactSpam.ReviewMaxSeconds = defaultContactSpam.ReviewMaxSeconds
	}

	// Branding and the default theme are part of the merged configuration.
	if cfg.Web.UI.Theme == "" {
		cfg.Web.UI.Theme = d.Web.UI.Theme
	}
	switch cfg.Web.UI.Theme {
	case "dark", "light", "auto":
	default:
		log.Printf("[config] WARNING: invalid web.ui.theme %q, using default \"dark\"", cfg.Web.UI.Theme)
		cfg.Web.UI.Theme = d.Web.UI.Theme
	}
	cfg.Web.Theme = cfg.Web.UI.Theme
	cfg.Web.SiteTitle = cfg.Server.Branding.EffectiveTitle()

	// Announcement type must be one of the valid values (AI.md 22527); an
	// entry with a blank/missing ID cannot be dismissed or matched against the
	// dismissed_announcements cookie, so it is dropped with a warning rather
	// than rendered forever.
	validAnnouncements := cfg.Web.Announcements.Messages[:0]
	for _, m := range cfg.Web.Announcements.Messages {
		if strings.TrimSpace(m.ID) == "" {
			log.Printf("[config] WARNING: web.announcements.messages entry with empty id skipped")
			continue
		}
		switch m.Type {
		case "info", "warning", "error", "success":
		default:
			log.Printf("[config] WARNING: invalid web.announcements.messages[%q].type %q, using default \"info\"", m.ID, m.Type)
			m.Type = "info"
		}
		validAnnouncements = append(validAnnouncements, m)
	}
	cfg.Web.Announcements.Messages = validAnnouncements

	// Rate limiting is always active. Invalid or zero limits fall back to the
	// documented defaults instead of disabling an abuse control.
	for name, pair := range map[string]struct {
		actual       *RateLimitEndpoint
		defaultValue RateLimitEndpoint
	}{
		"read":   {&cfg.Server.RateLimit.Read, d.Server.RateLimit.Read},
		"write":  {&cfg.Server.RateLimit.Write, d.Server.RateLimit.Write},
		"health": {&cfg.Server.RateLimit.Health, d.Server.RateLimit.Health},
		"strict": {&cfg.Server.RateLimit.Strict, d.Server.RateLimit.Strict},
	} {
		if pair.actual.Requests <= 0 || pair.actual.Window <= 0 {
			log.Printf("[config] WARNING: invalid limit.%s settings, using defaults", name)
			*pair.actual = pair.defaultValue
		}
	}
	if cfg.Server.RateLimit.AuthFailures.Requests <= 0 || cfg.Server.RateLimit.AuthFailures.Window <= 0 {
		log.Printf("[config] WARNING: invalid limit.auth_failures settings, using defaults")
		cfg.Server.RateLimit.AuthFailures = d.Server.RateLimit.AuthFailures
	}
	if cfg.Server.RateLimit.AuthFailures.PrefixRequests <= 0 {
		log.Printf("[config] WARNING: invalid limit.auth_failures.prefix_requests, using default %d", d.Server.RateLimit.AuthFailures.PrefixRequests)
		cfg.Server.RateLimit.AuthFailures.PrefixRequests = d.Server.RateLimit.AuthFailures.PrefixRequests
	}
	if cfg.Server.RateLimit.AuthFailures.GlobalRequests <= 0 {
		log.Printf("[config] WARNING: invalid limit.auth_failures.global_requests, using default %d", d.Server.RateLimit.AuthFailures.GlobalRequests)
		cfg.Server.RateLimit.AuthFailures.GlobalRequests = d.Server.RateLimit.AuthFailures.GlobalRequests
	}
	if cfg.Server.RateLimit.GlobalBurst <= 0 {
		log.Printf("[config] WARNING: invalid limit.global_burst, using default %d", d.Server.RateLimit.GlobalBurst)
		cfg.Server.RateLimit.GlobalBurst = d.Server.RateLimit.GlobalBurst
	}

	// Paste size must be a valid human-readable size ("10mb", "1gb", ...); zero
	// or negative is allowed and means unlimited.
	if !cfg.Paste.maxSizeBytesEnvSet {
		if n, err := ParseSize(cfg.Paste.MaxSize, d.Paste.MaxSizeBytes); err != nil {
			log.Printf("[config] WARNING: invalid paste.max_size %q, using default %s",
				cfg.Paste.MaxSize, d.Paste.MaxSize)
			cfg.Paste.MaxSize = d.Paste.MaxSize
			cfg.Paste.MaxSizeBytes = d.Paste.MaxSizeBytes
		} else {
			cfg.Paste.MaxSizeBytes = n
		}
	}

	// Cache TTL and timeout must be parseable.
	for _, pair := range []struct {
		name *string
		def  string
	}{
		{&cfg.Server.Cache.Timeout, d.Server.Cache.Timeout},
		{&cfg.Server.Cache.TTL, d.Server.Cache.TTL},
	} {
		if dur, err := time.ParseDuration(*pair.name); err != nil || dur <= 0 {
			log.Printf("[config] WARNING: invalid cache duration %q, using default %s",
				*pair.name, pair.def)
			*pair.name = pair.def
		}
	}

	// Logging level must be a known value.
	switch cfg.Server.Logging.Level {
	case "debug", "info", "warn", "error":
	default:
		log.Printf("[config] WARNING: invalid logging.level %q, using default \"warn\"",
			cfg.Server.Logging.Level)
		cfg.Server.Logging.Level = "warn"
	}
	if cfg.Server.Logging.Defaults.Rotate == "" {
		cfg.Server.Logging.Defaults.Rotate = d.Server.Logging.Defaults.Rotate
	}
	if cfg.Server.Logging.Defaults.Keep == "" {
		cfg.Server.Logging.Defaults.Keep = d.Server.Logging.Defaults.Keep
	}
	logDefaults := cfg.Server.Logging.Defaults
	for path, file := range map[string]*LogFileConfig{
		"server.logs.access":   (*LogFileConfig)(nil),
		"server.logs.server":   &cfg.Server.Logging.Server,
		"server.logs.error":    &cfg.Server.Logging.Error,
		"server.logs.app":      &cfg.Server.Logging.App,
		"server.logs.auth":     &cfg.Server.Logging.Auth,
		"server.logs.security": &cfg.Server.Logging.Security,
	} {
		if path == "server.logs.access" {
			if cfg.SourceFile(path+".custom") == "" {
				cfg.Server.Logging.Access.Custom = logDefaults.Custom
			}
			if cfg.SourceFile(path+".rotate") == "" {
				cfg.Server.Logging.Access.Rotate = logDefaults.Rotate
			}
			if cfg.SourceFile(path+".keep") == "" {
				cfg.Server.Logging.Access.Keep = logDefaults.Keep
			}
			continue
		}
		if file == nil {
			continue
		}
		if cfg.SourceFile(path+".custom") == "" {
			file.Custom = logDefaults.Custom
		}
		if cfg.SourceFile(path+".rotate") == "" {
			file.Rotate = logDefaults.Rotate
		}
		if cfg.SourceFile(path+".keep") == "" {
			file.Keep = logDefaults.Keep
		}
	}
	if cfg.SourceFile("server.logs.debug.custom") == "" {
		cfg.Server.Logging.Debug.Custom = logDefaults.Custom
	}
	if cfg.SourceFile("server.logs.debug.rotate") == "" {
		cfg.Server.Logging.Debug.Rotate = logDefaults.Rotate
	}
	if cfg.SourceFile("server.logs.debug.keep") == "" {
		cfg.Server.Logging.Debug.Keep = logDefaults.Keep
	}

	// Per-file log settings: blank filename/format/rotate/keep fall back to
	// the defaults; unknown formats warn and default (never fail startup).
	accessAsFile := LogFileConfig{
		Filename: cfg.Server.Logging.Access.Filename,
		Format:   cfg.Server.Logging.Access.Format,
		Custom:   cfg.Server.Logging.Access.Custom,
		Rotate:   cfg.Server.Logging.Access.Rotate,
		Keep:     cfg.Server.Logging.Access.Keep,
	}
	validateLogFile("logs.access", &accessAsFile, LogFileConfig{
		Filename: d.Server.Logging.Access.Filename,
		Format:   d.Server.Logging.Access.Format,
		Custom:   d.Server.Logging.Access.Custom,
		Rotate:   d.Server.Logging.Access.Rotate,
		Keep:     d.Server.Logging.Access.Keep,
	}, "apache", "nginx", "json", "custom")
	cfg.Server.Logging.Access.Filename = accessAsFile.Filename
	cfg.Server.Logging.Access.Format = accessAsFile.Format
	cfg.Server.Logging.Access.Custom = accessAsFile.Custom
	cfg.Server.Logging.Access.Rotate = accessAsFile.Rotate
	cfg.Server.Logging.Access.Keep = accessAsFile.Keep
	validateLogFile("logs.server", &cfg.Server.Logging.Server, d.Server.Logging.Server,
		"text", "json")
	validateLogFile("logs.error", &cfg.Server.Logging.Error, d.Server.Logging.Error,
		"text", "json")
	validateLogFile("logs.app", &cfg.Server.Logging.App, d.Server.Logging.App,
		"logfmt", "json")
	validateLogFile("logs.auth", &cfg.Server.Logging.Auth, d.Server.Logging.Auth,
		"syslog", "json")
	validateLogFile("logs.security", &cfg.Server.Logging.Security, d.Server.Logging.Security,
		"fail2ban", "syslog", "cef", "json", "text")
	debugAsFile := LogFileConfig{
		Filename: cfg.Server.Logging.Debug.Filename,
		Format:   cfg.Server.Logging.Debug.Format,
		Custom:   cfg.Server.Logging.Debug.Custom,
		Rotate:   cfg.Server.Logging.Debug.Rotate,
		Keep:     cfg.Server.Logging.Debug.Keep,
	}
	validateLogFile("logs.debug", &debugAsFile, LogFileConfig{
		Filename: d.Server.Logging.Debug.Filename,
		Format:   d.Server.Logging.Debug.Format,
		Rotate:   d.Server.Logging.Debug.Rotate,
		Keep:     d.Server.Logging.Debug.Keep,
	}, "text", "json")
	cfg.Server.Logging.Debug.Filename = debugAsFile.Filename
	cfg.Server.Logging.Debug.Format = debugAsFile.Format
	cfg.Server.Logging.Debug.Rotate = debugAsFile.Rotate
	cfg.Server.Logging.Debug.Keep = debugAsFile.Keep
	validateRemoteLogging(cfg)

	// Consent banner position must be top or bottom.
	switch cfg.Server.Privacy.Consent.Position {
	case "top", "bottom":
	default:
		log.Printf("[config] WARNING: invalid privacy.consent.position %q, using default %q",
			cfg.Server.Privacy.Consent.Position, d.Server.Privacy.Consent.Position)
		cfg.Server.Privacy.Consent.Position = d.Server.Privacy.Consent.Position
	}
	// Fall back to default text for any blank consent-banner field.
	for _, pair := range []struct {
		val *string
		def string
	}{
		{&cfg.Server.Privacy.Consent.Message, d.Server.Privacy.Consent.Message},
		{&cfg.Server.Privacy.Consent.MessageIfSold, d.Server.Privacy.Consent.MessageIfSold},
		{&cfg.Server.Privacy.Consent.Policy.Text, d.Server.Privacy.Consent.Policy.Text},
		{&cfg.Server.Privacy.Consent.Policy.URL, d.Server.Privacy.Consent.Policy.URL},
		{&cfg.Server.Privacy.Consent.Policy.Version, d.Server.Privacy.Consent.Policy.Version},
		{&cfg.Server.Privacy.Consent.Buttons.Decline, d.Server.Privacy.Consent.Buttons.Decline},
		{&cfg.Server.Privacy.Consent.Buttons.Accept, d.Server.Privacy.Consent.Buttons.Accept},
		{&cfg.Server.Privacy.Consent.PreferencesText, d.Server.Privacy.Consent.PreferencesText},
	} {
		if strings.TrimSpace(*pair.val) == "" {
			*pair.val = pair.def
		}
	}

	// Analytics configuration must be valid; on error warn and disable tracking
	// (warn-and-default: never fail startup, PART 5).
	if err := ValidateTracking(&cfg.Tracking); err != nil {
		log.Printf("[config] WARNING: invalid tracking (%v), disabling analytics", err)
		cfg.Tracking = TrackingConfig{}
	}

	// Footer custom HTML must survive sanitization; content that sanitizes
	// down to nothing is a configuration error, so warn and fall back to the
	// default (empty = built-in branding) rather than silently rendering
	// nothing (PART 16 Custom HTML Validation, warn-and-default per PART 5).
	if _, err := ValidateFooterHTML(cfg.Web.Footer.CustomHTML); err != nil {
		log.Printf("[config] WARNING: invalid web.footer.custom_html (%v), using default branding", err)
		cfg.Web.Footer.CustomHTML = d.Web.Footer.CustomHTML
	}
}

func validProxyIPHeader(name string) bool {
	if strings.EqualFold(name, "auto") {
		return true
	}
	if len(name) < 1 || len(name) > 64 {
		return false
	}
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("!#$%&'*+-.^_`|~", r) {
			return false
		}
	}
	return true
}

func validateLocalizedBranding(branding *BrandingConfig, settings I18nConfig) {
	allowed := make(map[string]bool, len(settings.AvailableLanguages))
	for _, lang := range settings.AvailableLanguages {
		allowed[strings.ToLower(strings.TrimSpace(lang))] = true
	}
	filter := func(field string, value any) any {
		if _, ok := value.(string); ok {
			return value
		}
		entries := brandingTextMap(value)
		keys := make([]string, 0, len(entries))
		for key := range entries {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		filtered := make(map[string]string, len(entries))
		for _, key := range keys {
			language := strings.ToLower(strings.TrimSpace(key))
			if !allowed[language] {
				log.Printf("[config] WARNING: unsupported %s language key %q ignored", field, key)
				continue
			}
			filtered[language] = entries[key]
		}
		return filtered
	}
	branding.Tagline = filter("server.branding.tagline", branding.Tagline)
	branding.Description = filter("server.branding.description", branding.Description)
}

func validateLibSQLHTTPURL(driver, rawURL string) error {
	if !strings.EqualFold(strings.TrimSpace(driver), "libsql") && !strings.EqualFold(strings.TrimSpace(driver), "turso") {
		return nil
	}
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("db.url: invalid connection URL")
	}
	if !strings.EqualFold(parsed.Scheme, "http") {
		return nil
	}
	host := parsed.Hostname()
	if host == "" {
		return fmt.Errorf("db.url: http:// requires a loopback or private-network host")
	}
	allowed := func(ip net.IP) bool {
		return ip != nil && (ip.IsLoopback() || ip.IsPrivate())
	}
	if ip := net.ParseIP(host); ip != nil {
		if allowed(ip) {
			return nil
		}
		return fmt.Errorf("db.url: http:// is allowed only for loopback or private-network hosts")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(addresses) == 0 {
		return fmt.Errorf("db.url: http:// host must resolve only to loopback or private-network addresses")
	}
	for _, address := range addresses {
		if !allowed(address.IP) {
			return fmt.Errorf("db.url: http:// host must resolve only to loopback or private-network addresses")
		}
	}
	return nil
}

func validateGeoIPContentRestrictions(cfg *GeoIPConfig) {
	if cfg.ContentRestrictions == nil {
		cfg.ContentRestrictions = map[string][]string{}
		return
	}
	for selector, ids := range cfg.ContentRestrictions {
		countrySelector := len(selector) == 2 && selector[0] >= 'A' && selector[0] <= 'Z' && selector[1] >= 'A' && selector[1] <= 'Z'
		if selector != "UNKNOWN" && selector != "TOR" && !countrySelector {
			log.Printf("[config] WARNING: invalid geoip.content_restrictions selector %q; ignoring it", selector)
			delete(cfg.ContentRestrictions, selector)
			continue
		}
		valid := ids[:0]
		for _, id := range ids {
			resourceType, canonicalID, found := strings.Cut(id, ":")
			if !found || resourceType != "paste" || !validGeoIPCanonicalID(canonicalID) {
				log.Printf("[config] WARNING: invalid geoip.content_restrictions ID %q; ignoring it", id)
				continue
			}
			valid = append(valid, id)
		}
		cfg.ContentRestrictions[selector] = valid
	}
}

func validGeoIPCanonicalID(id string) bool {
	if id == "" {
		return false
	}
	for _, c := range id {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-._~", c) {
			continue
		}
		return false
	}
	return true
}

func validateKeyservers(keyservers *[]string) {
	seen := make(map[string]struct{}, len(*keyservers))
	valid := make([]string, 0, len(*keyservers))
	for _, host := range *keyservers {
		if !validKeyserverHost(host) {
			log.Printf("[config] WARNING: invalid web.security.keyservers host %q; ignoring", host)
			continue
		}
		host = strings.ToLower(host)
		if _, ok := seen[host]; ok {
			continue
		}
		seen[host] = struct{}{}
		valid = append(valid, host)
	}
	*keyservers = valid
}

func validKeyserverHost(host string) bool {
	if host == "" || strings.TrimSpace(host) != host || len(host) > 253 || net.ParseIP(host) != nil {
		return false
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' {
				return false
			}
		}
	}
	return true
}

func validateToastConfig(c *ToastConfig, defaults ToastConfig) {
	switch c.Position {
	case "top-right", "top-left", "bottom-right", "bottom-left":
	default:
		log.Printf("[config] WARNING: invalid notify.webui.position %q, using default %q", c.Position, defaults.Position)
		c.Position = defaults.Position
	}
	if c.Duration < 0 || c.Duration > 3600 {
		log.Printf("[config] WARNING: invalid notify.webui.duration %d, using default %d", c.Duration, defaults.Duration)
		c.Duration = defaults.Duration
	}
	if c.WarningDuration < 0 || c.WarningDuration > 3600 {
		log.Printf("[config] WARNING: invalid notify.webui.warning_duration %d, using default %d", c.WarningDuration, defaults.WarningDuration)
		c.WarningDuration = defaults.WarningDuration
	}
}

func validateDatabaseErrorConfig(c *DatabaseErrorConfig, defaults DatabaseErrorConfig) {
	if c.Failures < 1 || c.Failures > 100 {
		log.Printf("[config] WARNING: invalid notify.database_error.failures %d, using default %d", c.Failures, defaults.Failures)
		c.Failures = defaults.Failures
	}
	if interval, err := time.ParseDuration(strings.TrimSpace(c.CheckInterval)); err != nil || interval <= 0 {
		log.Printf("[config] WARNING: invalid notify.database_error.check_interval %q, using default %q", c.CheckInterval, defaults.CheckInterval)
		c.CheckInterval = defaults.CheckInterval
	}
	if repeat, err := time.ParseDuration(strings.TrimSpace(c.Repeat)); err != nil || repeat <= 0 {
		log.Printf("[config] WARNING: invalid notify.database_error.repeat %q, using default %q", c.Repeat, defaults.Repeat)
		c.Repeat = defaults.Repeat
	}
}

func ownerCookieMaxAge(value string) (time.Duration, bool) {
	if strings.HasSuffix(value, "y") || strings.HasSuffix(value, "d") {
		unit := value[len(value)-1]
		n, err := strconv.Atoi(value[:len(value)-1])
		if err != nil || n <= 0 || n > 36500 {
			return 0, false
		}
		days := int64(n)
		if unit == 'y' {
			days *= 365
		}
		return time.Duration(days) * 24 * time.Hour, true
	}
	d, err := time.ParseDuration(value)
	return d, err == nil
}

// ValidateTracking validates the analytics tracking configuration (PART 31).
// An empty or "none" type is valid (disabled). Returns a descriptive error for
// any malformed ID/URL so the caller can warn-and-disable.
func ValidateTracking(cfg *TrackingConfig) error {
	if cfg.Type == "" || cfg.Type == "none" {
		return nil
	}
	switch cfg.Type {
	case "google":
		if !regexp.MustCompile(`^(UA-\d+-\d+|G-[A-Z0-9]+)$`).MatchString(cfg.ID) {
			return errors.New("invalid Google Analytics ID format")
		}
	case "matomo", "piwik":
		if _, err := strconv.Atoi(cfg.ID); err != nil {
			return errors.New("matomo/piwik ID must be an integer")
		}
		if cfg.URL == "" {
			return errors.New("matomo/piwik requires URL")
		}
	case "owa":
		if cfg.ID == "" {
			return errors.New("OWA requires site ID")
		}
		if cfg.URL == "" {
			return errors.New("OWA requires URL")
		}
	case "fathom":
		if cfg.ID == "" {
			return errors.New("fathom requires site ID")
		}
	case "plausible":
		if cfg.ID == "" {
			return errors.New("plausible requires domain")
		}
	case "umami":
		if _, err := uuid.Parse(cfg.ID); err != nil {
			return errors.New("umami ID must be a valid UUID")
		}
		if cfg.URL == "" {
			return errors.New("umami requires URL")
		}
	case "simple":
	case "cloudflare":
		if cfg.ID == "" {
			return errors.New("cloudflare requires beacon token")
		}
	default:
		return fmt.Errorf("unknown tracking type: %s", cfg.Type)
	}
	// Any provided self-hosted URL must be a parseable absolute URL.
	if cfg.URL != "" {
		u, err := url.Parse(cfg.URL)
		if err != nil {
			return fmt.Errorf("invalid tracking URL: %w", err)
		}
		if u.Scheme == "" || u.Host == "" {
			return fmt.Errorf("invalid tracking URL: %q is not absolute", cfg.URL)
		}
	}
	return nil
}

// Save writes configuration atomically and stores generated runtime credentials
// in the adjacent secrets.yml file.
func Save(path string, cfg *Config) error {
	if _, err := cfg.ensureWebhookSecrets(); err != nil {
		return fmt.Errorf("generate webhook secrets: %w", err)
	}
	if err := persistGeneratedSecrets(path, cfg); err != nil {
		return err
	}
	saveCfg := *cfg
	saveCfg.Server = cfg.Server
	if cfg.Web.SiteTitle != "" {
		saveCfg.Server.Branding.Title = cfg.Web.SiteTitle
	}
	if cfg.Web.Theme != "" {
		saveCfg.Web.UI.Theme = cfg.Web.Theme
	}
	// First-run persistence stores file defaults, not the MODE runtime override.
	if cfg.FirstRun {
		saveCfg.Server.Mode = DefaultConfig().Server.Mode
	}
	saveCfg.Server.Token = ""
	saveCfg.Server.Security.EncryptionKey = ""
	saveCfg.Server.Security.EncryptionKeyVersion = ""
	if inheritedSecret(cfg, "cache.password") {
		saveCfg.Server.Cache.Password = ""
	}
	if inheritedSecret(cfg, "db.token") {
		saveCfg.Server.Database.Token = ""
	}
	if inheritedSecret(cfg, "server.notifications.email.smtp.password") {
		saveCfg.Server.Notifications.Email.SMTP.Password = ""
	}
	if inheritedSecret(cfg, "page.contact.captcha_secret_key") {
		saveCfg.Server.Pages.Contact.CaptchaSecretKey = ""
	}
	if inheritedSecret(cfg, "metrics.prometheus.token") {
		saveCfg.Server.Metrics.Prometheus.Token = ""
	}
	if inheritedSecret(cfg, "metrics.grafana.token") {
		saveCfg.Server.Metrics.Grafana.Token = ""
	}
	if inheritedSecret(cfg, "metrics.loki.token.pull") {
		saveCfg.Server.Metrics.Loki.Token.Pull = ""
	}
	if inheritedSecret(cfg, "metrics.loki.token.push") {
		saveCfg.Server.Metrics.Loki.Token.Push = ""
	}
	if inheritedSecret(cfg, "metrics.loki.username") {
		saveCfg.Server.Metrics.Loki.Username = ""
	}
	if inheritedSecret(cfg, "metrics.loki.password") {
		saveCfg.Server.Metrics.Loki.Password = ""
	}
	if len(cfg.Server.TLS.LetsEncrypt.DNSCredentials) != 0 {
		saveCfg.Server.TLS.LetsEncrypt.DNSCredentials = make(map[string]string)
		for name, value := range cfg.Server.TLS.LetsEncrypt.DNSCredentials {
			field := "ssl.letsencrypt.dns_credentials." + name
			if !inheritedSecret(cfg, field) {
				saveCfg.Server.TLS.LetsEncrypt.DNSCredentials[name] = value
			}
		}
	}
	stripInheritedWebhookSecrets(cfg, &saveCfg.Server.Contact)
	data, err := encodeCanonicalConfig(&saveCfg)
	if err != nil {
		return err
	}
	var savedDocument yaml.Node
	if err := yaml.Unmarshal(data, &savedDocument); err != nil {
		return err
	}
	for _, path := range configSecretPaths() {
		key := strings.Join(path, ".")
		if key == "db.url" || key == "cache.url" {
			value := yamlPathValue(savedDocument.Content[0], path)
			if value == nil || !urlHasCredential(value.Value) {
				continue
			}
		}
		deleteYAMLPath(savedDocument.Content[0], path)
	}
	for _, path := range canonicalWebhookPaths(savedDocument.Content[0]) {
		deleteYAMLPath(savedDocument.Content[0], path)
	}
	data, err = marshalYAML2(&savedDocument)
	if err != nil {
		return err
	}
	return saveChangedConfigValues(path, cfg, data)
}

func saveChangedConfigValues(configPath string, cfg *Config, desiredData []byte) error {
	var desired yaml.Node
	if err := yaml.Unmarshal(desiredData, &desired); err != nil || len(desired.Content) == 0 || desired.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("saved configuration must be a YAML mapping")
	}
	defaults, err := encodeCanonicalConfig(DefaultConfig())
	if err != nil {
		return err
	}
	var defaultDoc yaml.Node
	if err := yaml.Unmarshal(defaults, &defaultDoc); err != nil || len(defaultDoc.Content) == 0 {
		return fmt.Errorf("decode built-in configuration defaults")
	}
	root, err := filepath.Abs(filepath.Clean(configPath))
	if err != nil {
		return err
	}
	targets := map[string]*yaml.Node{}
	loadTarget := func(path string) (*yaml.Node, error) {
		path = filepath.Clean(path)
		if target, ok := targets[path]; ok {
			return target, nil
		}
		var document yaml.Node
		data, readErr := os.ReadFile(path)
		if readErr != nil && !os.IsNotExist(readErr) {
			return nil, readErr
		}
		if len(data) == 0 {
			document = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
		} else if err := yaml.Unmarshal(data, &document); err != nil {
			return nil, fmt.Errorf("parse configuration source %s: %w", path, err)
		}
		if len(document.Content) == 0 || document.Content[0].Kind != yaml.MappingNode {
			return nil, fmt.Errorf("configuration source %s must be a mapping", path)
		}
		targets[path] = &document
		return &document, nil
	}
	if _, err := os.Stat(root); os.IsNotExist(err) {
		if _, err := loadTarget(root); err != nil {
			return err
		}
	}
	if err := copyChangedYAMLLeaves(desired.Content[0], defaultDoc.Content[0], nil, root, cfg, targets, loadTarget); err != nil {
		return err
	}
	for path, document := range targets {
		if path != root {
			if info, statErr := os.Lstat(path); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("configuration source %s is a read-only symlink", path)
			}
		}
		encoded, err := marshalYAML2(document)
		if err != nil {
			return fmt.Errorf("encode configuration source %s: %w", path, err)
		}
		if path == root {
			if cfg.FirstRun || isNewlyCreatedConfig(path) {
				encoded = append([]byte(serverYAMLHeader), encoded...)
			}
			if err := writePrivateYAML(path, encoded, ".server.yml.*.tmp"); err != nil {
				return fmt.Errorf("write configuration source %s: %w", path, err)
			}
		} else if err := writePrivateYAML(path, encoded, ".drop-in-*.tmp"); err != nil {
			return fmt.Errorf("write configuration source %s: %w", path, err)
		}
	}
	return nil
}

func isNewlyCreatedConfig(path string) bool {
	info, err := os.Stat(path)
	return os.IsNotExist(err) || (err == nil && info.Size() == 0)
}

func copyChangedYAMLLeaves(desired, defaults *yaml.Node, keys []string, root string, cfg *Config, targets map[string]*yaml.Node, loadTarget func(string) (*yaml.Node, error)) error {
	if desired == nil {
		return nil
	}
	if desired.Kind == yaml.MappingNode {
		if len(desired.Content) == 0 {
			return copyConfigLeaf(desired, defaults, keys, root, cfg, targets, loadTarget)
		}
		for i := 0; i+1 < len(desired.Content); i += 2 {
			key := desired.Content[i].Value
			next := append(append([]string(nil), keys...), key)
			defaultValue := mappingYAMLValue(defaults, key)
			if err := copyChangedYAMLLeaves(desired.Content[i+1], defaultValue, next, root, cfg, targets, loadTarget); err != nil {
				return err
			}
		}
		return nil
	}
	return copyConfigLeaf(desired, defaults, keys, root, cfg, targets, loadTarget)
}

func copyConfigLeaf(value, defaultValue *yaml.Node, keys []string, root string, cfg *Config, targets map[string]*yaml.Node, loadTarget func(string) (*yaml.Node, error)) error {
	key := strings.Join(keys, ".")
	source := cfg.SourceFile(key)
	if source == "MODE" || source == "PORT" || source == "LISTEN" || source == "DOMAIN" || source == "DEBUG" || source == "PID_FILE" || source == "TZ" {
		return nil
	}
	if source == "secrets.yml" || strings.HasSuffix(filepath.Clean(source), string(filepath.Separator)+"secrets.yml") {
		return nil
	}
	if source == "" && yamlValuesEqual(value, defaultValue) {
		return nil
	}
	targetPath := root
	if source != "" && source != "generated" {
		if abs, err := filepath.Abs(source); err == nil {
			if abs != root {
				targetPath = abs
			}
		}
	}
	target, err := loadTarget(targetPath)
	if err != nil {
		return err
	}
	old := yamlPathValue(target.Content[0], keys)
	if yamlValuesEqual(value, old) {
		return nil
	}
	return setConfigYAMLPath(target.Content[0], keys, value)
}

func mappingYAMLValue(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}

func yamlValuesEqual(left, right *yaml.Node) bool {
	if left == nil || right == nil {
		return left == right
	}
	if left.Kind != right.Kind || left.Tag != right.Tag || left.Value != right.Value || len(left.Content) != len(right.Content) {
		return false
	}
	for i := range left.Content {
		if !yamlValuesEqual(left.Content[i], right.Content[i]) {
			return false
		}
	}
	return true
}

func setConfigYAMLPath(root *yaml.Node, keys []string, value *yaml.Node) error {
	if root == nil || root.Kind != yaml.MappingNode || len(keys) == 0 {
		return fmt.Errorf("configuration path %s must be a mapping", strings.Join(keys, "."))
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value != keys[0] {
			continue
		}
		if len(keys) == 1 {
			old := root.Content[i+1]
			replacement := cloneYAMLNode(value)
			replacement.HeadComment = old.HeadComment
			replacement.LineComment = old.LineComment
			replacement.FootComment = old.FootComment
			root.Content[i+1] = replacement
			return nil
		}
		if root.Content[i+1].Kind != yaml.MappingNode {
			return fmt.Errorf("configuration key %s is not a mapping", strings.Join(keys[:1], "."))
		}
		return setConfigYAMLPath(root.Content[i+1], keys[1:], value)
	}
	if len(keys) == 1 {
		root.Content = append(root.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: keys[0]}, cloneYAMLNode(value))
		return nil
	}
	child := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	if err := setConfigYAMLPath(child, keys[1:], value); err != nil {
		return err
	}
	root.Content = append(root.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: keys[0]}, child)
	return nil
}

func inheritedSecret(cfg *Config, key string) bool {
	source := cfg.SourceFile(key)
	return source != "" && source != cfg.configPath
}

func stripInheritedWebhookSecrets(cfg *Config, contact *ContactConfig) {
	roles := map[string]*ContactRole{
		"admin": &contact.Admin, "security": &contact.Security, "abuse": &contact.Abuse,
		"general": &contact.General, "dpo": &contact.DPO,
	}
	for role, configRole := range roles {
		cloned := make(map[string]string, len(configRole.Webhooks))
		for key, value := range configRole.Webhooks {
			field := "contact." + role + ".webhooks_" + key
			if !inheritedSecret(cfg, field) {
				cloned[key] = value
			}
		}
		configRole.Webhooks = cloned
	}
}

// persistGeneratedSecrets persists generated values in the canonical config
// file; drop-ins remain independent inputs and continue to win on reload.
func persistGeneratedSecrets(configPath string, cfg *Config) error {
	values := map[string]string{}
	if urlHasCredential(cfg.Server.Database.Path) {
		values["db.url"] = cfg.Server.Database.Path
	}
	if urlHasCredential(cfg.Server.Cache.URL) {
		values["cache.url"] = cfg.Server.Cache.URL
	}
	if cfg.Data.CVE.APIKey != "" {
		values["data.cve.api_key"] = cfg.Data.CVE.APIKey
	}
	if cfg.Server.Database.Token != "" {
		source := cfg.SourceFile("db.token")
		if source == "" || source == "generated" {
			values["db.token"] = cfg.Server.Database.Token
		}
	}
	for _, key := range []string{"server.token", "security.encryption_key", "security.encryption_key_version"} {
		source := cfg.SourceFile(key)
		if source == "" || source == "generated" {
			value := cfg.Server.Token
			switch key {
			case "security.encryption_key":
				value = cfg.Server.Security.EncryptionKey
			case "security.encryption_key_version":
				value = cfg.Server.Security.EncryptionKeyVersion
			}
			if value != "" && (key != "security.encryption_key_version" || cfg.Server.Security.EncryptionKey != "") {
				values[key] = value
			}
		}
	}
	for key, value := range map[string]string{
		"notify.email.smtp_password":      cfg.Server.Notifications.Email.SMTP.Password,
		"cache.password":                  cfg.Server.Cache.Password,
		"backup.encryption.password":      cfg.Server.Backup.EncryptionPassword,
		"page.contact.captcha_secret_key": cfg.Server.Pages.Contact.CaptchaSecretKey,
		"metrics.prometheus.token":        cfg.Server.Metrics.Prometheus.Token,
		"metrics.grafana.token":           cfg.Server.Metrics.Grafana.Token,
		"metrics.loki.token.pull":         cfg.Server.Metrics.Loki.Token.Pull,
		"metrics.loki.token.push":         cfg.Server.Metrics.Loki.Token.Push,
		"metrics.loki.username":           cfg.Server.Metrics.Loki.Username,
		"metrics.loki.password":           cfg.Server.Metrics.Loki.Password,
	} {
		source := cfg.SourceFile(key)
		if value != "" && (source == "" || source == "generated" || source == "secrets.yml") {
			values[key] = value
		}
	}
	for name, value := range cfg.Server.TLS.LetsEncrypt.DNSCredentials {
		if value != "" {
			values["ssl.letsencrypt.dns_credentials."+name] = value
		}
	}
	roles := map[string]ContactRole{"admin": cfg.Server.Contact.Admin, "security": cfg.Server.Contact.Security, "abuse": cfg.Server.Contact.Abuse, "general": cfg.Server.Contact.General, "dpo": cfg.Server.Contact.DPO}
	for role, contact := range roles {
		for key, value := range contact.Webhooks {
			field := "contact." + role + ".webhooks_" + key
			if value != "" {
				values[field] = value
			}
		}
	}
	if len(values) == 0 {
		return nil
	}
	secretsPath := filepath.Join(filepath.Dir(configPath), "secrets.yml")
	data, err := os.ReadFile(secretsPath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	root := yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	if len(data) > 0 {
		if err := yaml.Unmarshal(data, &root); err != nil {
			return err
		}
		if len(root.Content) == 0 || root.Content[0].Kind != yaml.MappingNode {
			return fmt.Errorf("secrets file is not a mapping")
		}
	}
	for key, value := range values {
		if err := setYAMLScalarPath(root.Content[0], strings.Split(key, "."), value); err != nil {
			return err
		}
	}
	encoded, err := marshalYAML2(&root)
	if err != nil {
		return err
	}
	return writePrivateYAML(secretsPath, encoded, ".secrets.yml-*")
}

func EnsureMetricsTokens(configPath string, cfg *Config) error {
	if cfg == nil {
		return fmt.Errorf("metrics token configuration is nil")
	}
	if cfg.SecretsUnreadable {
		return nil
	}
	tokens := []struct {
		key   string
		value *string
	}{
		{"server.metrics.prometheus.token", &cfg.Server.Metrics.Prometheus.Token},
		{"server.metrics.grafana.token", &cfg.Server.Metrics.Grafana.Token},
		{"server.metrics.loki.token.pull", &cfg.Server.Metrics.Loki.Token.Pull},
	}
	generated := false
	for _, token := range tokens {
		if strings.TrimSpace(*token.value) != "" {
			continue
		}
		raw := make([]byte, 32)
		if _, err := crand.Read(raw); err != nil {
			return fmt.Errorf("generate %s: %w", token.key, err)
		}
		encoded := make([]byte, len(raw))
		for i, value := range raw {
			encoded[i] = tokenCharset[int(value)%len(tokenCharset)]
		}
		*token.value = "mtr_" + string(encoded)
		if cfg.fieldSources == nil {
			cfg.fieldSources = make(map[string]string)
		}
		cfg.fieldSources[token.key] = "generated"
		generated = true
	}
	if !generated {
		return nil
	}
	return persistGeneratedSecrets(configPath, cfg)
}

func migrateRuntimeSecrets(configPath string) error {
	serverData, err := os.ReadFile(configPath)
	if err != nil {
		return err
	}
	secretsPath := filepath.Join(filepath.Dir(configPath), "secrets.yml")
	secretData, err := os.ReadFile(secretsPath)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("read secrets file %s: %w", secretsPath, err)
	}
	originalSecretData := append([]byte(nil), secretData...)
	secretsDoc := yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	legacySecretsMigrated := false
	if len(secretData) > 0 {
		canonicalSecrets := migrateLegacyKeys(secretData)
		legacySecretsMigrated = !bytes.Equal(canonicalSecrets, secretData)
		secretData = canonicalSecrets
		if err := yaml.Unmarshal(secretData, &secretsDoc); err != nil {
			return fmt.Errorf("parse secrets file %s: %w", secretsPath, err)
		}
		if len(secretsDoc.Content) == 0 || secretsDoc.Content[0].Kind != yaml.MappingNode {
			return fmt.Errorf("parse secrets file %s: expected a YAML mapping", secretsPath)
		}
	}
	legacySecretsMigrated = migrateLegacyMetricsSecretPaths(secretsDoc.Content[0]) || legacySecretsMigrated
	originalSecrets := cloneYAMLNode(secretsDoc.Content[0])
	sources := []yamlConfigSource{{path: configPath, data: serverData}}
	dropIns, err := readYAMLDropIns(configPath)
	if err != nil {
		return err
	}
	sources = append(sources, dropIns...)
	secretPaths := configSecretPaths()
	secretChanged := legacySecretsMigrated
	type changedSource struct {
		path   string
		before []byte
		doc    yaml.Node
	}
	changedSources := make([]changedSource, 0)
	for _, source := range sources {
		before := source.data
		source.data = migrateLegacyKeys(source.data)
		var doc yaml.Node
		if err := yaml.Unmarshal(source.data, &doc); err != nil || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
			continue
		}
		changed := false
		if databaseURL := yamlPathValue(doc.Content[0], []string{"db", "url"}); databaseURL != nil && databaseURL.Kind == yaml.ScalarNode {
			cleanURL, urlToken := normalizeLibSQLURL(databaseURL.Value)
			if cleanURL != databaseURL.Value {
				databaseURL.Value = cleanURL
				changed = true
			}
			if urlToken != "" {
				tokenPath := []string{"db", "token"}
				existing := yamlPathValue(originalSecrets, tokenPath)
				if existing == nil || strings.TrimSpace(existing.Value) == "" {
					existing = yamlPathValue(doc.Content[0], tokenPath)
				}
				if existing == nil || strings.TrimSpace(existing.Value) == "" {
					if err := setYAMLScalarPath(secretsDoc.Content[0], tokenPath, urlToken); err != nil {
						return err
					}
					secretChanged = true
					originalSecrets = cloneYAMLNode(secretsDoc.Content[0])
				} else if existing.Value != urlToken {
					log.Printf("config: db.token from URL was discarded because secrets.yml already defines db.token")
				}
			}
		}
		sourceSecretPaths := append(append([][]string(nil), secretPaths...), canonicalWebhookPaths(doc.Content[0])...)
		for _, key := range sourceSecretPaths {
			value := yamlPathValue(doc.Content[0], key)
			if value == nil || value.Kind == yaml.ScalarNode && value.Value == "" {
				continue
			}
			if (strings.Join(key, ".") == "db.url" || strings.Join(key, ".") == "cache.url") && !urlHasCredential(value.Value) {
				continue
			}
			if yamlPathValue(originalSecrets, key) == nil {
				if err := setYAMLNodePath(secretsDoc.Content[0], key, cloneYAMLNode(value)); err != nil {
					return err
				}
				secretChanged = true
			}
			deleteYAMLPath(doc.Content[0], key)
			changed = true
		}
		if changed {
			changedSources = append(changedSources, changedSource{path: source.path, before: before, doc: doc})
		}
	}
	if yamlPathValue(secretsDoc.Content[0], []string{"security", "encryption_key"}) != nil && yamlPathValue(secretsDoc.Content[0], []string{"security", "encryption_key_version"}) == nil {
		if err := setYAMLScalarPath(secretsDoc.Content[0], []string{"security", "encryption_key_version"}, "v1"); err != nil {
			return err
		}
		secretChanged = true
	}
	if len(changedSources) == 0 && !secretChanged {
		return nil
	}
	for _, source := range changedSources {
		if source.path == configPath {
			continue
		}
		if info, err := os.Lstat(source.path); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("configuration source %s is a read-only symlink", source.path)
		}
	}
	if secretChanged {
		secretBytes, err := marshalYAML2(&secretsDoc)
		if err != nil {
			return err
		}
		if legacySecretsMigrated {
			if err := writePrivateYAML(secretsPath+".bak", originalSecretData, ".secrets.yml.bak-*"); err != nil {
				return fmt.Errorf("backup legacy secrets %s: %w", secretsPath, err)
			}
		}
		if err := writePrivateYAML(secretsPath, secretBytes, ".secrets.yml-*"); err != nil {
			return err
		}
	}
	for _, source := range changedSources {
		encoded, err := marshalYAML2(&source.doc)
		if err != nil {
			return err
		}
		if source.path == configPath {
			if err := writePrivateYAML(configPath+".bak", source.before, ".server.yml.bak-*"); err != nil {
				return err
			}
			encoded = append([]byte(serverYAMLHeader), encoded...)
		} else if err := writePrivateYAML(source.path+".bak", source.before, ".secret-source.bak-*"); err != nil {
			return err
		}
		if err := writePrivateYAML(source.path, encoded, ".secret-source-*"); err != nil {
			return err
		}
	}
	return nil
}

func migrateLegacyMetricsSecretPaths(root *yaml.Node) bool {
	moves := []struct{ old, canonical []string }{
		{[]string{"metrics", "auth", "tokens", "prometheus"}, []string{"metrics", "prometheus", "token"}},
		{[]string{"metrics", "auth", "tokens", "grafana"}, []string{"metrics", "grafana", "token"}},
		{[]string{"metrics", "auth", "tokens", "loki"}, []string{"metrics", "loki", "token", "pull"}},
		{[]string{"metrics", "token"}, []string{"metrics", "prometheus", "token"}},
	}
	changed := false
	for _, move := range moves {
		legacy := yamlPathValue(root, move.old)
		if legacy == nil {
			continue
		}
		if yamlPathValue(root, move.canonical) == nil {
			if err := setYAMLNodePath(root, move.canonical, cloneYAMLNode(legacy)); err != nil {
				continue
			}
		}
		deleteYAMLPath(root, move.old)
		changed = true
	}
	return changed
}

func configSecretPaths() [][]string {
	paths := [][]string{
		{"server", "token"},
		{"security", "encryption_key"},
		{"security", "encryption_key_version"},
		{"notify", "email", "smtp_password"},
		{"cache", "password"},
		{"db", "url"},
		{"cache", "url"},
		{"db", "token"},
		{"db", "password"},
		{"page", "contact", "captcha_secret_key"},
		{"ssl", "letsencrypt", "dns_credentials"},
		{"data", "cve", "api_key"},
		{"backup", "encryption", "password"},
		{"metrics", "prometheus", "token"},
		{"metrics", "grafana", "token"},
		{"metrics", "loki", "token"},
		{"metrics", "loki", "username"},
		{"metrics", "loki", "password"},
	}
	return paths
}

func canonicalWebhookPaths(root *yaml.Node) [][]string {
	var paths [][]string
	contact := yamlPathValue(root, []string{"contact"})
	if contact == nil || contact.Kind != yaml.MappingNode {
		return paths
	}
	for _, role := range []string{"admin", "security", "abuse", "general", "dpo"} {
		roleNode := yamlPathValue(contact, []string{role})
		if roleNode == nil || roleNode.Kind != yaml.MappingNode {
			continue
		}
		for i := 0; i+1 < len(roleNode.Content); i += 2 {
			key := roleNode.Content[i].Value
			if strings.HasPrefix(key, "webhooks_") {
				paths = append(paths, []string{"contact", role, key})
			}
		}
	}
	return paths
}

func urlHasCredential(raw string) bool {
	nativePassword := regexp.MustCompile(`(?i)(^|[;\s])(?:password|pwd)\s*=\s*(?:\{[^}]*\}|'[^']*'|[^\s;]+)`)
	if nativePassword.MatchString(strings.TrimSpace(raw)) {
		return true
	}
	if dbconfig.HasURLPassword(raw) {
		return true
	}
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	if parsed.User != nil {
		if _, ok := parsed.User.Password(); ok {
			return true
		}
	}
	for key, values := range parsed.Query() {
		switch strings.ToLower(key) {
		case "password", "pwd", "token", "authtoken", "auth_token", "jwt":
			for _, value := range values {
				if strings.TrimSpace(value) != "" {
					return true
				}
			}
		}
	}
	return false
}

func parseDatabaseConnectionURL(raw string) (*url.URL, error) {
	encoded, err := dbconfig.EncodeRawURLUserInfo(raw)
	if err != nil {
		return nil, err
	}
	return url.Parse(encoded)
}

func normalizeLibSQLURL(raw string) (string, string) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return raw, ""
	}
	switch strings.ToLower(parsed.Scheme) {
	case "libsql", "libsqls", "turso", "https", "http":
	default:
		return raw, ""
	}
	query := parsed.Query()
	token := ""
	var ignored []string
	for key, values := range query {
		switch strings.ToLower(key) {
		case "token", "authtoken", "auth_token", "jwt":
			if token == "" && len(values) > 0 {
				token = values[0]
			}
		default:
			ignored = append(ignored, key)
		}
		query.Del(key)
	}
	if len(ignored) > 0 {
		slices.Sort(ignored)
		log.Printf("config: unsupported libSQL URL query parameter(s) %q removed", strings.Join(ignored, ", "))
	}
	parsed.RawQuery = query.Encode()
	return parsed.String(), token
}

func setYAMLNodePath(node *yaml.Node, path []string, value *yaml.Node) error {
	if len(path) == 0 {
		return nil
	}
	if len(path) == 1 {
		index := mappingValueIndex(node, path[0])
		if index >= 0 {
			node.Content[index] = value
		} else {
			node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: path[0]}, value)
		}
		return nil
	}
	index := mappingValueIndex(node, path[0])
	if index < 0 {
		child := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: path[0]}, child)
		index = len(node.Content) - 1
	}
	return setYAMLNodePath(node.Content[index], path[1:], value)
}

// SetConfigValue updates one YAML setting in the file that supplied it.
func SetConfigValue(path, key string, value any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return err
	}
	if len(document.Content) == 0 || document.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("configuration file %s must be a mapping", path)
	}
	encodedValue, err := yaml.Marshal(value)
	if err != nil {
		return err
	}
	var valueDocument yaml.Node
	if err := yaml.Unmarshal(encodedValue, &valueDocument); err != nil {
		return err
	}
	if len(valueDocument.Content) == 0 {
		return fmt.Errorf("encode configuration value for %s", key)
	}
	valueNode := cloneYAMLNode(valueDocument.Content[0])
	keys := strings.Split(key, ".")
	if existing := yamlPathValue(document.Content[0], keys); existing != nil {
		valueNode.HeadComment = existing.HeadComment
		valueNode.LineComment = existing.LineComment
		valueNode.FootComment = existing.FootComment
	}
	if err := setYAMLNodePath(document.Content[0], keys, valueNode); err != nil {
		return err
	}
	output, err := marshalYAML2(&document)
	if err != nil {
		return err
	}
	return writePrivateYAML(path, output, ".config-value-*.tmp")
}

func mappingValueIndex(node *yaml.Node, key string) int {
	if node == nil || node.Kind != yaml.MappingNode {
		return -1
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return i + 1
		}
	}
	return -1
}

func yamlPathValue(node *yaml.Node, path []string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode || len(path) == 0 {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == path[0] {
			if len(path) == 1 {
				return node.Content[i+1]
			}
			return yamlPathValue(node.Content[i+1], path[1:])
		}
	}
	return nil
}

func deleteYAMLPath(node *yaml.Node, path []string) {
	if node == nil || node.Kind != yaml.MappingNode || len(path) == 0 {
		return
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value != path[0] {
			continue
		}
		if len(path) == 1 {
			node.Content = append(node.Content[:i], node.Content[i+2:]...)
		} else {
			deleteYAMLPath(node.Content[i+1], path[1:])
		}
		return
	}
}

func writePrivateYAML(path string, data []byte, pattern string) error {
	target, err := paths.ResolveAppPath(path)
	if err != nil {
		return err
	}
	path = target
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), pattern)
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

func marshalYAML2(value interface{}) ([]byte, error) {
	var out bytes.Buffer
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	if err := encoder.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func persistDNSCredential(path, name, encrypted string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return err
	}
	if len(root.Content) == 0 || root.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("config document is not a mapping")
	}
	if err := setYAMLScalarPath(root.Content[0], []string{"ssl", "letsencrypt", "dns_credentials", name}, encrypted); err != nil {
		return err
	}
	encoded, err := yaml.Marshal(&root)
	if err != nil {
		return err
	}
	return writePrivateYAML(path, encoded, ".dns-credentials.*.tmp")
}

func migrateEncryptedLegacyDNS(configPath string, cfg *Config) error {
	dropIns, err := readYAMLDropIns(configPath)
	if err != nil {
		return fmt.Errorf("read legacy DNS sources")
	}
	sources := []yamlConfigSource{{path: configPath}}
	sources = append(sources, dropIns...)
	type sourceDoc struct {
		path      string
		data      []byte
		doc       yaml.Node
		hasLegacy bool
	}
	docs := make([]sourceDoc, 0, len(sources))
	var effective string
	legacyFound := false
	for _, source := range sources {
		data, err := os.ReadFile(source.path)
		if err != nil {
			return fmt.Errorf("read legacy DNS source")
		}
		var doc yaml.Node
		if err := yaml.Unmarshal(data, &doc); err != nil || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
			continue
		}
		var values []string
		for _, path := range [][]string{
			{"ssl", "dns01", "credentials_encrypted"},
			{"ssl", "letsencrypt", "credentials_encrypted"},
		} {
			if value := yamlPathValue(doc.Content[0], path); value != nil {
				if value.Kind != yaml.ScalarNode || value.Tag != "!!str" {
					return fmt.Errorf("legacy DNS credential has an invalid value type")
				}
				values = append(values, value.Value)
			}
		}
		if len(values) > 1 && values[0] != values[1] {
			return fmt.Errorf("legacy DNS credential aliases conflict")
		}
		if len(values) > 0 {
			effective = values[len(values)-1]
			legacyFound = true
		}
		docs = append(docs, sourceDoc{path: source.path, data: data, doc: doc, hasLegacy: len(values) > 0})
	}
	if !legacyFound {
		return nil
	}
	for _, source := range docs[1:] {
		if source.hasLegacy {
			if info, err := os.Lstat(source.path); err == nil && info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("legacy DNS source %s is a read-only symlink", source.path)
			}
		}
	}
	rootData, err := os.ReadFile(configPath)
	if err != nil {
		return fmt.Errorf("read server configuration backup source")
	}
	if err := writePrivateYAML(configPath+".bak", rootData, ".server.yml.bak-*"); err != nil {
		return fmt.Errorf("backup server configuration")
	}
	for _, source := range docs[1:] {
		if !source.hasLegacy {
			continue
		}
		if err := writePrivateYAML(source.path+".bak", source.data, ".dns-source.bak-*"); err != nil {
			return fmt.Errorf("backup legacy DNS drop-in")
		}
	}
	if !strings.HasPrefix(effective, "enc:v1:") {
		return fmt.Errorf("legacy DNS credential is not encrypted with enc:v1")
	}
	provider := strings.TrimSpace(cfg.Server.TLS.LetsEncrypt.DNSProvider)
	if provider == "" || provider != strings.ToLower(provider) || !regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`).MatchString(provider) {
		return fmt.Errorf("legacy DNS provider is missing or invalid")
	}
	plain, err := cfg.decryptDNSCredential(effective)
	if err != nil {
		return fmt.Errorf("legacy DNS credential decryption failed")
	}
	var decoded map[string]string
	if err := json.Unmarshal([]byte(plain), &decoded); err != nil || decoded == nil {
		return fmt.Errorf("legacy DNS credential JSON is invalid")
	}
	envName := regexp.MustCompile(`^[A-Z0-9_]+$`)
	for name := range decoded {
		if !envName.MatchString(name) {
			return fmt.Errorf("legacy DNS credential variable name is invalid")
		}
	}
	canonical, err := cfg.DecryptDNSCredentials()
	if err != nil {
		return fmt.Errorf("canonical DNS credential validation failed")
	}
	for name, value := range decoded {
		if current, exists := canonical[name]; exists && current != value {
			return fmt.Errorf("legacy DNS credentials collide with canonical values")
		}
		canonical[name] = value
	}
	if err := dnsprovider.Validate(provider, canonical); err != nil {
		return fmt.Errorf("legacy DNS provider or credentials are invalid")
	}
	secretsPath := filepath.Join(filepath.Dir(configPath), "secrets.yml")
	secretData, err := os.ReadFile(secretsPath)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("read secrets file for DNS migration")
	}
	secretDoc := yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	if len(secretData) > 0 {
		if err := yaml.Unmarshal(secretData, &secretDoc); err != nil || len(secretDoc.Content) == 0 || secretDoc.Content[0].Kind != yaml.MappingNode {
			return fmt.Errorf("parse secrets file for DNS migration")
		}
	}
	if cfg.Server.TLS.LetsEncrypt.DNSCredentials == nil {
		cfg.Server.TLS.LetsEncrypt.DNSCredentials = map[string]string{}
	}
	for name, value := range canonical {
		sealed := value
		if !strings.HasPrefix(value, "enc:v1:") {
			sealed, err = cfg.encryptDNSCredential(value)
			if err != nil {
				return fmt.Errorf("encrypt canonical DNS credential")
			}
		}
		if err := setYAMLScalarPath(secretDoc.Content[0], []string{"ssl", "letsencrypt", "dns_credentials", name}, sealed); err != nil {
			return fmt.Errorf("prepare canonical DNS credential")
		}
		cfg.Server.TLS.LetsEncrypt.DNSCredentials[name] = sealed
	}
	cfg.Server.TLS.LetsEncrypt.DNSProvider = provider
	encodedSecrets, err := marshalYAML2(&secretDoc)
	if err != nil {
		return fmt.Errorf("encode migrated DNS credentials")
	}
	if err := writePrivateYAML(secretsPath, encodedSecrets, ".secrets.yml-*"); err != nil {
		return fmt.Errorf("write migrated DNS credentials")
	}
	for i := range docs {
		if !docs[i].hasLegacy {
			continue
		}
		root := docs[i].doc.Content[0]
		deleteYAMLPath(root, []string{"ssl", "dns01", "credentials_encrypted"})
		deleteYAMLPath(root, []string{"ssl", "letsencrypt", "credentials_encrypted"})
		encoded, err := marshalYAML2(&docs[i].doc)
		if err != nil {
			return fmt.Errorf("encode cleaned DNS source")
		}
		if i == 0 {
			encoded = append([]byte(serverYAMLHeader), encoded...)
		}
		if err := writePrivateYAML(docs[i].path, encoded, ".dns-source-*"); err != nil {
			return fmt.Errorf("remove migrated DNS source value")
		}
	}
	return nil
}

func migrateLegacyTLSFiles(configPath string) error {
	dropIns, err := readYAMLDropIns(configPath)
	if err != nil {
		return err
	}
	paths := []string{configPath}
	for _, dropIn := range dropIns {
		paths = append(paths, dropIn.path)
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read config %s: %w", path, err)
		}
		var root yaml.Node
		if err := yaml.Unmarshal(data, &root); err != nil {
			return fmt.Errorf("parse config %s: %w", path, err)
		}
		if hasLegacyTLSNode(&root) {
			if err := persistLegacyTLSKey(path); err != nil {
				return fmt.Errorf("migrate legacy TLS config in %s: %w", path, err)
			}
		}
	}
	return nil
}

func migrateLegacyConfigKeys(configPath string) error {
	dropIns, err := readYAMLDropIns(configPath)
	if err != nil {
		return err
	}
	paths := []string{configPath}
	for _, dropIn := range dropIns {
		paths = append(paths, dropIn.path)
	}
	var failures []error
	for _, path := range paths {
		before, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			failures = append(failures, err)
			continue
		}
		after := migrateLegacyKeys(before)
		if bytes.Equal(before, after) {
			continue
		}
		after = preserveYAMLLayout(before, after)
		if err := writePrivateYAML(path+".bak", before, ".legacy.yml.bak-*"); err != nil {
			failures = append(failures, fmt.Errorf("backup %s: %w", path, err))
			continue
		}
		if err := writePrivateYAML(path, after, ".legacy-*.tmp"); err != nil {
			failures = append(failures, fmt.Errorf("rewrite %s: %w", path, err))
		}
	}
	return errors.Join(failures...)
}

func preserveYAMLLayout(original, migrated []byte) []byte {
	var before, after yaml.Node
	if yaml.Unmarshal(original, &before) != nil || yaml.Unmarshal(migrated, &after) != nil || len(before.Content) == 0 || len(after.Content) == 0 {
		return migrated
	}
	preserveYAMLNodeLayout(before.Content[0], after.Content[0])
	encoded, err := marshalYAML2(&after)
	if err != nil {
		return migrated
	}
	return encoded
}

func preserveYAMLNodeLayout(original, migrated *yaml.Node) {
	if original == nil || migrated == nil {
		return
	}
	migrated.HeadComment = original.HeadComment
	migrated.LineComment = original.LineComment
	migrated.FootComment = original.FootComment
	if original.Kind != yaml.MappingNode || migrated.Kind != yaml.MappingNode {
		return
	}
	positions := make(map[string]int, len(migrated.Content)/2)
	for i := 0; i+1 < len(migrated.Content); i += 2 {
		positions[migrated.Content[i].Value] = i
	}
	used := make(map[int]bool, len(positions))
	ordered := make([]*yaml.Node, 0, len(migrated.Content))
	for i := 0; i+1 < len(original.Content); i += 2 {
		key := original.Content[i].Value
		position, exists := positions[key]
		if !exists {
			for candidate := 0; candidate+1 < len(migrated.Content); candidate += 2 {
				if !used[candidate] && yamlValuesEqual(original.Content[i+1], migrated.Content[candidate+1]) {
					position, exists = candidate, true
					break
				}
			}
		}
		if !exists || used[position] {
			continue
		}
		newKey, newValue := migrated.Content[position], migrated.Content[position+1]
		newKey.HeadComment = original.Content[i].HeadComment
		newKey.LineComment = original.Content[i].LineComment
		newKey.FootComment = original.Content[i].FootComment
		preserveYAMLNodeLayout(original.Content[i+1], newValue)
		ordered = append(ordered, newKey, newValue)
		used[position] = true
	}
	for i := 0; i+1 < len(migrated.Content); i += 2 {
		if used[i] {
			continue
		}
		ordered = append(ordered, migrated.Content[i], migrated.Content[i+1])
	}
	migrated.Content = ordered
}

func hasLegacyTLSNode(doc *yaml.Node) bool {
	if doc == nil || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return false
	}
	root := doc.Content[0]
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value != "server" || root.Content[i+1].Kind != yaml.MappingNode {
			continue
		}
		server := root.Content[i+1]
		for j := 0; j+1 < len(server.Content); j += 2 {
			if server.Content[j].Value == "tls" {
				return true
			}
		}
	}
	return false
}

func persistLegacyTLSKey(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return err
	}
	if len(root.Content) == 0 {
		return fmt.Errorf("config document is empty")
	}
	migrateLegacyTLSNode(root.Content[0])
	encoded, err := yaml.Marshal(&root)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tls-config.*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

func migrateLegacyTLSNode(root *yaml.Node) {
	if root == nil || root.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value != "server" || root.Content[i+1].Kind != yaml.MappingNode {
			continue
		}
		server := root.Content[i+1]
		legacy, current := -1, -1
		for j := 0; j+1 < len(server.Content); j += 2 {
			switch server.Content[j].Value {
			case "tls":
				legacy = j
			case "ssl":
				current = j
			}
		}
		if legacy < 0 {
			return
		}
		if current < 0 {
			server.Content[legacy].Value = "ssl"
			return
		}
		server.Content = append(server.Content[:legacy], server.Content[legacy+2:]...)
		return
	}
}

func setYAMLScalarPath(node *yaml.Node, path []string, value string) error {
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("server.yml path %s is not a mapping", strings.Join(path, "."))
	}
	for i := 0; i < len(node.Content); i += 2 {
		if node.Content[i].Value != path[0] {
			continue
		}
		if len(path) == 1 {
			node.Content[i+1] = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
			return nil
		}
		return setYAMLScalarPath(node.Content[i+1], path[1:], value)
	}
	key := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: path[0]}
	if len(path) == 1 {
		node.Content = append(node.Content, key, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value})
		return nil
	}
	child := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	if err := setYAMLScalarPath(child, path[1:], value); err != nil {
		return err
	}
	node.Content = append(node.Content, key, child)
	return nil
}

// SetUpdateBranch loads the config at path, sets server.update.branch to the
// given value, and saves the file back. Creates the file and parent dirs if absent.
func SetUpdateBranch(path, branch string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("creating config dir: %w", err)
	}
	cfg, err := LoadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("loading config: %w", err)
	}
	if cfg == nil {
		cfg = DefaultConfig()
	}
	cfg.Server.Update.Branch = branch
	return Save(path, cfg)
}

// ResolvePort finalises cfg.Server.Port according to the PART 5 / PART 8 rules.
// Precedence (highest first):
//
//   - Explicit --port flag / $PORT env / config file value → use as-is
//   - No port configured (empty), container environment → "80" (docker default)
//   - No port configured (empty), non-container → pick a random unused port in
//     64000-64999, persist it to cfgPath so subsequent restarts use the same port
//
// The caller must apply CLI flag overrides to cfg BEFORE calling this function
// so that an explicit --port value takes precedence over the container default
// and the persisted value. cfgPath is the path used to save the selected random
// port. In a container an explicit port always wins; 80 is only the fallback
// default when nothing else set it.
func ResolvePort(cfgPath string, cfg *Config, inContainer bool) error {
	persist := cfg.Server.Port == ""
	// An explicit value (flag, env, or config file) always wins, in or out of
	// a container when it is a valid listener port specification.
	if cfg.Server.Port != "" {
		if validPortSpec(cfg.Server.Port) {
			return nil
		}
		log.Printf("[config] WARNING: invalid server.port %q; selecting a random port in 64000-64999", cfg.Server.Port)
		persist = false
		cfg.Server.Port = ""
	}
	if cfg.Server.Port == "" && cfg.IsDropInOverride("server.port") {
		return fmt.Errorf("server.port is defined by %s but empty", cfg.SourceFile("server.port"))
	}
	if inContainer && cfg.Server.Port == "" {
		// Container default when nothing else configured the port.
		cfg.Server.Port = "80"
		return nil
	}

	// First run: no port configured — pick a random unused port in 64000-64999.
	port, err := randomUnusedPort(64000, 64999)
	if err != nil {
		return fmt.Errorf("port allocator: %w", err)
	}
	cfg.Server.Port = strconv.Itoa(port)
	if !persist {
		return nil
	}

	// Persist only the port. Read the canonical config file, update Server.Port,
	// and save it back. Never save cfg directly: cfg carries runtime env-var
	// overrides (MODE, etc.) that must not be baked into the persisted config
	// (AI.md PART 5 — runtime variables are never persisted).
	if saveErr := persistPortOnly(cfgPath, cfg.Server.Port); saveErr != nil {
		// Non-fatal: log at the call site; the server can still start.
		return fmt.Errorf("port allocator: could not persist port to %s: %w", cfgPath, saveErr)
	}
	return nil
}

func validPortSpec(spec string) bool {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return false
	}
	commaCount := strings.Count(spec, ",")
	colonCount := strings.Count(spec, ":")
	if commaCount > 0 && colonCount > 0 || commaCount > 1 || colonCount > 1 {
		return false
	}
	if commaCount+colonCount == 0 {
		return validListenerPort(spec)
	}
	separator := ","
	if colonCount == 1 {
		separator = ":"
	}
	parts := strings.Split(spec, separator)
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || !validListenerPort(strings.TrimSpace(parts[1])) {
		return false
	}
	first := strings.TrimSpace(parts[0])
	if !isFalseyHTTPPort(first) && !validListenerPort(first) {
		return false
	}
	return true
}

func validListenerPort(value string) bool {
	port, err := strconv.Atoi(strings.TrimSpace(value))
	return err == nil && port >= 1 && port <= 65535
}

func isFalseyHTTPPort(value string) bool {
	return strings.EqualFold(strings.TrimSpace(value), "none") || IsFalsy(value)
}

// PeekServerPort reads only the top-level server.port scalar from an existing
// YAML config. It deliberately avoids Config validation so unrelated invalid
// settings cannot prevent early listener setup.
func PeekServerPort(path string) string {
	return peekServerScalar(path, "port")
}

// PeekServerAddress reads only server.address before full config validation.
func PeekServerAddress(path string) string {
	return peekServerScalar(path, "address")
}

// PeekServerSSLEnabled reads only server.ssl.enabled for read-only status probes.
func PeekServerSSLEnabled(path string) bool {
	return ParseBoolOrDefault("server.ssl.enabled", peekServerNestedScalar(path, "ssl", "enabled"), false)
}

// PeekServerDaemonize reads only the manual-start daemonize setting. It is an
// early startup exception needed to preserve daemon re-exec before privilege
// drop; AI.md's early-peek list currently names only port and address.
func PeekServerDaemonize(path string) bool {
	return strings.EqualFold(peekServerScalar(path, "daemonize"), "true")
}

func peekServerScalar(path, key string) string {
	return peekServerNestedScalar(path, key)
}

func peekServerNestedScalar(path string, keys ...string) string {
	var sources [][]byte
	if data, err := os.ReadFile(path); err == nil {
		sources = append(sources, data)
	}
	if dropIns, err := readYAMLDropIns(path); err == nil {
		for _, source := range dropIns {
			sources = append(sources, source.data)
		}
	}
	value := ""
	for _, data := range sources {
		var root yaml.Node
		if yaml.Unmarshal(data, &root) != nil || len(root.Content) == 0 {
			continue
		}
		doc := root.Content[0]
		if doc.Kind != yaml.MappingNode {
			continue
		}
		path := append([]string{"server"}, keys...)
		node := yamlPathValue(doc, path)
		if node != nil && node.Kind == yaml.ScalarNode {
			value = strings.TrimSpace(node.Value)
		}
	}
	return value
}

// persistPortOnly reads the config file at path, sets Server.Port to port, and
// saves the result. Using a clean file-round-trip ensures runtime env-var
// overrides are never written to disk (AI.md PART 5).
func persistPortOnly(path string, port string) error {
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if len(data) > 0 {
		var check Config
		if err := decodeConfig(data, &check); err != nil {
			return fmt.Errorf("parse existing config %s: %w", path, err)
		}
	}
	var root yaml.Node
	if len(data) == 0 {
		root = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	} else if err := yaml.Unmarshal(data, &root); err != nil {
		return err
	}
	if len(root.Content) == 0 {
		root.Content = []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}
	}
	if err := setYAMLScalarPath(root.Content[0], []string{"server", "port"}, port); err != nil {
		return err
	}
	encoded, err := yaml.Marshal(&root)
	if err != nil {
		return err
	}
	return writeConfigAtomic(path, encoded)
}

func writeConfigAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".server.yml-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

func decodeConfig(data []byte, cfg *Config) error {
	var err error
	data, err = canonicalToRuntimeYAML(data)
	if err != nil {
		return err
	}
	data = normalizeBoolDocument(data, cfg)
	decoder := yaml.NewDecoder(strings.NewReader(string(data)))
	decoder.KnownFields(true)
	if err := decoder.Decode(cfg); err != nil {
		return err
	}
	cfg.Server.Lang = cfg.Server.I18n.DefaultLanguage
	return nil
}

// SplitPorts parses a port specification into an optional plain-HTTP port and an
// optional HTTPS port following the PART 15 dual-port rule ("First = HTTP,
// Second = HTTPS"). A single value (e.g. "8080") returns (value, "") and the
// caller applies the existing single-port TLS logic. A comma- or colon-separated
// pair returns the first field as HTTP and the second as HTTPS. A falsey HTTP
// field is returned empty to represent HTTPS-only service.
func SplitPorts(spec string) (httpPort, httpsPort string) {
	spec = strings.TrimSpace(spec)
	commaCount := strings.Count(spec, ",")
	colonCount := strings.Count(spec, ":")
	if commaCount == 1 && colonCount == 0 {
		parts := strings.SplitN(spec, ",", 2)
		first, second := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		if isFalseyHTTPPort(first) {
			first = ""
		}
		return first, second
	}
	if colonCount == 1 && commaCount == 0 {
		parts := strings.SplitN(spec, ":", 2)
		first, second := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		if isFalseyHTTPPort(first) {
			first = ""
		}
		return first, second
	}
	return spec, ""
}

// randomUnusedPort picks a random port in [lo, hi] that can be bound.
func randomUnusedPort(lo, hi int) (int, error) {
	ports := rand.Perm(hi - lo + 1)
	for _, offset := range ports {
		port := lo + offset
		ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
		if err != nil {
			continue
		}
		_ = ln.Close()
		return port, nil
	}
	return 0, fmt.Errorf("no unused port found in %d-%d", lo, hi)
}

// ConfigManager watches a config file and hot-reloads eligible settings.
// Restart-required settings are logged as warnings but not applied.
type ConfigManager struct {
	configPath      string
	current         *Config
	lastModTime     time.Time
	lastFingerprint string
	reloadRejected  func([]string)
	mu              sync.RWMutex
}

// NewConfigManager constructs a ConfigManager for configPath with the already-loaded cfg as its initial state.
func NewConfigManager(configPath string, cfg *Config) *ConfigManager {
	var modTime time.Time
	if info, err := os.Stat(configPath); err == nil {
		modTime = info.ModTime()
	}
	return &ConfigManager{
		configPath:      configPath,
		current:         cfg,
		lastModTime:     modTime,
		lastFingerprint: configFilesFingerprint(configPath),
	}
}

// Get returns the current active config. Safe for concurrent use.
func (m *ConfigManager) Get() *Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.current
}

// SetReloadRejectedHook registers a callback for rejected file reloads. The
// callback receives configuration key names only; parse error text and values
// are deliberately not passed to the application audit log.
func (m *ConfigManager) SetReloadRejectedHook(hook func([]string)) {
	m.mu.Lock()
	m.reloadRejected = hook
	m.mu.Unlock()
}

// Start launches the background polling goroutine; it runs until stop is closed.
// Optional onChange callbacks are called after each successful hot-reload with the new config.
func (m *ConfigManager) Start(stop <-chan struct{}, onChange ...func(*Config)) {
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if next := m.checkFileChanges(); next != nil {
					for _, fn := range onChange {
						fn(next)
					}
				}
			case <-stop:
				return
			}
		}
	}()
}

// checkFileChanges stat-checks the config file and reloads if the modtime changed.
// Returns the new config on a successful reload, nil otherwise.
func (m *ConfigManager) checkFileChanges() *Config {
	info, _ := os.Stat(m.configPath)
	fingerprint := configFilesFingerprint(m.configPath)
	if m.lastFingerprint != "" && fingerprint == m.lastFingerprint {
		return nil
	}
	if m.lastFingerprint == "" && (info == nil || !info.ModTime().After(m.lastModTime)) {
		return nil
	}

	next, err := loadFileWithPermissionRepair(m.configPath, false, false)
	if err != nil {
		m.mu.Lock()
		m.lastFingerprint = fingerprint
		if info != nil {
			m.lastModTime = info.ModTime()
		}
		m.mu.Unlock()
		m.mu.RLock()
		hook := m.reloadRejected
		m.mu.RUnlock()
		if hook != nil {
			hook(rejectedConfigKeys(m.configPath, err))
		}
		log.Printf("[config] reload rejected; active settings remain in effect (%T)", err)
		return nil
	}

	m.mu.Lock()
	prev := m.current
	m.applyHotSettings(prev, next)
	m.current = next
	if info != nil {
		m.lastModTime = info.ModTime()
	}
	m.lastFingerprint = fingerprint
	m.mu.Unlock()

	log.Printf("[config] reloaded from %s", m.configPath)
	return next
}

var (
	configErrorPathPattern  = regexp.MustCompile(`\b(?:server|paste|web|data)(?:\.[A-Za-z0-9_-]+)+\b`)
	configErrorLinePattern  = regexp.MustCompile(`line\s+([0-9]+)`)
	configKeyLinePattern    = regexp.MustCompile(`^\s*([A-Za-z0-9_-]+)\s*:`)
	configSourcePathPattern = regexp.MustCompile(`^([^:]+):([0-9]+):`)
)

func rejectedConfigKeys(path string, cause error) []string {
	if cause == nil {
		return nil
	}
	seen := make(map[string]struct{})
	var keys []string
	add := func(key string) {
		key = strings.TrimSpace(key)
		if key == "" {
			return
		}
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		keys = append(keys, key)
	}
	for _, match := range configErrorPathPattern.FindAllString(cause.Error(), -1) {
		if strings.HasSuffix(match, ".yml") || strings.HasSuffix(match, ".yaml") {
			continue
		}
		add(match)
	}
	if len(keys) > 0 {
		slices.Sort(keys)
		return keys
	}
	sourceMatch := configSourcePathPattern.FindStringSubmatch(cause.Error())
	if len(sourceMatch) == 3 {
		sourcePath := sourceMatch[1]
		if !filepath.IsAbs(sourcePath) {
			sourcePath = filepath.Join(filepath.Dir(path), sourcePath)
		}
		baseDir, baseErr := filepath.Abs(filepath.Dir(path))
		candidatePath, candidateErr := filepath.Abs(sourcePath)
		if baseErr == nil && candidateErr == nil {
			if rel, relErr := filepath.Rel(baseDir, candidatePath); relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
				path = candidatePath
			}
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	lineNumbers := configErrorLinePattern.FindAllStringSubmatch(cause.Error(), -1)
	if len(sourceMatch) == 3 {
		lineNumbers = append(lineNumbers, []string{sourceMatch[0], sourceMatch[2]})
	}
	lines := strings.Split(string(data), "\n")
	for _, match := range lineNumbers {
		lineNumber, convErr := strconv.Atoi(match[1])
		if convErr != nil || lineNumber < 1 || lineNumber > len(lines) {
			continue
		}
		type keyLevel struct {
			indent int
			key    string
		}
		var parents []keyLevel
		var rejected string
		for i := 0; i < lineNumber; i++ {
			line := lines[i]
			if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
				continue
			}
			indent := len(line) - len(strings.TrimLeft(line, " \t"))
			keyMatch := configKeyLinePattern.FindStringSubmatch(line)
			if len(keyMatch) == 0 {
				continue
			}
			for len(parents) > 0 && parents[len(parents)-1].indent >= indent {
				parents = parents[:len(parents)-1]
			}
			parts := make([]string, 0, len(parents)+1)
			for _, parent := range parents {
				parts = append(parts, parent.key)
			}
			parts = append(parts, keyMatch[1])
			candidate := strings.Join(parts, ".")
			if i == lineNumber-1 {
				rejected = candidate
				break
			}
			parents = append(parents, keyLevel{indent: indent, key: keyMatch[1]})
		}
		if rejected != "" {
			add(rejected)
		}
	}
	slices.Sort(keys)
	return keys
}

// applyHotSettings logs warnings for restart-required changes and applies
// hot-reloadable settings from next into next (they are always applied on swap).
// The separate prev reference allows detecting which restart-required keys changed.
func (m *ConfigManager) applyHotSettings(prev, next *Config) {
	if prev.Server.Port != next.Server.Port {
		log.Printf("[config] WARNING: server.port changed from %s to %s — restart required",
			prev.Server.Port, next.Server.Port)
	}
	if prev.Server.Address != next.Server.Address {
		log.Printf("[config] WARNING: server.address changed (%s → %s) — restart required",
			prev.Server.Address, next.Server.Address)
	}
	if prev.Server.Database.Type != next.Server.Database.Type || prev.Server.Database.Path != next.Server.Database.Path {
		log.Printf("[config] WARNING: database settings changed — restart required")
	}
	if !reflect.DeepEqual(prev.Server.Tor, next.Server.Tor) {
		log.Printf("[config] hot-reload: tor settings changed; restarting Tor child process")
	}
	if prev.Server.Limits.MaxBodySize != next.Server.Limits.MaxBodySize ||
		!reflect.DeepEqual(prev.Server.Limits.MaxActiveRequests, next.Server.Limits.MaxActiveRequests) ||
		prev.Server.Limits.ReadTimeout != next.Server.Limits.ReadTimeout ||
		prev.Server.Limits.WriteTimeout != next.Server.Limits.WriteTimeout ||
		prev.Server.Limits.IdleTimeout != next.Server.Limits.IdleTimeout {
		log.Printf("[config] hot-reload: server.limits updated")
	}

	// Hot-reloadable settings are applied by replacing the entire current pointer
	// on the outer swap. Log what changed for operator visibility.
	if prev.Server.Logging.Level != next.Server.Logging.Level {
		log.Printf("[config] hot-reload: logging.level %s → %s",
			prev.Server.Logging.Level, next.Server.Logging.Level)
	}
	if prev.Server.RateLimit.Read != next.Server.RateLimit.Read ||
		prev.Server.RateLimit.Write != next.Server.RateLimit.Write ||
		prev.Server.RateLimit.Health != next.Server.RateLimit.Health ||
		prev.Server.RateLimit.Strict != next.Server.RateLimit.Strict ||
		prev.Server.RateLimit.AuthFailures != next.Server.RateLimit.AuthFailures ||
		prev.Server.RateLimit.GlobalBurst != next.Server.RateLimit.GlobalBurst {
		log.Printf("[config] hot-reload: rate_limit settings updated")
	}
	if !slices.Equal(prev.Server.Cors.AllowedOrigins, next.Server.Cors.AllowedOrigins) ||
		prev.Server.Cors.AllowCredentials != next.Server.Cors.AllowCredentials ||
		prev.Server.Cors.MaxAge != next.Server.Cors.MaxAge {
		log.Printf("[config] hot-reload: cors policy updated")
	}
	if prev.Web.SiteTitle != next.Web.SiteTitle || prev.Web.Theme != next.Web.Theme {
		log.Printf("[config] hot-reload: branding settings updated")
	}
}

// StartupScheme returns "https" when the server is configured to serve TLS and
// "http" otherwise. Without a live request the protocol comes from config:
// server.tls.enabled, Let's Encrypt, or port 443 all imply HTTPS (PART 12/15).
func (c *Config) StartupScheme() string {
	_, httpsPort := SplitPorts(c.Server.Port)
	if httpsPort != "" {
		return "https"
	}
	if c.Server.TLS.Enabled || c.Server.TLS.LetsEncrypt.Enabled {
		return "https"
	}
	if strings.TrimSpace(c.Server.Port) == "443" {
		return "https"
	}
	return "http"
}

// StartupBaseURL builds the canonical base URL when no HTTP request is
// available (startup banner, background-task email links, the raw-TCP termbin
// reply). server.baseurl is a path prefix, never an absolute origin (PART 12).
func (c *Config) StartupBaseURL() string {
	proto := c.StartupScheme()
	fqdn := c.ResolveFQDN()
	if fqdn == "" {
		return ""
	}
	httpPort, httpsPort := SplitPorts(c.Server.Port)
	port := httpPort
	if httpsPort != "" {
		port = httpsPort
	}
	if (proto == "http" && port == "80") || (proto == "https" && port == "443") {
		port = ""
	}
	host := fqdn
	if port != "" {
		host = net.JoinHostPort(fqdn, port)
	}
	base := proto + "://" + host
	if prefix, err := paths.SafePath(c.Server.BaseURL); err == nil && prefix != "" {
		base += "/" + prefix
	}
	return base
}

// legacyKeyMoves lists top-level config keys that older releases wrote outside
// `server:`; each is read from server.<key> now (AI.md location).
// migrateLegacyKeys rewrites an older server.yml so keys that moved are read
// from their new location, never overwriting a value already set there. A
// document that does not parse as a YAML mapping is returned unchanged so the
// normal decode reports the syntax error.
func migrateLegacyKeys(data []byte) []byte {
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil || doc == nil {
		return data
	}
	changed := migrateWebSecurityKeys(doc)
	changed = migrateLegacyMetricsKeys(doc) || changed
	changed = migrateLegacyDNSProvider(doc) || changed
	changed = migrateLegacySchedules(doc) || changed
	changed = migrateSchedulerTaskKeys(doc) || changed
	changed = removeLegacyDatabaseCacheSwitches(doc) || changed
	changed = removeLegacyRateLimitEnabled(doc) || changed
	changed = removeLegacyGeoIPSettings(doc) || changed
	changed = migrateServerSections(doc) || changed
	changed = migrateSectionAliases(doc) || changed
	changed = canonicalizeLegacyFields(doc) || changed
	if !changed {
		return data
	}
	out, err := yaml.Marshal(doc)
	if err != nil {
		return data
	}
	return out
}

func migrateSectionAliases(doc map[string]any) bool {
	changed := false
	aliases := [][2]string{
		{"database", "db"},
		{"logs", "log"},
		{"notifications", "notify"},
		{"rate_limit", "limit"},
		{"limits", "limit"},
		{"pages", "page"},
		{"tokens", "token"},
		{"trusted_proxies", "proxy"},
	}
	for _, alias := range aliases {
		old, canonical := alias[0], alias[1]
		legacy, exists := doc[old]
		if !exists {
			continue
		}
		doc[canonical] = mergeRuntimeValue(legacy, doc[canonical])
		delete(doc, old)
		changed = true
	}
	return changed
}

func migrateServerSections(doc map[string]any) bool {
	server, ok := doc["server"].(map[string]any)
	if !ok {
		return false
	}
	changed := false
	for key, canonical := range runtimeServerSections {
		legacy, exists := server[key]
		if !exists {
			continue
		}
		doc[canonical] = mergeRuntimeValue(legacy, doc[canonical])
		delete(server, key)
		changed = true
	}
	for _, key := range []string{"web", "paste", "data"} {
		value, exists := server[key]
		if !exists {
			continue
		}
		doc[key] = mergeRuntimeValue(value, doc[key])
		delete(server, key)
		changed = true
	}
	if value, exists := server["rate_limit"]; exists {
		doc["limit"] = mergeRuntimeValue(value, doc["limit"])
		delete(server, "rate_limit")
		changed = true
	}
	if value, exists := server["limits"]; exists {
		doc["limit"] = mergeRuntimeValue(value, doc["limit"])
		delete(server, "limits")
		changed = true
	}
	if value, exists := server["tokens"]; exists {
		doc["token"] = mergeRuntimeValue(value, doc["token"])
		delete(server, "tokens")
		changed = true
	}
	if value, exists := server["pidfile"]; exists {
		if _, hasCanonical := server["pid"]; !hasCanonical {
			server["pid"] = value
		}
		delete(server, "pidfile")
		changed = true
	}
	if value, exists := server["data_dir"]; exists {
		data, _ := doc["data"].(map[string]any)
		if data == nil {
			data = map[string]any{}
		}
		if _, hasCanonical := data["dir"]; !hasCanonical {
			data["dir"] = value
		}
		doc["data"] = data
		delete(server, "data_dir")
		changed = true
	}
	for _, key := range []string{"cors", "csrf"} {
		value, exists := server[key]
		if !exists {
			continue
		}
		web, _ := doc["web"].(map[string]any)
		if web == nil {
			web = map[string]any{}
		}
		if _, hasCanonical := web[key]; !hasCanonical {
			web[key] = value
		}
		doc["web"] = web
		delete(server, key)
		changed = true
	}
	if len(server) == 0 {
		delete(doc, "server")
	}
	return changed
}

func migrateLegacyMetricsKeys(doc map[string]any) bool {
	server, _ := doc["server"].(map[string]any)
	changed := migrateLegacyMetricsMap(doc["metrics"])
	if server != nil {
		changed = migrateLegacyMetricsMap(server["metrics"]) || changed
	}
	return changed
}

func migrateLegacyMetricsMap(raw any) bool {
	metrics, _ := raw.(map[string]any)
	if metrics == nil {
		return false
	}
	changed := false
	move := func(source map[string]any, oldKey string, target map[string]any, newKey string) {
		value, exists := source[oldKey]
		if !exists {
			return
		}
		if _, alreadyCanonical := target[newKey]; !alreadyCanonical {
			target[newKey] = value
		}
		delete(source, oldKey)
		changed = true
	}
	auth, _ := metrics["auth"].(map[string]any)
	if auth != nil {
		move(auth, "allow_unauthenticated", metrics, "allow_unauthenticated")
		tokens, _ := auth["tokens"].(map[string]any)
		if tokens != nil {
			for oldService, newService := range map[string]string{
				"prometheus": "prometheus", "grafana": "grafana", "loki": "loki",
			} {
				value, exists := tokens[oldService]
				if !exists {
					continue
				}
				service, _ := metrics[newService].(map[string]any)
				if service == nil {
					service = map[string]any{}
					metrics[newService] = service
				}
				key := "token"
				if newService == "loki" {
					key = "pull"
					lokiToken, _ := service["token"].(map[string]any)
					if lokiToken == nil {
						lokiToken = map[string]any{}
						service["token"] = lokiToken
					}
					service = lokiToken
				}
				if _, alreadyCanonical := service[key]; !alreadyCanonical {
					service[key] = value
				}
				delete(tokens, oldService)
				changed = true
			}
			if len(tokens) == 0 {
				delete(auth, "tokens")
			}
		}
		if len(auth) == 0 {
			delete(metrics, "auth")
		}
	}
	move(metrics, "token", ensureMap(metrics, "prometheus"), "token")
	return changed
}

func ensureMap(parent map[string]any, key string) map[string]any {
	child, _ := parent[key].(map[string]any)
	if child == nil {
		child = map[string]any{}
		parent[key] = child
	}
	return child
}

func removeLegacyDatabaseCacheSwitches(doc map[string]any) bool {
	server, _ := doc["server"].(map[string]any)
	databaseConfig, _ := doc["db"].(map[string]any)
	if databaseConfig == nil && server != nil {
		databaseConfig, _ = server["database"].(map[string]any)
	}
	if databaseConfig == nil {
		return false
	}
	cache, ok := databaseConfig["cache"].(map[string]any)
	if !ok {
		return false
	}
	changed := false
	for _, key := range []string{"enabled", "offline_mode"} {
		if _, exists := cache[key]; exists {
			delete(cache, key)
			changed = true
		}
	}
	if len(cache) == 0 {
		delete(databaseConfig, "cache")
	}
	return changed
}

func migrateLegacyDNSProvider(doc map[string]any) bool {
	server, _ := doc["server"].(map[string]any)
	sslConfig, _ := doc["ssl"].(map[string]any)
	if sslConfig == nil && server != nil {
		sslConfig, _ = server["ssl"].(map[string]any)
	}
	if sslConfig == nil {
		return false
	}
	letsencrypt, _ := sslConfig["letsencrypt"].(map[string]any)
	dns01, _ := sslConfig["dns01"].(map[string]any)
	if letsencrypt == nil {
		letsencrypt = map[string]any{}
	}
	_, canonicalExists := letsencrypt["dns_provider"]
	changed := false
	if _, exists := dns01["provider"]; exists {
		if _, canonicalExists := letsencrypt["dns_provider"]; !canonicalExists {
			letsencrypt["dns_provider"] = dns01["provider"]
		}
		delete(dns01, "provider")
		changed = true
	}
	if value, exists := letsencrypt["provider"]; exists {
		if !canonicalExists {
			letsencrypt["dns_provider"] = value
		}
		delete(letsencrypt, "provider")
		changed = true
	}
	if len(dns01) == 0 {
		delete(sslConfig, "dns01")
	}
	if len(letsencrypt) != 0 {
		sslConfig["letsencrypt"] = letsencrypt
	}
	return changed
}

func migrateSchedulerTaskKeys(doc map[string]any) bool {
	server, _ := doc["server"].(map[string]any)
	schedulerConfig, _ := doc["scheduler"].(map[string]any)
	serverScheduler := false
	if schedulerConfig == nil && server != nil {
		schedulerConfig, _ = server["scheduler"].(map[string]any)
		serverScheduler = schedulerConfig != nil
	}
	if schedulerConfig == nil {
		return false
	}
	tasks, ok := schedulerConfig["tasks"].(map[string]any)
	if !ok {
		return false
	}
	allowed := map[string]bool{
		"enabled": true, "schedule": true, "retry_on_fail": true,
		"retry_delay": true, "timeout": true,
	}
	changed := true
	delete(schedulerConfig, "tasks")
	for taskID, raw := range tasks {
		task, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if !builtInScheduleIDs[taskID] {
			log.Printf("[config] WARNING: unknown scheduler task %q was preserved in the configuration backup", taskID)
			continue
		}
		canonicalTask, _ := schedulerConfig[taskID].(map[string]any)
		if canonicalTask == nil {
			canonicalTask = map[string]any{}
		}
		for key := range task {
			if !allowed[key] {
				delete(task, key)
				log.Printf("[config] WARNING: removed unsupported server.scheduler.tasks.%s.%s key", taskID, key)
			}
		}
		for key, value := range task {
			if _, exists := canonicalTask[key]; !exists {
				canonicalTask[key] = value
			}
		}
		schedulerConfig[taskID] = canonicalTask
		changed = true
	}
	if serverScheduler {
		server["scheduler"] = schedulerConfig
	}
	return changed
}

var builtInScheduleIDs = map[string]bool{
	"ssl_renewal": true, "blocklist_update": true, "cve_update": true,
	"token_cleanup":   true,
	"keyserver_retry": true, "log_rotation": true, "security_cleanup": true, "cookie_key_rotation": true, "disk_check": true,
	"database_check": true, "backup_daily": true, "backup_hourly": true,
	"healthcheck_self": true, "ip_block_cleanup": true,
	"geoip_update": true, "tor_health": true, "i2p_health": true,
	"update_check": true,
}

func migrateLegacySchedules(doc map[string]any) bool {
	server, ok := doc["server"].(map[string]any)
	if !ok {
		return false
	}
	legacy, ok := server["schedule"].(map[string]any)
	if !ok {
		return false
	}
	valid := make(map[string]any)
	bad := false
	for id, raw := range legacy {
		expression, scalar := raw.(string)
		_, known := builtInScheduleIDs[id]
		if !scalar || !known {
			bad = true
			continue
		}
		if _, err := schedule.ParseSchedule(expression); err != nil {
			bad = true
			continue
		}
		valid[id] = expression
	}
	if bad {
		log.Printf("[config] WARNING: unknown or malformed server.schedule entries were preserved in server.yml.bak")
	}
	canonicalScheduler, _ := doc["scheduler"].(map[string]any)
	if canonicalScheduler == nil {
		canonicalScheduler = map[string]any{}
	}
	for id, value := range valid {
		task, _ := canonicalScheduler[id].(map[string]any)
		if task == nil {
			task = map[string]any{}
		}
		if _, exists := task["schedule"]; !exists {
			task["schedule"] = value
		}
		canonicalScheduler[id] = task
	}
	doc["scheduler"] = canonicalScheduler
	delete(server, "schedule")
	return true
}

func removeLegacyGeoIPSettings(doc map[string]any) bool {
	server, _ := doc["server"].(map[string]any)
	geoip, _ := doc["geoip"].(map[string]any)
	legacy := geoip == nil && server != nil
	if legacy {
		geoip, _ = server["geoip"].(map[string]any)
	}
	if geoip == nil {
		return false
	}
	changed := false
	for _, key := range []string{"enabled", "dir", "databases"} {
		if _, exists := geoip[key]; exists {
			delete(geoip, key)
			changed = true
		}
	}
	if len(geoip) == 0 {
		if legacy {
			delete(server, "geoip")
		} else {
			delete(doc, "geoip")
		}
	}
	return changed
}

func mergeLegacyMapping(legacy, canonical map[string]any) map[string]any {
	merged := make(map[string]any, len(legacy)+len(canonical))
	for key, value := range legacy {
		merged[key] = value
	}
	for key, value := range canonical {
		if old, exists := merged[key]; exists {
			oldMap, oldOK := old.(map[string]any)
			newMap, newOK := value.(map[string]any)
			if oldOK && newOK {
				merged[key] = mergeLegacyMapping(oldMap, newMap)
				continue
			}
		}
		merged[key] = value
	}
	return merged
}

func removeLegacyRateLimitEnabled(doc map[string]any) bool {
	changed := false
	remove := func(value any) {
		if limits, ok := value.(map[string]any); ok {
			if _, exists := limits["enabled"]; exists {
				delete(limits, "enabled")
				changed = true
			}
		}
	}
	if server, ok := doc["server"].(map[string]any); ok {
		remove(server["rate_limit"])
	}
	remove(doc["rate_limit"])
	remove(doc["limit"])
	return changed
}

// legacyWebSecurityMoves lists the web.security keys that AI.md PART 11 places
// under server.security.
var legacyWebSecurityMoves = []string{
	"encryption_key", "allowlist", "blocked_ips", "blocklists", "cve", "trivy",
}

// migrateWebSecurityKeys moves legacy web.security.<key> values to
// server.security.<key> in doc without overwriting a value already present at
// the new location. It reports whether doc changed.
func migrateWebSecurityKeys(doc map[string]any) bool {
	web, _ := doc["web"].(map[string]any)
	old, _ := web["security"].(map[string]any)
	if old == nil {
		return false
	}
	changed := false
	for _, key := range legacyWebSecurityMoves {
		val, ok := old[key]
		if !ok {
			continue
		}
		server, _ := doc["server"].(map[string]any)
		if server == nil {
			server = map[string]any{}
		}
		sec, _ := server["security"].(map[string]any)
		if sec == nil {
			sec = map[string]any{}
		}
		if _, exists := sec[key]; !exists {
			sec[key] = val
		}
		server["security"] = sec
		doc["server"] = server
		delete(old, key)
		changed = true
	}
	return changed
}

// ReportsConfig is web.reports.* (PART 11 → Reporting API): per-IP limits for
// the public /api/{api_version}/server/reports/{name} endpoints.
type ReportsConfig struct {
	// RateLimitPerMinute is the max reports per minute per IP across all types.
	RateLimitPerMinute int `yaml:"rate_limit_per_minute"`
	// RateLimitPerIPBurst is the short-window ceiling (max reports per 10 seconds per IP).
	RateLimitPerIPBurst int `yaml:"rate_limit_per_ip_burst"`
}

// validateReportsConfig warns and substitutes the PART 11 defaults for
// non-positive values; startup never fails on a bad reports setting.
func validateReportsConfig(r *ReportsConfig) {
	if r.RateLimitPerMinute <= 0 {
		log.Printf("[config] WARNING: invalid web.reports.rate_limit_per_minute %d, using default 60", r.RateLimitPerMinute)
		r.RateLimitPerMinute = 60
	}
	if r.RateLimitPerIPBurst <= 0 {
		log.Printf("[config] WARNING: invalid web.reports.rate_limit_per_ip_burst %d, using default 10", r.RateLimitPerIPBurst)
		r.RateLimitPerIPBurst = 10
	}
}

// validateDebugConfig warns and substitutes the PART 6 default for an invalid
// server.debug value; startup never fails on a bad debug setting.
func validateDebugConfig(d *DebugConfig) {
	if d.BlockProfileRate < 0 {
		log.Printf("[config] WARNING: invalid debug.block_profile_rate %d, using default 1", d.BlockProfileRate)
		d.BlockProfileRate = 1
	}
	if d.MutexProfileFraction < 0 {
		log.Printf("[config] WARNING: invalid debug.mutex_profile_fraction %d, using default 1", d.MutexProfileFraction)
		d.MutexProfileFraction = 1
	}
	if n, err := ParseSize(d.MaxBodyLogSize, -1); err != nil || n <= 0 {
		if d.MaxBodyLogSize != "" {
			log.Printf("[config] WARNING: invalid debug.max_body_log_size %q, using default 10KB", d.MaxBodyLogSize)
		}
		d.MaxBodyLogSize = "10KB"
	}
}

// validateRestoreLimits warns and substitutes the PART 21 default for any
// server.restore value that is unparsable or below its minimum; startup never
// fails on a bad limit.
func validateRestoreLimits(r *RestoreConfig) {
	def := RestoreConfig{MaxArchiveSize: "1G", MaxExpandedSize: "4G", MaxFiles: 10000, MaxFileSize: "512M", MaxRatio: 100}
	fix := func(name string, v *string, d string) {
		if n, err := ParseSize(*v, -1); err != nil || n <= 0 {
			log.Printf("[config] WARNING: invalid restore.%s %q, using default %s", name, *v, d)
			*v = d
		}
	}
	fix("max_archive_size", &r.MaxArchiveSize, def.MaxArchiveSize)
	fix("max_expanded_size", &r.MaxExpandedSize, def.MaxExpandedSize)
	fix("max_file_size", &r.MaxFileSize, def.MaxFileSize)
	if r.MaxFiles < 1 {
		log.Printf("[config] WARNING: invalid restore.max_files %d, using default %d", r.MaxFiles, def.MaxFiles)
		r.MaxFiles = def.MaxFiles
	}
	if r.MaxRatio < 1 {
		log.Printf("[config] WARNING: invalid restore.max_ratio %d, using default %d", r.MaxRatio, def.MaxRatio)
		r.MaxRatio = def.MaxRatio
	}
}

// validateBackupRetention applies the PART 21 retention rules: an invalid
// value warns and falls back to the default (max_backups 1, others 0); values
// above the recommended thresholds are accepted with a warning.
func validateBackupRetention(r *BackupRetentionConfig) {
	if r.MaxBackups < 1 {
		log.Printf("[config] WARNING: max_backups: %d invalid, using default 1", r.MaxBackups)
		r.MaxBackups = 1
	}
	for _, f := range []struct {
		name string
		v    *int
	}{{"keep_weekly", &r.KeepWeekly}, {"keep_monthly", &r.KeepMonthly}, {"keep_yearly", &r.KeepYearly}} {
		if *f.v < 0 {
			log.Printf("[config] WARNING: %s: %d invalid, using default 0", f.name, *f.v)
			*f.v = 0
		}
	}
	if r.MaxBackups > 7 {
		log.Printf("[config] WARNING: max_backups: %d exceeds recommended 7 (%d days of daily backups)", r.MaxBackups, r.MaxBackups)
	}
	if r.KeepWeekly > 8 {
		log.Printf("[config] WARNING: keep_weekly: %d exceeds recommended 8", r.KeepWeekly)
	}
	if r.KeepMonthly > 12 {
		log.Printf("[config] WARNING: keep_monthly: %d exceeds recommended 12", r.KeepMonthly)
	}
	if r.KeepYearly > 2 {
		log.Printf("[config] WARNING: keep_yearly: %d exceeds recommended 2", r.KeepYearly)
	}
}

// CLIDistConfig is the cli block (PART 32 CLI Auto-Update).
type CLIDistConfig struct {
	BinaryDownload CLIBinaryDownloadConfig `yaml:"binary_download"`
}

// CLIBinaryDownloadConfig gates GET /api/{api_version}/cli/binaries/{filename}. The default is a
// public download so new users can install the CLI before they hold a token.
type CLIBinaryDownloadConfig struct {
	Dir         string `yaml:"dir"`
	RequireAuth bool   `yaml:"require_auth"`
}

// I18nConfig is the server.i18n block (PART 30 Configuration).
type I18nConfig struct {
	Enabled            bool     `yaml:"enabled"`
	DefaultLanguage    string   `yaml:"default_language"`
	AvailableLanguages []string `yaml:"available_languages"`
	FallbackLanguage   string   `yaml:"fallback_language"`
	CookieName         string   `yaml:"cookie_name"`
	CookieMaxAge       string   `yaml:"cookie_max_age"`
}

// validateI18n keeps server.i18n usable: unknown codes are dropped, an empty
// list means all languages, the default and fallback must be available, and
// the cookie name/age must be sane. Invalid values warn and take the default.
func validateI18n(c *I18nConfig) {
	known := map[string]bool{}
	for _, l := range i18n.SupportedCodes() {
		known[l] = true
	}
	var avail []string
	seen := map[string]bool{}
	for _, l := range c.AvailableLanguages {
		l = strings.ToLower(strings.TrimSpace(l))
		if !known[l] {
			log.Printf("[config] WARNING: unsupported i18n.available_languages entry %q ignored", l)
			continue
		}
		if !seen[l] {
			seen[l] = true
			avail = append(avail, l)
		}
	}
	if len(avail) == 0 {
		avail = i18n.SupportedCodes()
		seen = map[string]bool{}
		for _, l := range avail {
			seen[l] = true
		}
	}
	c.AvailableLanguages = avail
	c.DefaultLanguage = strings.ToLower(strings.TrimSpace(c.DefaultLanguage))
	if !seen[c.DefaultLanguage] {
		log.Printf("[config] WARNING: i18n.default_language %q not available, using en", c.DefaultLanguage)
		c.DefaultLanguage = "en"
		if !seen["en"] {
			c.DefaultLanguage = avail[0]
		}
	}
	c.FallbackLanguage = strings.ToLower(strings.TrimSpace(c.FallbackLanguage))
	if !seen[c.FallbackLanguage] {
		c.FallbackLanguage = "en"
	}
	c.CookieName = strings.TrimSpace(c.CookieName)
	if c.CookieName == "" || strings.ContainsAny(c.CookieName, " \t;=,\"") {
		c.CookieName = "lang"
	}
	if age, ok := ownerCookieMaxAge(strings.TrimSpace(c.CookieMaxAge)); !ok || age <= 0 {
		log.Printf("[config] WARNING: invalid i18n.cookie_max_age %q, using default 365d", c.CookieMaxAge)
		c.CookieMaxAge = "365d"
	}
}

// I18nCookieSeconds returns server.i18n.cookie_max_age in seconds (default one year).
func (c I18nConfig) I18nCookieSeconds() int {
	if age, ok := ownerCookieMaxAge(strings.TrimSpace(c.CookieMaxAge)); ok && age > 0 {
		return int(age / time.Second)
	}
	return 365 * 24 * 60 * 60
}

// validateUpdate canonicalizes server.update.branch (devel aliases accepted)
// and bounds defer_days to 0-365; invalid values warn and take the default.
func validateUpdate(u *UpdateConfig) {
	if canon, ok := updater.NormalizeBranch(u.Branch); ok {
		u.Branch = canon
	} else {
		log.Printf("[config] WARNING: invalid update.branch %q, using default stable", u.Branch)
		u.Branch = "stable"
	}
	if u.DeferDays < 0 || u.DeferDays > 365 {
		log.Printf("[config] WARNING: invalid update.defer_days %d (0-365), using default 0", u.DeferDays)
		u.DeferDays = 0
	}
}
