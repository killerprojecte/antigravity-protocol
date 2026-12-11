package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func invoke(t *testing.T, args []string, input string) (string, string, error) {
	t.Helper()
	var out, stderr bytes.Buffer
	err := run(context.Background(), args, strings.NewReader(input), &out, &stderr)
	return out.String(), stderr.String(), err
}

func TestHelpVersionAndFlagErrors(t *testing.T) {
	for _, args := range [][]string{nil, {"--help"}, {"version"}, {"--version"}} {
		out, _, err := invoke(t, args, "")
		if err != nil || !strings.Contains(out, "antigravity-protocol") {
			t.Fatalf("%v: %s %v", args, out, err)
		}
	}
	for _, args := range [][]string{{"serve", "--help"}, {"healthcheck", "--help"}, {"login", "--help"}, {"models", "--help"}, {"client-config", "--help"}} {
		_, out, err := invoke(t, args, "")
		if !errors.Is(err, flag.ErrHelp) || !strings.Contains(out, "Usage") {
			t.Fatalf("command help %v: %s %v", args, out, err)
		}
	}
	for _, args := range [][]string{{"unknown"}, {"serve", "--unknown"}, {"--state-dir"}, {"accounts", "remove"}, {"version", "extra"}} {
		if _, _, err := invoke(t, args, ""); err == nil {
			t.Fatalf("accepted invalid args %v", args)
		}
	}
}

func TestExamplesNeverPrintRuntimeSecrets(t *testing.T) {
	t.Setenv("AGP_API_KEY", "real-runtime-api-key-do-not-print")
	t.Setenv("AGP_OAUTH_CLIENT_SECRET", "real-runtime-oauth-secret-do-not-print")
	out, _, err := invoke(t, []string{"config", "example"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "do-not-print") {
		t.Fatal("config example leaked a runtime secret")
	}
	var cfg map[string]any
	if err = json.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatal(err)
	}
	bridge, ok := cfg["prompt_bridge"].(map[string]any)
	if !ok || bridge["enabled"] != true {
		t.Fatal("generated configuration did not select the native-base default")
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if _, _, err = invoke(t, []string{"config", "init", "--output", path}, ""); err != nil {
		t.Fatal(err)
	}
	original, _ := os.ReadFile(path)
	if _, _, err = invoke(t, []string{"config", "init", "--output", path}, ""); err == nil {
		t.Fatal("existing config was overwritten")
	}
	current, _ := os.ReadFile(path)
	if !bytes.Equal(current, original) {
		t.Fatal("failed creation changed existing file")
	}
}

func TestAccountCommandsDoNotExposeTokensAndSupportGlobalFlags(t *testing.T) {
	dir := t.TempDir()
	raw := `{"token":{"access_token":"private-access-fixture","refresh_token":"private-refresh-fixture"},"auth_method":"consumer","id_token_email":"cli@example.test"}`
	out, _, err := invoke(t, []string{"--state-dir", dir, "accounts", "import", "--file", "-", "--default", "--json"}, raw)
	if err != nil {
		t.Fatal(err)
	}
	var account map[string]any
	if err = json.Unmarshal([]byte(out), &account); err != nil {
		t.Fatal(err)
	}
	id := account["id"].(string)
	if strings.Contains(out, "private-access") || strings.Contains(out, "private-refresh") {
		t.Fatal("import output leaked tokens")
	}
	for _, suffix := range [][]string{{"list"}, {"list", "--json"}, {"default", id}} {
		args := append([]string{"--state-dir", dir, "accounts"}, suffix...)
		out, _, err = invoke(t, args, "")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out, "private-access") || strings.Contains(out, "private-refresh") {
			t.Fatal("account command leaked a token")
		}
	}
	if _, _, err = invoke(t, []string{"accounts", "remove", "--state-dir", dir, id}, ""); err != nil {
		t.Fatal(err)
	}
	out, _, err = invoke(t, []string{"accounts", "list", "--state-dir", dir, "--json"}, "")
	if err != nil || strings.TrimSpace(out) != "[]" {
		t.Fatalf("empty list %s %v", out, err)
	}
}

func TestClientConfigOfflineGeneration(t *testing.T) {
	t.Setenv("AGP_API_KEY", "private-gateway-api-key")
	for _, client := range []string{"pi", "opencode", "opencode-v1"} {
		out, stderr, err := invoke(t, []string{"client-config", "--client", client, "--model", "gemini-test", "--offline", "--state-dir", t.TempDir(), "--context-window", "200000", "--max-tokens", "32000", "--thinking", "--images"}, "")
		if err != nil {
			t.Fatal(err)
		}
		if stderr != "" {
			t.Errorf("unexpected metadata warning: %s", stderr)
		}
		if strings.Contains(out, "private-gateway-api-key") || !strings.Contains(out, "AGP_API_KEY") {
			t.Fatal("generated config contains a secret instead of an env reference")
		}
		var cfg map[string]any
		if err = json.Unmarshal([]byte(out), &cfg); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := invoke(t, []string{"client-config", "--client", "pi", "--offline"}, ""); err == nil {
		t.Fatal("missing model accepted")
	}
}

func TestServeRejectsUnsafeBindAndInvalidRoute(t *testing.T) {
	t.Setenv("AGP_API_KEY", "")
	if _, _, err := invoke(t, []string{"serve", "--listen", "0.0.0.0:8787", "--state-dir", t.TempDir()}, ""); err == nil || !strings.Contains(err.Error(), "API key") {
		t.Fatalf("public bind without auth: %v", err)
	}
	if _, _, err := invoke(t, []string{"serve", "--route", "unknown", "--state-dir", t.TempDir()}, ""); err == nil {
		t.Fatal("unknown native route accepted")
	}
}

type serverOutput struct {
	mu        sync.Mutex
	text      bytes.Buffer
	listening chan string
	once      sync.Once
}

func (w *serverOutput) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.text.Write(b)
	line := w.text.String()
	if start := strings.Index(line, "Listening on http://"); start >= 0 {
		address := strings.SplitN(line[start+len("Listening on http://"):], " ", 2)[0]
		w.once.Do(func() { w.listening <- address })
	}
	return n, err
}

func TestServeHealthAndGracefulShutdown(t *testing.T) {
	unsetPromptBridgeEnv(t)
	testServePromptMode(t, nil, "native-base")
}

func TestServePromptBridgeFlagPrecedence(t *testing.T) {
	unsetPromptBridgeEnv(t)
	for _, tc := range []struct {
		name, body, env, flag, mode string
	}{
		{name: "legacy_config_without_flag", body: `{"prompt_bridge":{"enabled":false}}`, mode: "passthrough"},
		{name: "explicit_false_overrides_env", env: "true", flag: "--prompt-bridge=false", mode: "passthrough"},
		{name: "explicit_true_overrides_env", env: "false", flag: "--prompt-bridge", mode: "native-base"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var args []string
			if tc.body != "" {
				path := filepath.Join(t.TempDir(), "config.json")
				if err := os.WriteFile(path, []byte(tc.body), 0600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--config", path)
			}
			if tc.env != "" {
				t.Setenv("AGP_PROMPT_BRIDGE", tc.env)
			}
			if tc.flag != "" {
				args = append(args, tc.flag)
			}
			testServePromptMode(t, args, tc.mode)
		})
	}
}

func unsetPromptBridgeEnv(t *testing.T) {
	t.Helper()
	previous, wasSet := os.LookupEnv("AGP_PROMPT_BRIDGE")
	if err := os.Unsetenv("AGP_PROMPT_BRIDGE"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if wasSet {
			_ = os.Setenv("AGP_PROMPT_BRIDGE", previous)
		} else {
			_ = os.Unsetenv("AGP_PROMPT_BRIDGE")
		}
	})
}

// Start only the local HTTP server; no account login or upstream call is needed
// to observe the mode that the complete CLI/configuration path selected.
func testServePromptMode(t *testing.T, extraArgs []string, wantMode string) {
	t.Helper()
	t.Setenv("AGP_API_KEY", "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stderr := &serverOutput{listening: make(chan string, 1)}
	done := make(chan error, 1)
	args := append([]string{"serve", "--state-dir", t.TempDir(), "--listen", "127.0.0.1:0"}, extraArgs...)
	go func() {
		done <- run(ctx, args, strings.NewReader(""), io.Discard, stderr)
	}()
	var address string
	select {
	case address = <-stderr.listening:
	case err := <-done:
		t.Fatalf("server stopped early: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("server did not listen")
	}
	response, err := http.Get("http://" + address + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatalf("health status %d", response.StatusCode)
	}
	var health map[string]any
	if err = json.NewDecoder(response.Body).Decode(&health); err != nil || health["status"] != "ok" {
		t.Fatalf("health: %v %v", health, err)
	}
	statusRequest, err := http.NewRequest(http.MethodGet, "http://"+address+"/admin/status", nil)
	if err != nil {
		t.Fatal(err)
	}
	statusRequest.Header.Set("X-Agp-Admin", "1")
	statusResponse, err := http.DefaultClient.Do(statusRequest)
	if err != nil {
		t.Fatal(err)
	}
	defer statusResponse.Body.Close()
	var status map[string]any
	if err := json.NewDecoder(statusResponse.Body).Decode(&status); err != nil || statusResponse.StatusCode != http.StatusOK || status["prompt_mode"] != wantMode {
		t.Fatalf("selected prompt mode: status=%d body=%v error=%v", statusResponse.StatusCode, status, err)
	}
	binding, _ := status["prompt_profile"].(string)
	if (binding != "") != (wantMode == "native-base") {
		t.Fatalf("mode %s has unexpected profile binding %q", wantMode, binding)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not stop")
	}
}

func TestReadLineCancellation(t *testing.T) {
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := readLine(ctx, reader); !errors.Is(err, context.Canceled) {
		t.Fatalf("read cancellation: %v", err)
	}
}
