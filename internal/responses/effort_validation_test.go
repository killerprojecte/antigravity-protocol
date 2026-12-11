package responses

import (
	"reflect"
	"testing"
)

func TestEffortCannotSilentlyIgnoreAnInvalidType(t *testing.T) {
	for _, value := range []any{1, true, []any{"high"}, Object{"value": "high"}} {
		r := testRequest()
		r.Reasoning = Object{"effort": value}
		if _, err := Convert(r, ConvertOptions{Model: testModel()}); err == nil {
			t.Fatalf("invalid effort type accepted: %#v", value)
		}
	}
}

func TestCatalogVariantRetainsDefaultsForNoneAndNonThinkingModels(t *testing.T) {
	for _, supports := range []bool{false, true} {
		m := testModel()
		m.ID = "fixture-none"
		m.SupportsThinking = supports
		m.MinimumThinkingBudget = 64
		m.ThinkingBudget = 128
		m.Raw = Object{"model": "MODEL_PLACEHOLDER_M1", "_agpThinkingEffort": "none"}
		base := testRequest()
		base.Model = m.ID
		without, err := Convert(base, ConvertOptions{Model: m})
		if err != nil {
			t.Fatal(err)
		}
		base.Reasoning = Object{"effort": "none"}
		with, err := Convert(base, ConvertOptions{Model: m})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(without.Native.GenerationConfig, with.Native.GenerationConfig) {
			t.Fatalf("explicit matching effort changed native defaults: %#v %#v", without.Native.GenerationConfig, with.Native.GenerationConfig)
		}
		thinking, _ := asObject(with.Native.GenerationConfig["thinkingConfig"])
		if thinking["includeThoughts"] != supports {
			t.Fatalf("catalog capability changed: %#v", thinking)
		}
		base.Reasoning["effort"] = "high"
		if _, err := Convert(base, ConvertOptions{Model: m}); err == nil {
			t.Fatal("mismatching native variant effort accepted")
		}
	}
}

func TestNativeFlatModelDoesNotUseCustomScalarEffort(t *testing.T) {
	m := testModel()
	m.Raw = Object{"model": "MODEL_PLACEHOLDER_M18"}
	r := testRequest()
	r.Reasoning = Object{"effort": "high"}
	if _, err := Convert(r, ConvertOptions{Model: m}); err == nil {
		t.Fatal("native flat model accepted generic custom effort")
	}
}
