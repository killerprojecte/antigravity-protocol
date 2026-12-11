package wire

import (
	"strings"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

func hydrogenVariant(id, enum string, level int) protocol.Model {
	return protocol.Model{
		ID:                    id,
		Name:                  "Gemini 4 Hydrogen (" + id[strings.LastIndex(id, "-")+1:] + ")",
		ModelEnum:             enum,
		SupportsThinking:      true,
		ThinkingLevel:         level,
		MaxInputTokens:        1048576,
		MaxOutputTokens:       262144,
		IsGemini:              true,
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
	got := collapseHydrogenVariants(models)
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
		"low": "gemini-4-hydrogen-low",
		"medium": "gemini-4-hydrogen-medium",
		"high": "gemini-4-hydrogen-high",
		"xhigh": "gemini-4-hydrogen-xhigh",
		"extra_high": "gemini-4-hydrogen-xhigh",
		"max": "gemini-4-hydrogen-xhigh",
		"minimal": "gemini-4-hydrogen-low",
		"none": "gemini-4-hydrogen-low",
	} {
		selected := ResolveThinkingVariant(base, effort)
		if selected.ID != want {
			t.Errorf("effort %q selected %q, want %q", effort, selected.ID, want)
		}
		if selected.ID == "gemini-4-hydrogen-xhigh" && selected.ThinkingLevel != 7 {
			t.Errorf("XHigh sentinel was not normalized to wire enum 7: %d", selected.ThinkingLevel)
		}
	}
}

func TestHydrogenVariantBuildsNativeModelAndEnum(t *testing.T) {
	models := collapseHydrogenVariants([]protocol.Model{
		hydrogenVariant("gemini-4-hydrogen-low", "MODEL_PLACEHOLDER_M527", 1),
		hydrogenVariant("gemini-4-hydrogen-medium", "MODEL_PLACEHOLDER_M526", 2),
		hydrogenVariant("gemini-4-hydrogen-high", "MODEL_PLACEHOLDER_M525", 3),
		hydrogenVariant("gemini-4-hydrogen-xhigh", "MODEL_PLACEHOLDER_M528", 100),
	})
	base := models[0]
	selected := ResolveThinkingVariant(base, "xhigh")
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
	if object(object(inner["generationConfig"])["thinkingConfig"])["thinkingLevel"] != float64(7) {
		t.Fatalf("wrong XHigh wire level: %#v", inner["generationConfig"])
	}
}
