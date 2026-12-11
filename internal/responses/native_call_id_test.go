package responses

import (
	"encoding/json"
	"os"
	"regexp"
	"testing"
)

// The original executable supplies a UUID when the provider omits an ID. Reuse
// its complete/partial/AICode fixture inputs, then verify the downstream ID and
// the next native functionResponse refer to the same generated call.
func TestMissingCallIDMatchesOriginalAndSurvivesReplay(t *testing.T) {
	data, err := os.ReadFile("../wire/testdata/native-inference-wire-1.5.28.json")
	if err != nil {
		t.Fatal(err)
	}
	var golden struct {
		Cases []struct {
			ID          string `json:"id"`
			Route       string `json:"route"`
			Fixture     Object `json:"fixture_response"`
			Observation Object `json:"observation"`
		} `json:"cases"`
	}
	if err = json.Unmarshal(data, &golden); err != nil {
		t.Fatal(err)
	}
	wanted := map[string]bool{"tool-no-id-full": true, "tool-no-id-partial": true, "aicode-tool-no-id-full": true}
	uuid := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	checked := 0
	for _, tc := range golden.Cases {
		if !wanted[tc.ID] {
			continue
		}
		checked++
		t.Run(tc.ID, func(t *testing.T) {
			original, _ := objects(tc.Observation["function_responses"])
			if len(original) == 0 || !uuid.MatchString(str(original[0]["id"])) {
				t.Fatal("original fixture did not establish a UUID v4 tool response")
			}
			legs, _ := objects(tc.Fixture["__wire_sequence__"])
			if len(legs) == 0 {
				t.Fatal("missing original synthetic response sequence")
			}
			events, _ := objects(legs[0]["events"])
			s := NewStream(testRequest(), StreamOptions{Codec: testCodec{}, Model: testModel().ID})
			for _, event := range events {
				response := event
				if tc.Route != "aicode" {
					response, _ = asObject(event["response"])
				}
				candidates, _ := objects(response["candidates"])
				for _, candidate := range candidates {
					content, _ := asObject(candidate["content"])
					parts, _ := objects(content["parts"])
					push(t, s, parts...)
				}
			}
			out, err := s.Finish(nil)
			if err != nil {
				t.Fatal(err)
			}
			items, _ := objects(out["output"])
			id := ""
			for _, item := range items {
				if item["type"] == "function_call" {
					id = str(item["call_id"])
				}
			}
			if !uuid.MatchString(id) {
				t.Fatalf("missing call ID did not use the original UUID format: %q", id)
			}
			if call, ok := asObject(s.Calls()[id]["functionCall"]); !ok || call["id"] != id {
				t.Fatal("native call store lost the generated ID")
			}
			input := []Object{{"role": "user", "content": "fixture"}}
			input = append(input, items...)
			input = append(input, Object{"type": "function_call_output", "call_id": id, "output": "fixture file contents"})
			replay, err := Convert(Request{Model: testModel().ID, Input: input}, ConvertOptions{Model: testModel(), Codec: testCodec{}})
			if err != nil {
				t.Fatal(err)
			}
			last := replay.Native.Contents[len(replay.Native.Contents)-1]
			parts, _ := objects(last["parts"])
			result, _ := asObject(parts[0]["functionResponse"])
			if result["id"] != id {
				t.Fatalf("replayed function response ID changed: %#v", result)
			}
		})
	}
	if checked != len(wanted) {
		t.Fatalf("expected all three original missing-ID fixtures, read %d", checked)
	}
}
