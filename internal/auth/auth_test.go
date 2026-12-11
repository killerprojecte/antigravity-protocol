package auth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testOptions(server *httptest.Server) Options {
	return Options{TokenURL: server.URL + "/token", UserInfoURL: server.URL + "/userinfo", AuthorizationURL: server.URL + "/authorize", ConsumerClientID: "test-consumer", ConsumerClientSecret: "test-consumer-secret", UnifiedClientID: "test-unified", UnifiedClientSecret: "test-unified-secret"}
}

func mustManager(t *testing.T, dir string, opts Options) *Manager {
	t.Helper()
	m, err := OpenManager(dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func syntheticIDToken(email string) string {
	b, _ := json.Marshal(map[string]string{"email": email, "sub": "subject-" + email})
	return "eyJhbGciOiJub25lIn0." + base64.RawURLEncoding.EncodeToString(b) + ".fixture"
}

func TestConsumerLoopbackPKCEAndEncryptedPersistence(t *testing.T) {
	var gotForm url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/token":
			if r.Method != "POST" || r.ProtoMajor != 1 {
				t.Errorf("token method/protocol %s %s", r.Method, r.Proto)
			}
			if r.Header.Get("Authorization") != "" {
				t.Error("client authentication must be in form")
			}
			if r.UserAgent() != "Go-http-client/1.1" || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" || r.Header.Get("Accept-Encoding") != "gzip" {
				t.Errorf("unexpected token headers: %v", r.Header)
			}
			body, _ := io.ReadAll(r.Body)
			form, err := url.ParseQuery(string(body))
			if err != nil {
				t.Error(err)
			}
			gotForm = form
			if string(body) != form.Encode() {
				t.Error("OAuth form was not Go Values.Encode ordered")
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"access_token":"fixture-access-private","refresh_token":"fixture-refresh-private","expires_in":3600,"token_type":"Bearer"}`)
		case "/userinfo":
			if r.Header.Get("Authorization") != "Bearer fixture-access-private" {
				t.Error("userinfo auth mismatch")
			}
			fmt.Fprint(w, `{"id":"user-1","email":"fixture@example.test","name":"Fixture"}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	m := mustManager(t, dir, testOptions(server))
	session, err := m.BeginLogin(context.Background(), LoginOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	u, _ := url.Parse(session.AuthURL)
	q := u.Query()
	if q.Get("client_id") != "test-consumer" || q.Get("scope") != strings.Join(ConsumerLoginScopes(), " ") {
		t.Fatal("incorrect consumer authorization parameters")
	}
	if len(q.Get("state")) != 22 || len(session.verifier) != 43 || len(q.Get("code_challenge")) != 43 {
		t.Fatal("wrong PKCE/state random lengths")
	}
	if q.Get("access_type") != "offline" || q.Get("prompt") != "consent" || q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" {
		t.Fatal("missing auth query field")
	}
	hash := sha256.Sum256([]byte(session.verifier))
	if q.Get("code_challenge") != base64.RawURLEncoding.EncodeToString(hash[:]) {
		t.Fatal("PKCE challenge does not match verifier")
	}
	bad, err := http.Get(session.RedirectURI + "?code=wrong&state=wrong")
	if err != nil {
		t.Fatal(err)
	}
	bad.Body.Close()
	if bad.StatusCode != 400 {
		t.Fatal("state mismatch accepted")
	}
	callback := session.RedirectURI + "?" + url.Values{"code": {"fixture-code"}, "state": {q.Get("state")}}.Encode()
	r, err := http.Get(callback)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != 200 {
		t.Fatalf("callback %d", r.StatusCode)
	}
	code, err := session.Wait(context.Background())
	if err != nil || code != "fixture-code" {
		t.Fatalf("wait: %q %v", code, err)
	}
	account, err := m.CompleteLogin(context.Background(), session, code)
	if err != nil {
		t.Fatal(err)
	}
	want := url.Values{"client_id": {"test-consumer"}, "client_secret": {"test-consumer-secret"}, "code": {"fixture-code"}, "code_verifier": {session.verifier}, "grant_type": {"authorization_code"}, "redirect_uri": {session.RedirectURI}}
	if !reflect.DeepEqual(gotForm, want) {
		t.Errorf("code form keys differ: got %v want %v", gotForm, want)
	}
	if account.Email != "fixture@example.test" || account.Track != "consumer" || !account.Default || !account.HasRefreshToken {
		t.Errorf("account view: %+v", account)
	}
	public, _ := json.Marshal(account)
	if bytes.Contains(public, []byte("fixture-access")) || bytes.Contains(public, []byte("fixture-refresh")) {
		t.Fatal("account view leaked a credential")
	}
	ciphertext, err := os.ReadFile(filepath.Join(dir, "accounts.enc"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"fixture-access-private", "fixture-refresh-private", "fixture@example.test"} {
		if bytes.Contains(ciphertext, []byte(secret)) {
			t.Error("credential store contains plaintext")
		}
	}
	if runtime.GOOS != "windows" {
		for _, name := range []string{"accounts.enc", "auth.key"} {
			st, _ := os.Stat(filepath.Join(dir, name))
			if st.Mode().Perm() != 0600 {
				t.Errorf("%s permissions: %v", name, st.Mode().Perm())
			}
		}
	}
	m2 := mustManager(t, dir, testOptions(server))
	accounts, err := m2.List()
	if err != nil || len(accounts) != 1 || accounts[0].ID != account.ID {
		t.Fatalf("reopen: %v %v", accounts, err)
	}
	credentials, err := m2.Credentials("")
	if err != nil {
		t.Fatal(err)
	}
	token, err := credentials.Token(context.Background())
	if err != nil || token != "fixture-access-private" {
		t.Fatalf("cached token %v", err)
	}
}

func TestPasteCallbackValidationDoesNotConsumeSession(t *testing.T) {
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/token" {
			count.Add(1)
			fmt.Fprint(w, `{"access_token":"access","refresh_token":"refresh","expires_in":3600}`)
		} else {
			fmt.Fprint(w, `{"email":"paste@example.test"}`)
		}
	}))
	defer server.Close()
	m := mustManager(t, t.TempDir(), testOptions(server))
	session, err := m.BeginLogin(context.Background(), LoginOptions{NoBrowser: true})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if session.RedirectURI != HostedRedirectURL || session.listener != nil {
		t.Fatal("paste flow must use hosted redirect without a local listener")
	}
	if _, err = m.CompleteLogin(context.Background(), session, HostedRedirectURL+"?code=x&state=bad"); err == nil || count.Load() != 0 {
		t.Fatal("bad state submitted to token endpoint")
	}
	if _, err = m.CompleteLogin(context.Background(), session, " bare-code "); err != nil {
		t.Fatal(err)
	}
	if _, err = m.CompleteLogin(context.Background(), session, "bare-code"); err == nil {
		t.Fatal("session replay accepted")
	}
}

func TestUnifiedNamedScopesAndRestrictedFallback(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		code      string
		wantCalls int
		track     string
		wantErr   bool
	}{
		{"business", 200, "", 2, "gcp", false},
		{"scope-refusal", 400, "invalid_scope", 3, "consumer", false},
		{"organization-refusal", 403, "org_internal", 3, "consumer", false},
		{"invalid-grant", 400, "invalid_grant", 2, "", true},
		{"arbitrary-forbidden", 403, "other_error", 2, "", true},
		{"server-error", 503, "invalid_scope", 2, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var forms []url.Values
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/userinfo" {
					w.WriteHeader(503)
					return
				}
				_ = r.ParseForm()
				forms = append(forms, r.PostForm)
				if r.PostForm.Get("client_id") != "test-unified" || r.PostForm.Get("client_secret") != "test-unified-secret" {
					t.Error("wrong unified installed client")
				}
				w.Header().Set("Content-Type", "application/json")
				switch len(forms) {
				case 1:
					json.NewEncoder(w).Encode(map[string]any{"access_token": "flexible-access", "refresh_token": "initial-refresh", "expires_in": 3600, "id_token": syntheticIDToken("unified@example.test")})
				case 2:
					if tc.status != 200 {
						w.WriteHeader(tc.status)
						json.NewEncoder(w).Encode(map[string]string{"error": tc.code})
						return
					}
					fallthrough
				default:
					fmt.Fprint(w, `{"access_token":"named-access","refresh_token":"rotated-refresh","expires_in":3600,"scope":"new-scope","refresh_token_expires_in":100000}`)
				}
			}))
			defer server.Close()
			m := mustManager(t, t.TempDir(), testOptions(server))
			session, err := m.BeginLogin(context.Background(), LoginOptions{NoBrowser: true, Unified: true})
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			u, _ := url.Parse(session.AuthURL)
			if u.Query().Get("scope") != FlexibleAPIScope || len(u.Query().Get("state")) != 43 {
				t.Fatal("wrong unified initial scopes/state")
			}
			account, err := m.CompleteLogin(context.Background(), session, "code")
			if (err != nil) != tc.wantErr {
				t.Fatalf("error=%v wantErr=%v", err, tc.wantErr)
			}
			if len(forms) != tc.wantCalls {
				t.Fatalf("token calls %d want %d", len(forms), tc.wantCalls)
			}
			if forms[0].Get("scope") != "" {
				t.Error("code exchange must not redundantly send scopes")
			}
			if forms[1].Get("scope") != strings.Join(BusinessScopes(), " ") || forms[1].Get("grant_type") != "refresh_token" || len(forms[1]) != 5 {
				t.Error("wrong business named refresh")
			}
			if len(forms) == 3 && forms[2].Get("scope") != strings.Join(ConsumerScopes(), " ") {
				t.Error("wrong consumer named refresh")
			}
			if !tc.wantErr {
				if account.Track != tc.track || !account.Unified || account.Email != "unified@example.test" {
					t.Errorf("unified account %+v", account)
				}
				a, e := m.account(context.Background(), account.ID)
				if e != nil {
					t.Fatal(e)
				}
				if a.Token.RefreshToken != "rotated-refresh" || a.Token.Scope != "new-scope" || a.Token.IDToken == "" || string(a.Token.RefreshTokenExpiresIn) != "100000" {
					t.Fatal("token extras/rotation not preserved")
				}
			}
		})
	}
}

func importFixture(t *testing.T, m *Manager, email, access, refresh string, expiry time.Time, unified bool, track string) Account {
	t.Helper()
	data, _ := json.Marshal(map[string]any{"token": Token{AccessToken: access, RefreshToken: refresh, Expiry: expiry}, "id_token_email": email, "auth_method": track, "unified": unified, "project_id": "old-project", "region": "old-region", "user_tier": "old-tier"})
	a, err := m.Import(context.Background(), bytes.NewReader(data), false)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestConcurrentRefreshAcrossManagersAndInvalidation(t *testing.T) {
	var count atomic.Int32
	var bodyMu sync.Mutex
	var forms []url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = r.ParseForm()
		bodyMu.Lock()
		forms = append(forms, r.PostForm)
		bodyMu.Unlock()
		n := count.Add(1)
		time.Sleep(20 * time.Millisecond)
		fmt.Fprintf(w, `{"access_token":"new-access-%d","expires_in":3600}`, n)
	}))
	defer server.Close()
	dir := t.TempDir()
	opts := testOptions(server)
	m1 := mustManager(t, dir, opts)
	account := importFixture(t, m1, "refresh@example.test", "old-access", "refresh-secret", time.Now().Add(120*time.Second), false, "consumer")
	m2 := mustManager(t, dir, opts)
	c1, _ := m1.Credentials(account.ID)
	c2, _ := m2.Credentials(account.ID)
	var wg sync.WaitGroup
	errs := make(chan error, 24)
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c := c1
			if i%2 == 0 {
				c = c2
			}
			token, err := c.Token(context.Background())
			if err != nil {
				errs <- err
			} else if token != "new-access-1" {
				errs <- fmt.Errorf("unexpected access token")
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if count.Load() != 1 {
		t.Fatalf("refresh stampede: %d HTTP calls", count.Load())
	}
	want := url.Values{"client_id": {"test-consumer"}, "client_secret": {"test-consumer-secret"}, "grant_type": {"refresh_token"}, "refresh_token": {"refresh-secret"}}
	if !reflect.DeepEqual(forms[0], want) {
		t.Error("consumer refresh must have exactly four form fields")
	}
	a, err := m2.account(context.Background(), account.ID)
	if err != nil {
		t.Fatal(err)
	}
	if a.Token.RefreshToken != "refresh-secret" {
		t.Fatal("omitted rotated refresh token lost original")
	}
	if a.Identity.ProjectID != "" || a.Identity.Region != "" || a.Identity.UserTier != "" {
		t.Fatal("consumer SaveToken did not clear persisted project/tier")
	}
	c1.InvalidateToken("old-access")
	_, _ = c1.Token(context.Background())
	if count.Load() != 1 {
		t.Fatal("late 401 invalidated a newer token")
	}
	c1.InvalidateToken("new-access-1")
	token, err := c1.Token(context.Background())
	if err != nil || token != "new-access-2" || count.Load() != 2 {
		t.Fatalf("401 invalidation %s %v %d", token, err, count.Load())
	}
}

func TestScopedTokenAlwaysRefreshesAndKeepsBaseToken(t *testing.T) {
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = r.ParseForm()
		n := count.Add(1)
		if r.PostForm.Get("scope") != strings.Join(BusinessScopes(), " ") {
			t.Error("wrong scoped refresh scopes")
		}
		if r.PostForm.Get("refresh_token") != "initial-refresh" {
			t.Error("named-scope refresh replaced the base refresh token")
		}
		fmt.Fprintf(w, `{"access_token":"scoped-%d","refresh_token":"rotate-%d","id_token":"scoped-id-token-%d","refresh_token_expires_in":7200,"expires_in":3600}`, n, n, n)
	}))
	defer server.Close()
	m := mustManager(t, t.TempDir(), testOptions(server))
	account := importFixture(t, m, "scope@example.test", "base-access", "initial-refresh", time.Now().Add(time.Hour), true, "consumer")
	c, _ := m.Credentials(account.ID)
	before, err := m.account(context.Background(), account.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		token, err := c.ScopedToken(context.Background(), BusinessScopes())
		if err != nil || token != fmt.Sprintf("scoped-%d", i) {
			t.Fatalf("scoped %s %v", token, err)
		}
	}
	base, err := c.Token(context.Background())
	if err != nil || base != "base-access" || count.Load() != 2 {
		t.Fatal("scoped token replaced base access token")
	}
	after, err := m.account(context.Background(), account.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Token.RefreshToken != before.Token.RefreshToken || after.Token.IDToken != before.Token.IDToken || string(after.Token.RefreshTokenExpiresIn) != string(before.Token.RefreshTokenExpiresIn) || !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatal("named-scope refresh persisted token metadata")
	}
	if _, err = c.ScopedToken(context.Background(), []string{"openid"}); err == nil || count.Load() != 2 {
		t.Fatal("unsupported named scope accepted")
	}
}

func TestStoreReloadMergesCLIAndServerChanges(t *testing.T) {
	m1 := mustManager(t, t.TempDir(), Options{})
	first := importFixture(t, m1, "first@example.test", "a", "r1", time.Now().Add(time.Hour), false, "consumer")
	m2 := mustManager(t, m1.dir, Options{})
	second := importFixture(t, m2, "second@example.test", "b", "r2", time.Now().Add(time.Hour), false, "consumer")
	if err := m2.SetDefault(second.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := m1.DefaultID(); err != nil || got != second.ID {
		t.Fatal("running manager did not observe CLI default change")
	}
	credentials, err := m1.Credentials(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	identity := credentials.Identity()
	identity.ProjectID = "resolved-project"
	if err = credentials.UpdateIdentity(context.Background(), identity); err != nil {
		t.Fatal(err)
	}
	list, err := m2.List()
	if err != nil || len(list) != 2 {
		t.Fatal("concurrent manager update clobbered another account")
	}
	if err = m2.Remove(first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = credentials.Token(context.Background()); !errors.Is(err, ErrAccountNotFound) {
		t.Fatal("removed credentials remained usable")
	}
	if err = m1.Remove(second.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = m2.DefaultID(); !errors.Is(err, ErrNoAccounts) {
		t.Fatal("empty store still has a default")
	}
}

func TestRefreshExpiryBoundary(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		token Token
		want  bool
	}{
		{Token{AccessToken: "a"}, true},
		{Token{AccessToken: "a", Expiry: now.Add(300 * time.Second)}, true},
		{Token{AccessToken: "a", Expiry: now.Add(300*time.Second - time.Nanosecond)}, false},
		{Token{Expiry: now.Add(time.Hour)}, false},
	} {
		if got := validToken(tc.token, now, 300*time.Second); got != tc.want {
			t.Errorf("valid=%v want %v", got, tc.want)
		}
	}
}

func TestTokenResponseMediaStatusAndErrors(t *testing.T) {
	cases := []struct {
		name, media, body string
		status            int
		wantErr           bool
		expires           int64
	}{
		{"json-201", "application/json", `{"access_token":"a","expires_in":123}`, 201, false, 123},
		{"form", "application/x-www-form-urlencoded", "access_token=a&expires_in=234&token_type=Bearer", 200, false, 234},
		{"text", "text/plain", "access_token=a&expires_in=345", 200, false, 345},
		{"json-string-expiry", "application/json", `{"access_token":"a","expires_in":"456"}`, 200, false, 456},
		{"clamped", "application/json", `{"access_token":"a","expires_in":2147483649}`, 200, false, 2147483647},
		{"error-200", "application/json", `{"error":"invalid_grant","error_description":"private-refresh-token"}`, 200, true, 0},
		{"missing-token", "application/json", `{"expires_in":100}`, 200, true, 0},
		{"invalid-json", "application/json", `private-refresh-token`, 200, true, 0},
		{"http-failure", "text/html", `private-refresh-token`, 500, true, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Content-Type", tc.media)
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			m := mustManager(t, t.TempDir(), testOptions(server))
			token, err := m.tokenRequest(context.Background(), url.Values{"refresh_token": {"original-refresh"}})
			if (err != nil) != tc.wantErr {
				t.Fatalf("token error %v wantErr %v", err, tc.wantErr)
			}
			if err != nil && strings.Contains(err.Error(), "private-refresh-token") {
				t.Fatal("OAuth error leaked body")
			}
			if !tc.wantErr && (token.ExpiresIn != tc.expires || token.RefreshToken != "original-refresh") {
				t.Fatal("token response not normalized correctly")
			}
		})
	}
}

func TestStoreTamperAndImportValidation(t *testing.T) {
	dir := t.TempDir()
	m := mustManager(t, dir, Options{})
	for _, raw := range []string{`{}`, `{"token":{}}`, `{"auth_method":"service-account","token":{"refresh_token":"r"}}`, `{"auth_method":"gcp","token":{"refresh_token":"r"}}`} {
		if _, err := m.Import(context.Background(), strings.NewReader(raw), false); err == nil {
			t.Fatalf("invalid import accepted: %s", raw)
		}
	}
	importFixture(t, m, "tamper@example.test", "access", "refresh", time.Now().Add(time.Hour), false, "consumer")
	path := filepath.Join(dir, "accounts.enc")
	b, _ := os.ReadFile(path)
	b[len(b)-1] ^= 1
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.List(); err == nil {
		t.Fatal("tampered AES-GCM ciphertext accepted")
	}
	if _, err := OpenManager(dir, Options{}); err == nil {
		t.Fatal("tampered store accepted on reopen")
	}
}

func TestCallbackCancellationAndLoopbackRestriction(t *testing.T) {
	m := mustManager(t, t.TempDir(), Options{})
	if _, err := m.BeginLogin(context.Background(), LoginOptions{ListenAddress: "0.0.0.0:0"}); err == nil {
		t.Fatal("non-loopback callback accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	s, err := m.BeginLogin(ctx, LoginOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cancel()
	if _, err = s.Wait(context.Background()); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel wait: %v", err)
	}
	if _, err = m.CompleteLogin(context.Background(), s, "code"); err == nil {
		t.Fatal("cancelled login completed")
	}
}

func TestScopeRefusalExactAllowlist(t *testing.T) {
	allowed := []string{"org_internal", "access_denied", "invalid_scope", "policy_enforced", "restricted_client", "access_not_configured", "admin_policy_enforced", "insufficient_scope_authorize"}
	sort.Strings(allowed)
	for _, code := range allowed {
		if !scopeRefused(&OAuthError{Status: 400, Code: code}) || !scopeRefused(&OAuthError{Status: 403, Code: code}) || scopeRefused(&OAuthError{Status: 500, Code: code}) {
			t.Fatalf("scope fallback differs for %s", code)
		}
	}
	if scopeRefused(context.DeadlineExceeded) || scopeRefused(&OAuthError{Status: 400, Code: "invalid_grant"}) {
		t.Fatal("fallback on non-scope error")
	}
}

func TestWaitingForRefreshHonorsCancellation(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"access_token":"new","expires_in":3600}`)
	}))
	defer server.Close()
	m := mustManager(t, t.TempDir(), testOptions(server))
	a := importFixture(t, m, "cancel@example.test", "expired", "refresh", time.Now().Add(-time.Hour), false, "consumer")
	c, _ := m.Credentials(a.ID)
	done := make(chan error, 1)
	go func() { _, err := c.Token(context.Background()); done <- err }()
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	_, err := c.Token(ctx)
	close(release)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting request did not cancel: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
