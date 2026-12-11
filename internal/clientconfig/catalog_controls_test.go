package clientconfig

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"github.com/killerprojecte/antigravity-protocol/internal/wire"
)

type configCredentials struct{}

func (configCredentials) Token(context.Context) (string, error) { return "fixture", nil }
func (configCredentials) ScopedToken(context.Context, []string) (string, error) {
	return "fixture", nil
}
func (configCredentials) InvalidateToken(string) {}
func (configCredentials) Identity() protocol.Identity {
	return protocol.Identity{ProjectID: "fixture-project"}
}
func (configCredentials) UpdateIdentity(context.Context, protocol.Identity) error { return nil }

// Exercise discovery/selection -> generated configuration, using the original
// executable's model fixtures rather than constructing the resolver's raw keys.
// scripts/test-sdks.sh also feeds these configurations to the published SDKs.
func TestCatalogControlsInClientConfiguration(t *testing.T) {
	data, err := os.ReadFile("../wire/testdata/native-hydrogen-thinking-1.5.28.json")
	if err != nil {
		t.Fatal(err)
	}
	var native struct {
		Cases []struct {
			Route   string `json:"route"`
			ID      string `json:"cli_model"`
			Catalog struct {
				Name             string `json:"displayName"`
				Enum             string `json:"model"`
				SupportsThinking bool   `json:"supportsThinking"`
				ThinkingLevel    int    `json:"thinkingLevel"`
				MaxTokens        int    `json:"maxTokens"`
				MaxOutputTokens  int    `json:"maxOutputTokens"`
			} `json:"catalog_model"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &native); err != nil {
		t.Fatal(err)
	}
	var catalog []protocol.Model
	for _, c := range native.Cases {
		if c.Route != "ccpa" {
			continue
		}
		catalog = append(catalog, protocol.Model{
			ID: c.ID, Name: c.Catalog.Name, ModelEnum: c.Catalog.Enum,
			SupportsThinking: c.Catalog.SupportsThinking, ThinkingLevel: c.Catalog.ThinkingLevel,
			MaxInputTokens: c.Catalog.MaxTokens, MaxOutputTokens: c.Catalog.MaxOutputTokens,
			IsGemini: true, Raw: protocol.Object{"model": c.Catalog.Enum},
		})
	}
	client := wire.NewClient(configCredentials{}, wire.Options{SkipDiscovery: true, Models: catalog})
	models, err := client.Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]protocol.Model{}
	for _, m := range models {
		byID[m.ID] = m
	}
	fixed, err := wire.ResolveThinkingVariant(byID["gemini-4-hydrogen"], "gemini-4-hydrogen-xhigh", "")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		model   protocol.Model
		efforts []string
	}{
		{"hydrogen", byID["gemini-4-hydrogen"], []string{"low", "medium", "high", "xhigh"}},
		{"tiered", byID["gemini-4-hydrogen-tiered"], []string{"high", "xhigh"}},
		{"fixed-xhigh", fixed, []string{"xhigh"}},
		// The native CLI rejects --effort for this thinking-capable flat model.
		{"flat-thinking", protocol.Model{ID: "gemini-3-flash", SupportsThinking: true, ThinkingLevel: 3, Raw: protocol.Object{"model": "MODEL_PLACEHOLDER_M18"}}, []string{}},
	}
	var exports []protocol.Object
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			export := protocol.Object{"name": tc.name, "efforts": tc.efforts}
			for _, name := range []string{"pi", "opencode", "opencode-v1"} {
				b, err := Generate(Options{Client: name, Model: tc.model})
				if err != nil {
					t.Fatal(err)
				}
				var cfg protocol.Object
				if err = json.Unmarshal(b, &cfg); err != nil {
					t.Fatal(err)
				}
				export[name] = cfg
				root := "providers"
				if name == "opencode-v1" {
					root = "provider"
				}
				provider := cfg[root].(map[string]any)["antigravity"].(map[string]any)
				var actual []string
				switch name {
				case "pi":
					model := provider["models"].([]any)[0].(map[string]any)
					levels := model["thinkingLevelMap"].(map[string]any)
					for _, key := range []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"} {
						value, present := levels[key]
						if !present {
							t.Fatalf("%s omitted %s; Pi would infer its own default", tc.name, key)
						}
						if value != nil {
							actual = append(actual, value.(string))
						}
					}
				case "opencode":
					model := provider["models"].(map[string]any)[tc.model.ID].(map[string]any)
					reasoning := model["capabilities"].(map[string]any)["reasoning"].(map[string]any)
					if levels, ok := reasoning["effort"].([]any); ok {
						for _, level := range levels {
							actual = append(actual, level.(string))
						}
					}
				case "opencode-v1":
					model := provider["models"].(map[string]any)[tc.model.ID].(map[string]any)
					variants := model["variants"].(map[string]any)
					for _, key := range []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"} {
						variant := variants[key].(map[string]any)
						if variant["disabled"] != true {
							actual = append(actual, variant["reasoningEffort"].(string))
						}
					}
				}
				if !reflect.DeepEqual(append([]string{}, actual...), tc.efforts) {
					t.Fatalf("%s %s controls: got %v want %v", tc.name, name, actual, tc.efforts)
				}
			}
			exports = append(exports, export)
		})
	}
	if path := os.Getenv("AGP_CLIENT_CONFIG_FIXTURE"); path != "" {
		b, err := json.MarshalIndent(exports, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
}
