package wire

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"github.com/killerprojecte/antigravity-protocol/internal/responses"
)

// Test the Responses-to-wire path, not only an in-memory ToolConfig value:
// AICode enum conversion used to turn injected VALIDATED into an empty object.
func TestCLI1530AutomaticToolChoicePresence(t *testing.T) {
	var fixture struct {
		Cases []struct {
			Capture           string   `json:"capture"`
			RequestIndex      int      `json:"request_index"`
			Route             string   `json:"route"`
			ToolNames         []string `json:"tool_names"`
			ToolConfigPresent bool     `json:"tool_config_present"`
		} `json:"cases"`
	}
	raw, err := os.ReadFile("testdata/native-tool-choice-1.5.30.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Cases) == 0 {
		t.Fatal("missing original CLI tool-choice observations")
	}
	for _, original := range fixture.Cases {
		for _, choice := range []any{nil, "auto"} {
			t.Run(fmt.Sprintf("%s/%d/%v", original.Capture, original.RequestIndex, choice), func(t *testing.T) {
				if len(original.ToolNames) == 0 {
					t.Fatal("capture must contain function declarations")
				}
				request := responses.Request{Model: "gemini-test", Input: "Fixture user request", ToolChoice: choice}
				for _, name := range original.ToolNames {
					request.Tools = append(request.Tools, protocol.Object{"type": "function", "name": name})
				}
				inner := convertedToolChoiceBody(t, original.Route, testModel(), request)
				if _, present := inner["toolConfig"]; present != original.ToolConfigPresent {
					t.Fatalf("toolConfig presence=%t, original=%t; value=%#v", present, original.ToolConfigPresent, inner["toolConfig"])
				}
				var gotNames []string
				for _, tool := range array(inner["tools"]) {
					for _, declaration := range array(object(tool)["functionDeclarations"]) {
						gotNames = append(gotNames, str(object(declaration)["name"]))
					}
				}
				if !reflect.DeepEqual(gotNames, original.ToolNames) {
					t.Fatalf("tool choice omitted or changed declarations: got %v, want %v", gotNames, original.ToolNames)
				}
			})
		}
	}
}

func TestResponsesExplicitToolChoicesAcrossNativeRoutes(t *testing.T) {
	for _, route := range []string{"ccpa", "aicode"} {
		for _, gemini := range []bool{true, false} {
			for _, test := range []struct {
				name   string
				choice any
				want   protocol.Object
			}{
				{"omitted", nil, nil},
				{"auto", "auto", nil},
				{"required", "required", protocol.Object{"mode": "ANY"}},
				{"none", "none", protocol.Object{"mode": "NONE"}},
				{"named", protocol.Object{"type": "function", "name": "second"}, protocol.Object{"mode": "ANY", "allowedFunctionNames": []any{"second"}}},
			} {
				t.Run(fmt.Sprintf("%s/gemini=%t/%s", route, gemini, test.name), func(t *testing.T) {
					model := testModel()
					model.IsGemini = gemini
					request := responses.Request{
						Model: model.ID, Input: "Fixture user request", ToolChoice: test.choice,
						Tools: []protocol.Object{{"type": "function", "name": "first"}, {"type": "function", "name": "second"}},
					}
					inner := convertedToolChoiceBody(t, route, model, request)
					config, present := inner["toolConfig"]
					if test.want == nil {
						if present {
							t.Fatalf("automatic choice must omit toolConfig, got %#v", config)
						}
						return
					}
					if got := object(object(config)["functionCallingConfig"]); !reflect.DeepEqual(got, test.want) {
						t.Fatalf("explicit choice changed during route conversion: got %#v, want %#v", got, test.want)
					}
				})
			}
		}
	}
}

func convertedToolChoiceBody(t *testing.T, route string, model protocol.Model, request responses.Request) protocol.Object {
	t.Helper()
	converted, err := responses.Convert(request, responses.ConvertOptions{Model: model})
	if err != nil {
		t.Fatal(err)
	}
	client := NewClient(credentials(), Options{Route: route})
	encoded, err := client.buildRequest(converted.Native, "")
	if err != nil {
		t.Fatal(err)
	}
	body := decode(t, encoded)
	if route == "ccpa" {
		return object(body["request"])
	}
	return body
}
