package wire

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"github.com/killerprojecte/antigravity-protocol/internal/responses"
)

// Exercise both Responses schema entry points through strict native encoding.
// AICode's smaller Schema message must not reject or discard tuple constraints.
func TestCLI132JSONSchemasReachBothRoutes(t *testing.T) {
	for _, route := range []string{"ccpa", "aicode"} {
		for _, tc := range []struct{ name, input, want string }{
			{"closed tuple", `{"type":"array","items":[{"type":"string"},{"type":"object","properties":{"n":{"type":"integer"}},"required":["n","n"]}],"additionalItems":false}`, `{"type":"array","prefixItems":[{"type":"string"},{"type":"object","properties":{"n":{"type":"integer"}},"required":["n"]}],"items":false}`},
			{"open tuple", `{"type":"array","items":[{"type":"string"}]}`, `{"type":"array","prefixItems":[{"type":"string"}]}`},
			{"true", `true`, `true`},
			{"false", `false`, `false`},
		} {
			t.Run(route+"/"+tc.name, func(t *testing.T) {
				var schema, want any
				if err := json.Unmarshal([]byte(tc.input), &schema); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal([]byte(tc.want), &want); err != nil {
					t.Fatal(err)
				}
				converted, err := responses.Convert(responses.Request{
					Model: testModel().ID, Input: "fixture",
					Tools: []protocol.Object{{"type": "function", "name": "fixture", "parameters": schema}},
					Text:  protocol.Object{"format": protocol.Object{"type": "json_schema", "name": "fixture", "schema": schema}},
				}, responses.ConvertOptions{Model: testModel()})
				if err != nil {
					t.Fatal(err)
				}
				client := NewClient(credentials(), Options{Route: route})
				defer client.Close()
				raw, err := client.buildRequest(converted.Native, "")
				if err != nil {
					t.Fatal(err)
				}
				request := decode(t, raw)
				if route == "ccpa" {
					request = object(request["request"])
				}
				declaration := object(array(object(array(request["tools"])[0])["functionDeclarations"])[0])
				generation := object(request["generationConfig"])
				if !reflect.DeepEqual(declaration["parametersJsonSchema"], want) || !reflect.DeepEqual(generation["responseJsonSchema"], want) {
					t.Fatalf("schema constraints lost on the wire: function=%#v response=%#v want=%#v", declaration, generation, want)
				}
				if _, exists := declaration["parameters"]; exists {
					t.Fatal("tuple/boolean schema must use the lossless JSON Schema field")
				}
			})
		}
	}
}
