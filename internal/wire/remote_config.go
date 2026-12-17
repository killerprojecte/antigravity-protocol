package wire

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

const (
	nativeMendelInterval      = time.Minute
	nativeAICodeConfigTTL     = 30 * time.Second
	nativeMendelHandoffBudget = 1500 * time.Millisecond
	nativeAICodeMendelTimeout = 10 * time.Second
	nativeAICodeScopeCooldown = time.Hour
)

type aicodeConfigQuotaKey struct{}
type remoteRequestEpochKey struct{}

var errRemoteConfigStale = errors.New("remote configuration belongs to an earlier credential epoch")

// Snapshots are immutable after publication. The base (MODEL_UNSPECIFIED)
// flags govern transport; model-specific experiments belong to the caller's
// agent runtime and must not be substituted for these account-wide values.
type remoteConfigSnapshot struct {
	flags         map[string]protocol.Object
	experimentIDs []any
	source        string
	fetchedAt     time.Time
	authEpoch     uint64
}

func (s *remoteConfigSnapshot) enabled(name string) bool {
	return s != nil && truth(s.flags[name]["boolValue"])
}

func (s *remoteConfigSnapshot) integer(name string) int64 {
	if s == nil {
		return 0
	}
	// The native descriptor canonicalizes int64 values to decimal strings.
	// A stringValue with the same spelling is a different oneof and is ignored.
	n, _ := strconv.ParseInt(str(s.flags[name]["intValue"]), 10, 64)
	return n
}

type remoteConfigFetch struct {
	done chan struct{}
	err  error
}

type remoteConfigState struct {
	ctx               context.Context
	cancel            context.CancelFunc
	start             sync.Once
	ready             chan struct{}
	done              chan struct{}
	wake              chan struct{}
	interval          time.Duration
	snapshot          atomic.Pointer[remoteConfigSnapshot]
	mu                sync.Mutex
	inFlight          *remoteConfigFetch
	lastError         error
	token             string
	authEpoch         uint64
	handoffAttempted  bool
	scopeMissingUntil time.Time
	aicodeConfig      *remoteConfigSnapshot
	aicodeConfigAt    time.Time
}

func newRemoteConfigState(parent context.Context) *remoteConfigState {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	return &remoteConfigState{ctx: ctx, cancel: cancel, ready: make(chan struct{}), done: make(chan struct{}), wake: make(chan struct{}, 1), interval: nativeMendelInterval}
}

func (c *Client) startRemoteConfig() (started bool) {
	c.remote.start.Do(func() {
		started = true
		go c.remoteConfigLoop()
	})
	return started
}

func (c *Client) remoteConfigLoop() {
	defer close(c.remote.done)
	ticker := time.NewTicker(c.remote.interval)
	defer ticker.Stop()
	_ = c.pollRemoteConfig(c.remote.ctx, false)
	close(c.remote.ready)
	for {
		select {
		case <-c.remote.ctx.Done():
			return
		case <-ticker.C:
			_ = c.pollRemoteConfig(c.remote.ctx, false)
		case <-c.remote.wake:
			// A lazy token refresh coalesces into one pending poll. Let an
			// existing manual refresh finish before spending the native 10s
			// budget on the pending attempt under the new credentials.
			c.remote.mu.Lock()
			fetch := c.remote.inFlight
			c.remote.mu.Unlock()
			if fetch != nil {
				select {
				case <-c.remote.ctx.Done():
					return
				case <-fetch.done:
				}
			}
			// Notifications received while the pending attempt was waiting
			// refer to credentials it will read when it starts. Coalesce them;
			// a later change during that attempt can enqueue one new poll.
			select {
			case <-c.remote.wake:
			default:
			}
			_ = c.pollRemoteConfigWithBudget(c.remote.ctx, false, nativeAICodeMendelTimeout)
		}
	}
}

func (c *Client) waitRemoteConfig(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.remote.ctx.Done():
		return c.remote.ctx.Err()
	case <-c.remote.ready:
		if err := ctx.Err(); err != nil {
			return err
		}
		return c.remote.ctx.Err()
	}
}

func (c *Client) ensureRemoteConfig(ctx context.Context) error {
	if c.opts.SkipDiscovery {
		return nil
	}
	c.startRemoteConfig()
	// WaitForReady in the CLI waits for the first attempt, not a successful
	// load. Failed refreshes keep the last good snapshot and retry on the ticker.
	return c.waitRemoteConfig(ctx)
}

// RefreshRemoteConfig also serves the existing explicit model-refresh action.
// A cancelled waiter does not cancel a refresh shared with another request.
func (c *Client) RefreshRemoteConfig(ctx context.Context) error {
	if c.opts.SkipDiscovery {
		return nil
	}
	if err := c.prepareAccount(ctx); err != nil {
		return err
	}
	if c.startRemoteConfig() {
		if err := c.waitRemoteConfig(ctx); err != nil {
			return err
		}
		c.remote.mu.Lock()
		err := c.remote.lastError
		c.remote.mu.Unlock()
		return err
	}
	return c.pollRemoteConfig(ctx, true)
}

func (c *Client) pollRemoteConfig(ctx context.Context, force bool) error {
	// A stalled shared request must not block readiness and all future ticks.
	// Bound it by one normal poll period, independently of individual waiters.
	return c.pollRemoteConfigWithBudget(ctx, force, nativeMendelInterval)
}

func (c *Client) pollRemoteConfigWithBudget(ctx context.Context, force bool, budget time.Duration) error {
	r := c.remote
	r.mu.Lock()
	if err := r.ctx.Err(); err != nil {
		r.mu.Unlock()
		return err
	}
	fetch := r.inFlight
	if fetch == nil {
		fetch = &remoteConfigFetch{done: make(chan struct{})}
		r.inFlight = fetch
		go func() {
			fetchCtx, cancel := context.WithTimeout(r.ctx, budget)
			defer cancel()
			snapshot, err := c.fetchRemoteConfig(fetchCtx, force)
			r.mu.Lock()
			if err == nil {
				if snapshot.authEpoch != r.authEpoch {
					err = errRemoteConfigStale
				} else {
					err = r.ctx.Err()
				}
			}
			if err == nil {
				r.snapshot.Store(snapshot)
			}
			fetch.err, r.lastError = err, err
			r.inFlight = nil
			close(fetch.done)
			r.mu.Unlock()
			// The token change that fences an obsolete result already queued
			// its refresh. Waking again here would duplicate the pending poll.
			if err != nil && c.opts.Debugf != nil && r.ctx.Err() == nil {
				c.opts.Debugf("remote configuration refresh failed; retaining the last successful snapshot: %v", err)
			}
		}()
	}
	r.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-fetch.done:
		return fetch.err
	}
}

func (c *Client) effectiveGzipMinBytes() int64 {
	if c.opts.GzipMinBytes != nil {
		return *c.opts.GzipMinBytes
	}
	return max(c.remote.snapshot.Load().integer("gzip-request-min-bytes"), 0)
}

func remoteSnapshot(body protocol.Object, source string) *remoteConfigSnapshot {
	s := &remoteConfigSnapshot{flags: make(map[string]protocol.Object), experimentIDs: array(body["experimentIds"]), source: source, fetchedAt: time.Now()}
	for _, value := range array(body["flags"]) {
		flag := object(value)
		// The native snapshot's name map uses the last duplicate. Presence and
		// the original value oneof are preserved, including explicit zero/false.
		s.flags[str(flag["name"])] = flag
	}
	return s
}

// Route handoff inspects the first matching declaration, unlike the effective
// name map above. This distinction is observable with duplicate native flags.
func remoteRequestsAICode(body protocol.Object) bool {
	for _, value := range array(body["flags"]) {
		flag := object(value)
		if str(flag["name"]) == "use-aicode-mendel" {
			return truth(flag["boolValue"])
		}
	}
	return false
}

func (c *Client) aicodeMendelAllowed() bool {
	id := c.credentials.Identity()
	if id.Track != "" && id.Track != "consumer" {
		return false
	}
	c.remote.mu.Lock()
	defer c.remote.mu.Unlock()
	return !time.Now().Before(c.remote.scopeMissingUntil)
}

func (c *Client) fetchRemoteConfig(ctx context.Context, force bool) (*remoteConfigSnapshot, error) {
	previous := c.remote.snapshot.Load()
	triedAICode := false
	if previous.enabled("use-aicode-mendel") && c.aicodeMendelAllowed() {
		triedAICode = true
		aicodeCtx, cancel := context.WithTimeout(ctx, nativeAICodeMendelTimeout)
		snapshot, err := c.fetchAICodeExperiments(aicodeCtx, force)
		cancel()
		if err == nil {
			return snapshot, nil
		}
		if errors.Is(err, errRemoteConfigStale) {
			return nil, err
		}
	}
	c.mu.Lock()
	project := c.project
	if c.opts.Route == "aicode" {
		// AICode does not discover a CCPA project through its licenses call.
		project = c.providerProject
	}
	c.mu.Unlock()
	body := protocol.Object{}
	if project != "" {
		body["project"] = project
	}
	started := time.Now()
	requestCtx, epoch := c.remoteRequestContext(ctx)
	response, err := c.action(requestCtx, "listExperiments", "ListExperimentsRequest", controlPrefix+"ListExperimentsResponse", body)
	if err != nil {
		return nil, err
	}
	if !c.remoteEpochCurrent(*epoch) {
		return nil, errRemoteConfigStale
	}
	if !triedAICode && remoteRequestsAICode(response) && c.aicodeMendelAllowed() {
		remaining := nativeMendelHandoffBudget - time.Since(started)
		c.remote.mu.Lock()
		if *epoch != c.remote.authEpoch {
			c.remote.mu.Unlock()
			return nil, errRemoteConfigStale
		}
		handoff := remaining > 0 && !c.remote.handoffAttempted
		if handoff {
			c.remote.handoffAttempted = true
		}
		c.remote.mu.Unlock()
		if handoff {
			aicodeCtx, cancel := context.WithTimeout(ctx, remaining)
			snapshot, err := c.fetchAICodeExperiments(aicodeCtx, force)
			cancel()
			if err == nil {
				return snapshot, nil
			}
			if errors.Is(err, errRemoteConfigStale) {
				return nil, err
			}
		}
	}
	snapshot := remoteSnapshot(response, "ccpa")
	snapshot.authEpoch = *epoch
	return snapshot, nil
}

func (c *Client) aicodeConfigBaseURL() string {
	if c.aicodeURLConfigured {
		return c.opts.AICodeURL
	}
	if c.base == "https://preprod-daily-cloudcode-pa.sandbox.googleapis.com" && c.remote.snapshot.Load().enabled("use-aicode-preprod-endpoint") {
		return "https://preprod-aicode.sandbox.googleapis.com"
	}
	return "https://aicode.googleapis.com"
}

func (c *Client) fetchAICodeExperiments(ctx context.Context, force bool) (*remoteConfigSnapshot, error) {
	r := c.remote
	r.mu.Lock()
	if !force && r.aicodeConfig != nil && time.Since(r.aicodeConfigAt) < nativeAICodeConfigTTL {
		cached := r.aicodeConfig
		r.mu.Unlock()
		return cached, nil
	}
	r.mu.Unlock()
	ctx, epoch := c.remoteRequestContext(ctx)
	ctx = context.WithValue(ctx, aicodeConfigQuotaKey{}, os.Getenv("AICODE_DEV_PROJECT"))
	response, err := c.do(ctx, http.MethodGet, c.aicodeConfigBaseURL()+"/v1alpha:fetchConfig", nil, false)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	raw, err := readBounded(response.Body, 32<<20)
	if err != nil {
		return nil, err
	}
	if !c.remoteEpochCurrent(*epoch) {
		return nil, errRemoteConfigStale
	}
	if response.StatusCode != http.StatusOK {
		if response.StatusCode == http.StatusForbidden && bytes.Contains(raw, []byte("ACCESS_TOKEN_SCOPE_INSUFFICIENT")) {
			r.mu.Lock()
			if *epoch != r.authEpoch {
				r.mu.Unlock()
				return nil, errRemoteConfigStale
			}
			r.scopeMissingUntil = time.Now().Add(nativeAICodeScopeCooldown)
			r.mu.Unlock()
		}
		response.Body = io.NopCloser(bytes.NewReader(raw))
		return nil, responseError(response)
	}
	config, _, err := decodeMessage("google.gca.aicode.v1main.FetchConfigResponse", raw)
	if err != nil {
		return nil, err
	}
	experiments := object(config["experimentConfig"])
	body := protocol.Object{"flags": experiments["experimentFlags"], "experimentIds": experiments["enabledExperimentIds"]}
	snapshot := remoteSnapshot(body, "aicode")
	snapshot.authEpoch = *epoch
	r.mu.Lock()
	defer r.mu.Unlock()
	if *epoch != r.authEpoch {
		return nil, errRemoteConfigStale
	}
	r.aicodeConfig, r.aicodeConfigAt = snapshot, time.Now()
	return snapshot, nil
}

// Each OAuth attempt records the epoch of the token it actually sends. This
// includes the replacement token on a successful 401 replay; capturing only
// the epoch before Token() would incorrectly discard that fresh response.
func (c *Client) remoteRequestContext(ctx context.Context) (context.Context, *uint64) {
	c.remote.mu.Lock()
	epoch := c.remote.authEpoch
	c.remote.mu.Unlock()
	return context.WithValue(ctx, remoteRequestEpochKey{}, &epoch), &epoch
}

func (c *Client) remoteEpochCurrent(epoch uint64) bool {
	c.remote.mu.Lock()
	defer c.remote.mu.Unlock()
	return epoch == c.remote.authEpoch
}

func (c *Client) wakeRemoteConfig() {
	select {
	case c.remote.wake <- struct{}{}:
	default:
	}
}

// Token calls can finish out of order: a caller may have read the old token
// just before another caller refreshes it. Re-read in that case instead of
// reverting the credential epoch to the old token.
func (c *Client) tokenForRequest(ctx context.Context) (string, uint64, error) {
	for {
		c.remote.mu.Lock()
		before := c.remote.authEpoch
		c.remote.mu.Unlock()
		token, err := c.credentials.Token(ctx)
		if err != nil {
			return "", 0, err
		}
		epoch, accepted := c.observeRemoteTokenAtEpoch(token, before)
		if accepted {
			return token, epoch, nil
		}
	}
}

// Native credential fencing clears only the three registered sensitive flags,
// along with AICode's cache, scope cooldown and one-time handoff latch. Gzip
// and other account flags remain effective until a successful replacement.
func (c *Client) observeRemoteTokenAtEpoch(token string, expected uint64) (uint64, bool) {
	r := c.remote
	r.mu.Lock()
	defer r.mu.Unlock()
	if token == r.token {
		return r.authEpoch, true
	}
	if expected != r.authEpoch {
		return r.authEpoch, false
	}
	// Advance on the first binding as well: a concurrently delayed initial
	// Token call must not overwrite an already observed newer credential.
	r.authEpoch++
	if r.token != "" {
		r.aicodeConfig, r.aicodeConfigAt = nil, time.Time{}
		r.scopeMissingUntil = time.Time{}
		r.handoffAttempted = false
		if previous := r.snapshot.Load(); previous != nil {
			next := *previous
			next.flags = make(map[string]protocol.Object, len(previous.flags))
			for name, value := range previous.flags {
				switch name {
				case "enable-inference-traffic-migration", "use-aicode-mendel", "disable-ccpa-admin-controls":
					continue
				}
				next.flags[name] = value
			}
			next.authEpoch = r.authEpoch
			r.snapshot.Store(&next)
		}
		c.wakeRemoteConfig()
	}
	r.token = token
	return r.authEpoch, true
}

func (c *Client) Close() error {
	if c.remote == nil {
		return nil
	}
	r := c.remote
	r.cancel()
	r.start.Do(func() { close(r.ready); close(r.done) })
	<-r.done
	r.mu.Lock()
	fetch := r.inFlight
	r.mu.Unlock()
	if fetch != nil {
		<-fetch.done
	}
	return nil
}
