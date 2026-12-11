// Package wire implements the observed Antigravity CLI 1.5.28 consumer wire
// protocol. It contains no agent loop or tool executor.
package wire

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

type Options struct {
	BaseURL             string
	AICodeURL           string
	LicenseURL          string
	Route               string // ccpa (default) or aicode; never silently changes models/routes.
	RequestReason       string
	ProxyURL            string
	UserAgent           string
	QuotaProject        string // Independent of the discovered body project.
	OnboardTier         string
	EntitlementUserTier string
	HTTPClient          *http.Client
	Models              []protocol.Model // Explicit metadata overrides/additions after discovery.
	ModelCacheTTL       time.Duration
	IdleTimeout         time.Duration
	MaxRetries          int
	MaxContinuations    int
	GzipMinBytes        int64
	EnableCredits       bool
	SkipDiscovery       bool                 // Explicit offline/static mode; requires a project and models.
	Debugf              func(string, ...any) // Sanitized control-plane diagnostics; never logs credentials or project values.
}

type Client struct {
	credentials  protocol.Credentials
	opts         Options
	httpClient   *http.Client
	initErr      error
	base         string
	quotaProject string
	mu           sync.Mutex
	prepared     bool
	project      string
	tier         string
	models       []protocol.Model
	modelsAt     time.Time
	tierSource   string
	gzipMu       sync.Mutex
	gzipDisabled map[string]bool
}

var _ protocol.Backend = (*Client)(nil)

func NewClient(credentials protocol.Credentials, opts Options) *Client {
	c := &Client{credentials: credentials, opts: opts, gzipDisabled: map[string]bool{}}
	if credentials == nil {
		c.initErr = fmt.Errorf("missing credentials")
		return c
	}
	id := credentials.Identity()
	c.project = id.ProjectID
	c.tier = id.UserTier
	c.base = strings.TrimRight(opts.BaseURL, "/")
	if c.base == "" {
		c.base = "https://daily-cloudcode-pa.googleapis.com"
		if id.Track == "gcp" {
			c.base = "https://cloudcode-pa.googleapis.com"
			c.initErr = fmt.Errorf("business account inference requires an explicitly configured compatible endpoint; BAIC/Vertex routing is not implemented")
		}
	}
	if opts.Route == "" {
		c.opts.Route = "ccpa"
	}
	if c.opts.Route != "ccpa" && c.opts.Route != "aicode" {
		c.initErr = fmt.Errorf("unsupported native route %q", c.opts.Route)
	}
	if opts.AICodeURL == "" {
		c.opts.AICodeURL = "https://aicode.googleapis.com"
	}
	c.opts.AICodeURL = strings.TrimRight(c.opts.AICodeURL, "/")
	if opts.LicenseURL == "" {
		c.opts.LicenseURL = c.opts.AICodeURL + "/v1alpha:fetchLicenses"
	}
	if opts.ModelCacheTTL <= 0 {
		c.opts.ModelCacheTTL = 5 * time.Minute
	}
	if opts.IdleTimeout <= 0 {
		c.opts.IdleTimeout = 300 * time.Second
		if c.opts.Route == "aicode" {
			c.opts.IdleTimeout = 600 * time.Second
		}
	}
	if opts.MaxRetries == 0 {
		c.opts.MaxRetries = 3
	}
	if opts.MaxRetries < 0 {
		c.opts.MaxRetries = 0
	}
	if opts.MaxContinuations == 0 {
		c.opts.MaxContinuations = 32
	}
	if opts.MaxContinuations < 0 {
		c.opts.MaxContinuations = 0
	}
	c.quotaProject = opts.QuotaProject
	if c.quotaProject == "" {
		// The original provider snapshots the project from the native token file
		// before a possible refresh. A newly discovered body project does not
		// become this header, and refreshing the token does not alter the snapshot.
		c.quotaProject = id.QuotaProject
	}
	if opts.HTTPClient != nil {
		copy := *opts.HTTPClient
		c.httpClient = &copy
	} else {
		t, err := NewTransport(opts.ProxyURL)
		if err != nil {
			c.initErr = err
		}
		c.httpClient = &http.Client{Transport: t}
	}
	if c.httpClient.CheckRedirect == nil {
		c.httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	for _, target := range []string{c.base, c.opts.AICodeURL, c.opts.LicenseURL} {
		u, err := url.Parse(target)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
			c.initErr = fmt.Errorf("invalid upstream URL")
		}
	}
	return c
}

func (c *Client) action(ctx context.Context, name, requestType, responseType string, body protocol.Object) (protocol.Object, error) {
	raw, err := marshalMessage(controlPrefix+requestType, body, false)
	if err != nil {
		return nil, err
	}
	target := c.base + "/v1internal:" + name
	if c.opts.Debugf != nil {
		fields := make([]string, 0, len(body))
		for key := range body {
			fields = append(fields, key)
		}
		sort.Strings(fields)
		c.opts.Debugf("control request: action=%s endpoint=%s fields=%v bytes=%d", name, target, fields, len(raw))
	}
	resp, err := c.do(ctx, http.MethodPost, target, raw, false)
	if err != nil {
		if c.opts.Debugf != nil {
			c.opts.Debugf("control transport error: action=%s error=%v", name, err)
		}
		return nil, err
	}
	if c.opts.Debugf != nil {
		c.opts.Debugf("control response: action=%s status=%d", name, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, responseError(resp)
	}
	defer resp.Body.Close()
	raw, err = readBounded(resp.Body, 32<<20)
	if err != nil {
		return nil, err
	}
	value, _, err := decodeMessage(responseType, raw)
	if value == nil && err == nil {
		value = protocol.Object{}
	}
	return value, err
}

func readBounded(r io.Reader, max int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("upstream response exceeds %d bytes", max)
	}
	return b, nil
}

func (c *Client) prepare(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.prepareLocked(ctx)
}

func (c *Client) prepareLocked(ctx context.Context) error {
	if c.initErr != nil {
		return c.initErr
	}
	if c.prepared {
		return nil
	}
	if c.opts.SkipDiscovery {
		if c.project == "" || len(c.opts.Models) == 0 {
			return fmt.Errorf("skip_discovery requires an account project and explicitly configured models")
		}
		c.prepared = true
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	licenseTier := ""
	if c.opts.Route == "aicode" {
		resp, err := c.do(ctx, http.MethodGet, c.opts.LicenseURL, nil, false)
		if err != nil {
			return err
		}
		if resp.StatusCode != http.StatusOK {
			return responseError(resp)
		}
		data, err := readBounded(resp.Body, 4<<20)
		_ = resp.Body.Close()
		if err != nil {
			return err
		}
		licenses, _, err := decodeMessage("google.gca.aicode.v1main.FetchLicensesResponse", data)
		if err != nil {
			return fmt.Errorf("invalid AICode license response: %w", err)
		}
		for _, item := range array(licenses["licenses"]) {
			if tier := str(object(item)["userTier"]); tier != "" {
				licenseTier = tier
				break
			}
		}
		if licenseTier == "" {
			return &protocol.Error{Status: 403, Code: "AICODE_INELIGIBLE", Message: "AICode eligibility response has no userTier"}
		}
		// The original AICode auth adapter maps the selected license to cached
		// LoadCodeAssistResponse.PaidTier. Its actual capture contains no CCPA
		// loadCodeAssist call. AICode's flat inference request needs no project.
		c.tier = licenseTier
		id := c.credentials.Identity()
		id.UserTier = licenseTier
		if err = c.credentials.UpdateIdentity(ctx, id); err != nil {
			return fmt.Errorf("persist AICode entitlement: %w", err)
		}
		c.prepared = true
		return nil
	}
	// Match the native CLI: the first loadCodeAssist request contains only
	// IDE metadata. A saved project is not sent speculatively; the server may
	// return a project that must be confirmed by the conditional second request.
	req := protocol.Object{"metadata": protocol.Object{"ideType": "ANTIGRAVITY"}}
	load, err := c.action(ctx, "loadCodeAssist", "LoadCodeAssistRequest", controlPrefix+"LoadCodeAssistResponse", req)
	if err != nil {
		return fmt.Errorf("loadCodeAssist (initial account discovery): %w", err)
	}
	if project := str(load["cloudaicompanionProject"]); project != "" && object(load["paidTier"]) == nil {
		req["cloudaicompanionProject"] = project
		load, err = c.action(ctx, "loadCodeAssist", "LoadCodeAssistRequest", controlPrefix+"LoadCodeAssistResponse", req)
		if err != nil {
			return fmt.Errorf("loadCodeAssist (project confirmation): %w", err)
		}
	}
	if failure := object(load["projectValidationError"]); number(failure["code"]) != 0 {
		return &protocol.Error{Status: 403, Code: "PROJECT_VALIDATION_FAILED", Message: str(failure["message"])}
	}
	if project := str(load["cloudaicompanionProject"]); project != "" {
		c.project = project
	}
	if tier := str(object(load["paidTier"])["id"]); tier != "" {
		c.tier, c.tierSource = tier, "paidTier"
	} else if tier = str(object(load["currentTier"])["id"]); tier != "" {
		c.tier, c.tierSource = tier, "currentTier"
	} else {
		c.tier, c.tierSource = "", "none"
	}
	if c.project == "" {
		tier := c.opts.OnboardTier
		if tier == "" {
			for _, t := range array(load["allowedTiers"]) {
				m := object(t)
				if truth(m["isDefault"]) {
					tier = str(m["id"])
					break
				}
			}
		}
		if tier == "" {
			return &protocol.Error{Status: 403, Code: "ONBOARDING_REQUIRED", Message: "account has no project; choose an allowed onboarding tier with onboard_tier"}
		}
		project, err := c.onboard(ctx, tier)
		if err != nil {
			return fmt.Errorf("onboardUser: %w", err)
		}
		c.project = project
		if c.tier == "" {
			c.tier, c.tierSource = tier, "onboardTier"
		}
	}
	id := c.credentials.Identity()
	id.ProjectID = c.project
	id.UserTier = c.tier
	if err = c.credentials.UpdateIdentity(ctx, id); err != nil {
		return fmt.Errorf("persist discovered account identity: %w", err)
	}
	c.prepared = true
	return nil
}

func (c *Client) onboard(ctx context.Context, tier string) (string, error) {
	body := protocol.Object{"tierId": tier, "metadata": protocol.Object{"ideType": "ANTIGRAVITY"}}
	if c.project != "" {
		body["cloudaicompanionProject"] = c.project
	}
	op, err := c.action(ctx, "onboardUser", "OnboardUserRequest", "google.longrunning.Operation", body)
	if err != nil {
		return "", err
	}
	for !truth(op["done"]) {
		name := str(op["name"])
		if name == "" || strings.Contains(name, "..") || strings.ContainsAny(name, "?#\\") {
			return "", fmt.Errorf("invalid onboarding operation name")
		}
		if err = pause(ctx, time.Second); err != nil {
			return "", err
		}
		resp, err := c.do(ctx, http.MethodGet, c.base+"/v1internal/"+name, nil, false)
		if err != nil {
			return "", err
		}
		if resp.StatusCode != 200 {
			return "", responseError(resp)
		}
		data, err := readBounded(resp.Body, 4<<20)
		_ = resp.Body.Close()
		if err != nil {
			return "", err
		}
		op, _, err = decodeMessage("google.longrunning.Operation", data)
		if err != nil {
			return "", err
		}
	}
	if e := object(op["error"]); e != nil {
		return "", &protocol.Error{Status: 403, Code: "ONBOARDING_FAILED", Message: str(e["message"])}
	}
	result := object(op["response"])
	if str(result["@type"]) != "type.googleapis.com/"+controlPrefix+"OnboardUserResponse" {
		return "", fmt.Errorf("unexpected onboarding operation response type")
	}
	project := str(object(result["cloudaicompanionProject"])["id"])
	if project == "" {
		return "", fmt.Errorf("onboarding completed without a project")
	}
	return project, nil
}

func (c *Client) Models(ctx context.Context) ([]protocol.Model, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.prepareLocked(ctx); err != nil {
		return nil, err
	}
	if c.models != nil && time.Since(c.modelsAt) < c.opts.ModelCacheTTL {
		return protocol.Clone(c.models), nil
	}
	if c.opts.SkipDiscovery {
		c.models = protocol.Clone(c.opts.Models)
		c.modelsAt = time.Now()
		return protocol.Clone(c.models), nil
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	// Native CLI GetEntitlement is independent from LoadCodeAssist's
	// paidTier/currentTier. BAICODE_USER_TIER wins; otherwise use an explicitly
	// supplied provider entitlement. If neither exists, omit entitlement.
	identity := c.credentials.Identity()
	entitlementTier := strings.TrimSpace(c.opts.EntitlementUserTier)
	entitlementSource := "BAICODE_USER_TIER"
	if entitlementTier == "" {
		entitlementTier = strings.TrimSpace(identity.EntitlementUserTier)
		entitlementSource = "provider.userTier"
	}
	body := protocol.Object{"project": c.project}
	if entitlementTier != "" {
		body["entitlement"] = protocol.Object{"userTier": entitlementTier}
		if location := strings.TrimSpace(identity.Region); location != "" {
			body["location"] = location
		}
	} else {
		entitlementSource = "none"
	}
	if c.opts.Debugf != nil {
		c.opts.Debugf("model catalog context: track=%s endpoint=%s project_present=%t load_tier_source=%s load_tier_present=%t entitlement_source=%s entitlement_sent=%t location_sent=%t request_fields=[project%s%s]", identity.Track, c.base, c.project != "", c.tierSource, c.tier != "", entitlementSource, entitlementTier != "", body["location"] != nil, map[bool]string{true: ",entitlement", false: ""}[entitlementTier != ""], map[bool]string{true: ",location", false: ""}[body["location"] != nil])
	}
	resp, err := c.action(ctx, "fetchAvailableModels", "FetchAvailableModelsRequest", controlPrefix+"FetchAvailableModelsResponse", body)
	if err != nil {
		return nil, fmt.Errorf("fetchAvailableModels (model catalog): %w", err)
	}
	byID := map[string]protocol.Model{}
	for id, value := range object(resp["models"]) {
		m := object(value)
		if truth(m["disabled"]) {
			continue
		}
		modelEnum := enumString(m["model"])
		gemini := nativeGeminiTarget(id, m)
		byID[id] = protocol.Model{ID: id, Name: str(m["displayName"]), ModelEnum: modelEnum, SupportsThinking: truth(m["supportsThinking"]), ThinkingLevel: int(number(m["thinkingLevel"])), ThinkingBudget: int(number(m["thinkingBudget"])), MinimumThinkingBudget: int(number(m["minThinkingBudget"])), MaxOutputTokens: int(number(m["maxOutputTokens"])), MaxInputTokens: int(number(m["maxTokens"])), IsGemini: gemini, Raw: m}
	}
	for alias, value := range object(resp["deprecatedModelIds"]) {
		id := str(object(value)["newModelId"])
		if m, ok := byID[id]; ok {
			m.Aliases = append(m.Aliases, alias)
			byID[id] = m
		}
	}
	for _, m := range c.opts.Models {
		if m.ID != "" {
			byID[m.ID] = protocol.Clone(m)
		}
	}
	models := make([]protocol.Model, 0, len(byID))
	for _, m := range byID {
		models = append(models, m)
	}
	models = collapseHydrogenVariants(models)
	sort.Slice(models, func(i, j int) bool { return models[i].ID < models[j].ID })
	if len(models) == 0 {
		return nil, &protocol.Error{Status: 503, Code: "NO_MODELS", Message: "upstream returned no enabled models; configure explicit model metadata if the account catalog is unavailable"}
	}
	c.models = models
	c.modelsAt = time.Now()
	return protocol.Clone(models), nil
}

// RefreshModels invalidates the catalog and its eligibility context, so an
// explicitly requested refresh can observe a changed plan/license. OAuth token
// refresh remains independent and is owned by the credentials provider.
func (c *Client) RefreshModels() {
	c.mu.Lock()
	c.models = nil
	c.prepared = false
	c.mu.Unlock()
}
