package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/killerprojecte/antigravity-protocol/internal/promptprofile"
	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

type Config struct {
	Listen                   string           `json:"listen"`
	StateDir                 string           `json:"state_dir"`
	APIKey                   string           `json:"api_key,omitempty"`
	Account                  string           `json:"account,omitempty"`
	Route                    string           `json:"route"`
	CloudCodeURL             string           `json:"cloud_code_url,omitempty"`
	AICodeURL                string           `json:"aicode_url,omitempty"`
	LicenseURL               string           `json:"license_url,omitempty"`
	ProxyURL                 string           `json:"proxy_url,omitempty"`
	EntitlementUserTier      string           `json:"entitlement_user_tier,omitempty"`
	QuotaProject             string           `json:"quota_project,omitempty"`
	OnboardTier              string           `json:"onboard_tier,omitempty"`
	RequestReason            string           `json:"request_reason,omitempty"`
	GzipMinBytes             *int64           `json:"gzip_min_bytes,omitempty"`
	MaxRetries               int              `json:"max_retries"`
	MaxContinuations         int              `json:"max_continuations"`
	EnableCredits            bool             `json:"enable_credits"`
	Models                   []protocol.Model `json:"models,omitempty"`
	ModelCacheSeconds        int              `json:"model_cache_seconds"`
	ResponseTTLHours         int              `json:"response_ttl_hours"`
	MaxResponseRecords       int              `json:"max_response_records"`
	MaxRequestBytes          int64            `json:"max_request_bytes"`
	MaxConcurrency           int              `json:"max_concurrency"`
	RequestTimeoutSeconds    int              `json:"request_timeout_seconds"`
	StreamIdleTimeoutSeconds int              `json:"stream_idle_timeout_seconds"`
	CORSOrigins              []string         `json:"cors_origins,omitempty"`
	OAuth                    OAuth            `json:"oauth,omitempty"`
	PromptBridge             PromptBridge     `json:"prompt_bridge"`
}

// PromptBridge is enabled by default; setting Enabled=false selects the legacy
// passthrough layout. SystemGuardrails remain in the upstream system field
// instead of the caller-instruction message prefix.
type PromptBridge struct {
	Enabled          bool     `json:"enabled"`
	Profile          string   `json:"profile,omitempty"`
	SystemGuardrails []string `json:"system_guardrails,omitempty"`
}

type OAuth struct {
	ClientID            string `json:"client_id,omitempty"`
	ClientSecret        string `json:"client_secret,omitempty"`
	UnifiedClientID     string `json:"unified_client_id,omitempty"`
	UnifiedClientSecret string `json:"unified_client_secret,omitempty"`
}

func Defaults() Config {
	dir, e := os.UserConfigDir()
	if e != nil {
		dir = "."
	}
	// An omitted threshold follows the native account's remote configuration.
	// A pointer preserves explicit local zero (disabled) and positive overrides.
	return Config{Listen: "127.0.0.1:8787", StateDir: filepath.Join(dir, "antigravity-protocol"), Route: "ccpa", MaxRetries: 3, MaxContinuations: 32, ModelCacheSeconds: 300, ResponseTTLHours: 24, MaxResponseRecords: 10000, MaxRequestBytes: 32 << 20, MaxConcurrency: 8, RequestTimeoutSeconds: 1800, StreamIdleTimeoutSeconds: 300, PromptBridge: PromptBridge{Enabled: true, Profile: promptprofile.AutoProfile}}
}

func Load(path string) (Config, error) {
	c := Defaults()
	if path != "" {
		f, e := os.Open(path)
		if e != nil {
			return c, e
		}
		defer f.Close()
		d := json.NewDecoder(f)
		d.DisallowUnknownFields()
		if e = d.Decode(&c); e != nil {
			return c, fmt.Errorf("config: %w", e)
		}
		var extra any
		if e = d.Decode(&extra); e != io.EOF {
			return c, errors.New("config must contain one JSON object")
		}
	}
	for key, dest := range map[string]*string{"AGP_LISTEN": &c.Listen, "AGP_STATE_DIR": &c.StateDir, "AGP_API_KEY": &c.APIKey, "AGP_ACCOUNT": &c.Account, "AGP_ROUTE": &c.Route, "CLOUD_CODE_URL": &c.CloudCodeURL, "AICODE_ENDPOINT_URL": &c.AICodeURL, "AGP_PROXY_URL": &c.ProxyURL, "BAICODE_USER_TIER": &c.EntitlementUserTier, "AGP_OAUTH_CLIENT_ID": &c.OAuth.ClientID, "AGP_OAUTH_CLIENT_SECRET": &c.OAuth.ClientSecret, "AGP_UNIFIED_CLIENT_ID": &c.OAuth.UnifiedClientID, "AGP_UNIFIED_CLIENT_SECRET": &c.OAuth.UnifiedClientSecret} {
		if v, ok := os.LookupEnv(key); ok {
			*dest = v
		}
	}
	if v, ok := os.LookupEnv("AGY_GZIP_REQUEST_MIN_BYTES"); ok {
		if n, e := strconv.ParseInt(strings.TrimSpace(v), 10, 64); e == nil {
			n = max(n, 0)
			c.GzipMinBytes = &n
		}
	}
	if v, ok := os.LookupEnv("AGP_PROMPT_BRIDGE"); ok {
		enabled, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return c, errors.New("AGP_PROMPT_BRIDGE must be a boolean")
		}
		c.PromptBridge.Enabled = enabled
	}
	if v := strings.TrimSpace(os.Getenv("AGP_PROMPT_PROFILE")); v != "" {
		c.PromptBridge.Profile = v
	}
	if strings.HasPrefix(c.StateDir, "~/") {
		home, e := os.UserHomeDir()
		if e != nil {
			return c, e
		}
		c.StateDir = filepath.Join(home, c.StateDir[2:])
	}
	return c, nil
}

func (c Config) Validate() error {
	host, _, e := net.SplitHostPort(c.Listen)
	if e != nil {
		return fmt.Errorf("listen must be host:port: %w", e)
	}
	loopback := host == "localhost"
	if ip := net.ParseIP(host); ip != nil {
		loopback = ip.IsLoopback()
	}
	if !loopback && len(c.APIKey) < 16 {
		return errors.New("a non-loopback listen address requires an API key with at least 16 characters")
	}
	if c.StateDir == "" {
		return errors.New("state_dir is required")
	}
	if c.Route != "ccpa" && c.Route != "aicode" {
		return errors.New("route must be ccpa or aicode")
	}
	if !promptprofile.ValidProfile(c.PromptBridge.Profile) {
		return fmt.Errorf("unknown prompt_bridge.profile %q", c.PromptBridge.Profile)
	}
	if c.MaxConcurrency < 1 || c.MaxConcurrency > 1024 {
		return errors.New("max_concurrency must be between 1 and 1024")
	}
	if c.ResponseTTLHours < 1 || c.MaxResponseRecords < 1 {
		return errors.New("response retention values must be positive")
	}
	if c.MaxRequestBytes < 1024 || c.MaxRequestBytes > 128<<20 {
		return errors.New("max_request_bytes must be between 1024 and 134217728")
	}
	if c.RequestTimeoutSeconds < 1 || c.StreamIdleTimeoutSeconds < 1 || c.ModelCacheSeconds < 1 {
		return errors.New("timeouts and model cache lifetime must be positive")
	}
	if c.MaxRetries < 0 || c.MaxRetries > 10 || c.MaxContinuations < 0 || c.MaxContinuations > 32 {
		return errors.New("max_retries must be 0..10 and max_continuations 0..32")
	}
	for name, value := range map[string]string{"cloud_code_url": c.CloudCodeURL, "aicode_url": c.AICodeURL, "license_url": c.LicenseURL, "proxy_url": c.ProxyURL} {
		if value == "" {
			continue
		}
		u, e := url.Parse(value)
		if e != nil || u.Host == "" {
			return fmt.Errorf("invalid %s", name)
		}
		if name == "proxy_url" {
			if u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5" && u.Scheme != "socks5h" {
				return errors.New("unsupported proxy URL scheme")
			}
			continue
		}
		if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("%s cannot contain credentials, query, or fragment", name)
		}
		if u.Scheme != "https" {
			ip := net.ParseIP(u.Hostname())
			if u.Scheme != "http" || (u.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback())) {
				return fmt.Errorf("%s must use HTTPS (HTTP is allowed only for loopback tests)", name)
			}
		}
	}
	for _, origin := range c.CORSOrigins {
		if origin == "*" {
			return errors.New("CORS origins must be explicit; wildcard is not supported")
		}
		u, e := url.Parse(origin)
		if e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.Path != "" {
			return fmt.Errorf("invalid CORS origin: %q", origin)
		}
	}
	return nil
}
