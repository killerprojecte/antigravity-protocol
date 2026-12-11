package auth

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

// Import reads an explicitly provided native antigravity-oauth-token JSON file,
// or an OAuth Token object. It does not scan the filesystem for credentials.
func (m *Manager) Import(ctx context.Context, reader io.Reader, makeDefault bool) (Account, error) {
	var result Account
	b, err := io.ReadAll(io.LimitReader(reader, 1<<20+1))
	if err != nil {
		return result, err
	}
	if len(b) > 1<<20 {
		return result, errors.New("token import exceeds 1 MiB")
	}
	defer func() {
		for i := range b {
			b[i] = 0
		}
	}()
	var native struct {
		Token      *Token `json:"token"`
		AuthMethod string `json:"auth_method"`
		Unified    bool   `json:"unified"`
		Email      string `json:"id_token_email"`
		ProjectID  string `json:"project_id"`
		Region     string `json:"region"`
		UserTier   string `json:"user_tier"`
	}
	if err = json.Unmarshal(b, &native); err != nil {
		return result, errors.New("invalid token import JSON")
	}
	if native.Token == nil {
		native.Token = new(Token)
		if err = json.Unmarshal(b, native.Token); err != nil {
			return result, errors.New("invalid token object")
		}
	}
	if native.Token.AccessToken == "" && native.Token.RefreshToken == "" {
		return result, errors.New("import requires an access token or refresh token")
	}
	if native.AuthMethod == "" {
		native.AuthMethod = "consumer"
	}
	if native.AuthMethod != "consumer" && native.AuthMethod != "gcp" {
		return result, errors.New("unsupported imported authentication method")
	}
	if native.AuthMethod == "gcp" && !native.Unified {
		return result, errors.New("GCP import requires unified OAuth tokens; service account/WIF credentials are not OAuth user tokens")
	}
	if native.Token.TokenType == "" {
		native.Token.TokenType = "Bearer"
	}
	info := claims(native.Token.IDToken)
	if native.Email != "" {
		info.Email = native.Email
	}
	// Native files normally contain id_token_email. Only resolve userinfo when
	// an explicitly imported, currently valid token has no local display identity.
	if info.Email == "" && validToken(*native.Token, m.opts.Now(), 0) {
		info = m.userInfo(ctx, *native.Token)
	}
	id, err := accountID(info, native.Unified, native.AuthMethod, m.opts.Random)
	if err != nil {
		return result, err
	}
	a := storedAccount{Identity: protocol.Identity{ID: id, Email: info.Email, Track: native.AuthMethod, Unified: native.Unified, ProjectID: native.ProjectID, QuotaProject: native.ProjectID, Region: native.Region, UserTier: native.UserTier, EntitlementUserTier: native.UserTier}, Name: info.Name, Token: *native.Token}
	return m.saveAccount(ctx, a, makeDefault)
}
