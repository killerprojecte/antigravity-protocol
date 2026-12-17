package responses

import (
	"encoding/json"
	"testing"
)

func TestSchemaNormalizationPreservesDataAndReferences(t *testing.T) {
	for _, tc := range []struct{ name, input, want string }{
		{"nested tuple and data", `{"type":"object","properties":{"pair":{"type":"array","items":[{"type":"string"},{"type":"object","required":["x","x"]}],"additionalItems":false}},"required":["pair","pair"],"default":{"items":[1,2],"additionalItems":false,"required":["x","x"]}}`, `{"type":"object","properties":{"pair":{"type":"array","prefixItems":[{"type":"string"},{"type":"object","required":["x"]}],"items":false}},"required":["pair"],"default":{"items":[1,2],"additionalItems":false,"required":["x","x"]}}`},
		{"additional schema", `{"items":[true,false],"additionalItems":{"type":"object","required":["b","a","b"]}}`, `{"prefixItems":[true,false],"items":{"type":"object","required":["b","a"]}}`},
		{"open tuple", `{"items":[{"type":"string"}]}`, `{"prefixItems":[{"type":"string"}]}`},
		{"existing modern tuple", `{"prefixItems":[{"type":"string"}],"items":false}`, `{"prefixItems":[{"type":"string"}],"items":false}`},
		{"declared dialect", `{"$schema":"http://json-schema.org/draft-07/schema#","items":[{"type":"string"}],"additionalItems":false}`, ""},
		{"pointer into tuple", `{"items":[{"type":"string"}],"additionalItems":false,"allOf":[{"$ref":"#/items/0"}]}`, ""},
		{"mixed tuple forms", `{"items":[{"type":"string"}],"prefixItems":[{"type":"number"}],"additionalItems":false}`, ""},
		{"invalid required entry retained", `{"required":["a",7,"a","b",false,"b"]}`, `{"required":["a",7,"b",false]}`},
		{"true schema", `true`, `true`},
		{"false schema", `false`, `false`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var source, want any
			if err := json.Unmarshal([]byte(tc.input), &source); err != nil {
				t.Fatal(err)
			}
			before, _ := json.Marshal(source)
			if tc.want == "" {
				tc.want = tc.input
			}
			if err := json.Unmarshal([]byte(tc.want), &want); err != nil {
				t.Fatal(err)
			}
			got := normalizeJSONSchema(source)
			if !schemasEqual(got, want) {
				t.Fatalf("schema constraints or data changed: got %#v, want %#v", got, want)
			}
			after, _ := json.Marshal(source)
			if string(after) != string(before) {
				t.Fatal("normalization mutated the caller's schema")
			}
		})
	}
}
