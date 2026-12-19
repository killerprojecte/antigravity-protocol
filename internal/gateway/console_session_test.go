package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/auth"
	"github.com/killerprojecte/antigravity-protocol/internal/config"
	"github.com/killerprojecte/antigravity-protocol/internal/state"
)

const consoleTestOrigin = "https://gateway.test:8123"

func consoleRequest(t *testing.T, s *Server, method, target string, cookie *http.Cookie, headers map[string]string, want int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, target, nil)
	if cookie != nil {
		r.AddCookie(cookie)
	}
	for name, value := range headers {
		r.Header.Set(name, value)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s: got %d, want %d: %s", method, target, w.Code, want, w.Body)
	}
	return w
}

func checkConsoleStatus(t *testing.T, w *httptest.ResponseRecorder, authenticated, local bool) {
	t.Helper()
	var status map[string]bool
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil || len(status) != 2 || status["authenticated"] != authenticated || status["local"] != local {
		t.Fatalf("session status: %s; want authenticated=%v local=%v", w.Body, authenticated, local)
	}
}

func loginConsole(t *testing.T, s *Server, origin string, previous *http.Cookie) *http.Cookie {
	t.Helper()
	w := consoleRequest(t, s, "POST", origin+"/admin/session", previous, map[string]string{
		"Authorization": "Bearer " + testKey, "X-Agp-Admin": "1", "Origin": origin,
	}, 200)
	checkConsoleStatus(t, w, true, false)
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("expected a session cookie, got %d cookies", len(cookies))
	}
	c := cookies[0]
	if c.Value == "" || strings.Contains(c.Value, testKey) || strings.Contains(w.Body.String(), c.Value) || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Secure != strings.HasPrefix(origin, "https://") || c.Domain != "" || c.Path != "/admin/" || c.MaxAge <= 0 || c.Expires.IsZero() {
		t.Fatal("invalid session cookie attributes or exposed credential")
	}
	return c
}

func TestConsoleSessionAccess(t *testing.T) {
	const foreign = "https://app.test"
	const session = consoleTestOrigin + "/admin/session"
	const accounts = consoleTestOrigin + "/admin/accounts"
	cfg := config.Defaults()
	cfg.CORSOrigins = []string{foreign}
	s := newTestServer(t, nil, cfg, nil).server
	checkConsoleStatus(t, consoleRequest(t, s, "GET", session, nil, nil, 200), false, false)
	consoleRequest(t, s, "POST", session, nil, map[string]string{"Authorization": "Bearer " + testKey}, 403)
	for _, auth := range []string{"", "Bearer wrong", testKey} {
		consoleRequest(t, s, "POST", session, nil, map[string]string{"Authorization": auth, "X-Agp-Admin": "1"}, 401)
	}
	consoleRequest(t, s, "POST", session, nil, map[string]string{"Authorization": "Bearer " + testKey, "X-Agp-Admin": "1", "Origin": foreign}, 403)
	cookie := loginConsole(t, s, consoleTestOrigin, nil)
	checkConsoleStatus(t, consoleRequest(t, s, "GET", session, cookie, nil, 200), true, false)
	consoleRequest(t, s, "GET", accounts, cookie, map[string]string{"Sec-Fetch-Site": "same-origin"}, 200)
	consoleRequest(t, s, "POST", consoleTestOrigin+"/admin/login", cookie, nil, 403)
	consoleRequest(t, s, "GET", consoleTestOrigin+"/v1/models", cookie, nil, 401)
	consoleRequest(t, s, "POST", consoleTestOrigin+"/v1/responses", cookie, nil, 401)
	consoleRequest(t, s, "GET", "https://gateway.test:8443/admin/accounts", cookie, nil, 401)
	consoleRequest(t, s, "GET", "http://gateway.test:8123/admin/accounts", cookie, nil, 401)
	consoleRequest(t, s, "GET", "http://gateway.test:8123/admin/accounts", cookie, map[string]string{"X-Forwarded-Proto": "https", "Forwarded": "proto=https"}, 401)
	consoleRequest(t, s, "GET", accounts, cookie, map[string]string{"Authorization": "Bearer invalid"}, 401)
	consoleRequest(t, s, "GET", accounts, cookie, map[string]string{"Origin": foreign}, 401)
	checkConsoleStatus(t, consoleRequest(t, s, "GET", session, cookie, map[string]string{"Origin": foreign}, 200), false, false)
	consoleRequest(t, s, "GET", accounts, cookie, map[string]string{"Sec-Fetch-Site": "same-site"}, 401)
	consoleRequest(t, s, "GET", accounts, cookie, map[string]string{"Referer": foreign + "/"}, 401)
	consoleRequest(t, s, "GET", accounts, nil, map[string]string{"Origin": foreign, "Authorization": "Bearer " + testKey}, 200)
	consoleRequest(t, s, "DELETE", session, cookie, nil, 403)
	consoleRequest(t, s, "DELETE", session, cookie, map[string]string{"Origin": foreign, "X-Agp-Admin": "1"}, 403)
	consoleRequest(t, s, "GET", accounts, cookie, nil, 200)
	fresh := loginConsole(t, s, consoleTestOrigin, cookie)
	consoleRequest(t, s, "GET", accounts, cookie, nil, 401)
	consoleRequest(t, s, "GET", accounts, fresh, nil, 200)
	w := consoleRequest(t, s, "DELETE", session, fresh, map[string]string{"X-Agp-Admin": "1"}, 200)
	checkConsoleStatus(t, w, false, false)
	if cookies := w.Result().Cookies(); len(cookies) != 1 || cookies[0].MaxAge >= 0 || cookies[0].Path != fresh.Path || cookies[0].Name != fresh.Name {
		t.Fatal("logout did not expire the cookie")
	}
	consoleRequest(t, s, "GET", accounts, fresh, nil, 401)
	loginConsole(t, s, "http://localhost:8123", nil)
}

func TestConsoleSessionTLSProxy(t *testing.T) {
	const backend = "http://gateway.test:8123"
	const foreign = "https://app.test"
	cfg := config.Defaults()
	cfg.CORSOrigins = []string{foreign, consoleTestOrigin}
	s := newTestServer(t, nil, cfg, nil).server
	headers := map[string]string{"Authorization": "Bearer " + testKey, "X-Agp-Admin": "1", "Origin": consoleTestOrigin}
	w := consoleRequest(t, s, "POST", backend+"/admin/session", nil, headers, 200)
	checkConsoleStatus(t, w, true, false)
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].Secure {
		t.Fatal("expected a Secure cookie behind the configured TLS proxy")
	}
	cookie := cookies[0]
	checkConsoleStatus(t, consoleRequest(t, s, "GET", backend+"/admin/session", cookie, nil, 200), true, false)
	consoleRequest(t, s, "GET", backend+"/admin/accounts", cookie, map[string]string{"Referer": consoleTestOrigin + "/"}, 200)
	consoleRequest(t, s, "GET", backend+"/admin/accounts", cookie, map[string]string{"Origin": foreign}, 401)
	consoleRequest(t, s, "GET", backend+"/admin/accounts", cookie, map[string]string{"Origin": backend}, 401)
	consoleRequest(t, s, "POST", "http://gateway.test:8443/admin/session", nil, headers, 403)
	consoleRequest(t, s, "POST", backend+"/admin/session", nil, map[string]string{
		"Authorization": "Bearer " + testKey, "X-Agp-Admin": "1", "Origin": foreign,
		"X-Forwarded-Host": "app.test", "X-Forwarded-Proto": "https", "Forwarded": "host=app.test;proto=https",
	}, 403)
	w = consoleRequest(t, s, "DELETE", backend+"/admin/session", cookie, map[string]string{"X-Agp-Admin": "1", "Origin": consoleTestOrigin}, 200)
	if cleared := w.Result().Cookies(); len(cleared) != 1 || !cleared[0].Secure || cleared[0].MaxAge >= 0 {
		t.Fatal("expected Secure cookie removal behind the configured TLS proxy")
	}
	consoleRequest(t, s, "GET", backend+"/admin/accounts", cookie, nil, 401)
}

func TestConsoleSessionRestartExpiryAndRotation(t *testing.T) {
	dir := t.TempDir()
	manager, err := auth.OpenManager(dir, auth.Options{})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	var s *Server
	closeServer := func() {
		if s != nil {
			if err := s.Shutdown(context.Background()); err != nil {
				t.Fatal(err)
			}
			if err := s.store.Close(); err != nil {
				t.Fatal(err)
			}
			s = nil
		}
	}
	t.Cleanup(closeServer)
	start := func(key string) {
		t.Helper()
		closeServer()
		store, err := state.Open(dir, state.Options{Now: func() time.Time { return now }})
		if err != nil {
			t.Fatal(err)
		}
		cfg := config.Defaults()
		cfg.StateDir, cfg.APIKey = dir, key
		s, err = New(cfg, manager, store, Options{})
		if err != nil {
			store.Close()
			t.Fatal(err)
		}
	}
	start(testKey)
	c := loginConsole(t, s, consoleTestOrigin, nil)
	start(testKey)
	const accounts = consoleTestOrigin + "/admin/accounts"
	consoleRequest(t, s, "GET", accounts, c, nil, 200)
	now = c.Expires
	consoleRequest(t, s, "GET", accounts, c, nil, 401)
	c = loginConsole(t, s, consoleTestOrigin, nil)
	start("rotated-fixture-key")
	start(testKey)
	consoleRequest(t, s, "GET", accounts, c, nil, 401)
	start("")
	const localSession = "http://localhost:8123/admin/session"
	checkConsoleStatus(t, consoleRequest(t, s, "GET", localSession, c, nil, 200), false, false)
	consoleRequest(t, s, "GET", "http://localhost:8123/admin/accounts", c, nil, 401)
	consoleRequest(t, s, "GET", consoleTestOrigin+"/admin/session", c, nil, 403)
	r := httptest.NewRequest("GET", localSession, nil)
	r.RemoteAddr = "127.0.0.1:1234"
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	checkConsoleStatus(t, w, true, true)
	if len(w.Result().Cookies()) != 0 {
		t.Fatal("local mode should not create a session cookie")
	}
}
