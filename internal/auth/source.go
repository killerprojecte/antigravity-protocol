package auth

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

type Source struct {
	manager     *Manager
	id          string
	mu          sync.Mutex
	gate        chan struct{}
	invalidated string
}

var _ protocol.Credentials = (*Source)(nil)

func (s *Source) acquire(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case s.gate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Source) isInvalidated(token string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return token == s.invalidated
}

func (s *Source) Identity() protocol.Identity {
	a, err := s.manager.account(context.Background(), s.id)
	if err != nil {
		return protocol.Identity{ID: s.id}
	}
	return a.Identity
}

func (s *Source) UpdateIdentity(ctx context.Context, identity protocol.Identity) error {
	if identity.ID != "" && identity.ID != s.id {
		return errors.New("cannot change account ID")
	}
	return s.manager.transaction(ctx, true, func(store *diskStore) error {
		a, ok := store.Accounts[s.id]
		if !ok {
			return ErrAccountNotFound
		}
		// Authentication route changes require a new login/scoped token. Control
		// plane callers may update the body project, region and load tier, but
		// cannot replace the quota or entitlement imported from native storage.
		a.Identity.ProjectID = identity.ProjectID
		a.Identity.Region = identity.Region
		a.Identity.UserTier = identity.UserTier
		if identity.Email != "" {
			a.Identity.Email = identity.Email
		}
		a.UpdatedAt = s.manager.opts.Now()
		store.Accounts[s.id] = a
		return nil
	})
}

func (s *Source) InvalidateToken(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := s.manager.account(context.Background(), s.id)
	if err == nil && token != "" && a.Token.AccessToken == token {
		s.invalidated = token
	}
}

func activeScopes(a storedAccount) []string {
	if a.Identity.Track == "gcp" {
		return BusinessScopes()
	}
	return ConsumerScopes()
}

func applyToken(a *storedAccount, token Token, now time.Time) {
	a.Token = token
	a.UpdatedAt = now
	if email := claims(token.IDToken).Email; email != "" {
		a.Identity.Email = email
	}
	if a.Identity.Track == "consumer" {
		a.Identity.ProjectID = ""
		a.Identity.QuotaProject = ""
		a.Identity.Region = ""
		a.Identity.UserTier = ""
		a.Identity.EntitlementUserTier = ""
	}
}

// Token returns a base token, refreshing at the native 300-second margin. Both
// local and OS locks deduplicate concurrent refreshes across gateway/CLI processes.
func (s *Source) Token(ctx context.Context) (string, error) {
	if err := s.acquire(ctx); err != nil {
		return "", err
	}
	defer func() { <-s.gate }()
	a, err := s.manager.account(ctx, s.id)
	if err != nil {
		return "", err
	}
	if !s.isInvalidated(a.Token.AccessToken) && validToken(a.Token, s.manager.opts.Now(), 300*time.Second) {
		return a.Token.AccessToken, nil
	}
	unlock, err := fileLock(ctx, filepath.Join(s.manager.dir, "refresh-"+s.id+".lock"))
	if err != nil {
		return "", err
	}
	defer unlock()
	a, err = s.manager.account(ctx, s.id)
	if err != nil {
		return "", err
	}
	if !s.isInvalidated(a.Token.AccessToken) && validToken(a.Token, s.manager.opts.Now(), 300*time.Second) {
		return a.Token.AccessToken, nil
	}
	// Native base sources apply their refresh timeout even when the caller has
	// a longer deadline. Explicit TokenForScopes has a separate deadline policy.
	refreshCtx, cancelRefresh := context.WithTimeout(ctx, s.manager.opts.RefreshTimeout)
	next, err := s.manager.refresh(refreshCtx, a.Token, a.Identity.Unified, activeScopes(a))
	cancelRefresh()
	if err != nil {
		return "", err
	}
	var selected Token
	err = s.manager.transaction(ctx, true, func(store *diskStore) error {
		current, ok := store.Accounts[s.id]
		if !ok {
			return ErrAccountNotFound
		}
		// A concurrently completed fresh login wins over an older refresh.
		if current.Token.RefreshToken != a.Token.RefreshToken || current.Token.AccessToken != a.Token.AccessToken {
			selected = current.Token
			return nil
		}
		applyToken(&current, next, s.manager.opts.Now())
		store.Accounts[s.id] = current
		selected = next
		return nil
	})
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	if s.invalidated == a.Token.AccessToken {
		s.invalidated = ""
	}
	s.mu.Unlock()
	if selected.AccessToken == "" {
		return "", errors.New("account changed during refresh; retry the request")
	}
	return selected.AccessToken, nil
}

// ScopedToken corresponds to UnifiedTokenSource.TokenForScopes: explicit named
// scope calls refresh every time without updating the base token or its refresh
// token. The native savingTokenSource forwards this call without persisting it.
func (s *Source) ScopedToken(ctx context.Context, scopes []string) (string, error) {
	a, err := s.manager.account(ctx, s.id)
	if err != nil {
		return "", err
	}
	if !a.Identity.Unified {
		return s.Token(ctx)
	}
	joined := strings.Join(scopes, " ")
	if joined != strings.Join(BusinessScopes(), " ") && joined != strings.Join(ConsumerScopes(), " ") {
		return "", errors.New("unsupported unified scope set")
	}
	if err := s.acquire(ctx); err != nil {
		return "", err
	}
	defer func() { <-s.gate }()
	unlock, err := fileLock(ctx, filepath.Join(s.manager.dir, "refresh-"+s.id+".lock"))
	if err != nil {
		return "", err
	}
	defer unlock()
	a, err = s.manager.account(ctx, s.id)
	if err != nil {
		return "", err
	}
	next, err := s.manager.refresh(ctx, a.Token, true, scopes)
	if err != nil {
		return "", err
	}
	err = s.manager.transaction(ctx, false, func(store *diskStore) error {
		current, ok := store.Accounts[s.id]
		if !ok {
			return ErrAccountNotFound
		}
		if current.Token.RefreshToken != a.Token.RefreshToken {
			return errors.New("account changed during scoped refresh; retry the request")
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return next.AccessToken, nil
}
