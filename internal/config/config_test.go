package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGzipDefaultsAndConfigurationPrecedence(t *testing.T) {
	previous, wasSet := os.LookupEnv("AGY_GZIP_REQUEST_MIN_BYTES")
	if err := os.Unsetenv("AGY_GZIP_REQUEST_MIN_BYTES"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if wasSet {
			_ = os.Setenv("AGY_GZIP_REQUEST_MIN_BYTES", previous)
		} else {
			_ = os.Unsetenv("AGY_GZIP_REQUEST_MIN_BYTES")
		}
	})
	for _, tc := range []struct {
		name, body, env string
		setEnv          bool
		want            int64
		wantOverride    bool
	}{
		{name: "native_remote_by_default"},
		{name: "omitted_keeps_remote", body: `{}`},
		{name: "null_keeps_remote", body: `{"gzip_min_bytes":null}`},
		{name: "explicit_json_zero_disables", body: `{"gzip_min_bytes":0}`, want: 0, wantOverride: true},
		{name: "existing_json_one_remains_explicit", body: `{"gzip_min_bytes":1}`, want: 1, wantOverride: true},
		{name: "json_threshold", body: `{"gzip_min_bytes":4096}`, want: 4096, wantOverride: true},
		{name: "env_enables_old_json", body: `{"gzip_min_bytes":0}`, env: " 1 ", setEnv: true, want: 1, wantOverride: true},
		{name: "env_zero_disables", env: "0", setEnv: true, want: 0, wantOverride: true},
		{name: "env_negative_disables", env: "-1", setEnv: true, want: 0, wantOverride: true},
		{name: "invalid_env_keeps_json", body: `{"gzip_min_bytes":4096}`, env: "invalid", setEnv: true, want: 4096, wantOverride: true},
		{name: "invalid_env_keeps_remote", env: "invalid", setEnv: true},
		{name: "empty_env_keeps_remote", env: "  ", setEnv: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.setEnv {
				t.Setenv("AGY_GZIP_REQUEST_MIN_BYTES", tc.env)
			}
			path := ""
			if tc.body != "" {
				path = filepath.Join(t.TempDir(), "config.json")
				if err := os.WriteFile(path, []byte(tc.body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			cfg, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			if (cfg.GzipMinBytes != nil) != tc.wantOverride {
				t.Fatalf("gzip override present = %t, want %t", cfg.GzipMinBytes != nil, tc.wantOverride)
			}
			if tc.wantOverride && *cfg.GzipMinBytes != tc.want {
				t.Fatalf("gzip threshold = %d, want %d", *cfg.GzipMinBytes, tc.want)
			}
			encoded, err := json.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			var saved map[string]json.RawMessage
			if err := json.Unmarshal(encoded, &saved); err != nil {
				t.Fatal(err)
			}
			if _, present := saved["gzip_min_bytes"]; present != tc.wantOverride {
				t.Fatalf("saved gzip override present = %t, want %t", present, tc.wantOverride)
			}
		})
	}
}

func TestPromptBridgeProfile(t *testing.T) {
	if got := Defaults().PromptBridge.Profile; got != "auto" {
		t.Fatalf("default profile = %q, want auto", got)
	}
	path := filepath.Join(t.TempDir(), "profile.json")
	if err := os.WriteFile(path, []byte(`{"prompt_bridge":{"profile":"codex"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	for env, want := range map[string]string{"": "codex", "auto": "auto", " client ": "client", "generic": "generic", "invalid": "invalid"} {
		t.Setenv("AGP_PROMPT_PROFILE", env)
		cfg, err := Load(path)
		if err != nil || cfg.PromptBridge.Profile != want {
			t.Fatalf("env=%q profile=%q err=%v", env, cfg.PromptBridge.Profile, err)
		}
		if err := cfg.Validate(); (err != nil) != (want == "invalid") {
			t.Fatalf("profile=%q validation=%v", want, err)
		}
	}
}

func TestPromptBridgeDefaultsAndConfigurationPrecedence(t *testing.T) {
	if !Defaults().PromptBridge.Enabled {
		t.Fatal("new configurations must default to the native-base prompt mode")
	}
	// Make the no-environment cases independent of the test runner's settings.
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
	for _, tc := range []struct {
		name, body, env string
		setEnv, want    bool
		invalidEnv      bool
	}{
		{name: "default", want: true},
		{name: "json_disables_bridge", body: `{"prompt_bridge":{"enabled":false,"system_guardrails":["keep this rule"]}}`, want: false},
		{name: "omitted_enabled_keeps_default", body: `{"prompt_bridge":{"system_guardrails":["keep this rule"]}}`, want: true},
		{name: "env_disables_default", setEnv: true, env: "false", want: false},
		{name: "env_overrides_json_false", body: `{"prompt_bridge":{"enabled":false,"system_guardrails":["keep this rule"]}}`, setEnv: true, env: " true ", want: true},
		{name: "env_overrides_json_true", body: `{"prompt_bridge":{"enabled":true,"system_guardrails":["keep this rule"]}}`, setEnv: true, env: "false", want: false},
		{name: "invalid_env_is_not_ignored", body: `{"prompt_bridge":{"enabled":true}}`, setEnv: true, env: "not-a-boolean", invalidEnv: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.setEnv {
				t.Setenv("AGP_PROMPT_BRIDGE", tc.env)
			}
			path := ""
			if tc.body != "" {
				path = filepath.Join(t.TempDir(), "config.json")
				if err := os.WriteFile(path, []byte(tc.body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			cfg, err := Load(path)
			if tc.invalidEnv {
				if err == nil || !strings.Contains(err.Error(), "AGP_PROMPT_BRIDGE must be a boolean") {
					t.Fatalf("invalid explicit mode was accepted: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.PromptBridge.Enabled != tc.want {
				t.Fatalf("prompt bridge enabled = %t, want %t", cfg.PromptBridge.Enabled, tc.want)
			}
			if strings.Contains(tc.body, "keep this rule") && (len(cfg.PromptBridge.SystemGuardrails) != 1 || cfg.PromptBridge.SystemGuardrails[0] != "keep this rule") {
				t.Fatal("mode override changed the configured guardrails")
			}
		})
	}
}

func TestEnvironmentAndRemoteBinding(t *testing.T) {
	t.Setenv("AGP_API_KEY", "fixture-api-key-12345")
	t.Setenv("AGP_LISTEN", "0.0.0.0:8787")
	t.Setenv("AGY_GZIP_REQUEST_MIN_BYTES", " -20 ")
	c, e := Load("")
	if e != nil {
		t.Fatal(e)
	}
	if e = c.Validate(); e != nil {
		t.Fatal(e)
	}
	if c.GzipMinBytes == nil || *c.GzipMinBytes != 0 {
		t.Fatal("negative threshold was not disabled")
	}
	c.APIKey = ""
	if e = c.Validate(); e == nil {
		t.Fatal("remote unauthenticated bind accepted")
	}
}
func TestUnknownAndConcatenatedConfig(t *testing.T) {
	for _, body := range []string{`{"lissten":"127.0.0.1:80"}`, `{} {}`} {
		p := filepath.Join(t.TempDir(), "config.json")
		if e := os.WriteFile(p, []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
		if _, e := Load(p); e == nil {
			t.Fatalf("accepted %s", body)
		}
	}
}
func TestEndpointValidation(t *testing.T) {
	for _, endpoint := range []string{"http://example.com", "https://user:pass@example.com", "https://example.com?token=value"} {
		c := Defaults()
		c.CloudCodeURL = endpoint
		if e := c.Validate(); e == nil {
			t.Fatal("unsafe endpoint", endpoint)
		}
	}
	c := Defaults()
	c.CloudCodeURL = "http://127.0.0.1:9876"
	if e := c.Validate(); e != nil {
		t.Fatal(e)
	}
}
