package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

type LoginOptions struct {
	Unified       bool
	NoBrowser     bool
	ListenAddress string
	RedirectURI   string
	MakeDefault   bool
}

type LoginSession struct {
	ID          string    `json:"id"`
	AuthURL     string    `json:"auth_url"`
	RedirectURI string    `json:"redirect_uri"`
	ExpiresAt   time.Time `json:"expires_at"`
	Unified     bool      `json:"unified"`
	Manual      bool      `json:"manual"`
	owner       *Manager
	state       string
	verifier    string
	makeDefault bool
	ctx         context.Context
	cancel      context.CancelFunc
	server      *http.Server
	listener    net.Listener
	done        chan struct{}
	resultOnce  sync.Once
	closeOnce   sync.Once
	mu          sync.Mutex
	code        string
	resultErr   error
	consumed    bool
}

func randomURL(reader io.Reader, n int) (string, error) {
	b := make([]byte, n)
	if _, err := io.ReadFull(reader, b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// BeginLogin binds only a loopback interface. Hosted/no-browser mode opens no
// listener and accepts the user's pasted redirect URL (or native-style bare code).
func (m *Manager) BeginLogin(ctx context.Context, opts LoginOptions) (*LoginSession, error) {
	verifier, err := randomURL(m.opts.Random, 32)
	if err != nil {
		return nil, err
	}
	stateSize := 16
	if opts.Unified {
		stateSize = 32
	}
	state, err := randomURL(m.opts.Random, stateSize)
	if err != nil {
		return nil, err
	}
	id, err := randomURL(m.opts.Random, 16)
	if err != nil {
		return nil, err
	}
	loginCtx, cancel := context.WithTimeout(ctx, m.opts.LoginTimeout)
	expires, _ := loginCtx.Deadline()
	// The unified client uses the hosted redirect in the native flow. Its
	// browser result is pasted back; consumer login also supports loopback.
	manual := opts.NoBrowser || opts.Unified
	s := &LoginSession{ID: id, Unified: opts.Unified, Manual: manual, ExpiresAt: expires, owner: m, state: state, verifier: verifier, makeDefault: opts.MakeDefault, ctx: loginCtx, cancel: cancel, done: make(chan struct{})}
	redirect := opts.RedirectURI
	if manual {
		if redirect == "" {
			redirect = m.opts.HostedRedirectURL
		}
	} else {
		address := opts.ListenAddress
		if address == "" {
			address = "127.0.0.1:0"
		}
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			cancel()
			return nil, errors.New("login listen address must include host:port")
		}
		if host != "localhost" {
			ip := net.ParseIP(host)
			if ip == nil || !ip.IsLoopback() {
				cancel()
				return nil, errors.New("OAuth callback must listen on a loopback address")
			}
		}
		listener, err := net.Listen("tcp", address)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("listen for OAuth callback: %w", err)
		}
		s.listener = listener
		_, port, _ := net.SplitHostPort(listener.Addr().String())
		if redirect == "" {
			redirect = "http://localhost:" + port + "/auth/callback"
		}
		u, err := url.Parse(redirect)
		if err != nil || u.Scheme != "http" || (u.Hostname() != "localhost" && net.ParseIP(u.Hostname()) == nil) || u.Port() != port || u.Path != "/auth/callback" {
			s.Close()
			return nil, errors.New("loopback redirect must use the listener port and /auth/callback")
		}
		if u.Hostname() != "localhost" && !net.ParseIP(u.Hostname()).IsLoopback() {
			s.Close()
			return nil, errors.New("OAuth redirect host must be loopback")
		}
		mux := http.NewServeMux()
		mux.HandleFunc("GET /auth/callback", s.callback)
		s.server = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 10 * time.Second}
		go func() {
			err := s.server.Serve(listener)
			if err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
				s.setResult("", errors.New("OAuth callback listener stopped"))
			}
		}()
	}
	u, err := url.Parse(m.opts.AuthorizationURL)
	if err != nil {
		s.Close()
		return nil, errors.New("invalid authorization endpoint")
	}
	if _, err := url.ParseRequestURI(redirect); err != nil {
		s.Close()
		return nil, errors.New("invalid OAuth redirect URI")
	}
	clientID, _ := m.opts.client(opts.Unified)
	scopes := ConsumerLoginScopes()
	if opts.Unified {
		scopes = []string{FlexibleAPIScope}
	}
	challenge := sha256.Sum256([]byte(verifier))
	q := u.Query()
	q.Set("access_type", "offline")
	q.Set("client_id", clientID)
	q.Set("code_challenge", base64.RawURLEncoding.EncodeToString(challenge[:]))
	q.Set("code_challenge_method", "S256")
	q.Set("prompt", "consent")
	q.Set("redirect_uri", redirect)
	q.Set("response_type", "code")
	q.Set("scope", strings.Join(scopes, " "))
	q.Set("state", state)
	u.RawQuery = q.Encode()
	s.AuthURL = u.String()
	s.RedirectURI = redirect
	go func() {
		<-loginCtx.Done()
		s.setResult("", loginCtx.Err())
		if s.server != nil {
			_ = s.server.Close()
		}
	}()
	return s, nil
}

func (s *LoginSession) setResult(code string, err error) {
	s.resultOnce.Do(func() { s.mu.Lock(); s.code = code; s.resultErr = err; s.mu.Unlock(); close(s.done) })
}

func (s *LoginSession) callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	q := r.URL.Query()
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(s.state)) != 1 {
		http.Error(w, "OAuth state mismatch", http.StatusBadRequest)
		return
	}
	if code := q.Get("error"); code != "" {
		s.setResult("", fmt.Errorf("OAuth authorization failed: %s", safeCode(code)))
		http.Error(w, "Authorization was not completed. Return to the terminal.", http.StatusBadRequest)
		return
	}
	if q.Get("code") == "" {
		http.Error(w, "Missing authorization code", http.StatusBadRequest)
		return
	}
	s.setResult(q.Get("code"), nil)
	_, _ = io.WriteString(w, "Authorization received. You can close this window and return to the terminal.\n")
}

func (s *LoginSession) Wait(ctx context.Context) (string, error) {
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-s.done:
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.code, s.resultErr
	}
}

func (s *LoginSession) Close() error {
	s.closeOnce.Do(func() {
		s.cancel()
		if s.server != nil {
			_ = s.server.Close()
		} else if s.listener != nil {
			_ = s.listener.Close()
		}
	})
	return nil
}

func extractCode(input, state string) (string, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return "", errors.New("authorization code is empty")
	}
	if strings.HasPrefix(input, "http://") || strings.HasPrefix(input, "https://") {
		u, err := url.Parse(input)
		if err != nil {
			return "", errors.New("invalid authorization callback URL")
		}
		q := u.Query()
		if code := q.Get("error"); code != "" {
			return "", fmt.Errorf("OAuth authorization failed: %s", safeCode(code))
		}
		if state != "" && subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(state)) != 1 {
			return "", errors.New("OAuth state mismatch")
		}
		if q.Get("code") == "" {
			return "", errors.New("callback URL has no authorization code")
		}
		return q.Get("code"), nil
	}
	return input, nil
}

func accountID(info userInfo, unified bool, track string, random io.Reader) (string, error) {
	// The native token file retains email rather than the full ID token. Prefer
	// email so importing that file and later logging in do not duplicate it.
	identity := strings.ToLower(info.Email)
	if identity == "" {
		identity = info.Sub
	}
	if identity == "" {
		identity = info.ID
	}
	if identity == "" {
		var err error
		identity, err = randomURL(random, 32)
		if err != nil {
			return "", err
		}
	}
	hash := sha256.Sum256([]byte(fmt.Sprintf("%t:%s:%s", unified, track, identity)))
	return "acct_" + hex.EncodeToString(hash[:16]), nil
}

func (m *Manager) CompleteLogin(ctx context.Context, s *LoginSession, input string) (Account, error) {
	var account Account
	if s == nil || s.owner != m {
		return account, errors.New("unknown login session")
	}
	if err := s.ctx.Err(); err != nil {
		return account, fmt.Errorf("login session expired or cancelled: %w", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ctx, cancel)
	defer cancel()
	defer stop()
	code, err := extractCode(input, s.state)
	if err != nil {
		return account, err
	}
	s.mu.Lock()
	if s.consumed {
		s.mu.Unlock()
		return account, errors.New("login session already used")
	}
	s.consumed = true
	s.mu.Unlock()
	defer s.Close()
	clientID, secret := m.opts.client(s.Unified)
	form := url.Values{"client_id": {clientID}, "client_secret": {secret}, "code": {code}, "code_verifier": {s.verifier}, "grant_type": {"authorization_code"}, "redirect_uri": {s.RedirectURI}}
	token, err := m.tokenRequest(ctx, form)
	if err != nil {
		return account, err
	}
	initialIDToken := token.IDToken
	track := "consumer"
	if s.Unified {
		if token.RefreshToken == "" {
			return account, errors.New("unified login requires an offline refresh token; authorize again with consent")
		}
		initial := token
		token, err = m.refresh(ctx, initial, true, BusinessScopes())
		track = "gcp"
		if err != nil && scopeRefused(err) {
			token, err = m.refresh(ctx, initial, true, ConsumerScopes())
			track = "consumer"
		}
		if err != nil {
			return account, err
		}
	}
	if token.RefreshToken == "" {
		return account, errors.New("OAuth login returned no refresh token; authorize again with consent")
	}
	info := claims(token.IDToken)
	if s.Unified && info.Email == "" {
		// exchangeAndScope first uses the scoped token's OIDC email, then the
		// original authorization token, before asking the userinfo endpoint.
		info = claims(initialIDToken)
	}
	if info.Email == "" {
		info = m.userInfo(ctx, token)
	}
	id, err := accountID(info, s.Unified, track, m.opts.Random)
	if err != nil {
		return account, err
	}
	a := storedAccount{Identity: protocol.Identity{ID: id, Email: info.Email, Track: track, Unified: s.Unified}, Name: info.Name, Token: token}
	return m.saveAccount(ctx, a, s.makeDefault)
}
