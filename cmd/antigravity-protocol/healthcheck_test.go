package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/gateway"
	"github.com/killerprojecte/antigravity-protocol/internal/state"
)

func unsetDeploymentEnv(t *testing.T, key string) {
	t.Helper()
	previous, present := os.LookupEnv(key)
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if present {
			_ = os.Setenv(key, previous)
		} else {
			_ = os.Unsetenv(key)
		}
	})
}

func deploymentConfig(t *testing.T, values map[string]any) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	body, err := json.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeHealthyResponse(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprintf(w, `{"status":"ok","protocol_version":%q}`, gateway.NativeVersion)
}

func TestCommonCommandsUseAGPConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing-config.json")
	t.Setenv("AGP_CONFIG", path)
	// An implementation that ignores AGP_CONFIG must still stay local and must
	// not start a server or a browser while this regression reports its error.
	t.Setenv("AGP_LISTEN", "invalid-listen-address")
	t.Setenv("AGP_STATE_DIR", t.TempDir())
	for _, args := range [][]string{
		{"serve"}, {"login", "--no-browser"}, {"auth", "login", "--no-browser"},
		{"accounts", "list", "--json"}, {"models"},
		{"client-config", "--client", "pi", "--model", "fixture", "--offline"},
		{"healthcheck"},
	} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			_, _, err := invoke(t, args, "")
			var pathErr *os.PathError
			if !errors.As(err, &pathErr) || pathErr.Path != path {
				t.Fatalf("command did not load AGP_CONFIG: %v", err)
			}
		})
	}
	if _, _, err := invoke(t, []string{"config", "example"}, ""); err != nil {
		t.Fatalf("config example must not load runtime configuration: %v", err)
	}
}

func TestHealthcheckConfigPrecedenceAndNoStateInitialization(t *testing.T) {
	unsetDeploymentEnv(t, "AGP_LISTEN")
	unsetDeploymentEnv(t, "AGP_STATE_DIR")
	unsetPromptBridgeEnv(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/healthz" || r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected health probe: %s %s, authorization present=%t", r.Method, r.URL.Path, r.Header.Get("Authorization") != "")
		}
		writeHealthyResponse(w)
	}))
	defer server.Close()
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(t.TempDir(), "uninitialized-state")
	path := deploymentConfig(t, map[string]any{
		"listen": "0.0.0.0:" + port, "state_dir": stateDir,
		"api_key":   "healthcheck-must-not-send-this-key",
		"proxy_url": "http://unused-proxy.invalid:8080",
	})
	t.Setenv("AGP_CONFIG", path)
	assertHealthy := func(args ...string) {
		t.Helper()
		out, _, err := invoke(t, args, "")
		if err != nil || strings.TrimSpace(out) != "ok" {
			t.Fatalf("healthcheck %v: output=%q error=%v", args, out, err)
		}
	}
	assertHealthy("healthcheck")
	// Explicit command and global flags both take precedence over AGP_CONFIG.
	t.Setenv("AGP_CONFIG", filepath.Join(t.TempDir(), "missing-config.json"))
	assertHealthy("healthcheck", "--config", path)
	assertHealthy("--config", path, "healthcheck")
	// Clearing the default config explicitly is supported, and AGP_LISTEN
	// still overrides a valid JSON file when one is selected.
	t.Setenv("AGP_LISTEN", server.Listener.Addr().String())
	assertHealthy("healthcheck", "--config", "")
	other := deploymentConfig(t, map[string]any{"listen": "invalid-address"})
	assertHealthy("healthcheck", "--config", other)
	if calls.Load() != 5 {
		t.Fatalf("expected five direct probes, got %d", calls.Load())
	}
	if _, err := os.Stat(stateDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("healthcheck initialized persistent state: %v", err)
	}
}

func TestHealthcheckDoesNotOpenLockedStoreOrUseProxy(t *testing.T) {
	unsetPromptBridgeEnv(t)
	t.Setenv("AGP_CONFIG", "")
	dir := t.TempDir()
	store, err := state.Open(dir, state.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	t.Setenv("AGP_STATE_DIR", dir)
	t.Setenv("AGP_API_KEY", "")
	t.Setenv("AGP_PROXY_URL", "http://unused-proxy.invalid:8080")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeHealthyResponse(w)
	}))
	defer server.Close()
	t.Setenv("AGP_LISTEN", server.Listener.Addr().String())
	// ProxyFromEnvironment bypasses loopback already, so an HTTP_PROXY-only
	// test would not detect accidentally inheriting a custom outbound proxy.
	var proxyCalls atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyCalls.Add(1)
		http.Error(w, "probe reached outbound proxy", http.StatusBadGateway)
	}))
	defer proxy.Close()
	proxyURL, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	previous := http.DefaultTransport
	transport := previous.(*http.Transport).Clone()
	transport.Proxy = http.ProxyURL(proxyURL)
	http.DefaultTransport = transport
	t.Cleanup(func() {
		http.DefaultTransport = previous
		transport.CloseIdleConnections()
	})
	if _, _, err := invoke(t, []string{"healthcheck"}, ""); err != nil {
		t.Fatalf("healthcheck must work with response DB locked and no accounts: %v", err)
	}
	if proxyCalls.Load() != 0 {
		t.Fatal("healthcheck used an outbound proxy")
	}
	if _, err := os.Stat(filepath.Join(dir, "auth.key")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("healthcheck opened the account store: %v", err)
	}
}

func TestHealthcheckRejectsUnhealthyResponsesAndRedirects(t *testing.T) {
	t.Setenv("AGP_CONFIG", "")
	unsetPromptBridgeEnv(t)
	var redirected atomic.Int32
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirected.Add(1)
		writeHealthyResponse(w)
	}))
	defer redirectTarget.Close()
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"unavailable", http.StatusServiceUnavailable, ""},
		{"wrong_status", http.StatusOK, `{"status":"starting","protocol_version":"1.5.28"}`},
		{"wrong_protocol", http.StatusOK, `{"status":"ok","protocol_version":"unknown"}`},
		{"invalid_json", http.StatusOK, `<html>not the gateway</html>`},
		{"oversized", http.StatusOK, strings.Repeat(" ", 4097)},
		{"redirect", http.StatusFound, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", redirectTarget.URL)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			t.Setenv("AGP_LISTEN", server.Listener.Addr().String())
			if out, _, err := invoke(t, []string{"healthcheck"}, ""); err == nil || out != "" {
				t.Fatalf("unhealthy response accepted: output=%q error=%v", out, err)
			}
		})
	}
	if redirected.Load() != 0 {
		t.Fatal("healthcheck followed a redirect")
	}
}

func TestHealthcheckTimeout(t *testing.T) {
	t.Setenv("AGP_CONFIG", "")
	unsetPromptBridgeEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()
	t.Setenv("AGP_LISTEN", server.Listener.Addr().String())
	start := time.Now()
	_, _, err := invoke(t, []string{"healthcheck", "--timeout", "50ms"}, "")
	var netErr net.Error
	if !errors.As(err, &netErr) || !netErr.Timeout() {
		t.Fatalf("expected bounded probe timeout, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("probe exceeded its short deadline: %s", elapsed)
	}
	for _, timeout := range []string{"0s", "-1s", "31s"} {
		if _, _, err := invoke(t, []string{"healthcheck", "--timeout", timeout}, ""); err == nil {
			t.Fatalf("accepted unbounded/invalid timeout %s", timeout)
		}
	}
}

func TestHealthcheckListenAddress(t *testing.T) {
	for _, tc := range []struct{ listen, want string }{
		{"0.0.0.0:8787", "http://127.0.0.1:8787/healthz"},
		{":8787", "http://127.0.0.1:8787/healthz"},
		{"[::]:8787", "http://[::1]:8787/healthz"},
		{"127.0.0.2:9000", "http://127.0.0.2:9000/healthz"},
		{"localhost:9000", "http://localhost:9000/healthz"},
	} {
		got, err := healthcheckURL(tc.listen)
		if err != nil || got != tc.want {
			t.Errorf("%q: got %q, want %q: %v", tc.listen, got, tc.want, err)
		}
	}
	for _, listen := range []string{"invalid", "127.0.0.1:0", "127.0.0.1:", "127.0.0.1:65536"} {
		if _, err := healthcheckURL(listen); err == nil {
			t.Errorf("accepted invalid probe address %q", listen)
		}
	}
}
