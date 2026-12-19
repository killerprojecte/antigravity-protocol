package responses

import (
	"context"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

type parallelSearchBackend struct {
	protocol.Backend
	query string
}

func (b *parallelSearchBackend) Generate(_ context.Context, req *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
	return nil, emit(protocol.Chunk{Candidates: []protocol.Candidate{{FinishReason: "STOP", Parts: []Object{
		{"thought": true, "text": "check sources"},
		{"functionCall": Object{"name": req.HostedSearchName, "id": "internal"}, "thoughtSignature": "YWJj"},
		{"functionCall": Object{"partialArgs": []Object{{"stringValue": `{"query":"weather","domain":"example.org"}`}}}},
		{"functionCall": Object{"name": "search_web", "id": "external", "args": Object{}}},
	}}}})
}
func (b *parallelSearchBackend) SearchWeb(_ context.Context, query string) (protocol.Chunk, error) {
	b.query = query
	return protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []Object{{"text": "summary"}}, GroundingMetadata: Object{"groundingChunks": []Object{{"web": Object{"uri": "https://example.org/"}}}}}}}, nil
}

func TestHostedSearchAlongsideClientCallAndReplay(t *testing.T) {
	req := testRequest()
	req.Tools = []Object{{"type": "function", "name": "search_web"}, {"type": "web_search_preview"}, {"type": "web_search"}}
	opts := ConvertOptions{Model: testModel(), Codec: testCodec{}}
	converted, err := Convert(req, opts)
	if err != nil {
		t.Fatal(err)
	}
	if converted.Native.HostedSearchName != "search_web_2" {
		t.Fatal("hosted function shadows client tool")
	}
	var events []Object
	s := NewStream(req, StreamOptions{Codec: testCodec{}, Emit: func(e Object) error { events = append(events, e); return nil }})
	backend := new(parallelSearchBackend)
	usage, err := s.Generate(t.Context(), backend, converted.Native)
	if err != nil {
		t.Fatal(err)
	}
	response, err := s.Finish(usage)
	if err != nil {
		t.Fatal(err)
	}
	if backend.query != "weather site:example.org" || len(s.Calls()) != 1 || s.Calls()["external"] == nil {
		t.Fatalf("wrong dispatch: %q %#v", backend.query, s.Calls())
	}
	kinds := eventKinds(events)
	if kinds["response.function_call_arguments.delta"] != 1 || kinds["response.web_search_call.completed"] != 1 {
		t.Fatal(kinds)
	}
	items, _ := objects(response["output"])
	if len(items) != 3 || items[1]["type"] != "web_search_call" {
		t.Fatalf("unexpected output: %#v", items)
	}
	action, _ := asObject(items[1]["action"])
	if action["query"] != backend.query || action["sources"] == nil {
		t.Fatalf("missing query or sources: %#v", action)
	}
	req.Input = append(items, Object{"type": "function_call_output", "call_id": "external", "output": "ok"})
	replayed, err := Convert(req, opts)
	if err != nil {
		t.Fatal(err)
	}
	if history := replayed.Native.Contents; len(history) != 3 || !schemasEqual(history[:2], s.NativeOutput()) {
		t.Fatalf("search or signature lost on replay: %#v", history)
	}
	req.Input = append(items, Object{"type": "function_call_output", "call_id": "internal", "output": "duplicate"})
	if _, err := Convert(req, opts); err == nil {
		t.Fatal("accepted a second result for a completed hosted search")
	}
}

func TestHostedSearchHonorsExplicitClientChoice(t *testing.T) {
	for _, choice := range []any{"none", Object{"type": "function", "name": "lookup"}} {
		req := testRequest()
		req.Tools = []Object{{"type": "function", "name": "lookup"}, {"type": "web_search"}}
		req.ToolChoice = choice
		converted, err := Convert(req, ConvertOptions{Model: testModel()})
		if err != nil {
			t.Fatal(err)
		}
		backend := new(parallelSearchBackend)
		_, err = NewStream(req, StreamOptions{}).Generate(t.Context(), backend, converted.Native)
		if err == nil || backend.query != "" {
			t.Fatalf("choice %v allowed a hosted search", choice)
		}
	}
}

func TestFunctionOnlyHarnessSearch(t *testing.T) {
	for _, tc := range []struct {
		name            string
		function        string
		choice          any
		available, want bool
	}{
		{"omitted", "lookup", nil, true, true},
		{"auto", "lookup", "auto", true, true},
		{"unavailable", "lookup", nil, false, false},
		{"no functions", "", nil, true, false},
		{"client search", "search_web", nil, true, false},
		{"client web search", "web_search", nil, true, false},
		{"disabled", "lookup", "none", true, false},
		{"required client function", "lookup", "required", true, false},
		{"named", "lookup", Object{"type": "function", "name": "lookup"}, true, false},
		{"restricted", "lookup", Object{"type": "allowed_tools"}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := testRequest()
			req.ToolChoice = tc.choice
			if tc.function != "" {
				req.Tools = []Object{{"type": "function", "name": tc.function}}
			}
			converted, err := Convert(req, ConvertOptions{Model: testModel(), OfferWebSearch: tc.available})
			if err != nil {
				t.Fatal(err)
			}
			var decls []Object
			if len(converted.Native.Tools) > 0 {
				decls, _ = objects(converted.Native.Tools[0]["functionDeclarations"])
			}
			if tc.want {
				if converted.Native.HostedSearchName != "search_web" || len(decls) != 2 || decls[1]["name"] != "search_web" {
					t.Fatalf("missing hosted search: %v", decls)
				}
			} else if converted.Native.HostedSearchName != "" || len(decls) != len(req.Tools) {
				t.Fatalf("unexpected hosted search: %v", decls)
			}
		})
	}
}
