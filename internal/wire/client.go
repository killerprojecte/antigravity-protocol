// Package wire implements the observed Antigravity CLI 1.5.28 consumer wire
// protocol. It contains no agent loop or tool executor.
package wire

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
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
	// Native identity context is an instance snapshot. A token refresh may
	// clear its persisted source; discovery must not replace it with paidTier
	// or promote a newly returned body project into a saved native project.
	providerProject string
	entitlementTier string
	providerRegion  string
	needsOnboarding bool
	eligibilityDone bool
	mu              sync.Mutex
	prepared        bool
	project         string
	tier            string
	models          []protocol.Model
	modelsAt        time.Time
	tierSource      string
	gzipMu          sync.Mutex
	gzipDisabled    map[string]bool
	quotaMu         sync.Mutex
	quotaAt         time.Time
	quotaData       protocol.Object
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
	// QuotaProject stores the original native token's project_id provenance.
	// opts.QuotaProject is a separate header override and never feeds this body.
	c.providerProject = id.QuotaProject
	c.entitlementTier = id.EntitlementUserTier
	c.providerRegion = id.Region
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
	err := c.prepareLocked(ctx)
	needsCatalog := err == nil && c.needsOnboarding && !c.eligibilityDone
	c.mu.Unlock()
	if needsCatalog {
		// The native CLI obtains the model catalog before its new-account
		// onboarding check. Generate callers cannot skip that eligibility gate.
		_, err = c.Models(ctx)
	}
	return err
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
	load, err := c.loadNativeContext(ctx)
	if err != nil {
		return fmt.Errorf("loadCodeAssist (initial account discovery): %w", err)
	}
	// Native getCAICProject prefers the provider snapshot even if the service
	// returns a different project. Fresh callers use the returned project,
	// which may be empty; the native catalog and inference then omit it.
	c.project = c.providerProject
	if c.project == "" {
		c.project = str(load["cloudaicompanionProject"])
	}
	if tier := str(object(load["paidTier"])["id"]); tier != "" {
		c.tier, c.tierSource = tier, "paidTier"
	} else if tier = str(object(load["currentTier"])["id"]); tier != "" {
		c.tier, c.tierSource = tier, "currentTier"
	} else {
		c.tier, c.tierSource = "", "none"
	}
	c.needsOnboarding = object(load["currentTier"]) == nil || (c.project == "" && c.opts.OnboardTier != "")
	c.eligibilityDone = !c.needsOnboarding
	id := c.credentials.Identity()
	id.ProjectID = c.project
	id.UserTier = c.tier
	if err = c.credentials.UpdateIdentity(ctx, id); err != nil {
		return fmt.Errorf("persist discovered account identity: %w", err)
	}
	c.prepared = true
	return nil
}

func (c *Client) loadNativeContext(ctx context.Context) (protocol.Object, error) {
	req := protocol.Object{"metadata": protocol.Object{"ideType": "ANTIGRAVITY"}}
	if c.providerProject != "" {
		req["cloudaicompanionProject"] = c.providerProject
	}
	load, err := c.action(ctx, "loadCodeAssist", "LoadCodeAssistRequest", controlPrefix+"LoadCodeAssistResponse", req)
	if err != nil {
		return nil, err
	}
	if project := str(load["cloudaicompanionProject"]); c.providerProject == "" && project != "" && object(load["paidTier"]) == nil {
		req["cloudaicompanionProject"] = project
		return c.action(ctx, "loadCodeAssist", "LoadCodeAssistRequest", controlPrefix+"LoadCodeAssistResponse", req)
	}
	return load, nil
}

// The CLI's eligibility check follows catalog discovery. Missing project alone
// does not require onboarding; missing currentTier does. A failed operation or
// HTTP error is terminal and must never be treated as permission to infer.
func (c *Client) ensureEligibilityLocked(ctx context.Context) error {
	if c.eligibilityDone || !c.needsOnboarding || c.opts.SkipDiscovery || c.opts.Route == "aicode" {
		return nil
	}
	load, err := c.loadNativeContext(ctx)
	if err != nil {
		return fmt.Errorf("loadCodeAssist (eligibility): %w", err)
	}
	if object(load["currentTier"]) != nil && c.opts.OnboardTier == "" {
		c.eligibilityDone = true
		return nil
	}
	tier := c.opts.OnboardTier
	if tier == "" {
		tier = "free-tier"
	}
	if _, err = c.onboard(ctx, tier); err != nil {
		return fmt.Errorf("onboardUser (eligibility): %w", err)
	}
	// The operation's response project is not adopted. CLI 1.5.28 reloads
	// account context after success, and only that discovery result may update
	// a fresh caller's request project. A saved provider project still wins.
	load, err = c.loadNativeContext(ctx)
	if err != nil {
		return fmt.Errorf("loadCodeAssist (after onboarding): %w", err)
	}
	c.project = c.providerProject
	if c.project == "" {
		c.project = str(load["cloudaicompanionProject"])
	}
	if paid := str(object(load["paidTier"])["id"]); paid != "" {
		c.tier, c.tierSource = paid, "paidTier"
	} else {
		c.tier, c.tierSource = str(object(load["currentTier"])["id"]), "currentTier"
	}
	id := c.credentials.Identity()
	id.ProjectID, id.UserTier = c.project, c.tier
	if err = c.credentials.UpdateIdentity(ctx, id); err != nil {
		return fmt.Errorf("persist account context after onboarding: %w", err)
	}
	c.eligibilityDone = true
	return nil
}

func (c *Client) onboard(ctx context.Context, tier string) (string, error) {
	body := protocol.Object{"tierId": tier, "metadata": protocol.Object{"ideType": "ANTIGRAVITY"}}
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
		c.models = collapseHydrogenVariants(protocol.Clone(c.opts.Models), "")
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
		entitlementTier = strings.TrimSpace(c.entitlementTier)
		entitlementSource = "provider.userTier"
	}
	body := protocol.Object{"project": c.project}
	if entitlementTier != "" {
		body["entitlement"] = protocol.Object{"userTier": entitlementTier}
		if location := strings.TrimSpace(c.providerRegion); location != "" {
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
	if err = c.ensureEligibilityLocked(ctx); err != nil {
		return nil, err
	}
	visible := nativeAgentModelIDs(resp)
	byID := map[string]protocol.Model{}
	for id, value := range object(resp["models"]) {
		m := object(value)
		if !visible[id] || truth(m["disabled"]) {
			continue
		}
		byID[id] = modelFromNativeDetails(id, m)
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
	models = collapseThinkingVariants(models, nativeCatalogDefault(resp))
	sort.Slice(models, func(i, j int) bool { return models[i].ID < models[j].ID })
	if len(models) == 0 {
		return nil, &protocol.Error{Status: 503, Code: "NO_MODELS", Message: "upstream returned no enabled models; configure explicit model metadata if the account catalog is unavailable"}
	}
	c.models = models
	c.modelsAt = time.Now()
	return protocol.Clone(models), nil
}

func modelFromNativeDetails(id string, detail protocol.Object) protocol.Model {
	raw := protocol.Clone(detail)
	if raw == nil {
		raw = protocol.Object{}
	}
	raw[nativeCatalogKey] = true
	return protocol.Model{
		ID: id, Name: str(detail["displayName"]), ModelEnum: enumString(detail["model"]),
		SupportsThinking: truth(detail["supportsThinking"]), ThinkingLevel: int(number(detail["thinkingLevel"])),
		ThinkingBudget: int(number(detail["thinkingBudget"])), MinimumThinkingBudget: int(number(detail["minThinkingBudget"])),
		MaxOutputTokens: int(number(detail["maxOutputTokens"])), MaxInputTokens: int(number(detail["maxTokens"])),
		IsGemini: nativeGeminiTarget(id, detail), Raw: raw,
	}
}

// AgentModelSorts controls the CLI's selectable agent catalog. The models map
// also contains image/tab/background models which are not necessarily valid
// --model targets. Explicit Options.Models entries are merged after this filter.
func nativeAgentModelIDs(catalog protocol.Object) map[string]bool {
	visible := make(map[string]bool)
	for _, ordering := range array(catalog["agentModelSorts"]) {
		for _, group := range array(object(ordering)["groups"]) {
			for _, id := range array(object(group)["modelIds"]) {
				visible[str(id)] = true
			}
		}
	}
	return visible
}

func nativeCatalogDefault(catalog protocol.Object) string {
	if id := str(catalog["defaultAgentModelId"]); id != "" {
		return id
	}
	// An omitted default starts at the first enabled entry in the first
	// ordering. It does not universally prefer high: low/xhigh first entries
	// select those native variants in the original executable.
	orderings := array(catalog["agentModelSorts"])
	if len(orderings) != 0 {
		models := object(catalog["models"])
		for _, group := range array(object(orderings[0])["groups"]) {
			for _, value := range array(object(group)["modelIds"]) {
				id := str(value)
				if detail := object(models[id]); detail != nil && !truth(detail["disabled"]) {
					return id
				}
			}
		}
	}
	return ""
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

type quotaBucket struct {
	BucketID          string          `json:"bucketId"`
	DisplayName       string          `json:"displayName"`
	Window            string          `json:"window"`
	RefreshWindowLabel string         `json:"refreshWindowLabel"`
	ResetTime         string          `json:"resetTime"`
	RemainingFraction json.RawMessage `json:"remainingFraction"`
	RemainingAmount   json.RawMessage `json:"remainingAmount"`
	Disabled          bool            `json:"disabled"`
}

type quotaGroup struct {
	DisplayName string        `json:"displayName"`
	Buckets     []quotaBucket `json:"buckets"`
}

// Quota refreshes the same CCPA control-plane summary used by the native CLI.
// Results are cached per authenticated Client for one minute; force refresh is
// exposed separately so dashboard polling does not repeatedly hit the quota API.
func (c *Client) Quota(ctx context.Context) (protocol.Object, error) {
	return c.QuotaWithRefresh(ctx, false)
}

func (c *Client) RefreshQuota(ctx context.Context) (protocol.Object, error) {
	return c.QuotaWithRefresh(ctx, true)
}

func (c *Client) QuotaWithRefresh(ctx context.Context, force bool) (protocol.Object, error) {
	c.quotaMu.Lock()
	defer c.quotaMu.Unlock()
	if !force && c.quotaData != nil && time.Since(c.quotaAt) < time.Minute {
		return protocol.Clone(c.quotaData), nil
	}
	if err := c.prepare(ctx); err != nil {
		return nil, fmt.Errorf("prepare account before quota lookup: %w", err)
	}
	c.mu.Lock()
	project := c.project
	c.mu.Unlock()
	body := protocol.Object{}
	if project != "" {
		body["project"] = project
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	resp, err := c.do(ctx, http.MethodPost, c.base+"/v1internal:retrieveUserQuotaSummary", raw, false)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, responseError(resp)
	}
	data, err := readBounded(resp.Body, 8<<20)
	_ = resp.Body.Close()
	if err != nil {
		return nil, err
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		return nil, fmt.Errorf("decode quota summary: %w", err)
	}
	// The native response is RetrieveUserQuotaSummaryResponse. Some compatible
	// backends wrap it in quotaSummary/response; unwrap only known envelopes.
	if nested := object(decoded["quotaSummary"]); nested != nil {
		decoded = nested
	} else if nested := object(decoded["response"]); nested != nil {
		decoded = nested
	}
	groupsRaw := array(decoded["groups"])
	groups := make([]any, 0, len(groupsRaw))
	for groupIndex, rawGroup := range groupsRaw {
		group := object(rawGroup)
		if group == nil {
			continue
		}
		label := str(group["displayName"])
		if strings.TrimSpace(label) == "" {
			label = fmt.Sprintf("Quota group %d", groupIndex+1)
		}
		bucketsRaw := array(group["buckets"])
		type normalizedBucket struct {
			data protocol.Object
			window string
		}
		parsed := make([]normalizedBucket, 0, len(bucketsRaw))
		seen := map[string]int{}
		for _, rawBucket := range bucketsRaw {
			bucket := object(rawBucket)
			if bucket == nil {
				continue
			}
			window := str(bucket["refreshWindowLabel"])
			if window == "" {
				window = str(bucket["window"])
			}
			item := protocol.Object{
				"id": str(bucket["bucketId"]),
				"display_name": str(bucket["displayName"]),
				"window": window,
				"reset_time": str(bucket["resetTime"]),
				"disabled": bucket["disabled"] == true,
			}
			if fraction, ok := validQuotaFraction(bucket["remainingFraction"]); ok {
				item["remaining_fraction"] = fraction
				item["remaining_percent"] = math.Round(fraction * 1000) / 10
			}
			if amount, ok := validQuotaScalar(bucket["remainingAmount"]); ok {
				item["remaining_amount"] = amount
			}
			if description := str(bucket["description"]); description != "" {
				item["description"] = description
			}
			if window != "" {
				seen[window]++
			}
			parsed = append(parsed, normalizedBucket{data: item, window: window})
		}
		buckets := make([]any, 0, len(parsed))
		for _, item := range parsed {
			if item.window != "" && seen[item.window] > 1 {
				item.data["ambiguous"] = true
				delete(item.data, "remaining_fraction")
				delete(item.data, "remaining_percent")
			}
			buckets = append(buckets, item.data)
		}
		groups = append(groups, protocol.Object{"display_name": label, "buckets": buckets})
	}
	result := protocol.Object{
		"fetched_at": time.Now().UTC().Format(time.RFC3339Nano),
		"groups": groups,
	}
	for _, key := range []string{"description", "modelAvailabilities", "bankedResets"} {
		if value, ok := decoded[key]; ok {
			result[key] = value
		}
	}
	c.quotaAt = time.Now()
	c.quotaData = protocol.Clone(result)
	return protocol.Clone(result), nil
}

func validQuotaFraction(value any) (float64, bool) {
	number, ok := value.(float64)
	if !ok || math.IsNaN(number) || math.IsInf(number, 0) || number < 0 || number > 1 {
		return 0, false
	}
	return number, true
}

func validQuotaScalar(value any) (any, bool) {
	switch v := value.(type) {
	case string:
		if strings.TrimSpace(v) == "" { return nil, false }
		return v, true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) { return nil, false }
		return v, true
	default:
		return nil, false
	}
}
