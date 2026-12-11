package clientconfig

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

func testModel() protocol.Model {
	return protocol.Model{ID: "gemini-test", Name: "Test Model", SupportsThinking: true, MaxInputTokens: 200000, MaxOutputTokens: 32000, Raw: protocol.Object{"supportsImages": true}}
}

func TestClientConfigurationsUseResponsesAndEnvironmentKeys(t *testing.T) {
	for _, client := range []string{"pi", "opencode", "opencode-v1"} {
		t.Run(client, func(t *testing.T) {
			b, err := Generate(Options{Client: client, BaseURL: "http://localhost:8787/", Model: testModel()})
			if err != nil {
				t.Fatal(err)
			}
			var cfg map[string]any
			if err = json.Unmarshal(b, &cfg); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(b), "openai-compatible") || strings.Contains(string(b), "chat/completions") {
				t.Fatal("configuration selected a Chat Completions transport")
			}
			rootKey := "providers"
			if client == "opencode-v1" {
				rootKey = "provider"
			}
			provider := cfg[rootKey].(map[string]any)["antigravity"].(map[string]any)
			switch client {
			case "pi":
				if provider["api"] != "openai-responses" || provider["baseUrl"] != "http://localhost:8787/v1" || provider["apiKey"] != "$AGP_API_KEY" || provider["authHeader"] != true {
					t.Fatal("Pi connection contract differs")
				}
				m := provider["models"].([]any)[0].(map[string]any)
				if m["contextWindow"] != float64(200000) || m["maxTokens"] != float64(32000) || m["reasoning"] != true {
					t.Fatal("Pi lost catalog capabilities")
				}
				levels := m["thinkingLevelMap"].(map[string]any)
				if off, present := levels["off"]; !present || off != nil {
					t.Fatal("Pi off level must be explicitly disabled for native thinking models")
				}
				compat := provider["compat"].(map[string]any)
				for _, key := range []string{"supportsAdditionalTools", "supportsToolSearch", "supportsExplicitPromptCacheMode"} {
					if value, present := compat[key]; !present || value != false {
						t.Fatalf("Pi %s must be explicitly disabled", key)
					}
				}
			case "opencode":
				if provider["package"] != "@opencode/ai/providers/openai" {
					t.Fatal("OpenCode must use its native Responses package")
				}
				settings := provider["settings"].(map[string]any)
				if settings["baseURL"] != "http://localhost:8787/v1" || settings["apiKey"] != "{env:AGP_API_KEY}" {
					t.Fatal("OpenCode connection contract differs")
				}
				m := provider["models"].(map[string]any)["gemini-test"].(map[string]any)
				if m["modelID"] != "gemini-test" || m["capabilities"].(map[string]any)["tools"] != true {
					t.Fatal("OpenCode lost model mapping")
				}
			case "opencode-v1":
				if provider["npm"] != "@ai-sdk/openai" {
					t.Fatal("legacy OpenCode provider package differs")
				}
				settings := provider["options"].(map[string]any)
				if settings["apiKey"] != "{env:AGP_API_KEY}" {
					t.Fatal("legacy OpenCode did not reference env key")
				}
			}
		})
	}
}

func TestConfigurationValidationAndConservativeCapabilities(t *testing.T) {
	for _, base := range []string{"ftp://example.test", "http://user:password@example.test", "http://example.test?token=secret", "http://example.test/v1/responses"} {
		if _, err := Generate(Options{Client: "pi", BaseURL: base, Model: testModel()}); err == nil {
			t.Errorf("invalid base accepted: %s", base)
		}
	}
	if _, err := Generate(Options{Client: "unknown", Model: testModel()}); err == nil {
		t.Fatal("unknown client accepted")
	}
	if _, err := Generate(Options{Client: "pi", Model: testModel(), APIKeyEnv: "secret-key-value"}); err == nil {
		t.Fatal("environment name accepted an API-key-like value")
	}
	if _, err := Generate(Options{Client: "pi"}); err == nil {
		t.Fatal("missing model accepted")
	}
	b, err := Generate(Options{Client: "pi", Model: protocol.Model{ID: "text-model"}})
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	_ = json.Unmarshal(b, &cfg)
	m := cfg["providers"].(map[string]any)["antigravity"].(map[string]any)["models"].([]any)[0].(map[string]any)
	if m["reasoning"] != false || len(m["input"].([]any)) != 1 || m["contextWindow"] != float64(128000) || m["maxTokens"] != float64(16384) {
		t.Fatal("unknown model capabilities were invented")
	}
}
