package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/testutil"
)

type auditAuthRoundTripFunc func(*http.Request) (*http.Response, error)

func (f auditAuthRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNativeBaseAndNamedRefreshDeadlines(t *testing.T) {
	for _, test := range []struct {
		name          string
		unified       bool
		named         bool
		callerTimeout time.Duration
		wantCaller    bool
	}{
		{"consumer_base", false, false, time.Minute, false},
		{"unified_base", true, false, time.Minute, false},
		{"earlier_caller", false, false, time.Second, true},
		{"named_caller", true, true, time.Minute, true},
		{"named_no_deadline", true, true, 0, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			const refreshTimeout = 5 * time.Second
			var requestDeadline time.Time
			client := &http.Client{Transport: auditAuthRoundTripFunc(func(request *http.Request) (*http.Response, error) {
				var ok bool
				requestDeadline, ok = request.Context().Deadline()
				if !ok {
					t.Error("refresh request has no deadline")
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"access_token":"refreshed","refresh_token":"rotated","expires_in":3600}`)), Request: request}, nil
			})}
			manager := mustManager(t, testutil.TempDir(t), Options{HTTPClient: client, RefreshTimeout: refreshTimeout})
			account := importFixture(t, manager, "deadline@example.test", "old-access", "refresh", time.Now().Add(-time.Hour), test.unified, "consumer")
			credentials, err := manager.Credentials(account.ID)
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			var callerDeadline time.Time
			if test.callerTimeout != 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, test.callerTimeout)
				defer cancel()
				callerDeadline, _ = ctx.Deadline()
			}
			started := time.Now()
			if test.named {
				_, err = credentials.ScopedToken(ctx, BusinessScopes())
			} else {
				_, err = credentials.Token(ctx)
			}
			if err != nil {
				t.Fatal(err)
			}
			if test.wantCaller {
				if !requestDeadline.Equal(callerDeadline) {
					t.Fatal("named/earlier caller deadline was replaced")
				}
			} else if requestDeadline.Before(started.Add(refreshTimeout)) || requestDeadline.After(time.Now().Add(refreshTimeout)) {
				t.Fatal("native base/fallback refresh timeout was not applied")
			}
		})
	}
}

func TestOAuthClientsAndScopesMatchNativeCaptures(t *testing.T) {
	data, err := os.ReadFile("testdata/native-auth-transport-1.5.28.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Cases []struct {
			Name          string `json:"name"`
			Authorization struct {
				URL         string   `json:"url"`
				RedirectURI string   `json:"redirect_uri"`
				Scope       []string `json:"scope"`
			} `json:"authorization"`
			TokenRequests []struct {
				ClientIDHash     string   `json:"client_id_sha256"`
				ClientSecretHash string   `json:"client_secret_sha256"`
				Scope            []string `json:"scope"`
				PKCEMatches      bool     `json:"pkce_matches_authorization_challenge"`
			} `json:"token_requests"`
		} `json:"cases"`
	}
	if err = json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	fingerprint := func(value string) string {
		sum := sha256.Sum256([]byte(value))
		return hex.EncodeToString(sum[:])
	}
	opts := (Options{}).defaults()
	checked := 0
	for _, captured := range fixture.Cases {
		var scopes []string
		unified := false
		switch captured.Name {
		case "consumer-login":
			if captured.Authorization.URL != opts.AuthorizationURL || captured.Authorization.RedirectURI != opts.HostedRedirectURL || !reflect.DeepEqual(captured.Authorization.Scope, ConsumerLoginScopes()) {
				t.Error("consumer authorization URL, redirect or ordered scopes differ from native capture")
			}
		case "unified-consumer-refresh":
			unified, scopes = true, ConsumerScopes()
		case "unified-gcp-refresh":
			unified, scopes = true, BusinessScopes()
		default:
			continue
		}
		checked++
		if len(captured.TokenRequests) != 1 {
			t.Fatalf("unexpected native token request count for %s", captured.Name)
		}
		request := captured.TokenRequests[0]
		id, secret := opts.client(unified)
		if fingerprint(id) != request.ClientIDHash || fingerprint(secret) != request.ClientSecretHash {
			t.Errorf("OAuth installed client fingerprint differs for %s", captured.Name)
		}
		if unified && !reflect.DeepEqual(scopes, request.Scope) {
			t.Errorf("unified ordered refresh scopes differ for %s", captured.Name)
		}
		if !unified && !request.PKCEMatches {
			t.Error("consumer capture does not establish S256 PKCE linkage")
		}
	}
	if checked != 3 {
		t.Fatalf("native OAuth fixture coverage changed: checked %d cases", checked)
	}
}

func TestNativeOAuthHTTPClientProfile(t *testing.T) {
	opts := (Options{}).defaults()
	transport, ok := opts.HTTPClient.Transport.(*http.Transport)
	if !ok {
		t.Fatal("OAuth must use the native HTTP transport")
	}
	defer transport.CloseIdleConnections()
	if opts.HTTPClient.Timeout != 0 || transport.MaxIdleConnsPerHost != 100 || transport.ResponseHeaderTimeout != 0 || transport.ForceAttemptHTTP2 || !transport.Protocols.HTTP1() || transport.Protocols.HTTP2() {
		t.Fatal("OAuth client changed the native timeout/HTTP1/pool profile")
	}
}

func TestNativeLoginOIDCEmailPrecedesUserInfo(t *testing.T) {
	for _, test := range []struct {
		name          string
		unified       bool
		initialEmail  string
		scopedEmail   string
		wantEmail     string
		wantUserInfos int
	}{
		{"consumer_oidc", false, "initial@example.test", "", "initial@example.test", 0},
		{"consumer_fallback", false, "", "", "remote@example.test", 1},
		{"unified_scoped_oidc", true, "initial@example.test", "scoped@example.test", "scoped@example.test", 0},
		{"unified_initial_oidc", true, "initial@example.test", "", "initial@example.test", 0},
		{"unified_fallback", true, "", "", "remote@example.test", 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			tokenCalls, userInfoCalls := 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/userinfo" {
					userInfoCalls++
					fmt.Fprint(w, `{"email":"remote@example.test","id":"remote-fixture"}`)
					return
				}
				tokenCalls++
				email := test.initialEmail
				if tokenCalls > 1 {
					email = test.scopedEmail
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token": "fixture-access", "refresh_token": "fixture-refresh", "expires_in": 3600,
					"id_token": syntheticIDToken(email),
				})
			}))
			defer server.Close()
			manager := mustManager(t, testutil.TempDir(t), testOptions(server))
			session, err := manager.BeginLogin(context.Background(), LoginOptions{NoBrowser: true, Unified: test.unified})
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			account, err := manager.CompleteLogin(context.Background(), session, "fixture-code")
			if err != nil {
				t.Fatal(err)
			}
			if account.Email != test.wantEmail || userInfoCalls != test.wantUserInfos {
				t.Fatalf("login chose email %q with %d userinfo requests; want %q / %d", account.Email, userInfoCalls, test.wantEmail, test.wantUserInfos)
			}
		})
	}
}

// The original CLI snapshots native metadata before refreshing. Its consumer
// token file then loses that metadata, while a GCP token file retains it.
func TestNativeImportedEntitlementAcrossRefresh(t *testing.T) {
	for _, test := range []struct {
		name    string
		track   string
		unified bool
	}{
		{"consumer", "consumer", false},
		{"unified_consumer", "consumer", true},
		{"unified_gcp", "gcp", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			now := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
			tokens := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"access_token":"refreshed","refresh_token":"rotated","token_type":"Bearer","expires_in":3600}`)
			}))
			defer tokens.Close()
			m := mustManager(t, testutil.TempDir(t), Options{Now: func() time.Time { return now }, TokenURL: tokens.URL, HTTPClient: tokens.Client()})
			encoded, err := json.Marshal(map[string]any{
				"auth_method": test.track, "unified": test.unified, "id_token_email": "native-metadata@example.test",
				"project_id": "native-project", "region": "native-region", "user_tier": "native-tier",
				"token": Token{AccessToken: "old", RefreshToken: "old-refresh", Expiry: now.Add(time.Hour)},
			})
			if err != nil {
				t.Fatal(err)
			}
			account, err := m.Import(context.Background(), strings.NewReader(string(encoded)), true)
			if err != nil {
				t.Fatal(err)
			}
			credentials, err := m.Credentials(account.ID)
			if err != nil {
				t.Fatal(err)
			}
			identity := credentials.Identity()
			if identity.EntitlementUserTier != "native-tier" || identity.QuotaProject != "native-project" {
				t.Fatalf("native context provenance was lost on import: %#v", identity)
			}
			identity.UserTier = "load-paid-tier"
			identity.EntitlementUserTier = "not-a-native-entitlement"
			identity.QuotaProject = "not-a-native-project"
			if err = credentials.UpdateIdentity(context.Background(), identity); err != nil {
				t.Fatal(err)
			}
			if got := credentials.Identity(); got.UserTier != "load-paid-tier" || got.EntitlementUserTier != "native-tier" || got.QuotaProject != "native-project" {
				t.Fatalf("load context replaced imported entitlement/quota provenance: %#v", got)
			}
			now = now.Add(2 * time.Hour)
			if _, err = credentials.Token(context.Background()); err != nil {
				t.Fatal(err)
			}
			got := credentials.Identity()
			if test.track == "consumer" {
				if got.ProjectID != "" || got.QuotaProject != "" || got.Region != "" || got.UserTier != "" || got.EntitlementUserTier != "" {
					t.Fatalf("consumer refresh retained persisted native metadata: %#v", got)
				}
			} else if got.ProjectID != "native-project" || got.QuotaProject != "native-project" || got.Region != "native-region" || got.UserTier != "load-paid-tier" || got.EntitlementUserTier != "native-tier" {
				t.Fatalf("GCP refresh cleared persisted native metadata: %#v", got)
			}
		})
	}
}
