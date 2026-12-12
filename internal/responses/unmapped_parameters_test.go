package responses

import (
	"encoding/json"
	"testing"
)

func TestUnmappedTopLevelParametersAreDiscarded(t *testing.T) {
	baseline, err := Convert(testRequest(), ConvertOptions{Model: testModel()})
	if err != nil {
		t.Fatal(err)
	}
	// These values deliberately cover types that previously failed typed
	// decoding even though the corresponding option was never implemented.
	values := []struct {
		name string
		json string
	}{
		{"null", `null`},
		{"bool", `false`},
		{"number", `0.5`},
		{"large_number", `1e1000`},
		{"string", `"future-value"`},
		{"array", `[1,"future-value",null]`},
		{"object", `{"caller":"future-client","nested":[true,123]}`},
	}
	for _, field := range []string{
		"client_metadata", "future_sdk_option", "frequency_penalty",
		"conversation", "parallel_tool_calls", "truncation", "service_tier",
		"prompt_cache_retention", "include", "stream_options",
	} {
		for _, value := range values {
			t.Run(field+"/"+value.name, func(t *testing.T) {
				request := jsonRequest(t, `{"model":"gemini-native","input":"hello","`+field+`":`+value.json+`}`)
				converted, err := Convert(request, ConvertOptions{Model: testModel()})
				if err != nil {
					t.Fatal(err)
				}
				if !schemasEqual(converted.Native, baseline.Native) {
					t.Fatalf("ignored parameter changed native inference: %#v", converted.Native)
				}
				encoded, err := json.Marshal(request)
				if err != nil {
					t.Fatal(err)
				}
				var retained map[string]json.RawMessage
				if err := json.Unmarshal(encoded, &retained); err != nil {
					t.Fatal(err)
				}
				if _, exists := retained[field]; exists {
					t.Fatal("unmapped top-level parameter was retained")
				}
			})
		}
	}
}

func TestUnmappedNestedOptionsPreserveNativeRequestAndResponse(t *testing.T) {
	const baselineJSON = `{
		"model":"gemini-native","input":"hello","instructions":"keep harness rules",
		"reasoning":{"effort":"high"},
		"tools":[{"type":"function","name":"read_file","description":"Read a file",
			"parameters":{"type":"object","properties":{"path":{"type":"string"}},"required":["path"],"unevaluatedProperties":false}}],
		"tool_choice":{"type":"function","name":"read_file"},
		"text":{"format":{"type":"json_schema","name":"result","description":"Typed result",
			"schema":{"type":"object","properties":{"future_option":{"type":"integer","exclusiveMinimum":0}},"unevaluatedProperties":false}}},
		"temperature":0.25,"top_p":0.9,"max_output_tokens":128,
		"metadata":{"trace":"keep-local-metadata"},"prompt_cache_key":"session-key",
		"user":"caller","safety_identifier":"safety-id"
	}`
	base := jsonRequest(t, baselineJSON)
	extra := jsonRequest(t, baselineJSON)
	extra.Reasoning["summary"] = Object{"unmapped": true}
	extra.Reasoning["future_option"] = []any{1, "reasoning-extension"}
	extra.Text["verbosity"] = Object{"unmapped": true}
	extra.Text["future_option"] = "text-extension"
	format, _ := asObject(extra.Text["format"])
	format["strict"] = true
	format["future_option"] = "format-extension"
	extra.Tools[0]["strict"] = Object{"unmapped": true}
	extra.Tools[0]["future_option"] = "tool-extension"
	choice, _ := asObject(extra.ToolChoice)
	choice["future_option"] = "choice-extension"
	before, err := json.Marshal(extra)
	if err != nil {
		t.Fatal(err)
	}
	want, err := Convert(base, ConvertOptions{Model: testModel()})
	if err != nil {
		t.Fatal(err)
	}
	got, err := Convert(extra, ConvertOptions{Model: testModel()})
	if err != nil {
		t.Fatal(err)
	}
	if !schemasEqual(got.Native, want.Native) {
		t.Fatalf("unmapped options changed native request: got %#v want %#v", got.Native, want.Native)
	}
	// Unknown schema constraints have a real lossless mapping. Do not mistake
	// them (or a schema property named future_option) for option annotations.
	decls, _ := objects(got.Native.Tools[0]["functionDeclarations"])
	if !schemasEqual(decls[0]["parametersJsonSchema"], base.Tools[0]["parameters"]) {
		t.Fatal("tool JSON Schema constraints were lost")
	}
	baseFormat, _ := asObject(base.Text["format"])
	if !schemasEqual(got.Native.GenerationConfig["responseJsonSchema"], baseFormat["schema"]) {
		t.Fatal("output JSON Schema constraints were lost")
	}
	options := StreamOptions{ID: "resp_unmapped_options", CreatedAt: 123}
	wantResponse, err := NewStream(base, options).Finish(nil)
	if err != nil {
		t.Fatal(err)
	}
	gotResponse, err := NewStream(extra, options).Finish(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !schemasEqual(gotResponse, wantResponse) {
		t.Fatalf("discarded options were echoed as effective: got %#v want %#v", gotResponse, wantResponse)
	}
	if gotResponse["prompt_cache_key"] != "session-key" || gotResponse["user"] != "caller" || gotResponse["safety_identifier"] != "safety-id" {
		t.Fatal("implemented gateway metadata was discarded")
	}
	after, err := json.Marshal(extra)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("conversion or response filtering mutated caller-owned options")
	}
}

func TestIgnoredNestedOptionsUseResponseDefaults(t *testing.T) {
	options := StreamOptions{ID: "resp_unmapped_defaults", CreatedAt: 123}
	want, err := NewStream(testRequest(), options).Finish(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`{"model":"gemini-native","input":"hello","reasoning":{"summary":"detailed","future_option":true}}`,
		`{"model":"gemini-native","input":"hello","text":{"verbosity":"low","future_option":true}}`,
		`{"model":"gemini-native","input":"hello","text":{"format":{"future_option":true}}}`,
		`{"model":"gemini-native","input":"hello","text":{"format":{}}}`,
		`{"model":"gemini-native","input":"hello","text":{"format":null}}`,
	} {
		t.Run(body, func(t *testing.T) {
			request := jsonRequest(t, body)
			if _, err := Convert(request, ConvertOptions{Model: testModel()}); err != nil {
				t.Fatal(err)
			}
			got, err := NewStream(request, options).Finish(nil)
			if err != nil {
				t.Fatal(err)
			}
			if !schemasEqual(got, want) {
				t.Fatalf("ignored options changed response defaults: %#v", got)
			}
		})
	}
}
