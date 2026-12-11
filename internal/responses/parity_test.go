package responses

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

// Original executable evidence: mock_run.py's tool response has a signed
// thought text followed by a separately signed function call. The next native
// request in BOTH fixtures/mock-tools.json and fixtures/aicode-tools.json has
// exactly the expected content below. This test covers response-to-history
// conversion, which request-builder-only golden tests cannot establish.
func TestOriginalSignedThoughtToolReplay(t *testing.T) {
	s := NewStream(testRequest(), StreamOptions{Codec: testCodec{}})
	push(t, s,
		Object{"text": "FIXTURE_THOUGHT", "thought": true, "thoughtSignature": "Zml4dHVyZS1zaWduYXR1cmU="},
		Object{"functionCall": Object{"id": "fixture-call-1", "name": "read_file", "args": Object{"Path": "/work/fixture.txt"}}, "thoughtSignature": "Zml4dHVyZS1jYWxsLXNpZw=="},
	)
	response, err := s.Finish(nil)
	if err != nil {
		t.Fatal(err)
	}
	expected := Object{"role": "model", "parts": []Object{
		{"text": "FIXTURE_THOUGHT", "thought": true},
		{"functionCall": Object{"id": "fixture-call-1", "name": "read_file", "args": Object{"Path": "/work/fixture.txt"}}, "thoughtSignature": "Zml4dHVyZS1jYWxsLXNpZw=="},
	}}
	if !schemasEqual(s.NativeOutput(), []Object{expected}) {
		t.Fatalf("native thought/call signatures differ from original executable: %#v", s.NativeOutput())
	}
	data, err := os.ReadFile("../wire/testdata/original-wire-goldens.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []struct {
		Case  string `json:"case"`
		Route string `json:"route"`
		Body  Object `json:"body"`
	}
	if err := json.Unmarshal(data, &fixtures); err != nil {
		t.Fatal(err)
	}
	compared := 0
	for _, fixture := range fixtures {
		if fixture.Case != "mock-tools" && fixture.Case != "aicode-tools" {
			continue
		}
		t.Run(fixture.Route, func(t *testing.T) {
			body := fixture.Body
			if fixture.Route == "ccpa" {
				body, _ = asObject(body["request"])
			}
			contents, _ := objects(body["contents"])
			if len(contents) < 2 || !schemasEqual(contents[1], s.NativeOutput()[0]) {
				t.Fatalf("adapter history differs from original %s capture: %#v", fixture.Case, contents)
			}
		})
		compared++
	}
	if compared != 2 {
		t.Fatal("missing original CCPA/AICode tool history fixtures")
	}
	items, _ := objects(response["output"])
	input := []Object{{"role": "user", "content": "Read fixture.txt"}}
	input = append(input, items...)
	input = append(input, Object{"type": "function_call_output", "call_id": "fixture-call-1", "output": "fixture file contents"})
	req := testRequest()
	req.Input = input
	converted, err := Convert(req, ConvertOptions{Model: testModel(), Codec: testCodec{}})
	if err != nil {
		t.Fatal(err)
	}
	if len(converted.Native.Contents) != 3 || !schemasEqual(converted.Native.Contents[1], expected) {
		t.Fatalf("Responses replay changed native content: %#v", converted.Native.Contents)
	}
	if !reflect.DeepEqual(s.Calls()["fixture-call-1"]["thoughtSignature"], "Zml4dHVyZS1jYWxsLXNpZw==") {
		t.Fatal("message signature replaced the original call-specific signature")
	}
}

func TestThoughtSignatureMessageAttachmentPriority(t *testing.T) {
	t.Run("visible text precedes signed call", func(t *testing.T) {
		s := NewStream(testRequest(), StreamOptions{Codec: testCodec{}})
		push(t, s,
			Object{"text": "thought", "thought": true, "thoughtSignature": "AQID"},
			Object{"text": "visible"},
			Object{"functionCall": Object{"id": "call", "name": "f", "args": Object{}}, "thoughtSignature": "BAUG"},
		)
		if _, err := s.Finish(nil); err != nil {
			t.Fatal(err)
		}
		parts, _ := objects(s.NativeOutput()[0]["parts"])
		if parts[0]["thoughtSignature"] != nil || parts[1]["thoughtSignature"] != "AQID" || parts[2]["thoughtSignature"] != "BAUG" {
			t.Fatalf("message attachment priority changed: %#v", parts)
		}
	})
	t.Run("thought-only fallback", func(t *testing.T) {
		s := NewStream(testRequest(), StreamOptions{Codec: testCodec{}})
		push(t, s, Object{"text": "thought", "thought": true, "thoughtSignature": "AQID"})
		if _, err := s.Finish(nil); err != nil {
			t.Fatal(err)
		}
		parts, _ := objects(s.NativeOutput()[0]["parts"])
		if len(parts) != 1 || parts[0]["thoughtSignature"] != "AQID" {
			t.Fatalf("message-only signature lost: %#v", parts)
		}
	})
}

// These are observations of the original Linux executable, not expected values
// derived from this adapter. The cases cover both transports, signature bytes
// split across SSE blocks, text/call interleaving, and signed-call precedence.
func TestOriginalSignatureReplayMatrix(t *testing.T) {
	data, err := os.ReadFile("testdata/original-signature-replay.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []struct {
		Case     string     `json:"case"`
		Route    string     `json:"route"`
		Chunks   [][]Object `json:"input_chunks"`
		Expected Object     `json:"expected_native_content"`
	}
	if err := json.Unmarshal(data, &fixtures); err != nil {
		t.Fatal(err)
	}
	if len(fixtures) != 16 {
		t.Fatal("incomplete original signature matrix")
	}
	for _, fixture := range fixtures {
		t.Run(fixture.Case, func(t *testing.T) {
			if fixture.Route != "ccpa" && fixture.Route != "aicode" {
				t.Fatal("unknown original route", fixture.Route)
			}
			s := NewStream(testRequest(), StreamOptions{Codec: testCodec{}})
			for _, parts := range fixture.Chunks {
				push(t, s, parts...)
			}
			response, err := s.Finish(nil)
			if err != nil {
				t.Fatal(err)
			}
			if !schemasEqual(s.NativeOutput(), []Object{fixture.Expected}) {
				t.Fatalf("history differs from original %s capture: got %#v want %#v", fixture.Route, s.NativeOutput(), fixture.Expected)
			}
			items, _ := objects(response["output"])
			input := []Object{{"role": "user", "content": "Read fixture.txt"}}
			input = append(input, items...)
			input = append(input, Object{"type": "function_call_output", "call_id": "fixture-call-1", "output": "fixture file contents"})
			req := testRequest()
			req.Input = input
			converted, err := Convert(req, ConvertOptions{Model: testModel(), Codec: testCodec{}})
			if err != nil {
				t.Fatal(err)
			}
			if len(converted.Native.Contents) != 3 || !schemasEqual(converted.Native.Contents[1], fixture.Expected) {
				t.Fatalf("Responses capsule roundtrip differs from original capture: %#v", converted.Native.Contents)
			}
		})
	}
}
