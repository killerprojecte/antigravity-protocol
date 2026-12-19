package gateway

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/auth"
	"github.com/killerprojecte/antigravity-protocol/internal/config"
	"github.com/killerprojecte/antigravity-protocol/internal/promptprofile"
	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"github.com/killerprojecte/antigravity-protocol/internal/responses"
	"github.com/killerprojecte/antigravity-protocol/internal/state"
	"github.com/killerprojecte/antigravity-protocol/internal/trace"
	"github.com/killerprojecte/antigravity-protocol/internal/wire"
)

const NativeVersion = wire.Version

type Options struct {
	BackendFactory    func(protocol.Credentials) protocol.Backend
	Logger            *slog.Logger
	BackgroundWorkers bool
}

type Server struct {
	cfg            config.Config
	accounts       *auth.Manager
	store          *state.Store
	factory        func(protocol.Credentials) protocol.Backend
	logger         *slog.Logger
	ctx            context.Context
	cancel         context.CancelFunc
	mu             sync.Mutex
	backends       map[string]protocol.Backend
	tasks          map[string]*task
	logins         map[string]*auth.LoginSession
	sessions       map[string]sessionState
	clientSessions map[string]string
	limiter        *concurrencyLimiter
	admission      chan struct{}
	wg             sync.WaitGroup
	workers        sync.WaitGroup
	usageTasks     usageTasks
	closed         bool
	promptBridge   *responses.PromptBridgeOptions
	profiles       map[string]*responses.PromptBridgeOptions
	traces         *trace.Manager
}

func New(cfg config.Config, accounts *auth.Manager, store *state.Store, opts Options) (*Server, error) {
	if e := cfg.Validate(); e != nil {
		return nil, e
	}
	if accounts == nil || store == nil {
		return nil, errors.New("account manager and response store are required")
	}
	if err := store.BindConsoleKey(cfg.APIKey); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	traces, err := trace.NewManager(cfg.StateDir)
	if err != nil {
		cancel()
		return nil, err
	}
	initialMaxConcurrency := loadMaxConcurrency(cfg.StateDir, cfg.MaxConcurrency)
	cfg.MaxConcurrency = initialMaxConcurrency
	s := &Server{cfg: cfg, accounts: accounts, store: store, factory: opts.BackendFactory, logger: opts.Logger, ctx: ctx, cancel: cancel, backends: map[string]protocol.Backend{}, tasks: map[string]*task{}, logins: map[string]*auth.LoginSession{}, sessions: map[string]sessionState{}, limiter: newConcurrencyLimiter(initialMaxConcurrency), admission: make(chan struct{}, cfg.MaxConcurrency*8), traces: traces}
	if s.logger == nil {
		s.logger = slog.Default()
	}
	if cfg.PromptBridge.Enabled {
		if cfg.PromptBridge.Profile == "" {
			s.cfg.PromptBridge.Profile = promptprofile.AutoProfile
		}
		s.profiles = promptprofile.Profiles(cfg.PromptBridge.SystemGuardrails)
		s.promptBridge = s.profiles[cfg.PromptBridge.Profile]
		if s.promptBridge == nil {
			s.promptBridge = s.profiles["generic"]
		}
	}
	if s.factory == nil {
		wireOptions := WireOptions(cfg)
		wireOptions.Context = s.ctx
		s.factory = func(c protocol.Credentials) protocol.Backend { return wire.NewClient(c, wireOptions) }
	}
	if opts.BackgroundWorkers {
		s.startUsageWorker()
		s.startQuotaWorker()
	}
	return s, nil
}

func (s *Server) promptBridgeBinding() string {
	if s.promptBridge == nil {
		return ""
	}
	return s.promptBridge.Binding
}

func (s *Server) promptMode() string {
	if s.promptBridge == nil {
		return "passthrough"
	}
	return "native-base"
}

func WireOptions(c config.Config) wire.Options {
	retries, continuations := c.MaxRetries, c.MaxContinuations
	if retries == 0 {
		retries = -1
	}
	if continuations == 0 {
		continuations = -1
	}
	return wire.Options{BaseURL: c.CloudCodeURL, AICodeURL: c.AICodeURL, LicenseURL: c.LicenseURL, Route: c.Route, ProxyURL: c.ProxyURL, QuotaProject: c.QuotaProject, OnboardTier: c.OnboardTier, EntitlementUserTier: c.EntitlementUserTier, RequestReason: c.RequestReason, GzipMinBytes: c.GzipMinBytes, MaxRetries: retries, MaxContinuations: continuations, EnableCredits: c.EnableCredits, Models: c.Models, ModelCacheTTL: time.Duration(c.ModelCacheSeconds) * time.Second, IdleTimeout: time.Duration(c.StreamIdleTimeoutSeconds) * time.Second}
}

func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	s.closed = true
	_, _ = s.traces.Stop()
	s.cancel()
	for _, l := range s.logins {
		_ = l.Close()
	}
	backends := make([]protocol.Backend, 0, len(s.backends))
	for _, backend := range s.backends {
		backends = append(backends, backend)
	}
	s.backends = nil
	s.mu.Unlock()
	done := make(chan error, 1)
	go func() {
		s.workers.Wait()
		closeErr := closeBackends(backends)
		s.wg.Wait()
		done <- closeErr
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Closing a backend can wait for its remote-configuration worker. Call this
// only after releasing the gateway mutex so completion can never block state
// access or other accounts.
func closeBackends(backends []protocol.Backend) error {
	var result error
	for _, backend := range backends {
		if closer, ok := backend.(io.Closer); ok {
			result = errors.Join(result, closer.Close())
		}
	}
	return result
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Agp-Protocol", "antigravity-cli/"+NativeVersion)
	if r.URL.Path == "/healthz" && r.Method == http.MethodGet {
		writeJSON(w, 200, protocol.Object{"status": "ok", "protocol_version": NativeVersion})
		return
	}
	if !s.checkOrigin(w, r) {
		return
	}
	if r.Method == http.MethodOptions {
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Agp-Admin, X-Agp-Account, X-Agp-Harness, X-Agp-Session-ID, Session-ID, X-Session-ID, X-Client-Request-ID, Last-Event-ID")
		w.Header().Set("Access-Control-Max-Age", "600")
		w.WriteHeader(204)
		return
	}
	if r.Method == http.MethodGet && (r.URL.Path == "/" || strings.HasPrefix(r.URL.Path, "/assets/")) {
		serveDashboard(w, r)
		return
	}
	if r.URL.Path == "/admin/session" {
		s.consoleSession(w, r)
		return
	}
	if !s.authorized(r) && !s.consoleAuthorized(r) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, 401, "invalid_api_key", "A valid gateway API key is required.", "")
		return
	}
	if strings.HasPrefix(r.URL.Path, "/admin/") {
		if r.Method != http.MethodGet && r.Header.Get("X-Agp-Admin") != "1" {
			writeError(w, 403, "admin_header_required", "Send X-Agp-Admin: 1 for account-management mutations.", "")
			return
		}
		s.admin(w, r)
		return
	}
	switch {
	case r.URL.Path == "/v1/models" && r.Method == http.MethodGet:
		s.models(w, r)
	case strings.HasPrefix(r.URL.Path, "/v1/models/") && r.Method == http.MethodGet:
		s.models(w, r)
	case r.URL.Path == "/v1/responses" && r.Method == http.MethodPost:
		s.traceResponse(w, r, s.create)
	case strings.HasPrefix(r.URL.Path, "/v1/responses/"):
		s.traceResponse(w, r, s.responseResource)
	default:
		writeError(w, 404, "not_found", "Unknown endpoint. This gateway provides the OpenAI Responses API at /v1/responses.", "")
	}
}

func (s *Server) authorized(r *http.Request) bool {
	if s.cfg.APIKey != "" {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		return subtle.ConstantTimeCompare([]byte(token), []byte(s.cfg.APIKey)) == 1
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) checkOrigin(w http.ResponseWriter, r *http.Request) bool {
	// Without an API key, restrict Host too, so a rebinding domain cannot read
	// a loopback service using the browser's same-origin privileges.
	if s.cfg.APIKey == "" {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		ip := net.ParseIP(strings.Trim(host, "[]"))
		if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			writeError(w, 403, "invalid_host", "Use a loopback host to access an unauthenticated local gateway.", "")
			return false
		}
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	allowed := err == nil && u.Host == r.Host && ((r.TLS == nil && u.Scheme == "http") || (r.TLS != nil && u.Scheme == "https"))
	for _, v := range s.cfg.CORSOrigins {
		if origin == v {
			allowed = true
		}
	}
	if !allowed {
		writeError(w, 403, "origin_not_allowed", "This browser origin is not permitted.", "")
		return false
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Set("Vary", "Origin")
	return true
}

func (s *Server) credentials(r *http.Request, preferred string) (protocol.Credentials, error) {
	id := r.Header.Get("X-Agp-Account")
	if id == "" {
		id = s.cfg.Account
	}
	if id == "" {
		id = preferred
	}
	if preferred != "" && id != "" && id != preferred {
		return nil, &responses.Error{Param: "previous_response_id", Code: "account_mismatch", Message: "The previous response belongs to another account."}
	}
	return s.accounts.Credentials(id)
}

func (s *Server) backend(c protocol.Credentials) protocol.Backend {
	id := c.Identity()
	key := id.ID + "/" + id.Track + "/" + strconv.FormatBool(id.Unified)
	s.mu.Lock()
	if b := s.backends[key]; b != nil {
		s.mu.Unlock()
		return b
	}
	// Identity may have changed while waiting for the gateway lock, including
	// account removal. Source.Identity returns only the ID for a removed account.
	// Recheck on creation, not on the normal cached-backend path.
	id = c.Identity()
	key = id.ID + "/" + id.Track + "/" + strconv.FormatBool(id.Unified)
	if b := s.backends[key]; b != nil {
		s.mu.Unlock()
		return b
	}
	var retired []protocol.Backend
	for oldKey, backend := range s.backends {
		if strings.HasPrefix(oldKey, id.ID+"/") {
			retired = append(retired, backend)
			delete(s.backends, oldKey)
		}
	}
	b := s.factory(c)
	if s.closed || id.ID == "" || id.Track == "" {
		// A default client also inherits the canceled server context after
		// shutdown. Do not retain a late client or leave its worker running.
		retired = append(retired, b)
	} else {
		s.backends[key] = b
	}
	s.mu.Unlock()
	if err := closeBackends(retired); err != nil {
		s.logger.Warn("could not close retired account backend", "error", err)
	}
	return b
}

func (s *Server) models(w http.ResponseWriter, r *http.Request) {
	c, err := s.credentials(r, "")
	if err != nil {
		respondError(w, err)
		return
	}
	models, err := s.backend(c).Models(r.Context())
	if err != nil {
		respondError(w, err)
		return
	}
	data := make([]protocol.Object, 0, len(models))
	id := strings.TrimPrefix(r.URL.Path, "/v1/models/")
	for _, m := range models {
		item := protocol.Object{"id": m.ID, "object": "model", "created": 0, "owned_by": "google", "name": m.Name}
		if r.URL.Path != "/v1/models" {
			if m.ID == id {
				writeJSON(w, 200, item)
				return
			}
		}
		data = append(data, item)
	}
	if r.URL.Path != "/v1/models" {
		writeError(w, 404, "model_not_found", "Model is not in the account's catalog.", "model")
		return
	}
	writeJSON(w, 200, protocol.Object{"object": "list", "data": data})
}

func decodeBody(w http.ResponseWriter, r *http.Request, maxBytes int64, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	d := json.NewDecoder(r.Body)
	if err := d.Decode(v); err != nil {
		return err
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return errors.New("request body must contain one JSON object")
	}
	return nil
}

func newID(prefix string) string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	if prefix != "" {
		return prefix + h
	}
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func writeError(w http.ResponseWriter, status int, code, message, param string) {
	t := "invalid_request_error"
	if status >= 500 {
		t = "server_error"
	}
	if status == 429 {
		t = "rate_limit_error"
	}
	if status == 401 {
		t = "authentication_error"
	}
	var p any
	if param != "" {
		p = param
	}
	writeJSON(w, status, protocol.Object{"error": protocol.Object{"message": message, "type": t, "code": code, "param": p}})
}
func respondError(w http.ResponseWriter, err error) {
	if errors.Is(err, auth.ErrNoAccounts) || errors.Is(err, auth.ErrAccountNotFound) {
		writeError(w, 401, "account_login_required", "Sign in with antigravity-protocol login, or select an existing account.", "")
		return
	}
	var oauth *auth.OAuthError
	if errors.As(err, &oauth) {
		status, code := 401, "reauth_required"
		if oauth.Status == 429 || oauth.Status >= 500 {
			status = oauth.Status
			code = "oauth_upstream_error"
		}
		writeError(w, status, code, oauth.Error(), "")
		return
	}
	var re *responses.Error
	if errors.As(err, &re) {
		writeError(w, 400, re.Code, re.Message, re.Param)
		return
	}
	var pe *protocol.Error
	if errors.As(err, &pe) {
		status := pe.Status
		if status < 400 || status > 599 {
			status = 502
		}
		if pe.RetryAfter != "" {
			w.Header().Set("Retry-After", pe.RetryAfter)
		}
		writeError(w, status, pe.Code, pe.Message, "")
		return
	}
	var max *http.MaxBytesError
	if errors.As(err, &max) {
		writeError(w, 413, "request_too_large", err.Error(), "")
		return
	}
	if errors.Is(err, state.ErrNotFound) {
		writeError(w, 404, "response_not_found", err.Error(), "previous_response_id")
		return
	}
	if errors.Is(err, context.DeadlineExceeded) {
		writeError(w, 504, "upstream_timeout", "Upstream request timed out.", "")
		return
	}
	if errors.Is(err, context.Canceled) {
		writeError(w, 499, "request_cancelled", "Request was cancelled.", "")
		return
	}
	writeError(w, 502, "upstream_error", err.Error(), "")
}

// ProtocolSummary is used by the CLI without printing credentials.
func ProtocolSummary() string {
	return fmt.Sprintf("Antigravity CLI %s; OpenAI Responses -> CCPA/AICode", NativeVersion)
}
