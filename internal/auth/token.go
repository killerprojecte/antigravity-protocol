package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Token is accepted by Import; it is never returned by list/login APIs or logs.
type Token struct {
	AccessToken           string          `json:"access_token"`
	TokenType             string          `json:"token_type,omitempty"`
	RefreshToken          string          `json:"refresh_token,omitempty"`
	Expiry                time.Time       `json:"expiry,omitempty"`
	ExpiresIn             int64           `json:"expires_in,omitempty"`
	IDToken               string          `json:"id_token,omitempty"`
	Scope                 string          `json:"scope,omitempty"`
	RefreshTokenExpiresIn json.RawMessage `json:"refresh_token_expires_in,omitempty"`
}

// OAuthError deliberately omits response bodies and descriptions: servers can
// echo credentials there. Code and status are sufficient for scope fallback.
type OAuthError struct {
	Status int
	Code   string
}

func (e *OAuthError) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("OAuth token request failed (HTTP %d)", e.Status)
	}
	return fmt.Sprintf("OAuth token request failed (HTTP %d, %s)", e.Status, e.Code)
}

func safeCode(v string) string {
	if len(v) > 64 {
		return "oauth_error"
	}
	for _, c := range v {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return "oauth_error"
		}
	}
	return v
}

func scopeRefused(err error) bool {
	var e *OAuthError
	if !errors.As(err, &e) || (e.Status != 400 && e.Status != 403) {
		return false
	}
	switch e.Code {
	case "org_internal", "access_denied", "invalid_scope", "policy_enforced", "restricted_client", "access_not_configured", "admin_policy_enforced", "insufficient_scope_authorize":
		return true
	}
	return false
}

func (m *Manager) tokenRequest(ctx context.Context, form url.Values) (Token, error) {
	var token Token
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.opts.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return token, errors.New("invalid OAuth token endpoint")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "Go-http-client/1.1")
	resp, err := m.opts.HTTPClient.Do(req)
	if err != nil {
		return token, fmt.Errorf("OAuth token request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
	if err != nil {
		return token, fmt.Errorf("read OAuth response: %w", err)
	}
	if len(body) > 1<<20 {
		return token, errors.New("OAuth response exceeds 1 MiB")
	}
	media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	var fields map[string]json.RawMessage
	if media == "text/plain" || media == "application/x-www-form-urlencoded" {
		values, parseErr := url.ParseQuery(string(body))
		if parseErr != nil {
			return token, errors.New("invalid OAuth form response")
		}
		fields = make(map[string]json.RawMessage, len(values))
		for k := range values {
			fields[k], _ = json.Marshal(values.Get(k))
		}
	} else if err = json.Unmarshal(body, &fields); err != nil {
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return token, &OAuthError{Status: resp.StatusCode}
		}
		return token, errors.New("invalid OAuth JSON response")
	}
	str := func(k string) string { var value string; _ = json.Unmarshal(fields[k], &value); return value }
	if code := str("error"); resp.StatusCode < 200 || resp.StatusCode >= 300 || code != "" {
		return token, &OAuthError{Status: resp.StatusCode, Code: safeCode(code)}
	}
	token.AccessToken = str("access_token")
	if token.AccessToken == "" {
		return token, errors.New("OAuth response is missing access_token")
	}
	token.TokenType = str("token_type")
	if token.TokenType == "" {
		token.TokenType = "Bearer"
	}
	token.RefreshToken = str("refresh_token")
	if token.RefreshToken == "" {
		token.RefreshToken = form.Get("refresh_token")
	}
	token.IDToken = str("id_token")
	token.Scope = str("scope")
	token.RefreshTokenExpiresIn = fields["refresh_token_expires_in"]
	if raw, ok := fields["expires_in"]; ok && string(raw) != "null" {
		number := strings.Trim(string(raw), "\"")
		if number != "" {
			n, e := strconv.ParseInt(number, 10, 64)
			if e != nil {
				return Token{}, errors.New("invalid OAuth expires_in")
			}
			if n > 2147483647 {
				n = 2147483647
			}
			token.ExpiresIn = n
			if n != 0 {
				token.Expiry = m.opts.Now().Add(time.Duration(n) * time.Second)
			}
		}
	}
	return token, nil
}

func (m *Manager) refresh(ctx context.Context, token Token, unified bool, scopes []string) (Token, error) {
	if token.RefreshToken == "" {
		return Token{}, errors.New("account has no refresh token; log in again")
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, m.opts.RefreshTimeout)
		defer cancel()
	}
	id, secret := m.opts.client(unified)
	form := url.Values{"client_id": {id}, "client_secret": {secret}, "grant_type": {"refresh_token"}, "refresh_token": {token.RefreshToken}}
	if unified {
		form.Set("scope", strings.Join(scopes, " "))
	}
	next, err := m.tokenRequest(ctx, form)
	if err != nil {
		return Token{}, err
	}
	if next.IDToken == "" {
		next.IDToken = token.IDToken
	}
	return next, nil
}

func validToken(token Token, now time.Time, margin time.Duration) bool {
	return token.AccessToken != "" && (token.Expiry.IsZero() || !token.Expiry.Round(0).Add(-margin).Before(now))
}

type userInfo struct {
	ID    string `json:"id"`
	Sub   string `json:"sub"`
	Email string `json:"email"`
	Name  string `json:"name"`
}

func claims(token string) userInfo {
	var info userInfo
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return info
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err == nil {
		_ = json.Unmarshal(b, &info)
	}
	return info
}

func (m *Manager) userInfo(ctx context.Context, token Token) userInfo {
	info := claims(token.IDToken)
	if info.Email != "" {
		return info
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.opts.UserInfoURL, nil)
	if err != nil {
		return info
	}
	req.Header.Set("User-Agent", "Go-http-client/1.1")
	req.Header.Set("Authorization", "Bearer "+token.AccessToken)
	resp, err := m.opts.HTTPClient.Do(req)
	if err != nil {
		return info
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return info
	}
	var remote userInfo
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&remote) != nil {
		return info
	}
	if remote.Email != "" {
		info.Email = remote.Email
	}
	if remote.ID != "" {
		info.ID = remote.ID
	}
	if remote.Sub != "" {
		info.Sub = remote.Sub
	}
	if remote.Name != "" {
		info.Name = remote.Name
	}
	return info
}
