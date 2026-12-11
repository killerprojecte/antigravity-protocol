package wire

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"github.com/killerprojecte/antigravity-protocol/internal/responses"
)

func hydrogenVariant(id, enum string, level int) protocol.Model {
	return protocol.Model{
		ID:               id,
		Name:             "Gemini 4 Hydrogen (" + id[strings.LastIndex(id, "-")+1:] + ")",
		ModelEnum:        enum,
		SupportsThinking: true,
		ThinkingLevel:    level,
		MaxInputTokens:   1048576,
		MaxOutputTokens:  262144,
		IsGemini:         true,
		Raw: protocol.Object{
			"model":         enum,
			"modelProvider": "MODEL_PROVIDER_GOOGLE",
			"apiProvider":   "API_PROVIDER_GOOGLE_GEMINI",
		},
	}
}

func TestCollapseHydrogenThinkingVariants(t *testing.T) {
	models := []protocol.Model{
		hydrogenVariant("gemini-4-hydrogen-low", "MODEL_PLACEHOLDER_M527", 1),
		hydrogenVariant("gemini-4-hydrogen-medium", "MODEL_PLACEHOLDER_M526", 2),
		hydrogenVariant("gemini-4-hydrogen-high", "MODEL_PLACEHOLDER_M525", 3),
		hydrogenVariant("gemini-4-hydrogen-xhigh", "MODEL_PLACEHOLDER_M528", 100),
		hydrogenVariant("gemini-4-hydrogen-tiered-high", "MODEL_PLACEHOLDER_M530", 3),
		hydrogenVariant("gemini-4-hydrogen-tiered-xhigh", "MODEL_PLACEHOLDER_M531", 100),
		{ID: "gemini-4-hydrogen-sonar", IsGemini: true},
	}
	got := collapseHydrogenVariants(models, "")
	byID := map[string]protocol.Model{}
	for _, model := range got {
		byID[model.ID] = model
	}
	for _, id := range []string{"gemini-4-hydrogen", "gemini-4-hydrogen-tiered", "gemini-4-hydrogen-sonar"} {
		if _, ok := byID[id]; !ok {
			t.Fatalf("missing canonical model %q", id)
		}
	}
	for _, id := range []string{
		"gemini-4-hydrogen-low", "gemini-4-hydrogen-medium",
		"gemini-4-hydrogen-high", "gemini-4-hydrogen-xhigh",
		"gemini-4-hydrogen-tiered-high", "gemini-4-hydrogen-tiered-xhigh",
	} {
		if _, ok := byID[id]; ok {
			t.Fatalf("variant %q leaked into public catalog", id)
		}
	}
	base := byID["gemini-4-hydrogen"]
	if base.Name != "Gemini 4 Hydrogen" || base.ThinkingLevel != 3 || base.MaxInputTokens != 1048576 || base.MaxOutputTokens != 262144 {
		t.Fatalf("wrong canonical model metadata: %#v", base)
	}
	for effort, want := range map[string]string{
		"low":    "gemini-4-hydrogen-low",
		"medium": "gemini-4-hydrogen-medium",
		"high":   "gemini-4-hydrogen-high",
		"xhigh":  "gemini-4-hydrogen-xhigh",
	} {
		selected, err := ResolveThinkingVariant(base, base.ID, effort)
		if err != nil {
			t.Fatal(err)
		}
		if selected.ID != want {
			t.Errorf("effort %q selected %q, want %q", effort, selected.ID, want)
		}
		if selected.ID == "gemini-4-hydrogen-xhigh" && selected.ThinkingLevel != 100 {
			t.Errorf("native XHigh catalog level was changed: %d", selected.ThinkingLevel)
		}
	}
}

func TestHydrogenVariantBuildsNativeModelAndEnum(t *testing.T) {
	models := collapseHydrogenVariants([]protocol.Model{
		hydrogenVariant("gemini-4-hydrogen-low", "MODEL_PLACEHOLDER_M527", 1),
		hydrogenVariant("gemini-4-hydrogen-medium", "MODEL_PLACEHOLDER_M526", 2),
		hydrogenVariant("gemini-4-hydrogen-high", "MODEL_PLACEHOLDER_M525", 3),
		hydrogenVariant("gemini-4-hydrogen-xhigh", "MODEL_PLACEHOLDER_M528", 100),
	}, "")
	base := models[0]
	selected, err := ResolveThinkingVariant(base, base.ID, "xhigh")
	if err != nil {
		t.Fatal(err)
	}
	req := testRequest()
	req.Model = selected
	req.GenerationConfig = nil
	raw, err := staticClient("http://example.invalid", nil).buildRequest(req, "")
	if err != nil {
		t.Fatal(err)
	}
	outer := decode(t, raw)
	inner := object(outer["request"])
	if outer["model"] != "gemini-4-hydrogen-xhigh" {
		t.Fatalf("upstream model = %v", outer["model"])
	}
	if object(inner["labels"])["model_enum"] != "MODEL_PLACEHOLDER_M528" {
		t.Fatalf("wrong model enum: %#v", inner["labels"])
	}
	if object(object(inner["generationConfig"])["thinkingConfig"])["thinkingLevel"] != float64(100) {
		t.Fatalf("wrong XHigh wire level: %#v", inner["generationConfig"])
	}
}

// The expected protocol fields are extracted from the unmodified 1.5.28
// executable, not inferred from the resolver or another gateway's mapping.
func TestHydrogenThinkingMatchesOriginalCLI(t *testing.T) {
	var fixture struct {
		Cases []struct {
			Name                   string            `json:"name"`
			Route                  string            `json:"route"`
			CLIModel               string            `json:"cli_model"`
			CatalogModel           protocol.Object   `json:"catalog_model"`
			Model                  any               `json:"model"`
			ModelEnum              string            `json:"model_enum"`
			GenerationConfig       protocol.Object   `json:"generationConfig"`
			FunctionParameterTypes []protocol.Object `json:"function_parameter_types"`
		} `json:"cases"`
	}
	data, err := os.ReadFile("testdata/native-hydrogen-thinking-1.5.28.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	var catalog []protocol.Model
	for _, tc := range fixture.Cases {
		if tc.Route != "ccpa" {
			continue
		}
		m := tc.CatalogModel
		catalog = append(catalog, protocol.Model{
			ID: tc.CLIModel, Name: str(m["displayName"]), ModelEnum: str(m["model"]),
			SupportsThinking: truth(m["supportsThinking"]), ThinkingLevel: int(number(m["thinkingLevel"])),
			MaxInputTokens: int(number(m["maxTokens"])), MaxOutputTokens: int(number(m["maxOutputTokens"])),
			IsGemini: true, Raw: m,
		})
	}
	client := staticClient("http://example.invalid", nil)
	client.opts.Models = catalog
	models, err := client.Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 {
		t.Fatalf("static catalog must aggregate both Hydrogen families: %#v", models)
	}
	for _, tc := range fixture.Cases {
		for _, mode := range []string{"native_defaults", "responses_effort"} {
			t.Run(tc.Name+"/"+mode, func(t *testing.T) {
				i := strings.LastIndex(tc.CLIModel, "-")
				publicID, effort := tc.CLIModel[:i], tc.CLIModel[i+1:]
				var selected protocol.Model
				for _, model := range models {
					if model.ID == publicID {
						selected, err = ResolveThinkingVariant(model, publicID, effort)
						if err != nil {
							t.Fatal(err)
						}
					}
				}
				if selected.ID != tc.CLIModel {
					t.Fatalf("wrong native variant: got %q want %q", selected.ID, tc.CLIModel)
				}
				converted, err := responses.Convert(responses.Request{
					Model: publicID, Input: "read fixture.txt", Reasoning: protocol.Object{"effort": effort},
					Tools: []protocol.Object{{"type": "function", "name": "read_file", "parameters": protocol.Object{
						"type": "object", "properties": protocol.Object{"path": protocol.Object{"type": "string"}},
					}}},
				}, responses.ConvertOptions{Model: selected})
				if err != nil {
					t.Fatal(err)
				}
				if mode == "native_defaults" {
					converted.Native.GenerationConfig = nil
				}
				client.opts.Route = tc.Route
				raw, err := client.buildRequest(converted.Native, "")
				if err != nil {
					t.Fatal(err)
				}
				outer := decode(t, raw)
				inner := outer
				if tc.Route == "ccpa" {
					inner = object(outer["request"])
				}
				if outer["model"] != tc.Model || object(inner["labels"])["model_enum"] != tc.ModelEnum {
					t.Fatalf("original model routing differs: model=%v labels=%v", outer["model"], inner["labels"])
				}
				if !reflect.DeepEqual(inner["generationConfig"], tc.GenerationConfig) {
					t.Fatalf("original thinking/output configuration differs: got %v want %v", inner["generationConfig"], tc.GenerationConfig)
				}
				decl := object(array(object(array(inner["tools"])[0])["functionDeclarations"])[0])
				if got, want := object(decl["parameters"])["type"], tc.FunctionParameterTypes[0]["parameters_type"]; got != want {
					t.Fatalf("whole-message enum encoding differs: got %v want %v", got, want)
				}
			})
		}
	}
}

func TestHydrogenExplicitCanonicalEntryWins(t *testing.T) {
	explicit := protocol.Model{ID: "gemini-4-hydrogen", Name: "Explicit model", MaxOutputTokens: 4096,
		Raw: protocol.Object{"chatModelName": "configured-upstream"}}
	models := collapseHydrogenVariants([]protocol.Model{
		hydrogenVariant("gemini-4-hydrogen-high", "MODEL_PLACEHOLDER_M525", 3), explicit,
	}, "")
	count := 0
	for _, model := range models {
		if model.ID == explicit.ID {
			count++
			if !reflect.DeepEqual(model, explicit) {
				t.Fatalf("explicit canonical metadata replaced: %#v", model)
			}
		}
	}
	if count != 1 {
		t.Fatalf("canonical model appears %d times", count)
	}
}
