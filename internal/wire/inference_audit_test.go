package wire

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

type nativeInferenceCase struct {
	ID              string          `json:"id"`
	Route           string          `json:"route"`
	FixtureResponse protocol.Object `json:"fixture_response"`
	Observation     struct {
		FirstAttemptRequests int               `json:"first_attempt_requests"`
		RequestTokens        []any             `json:"request_tokens"`
		CLIUsage             map[string]int64  `json:"first_attempt_cli_usage"`
		Replay               []protocol.Object `json:"replay_model_contents"`
	} `json:"observation"`
}

func nativeInferenceCases(t *testing.T) map[string]nativeInferenceCase {
	t.Helper()
	data, err := os.ReadFile("testdata/native-inference-wire-1.5.28.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		SHA   string                `json:"binary_sha256"`
		Cases []nativeInferenceCase `json:"cases"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.SHA != "ac7c7ffdd49aad6a38cf7c71177782c29d2e8d6d7c7508951ba8674cca3dfb16" {
		t.Fatal("inference golden is not from the pinned executable")
	}
	result := map[string]nativeInferenceCase{}
	for _, row := range fixture.Cases {
		result[row.ID] = row
	}
	return result
}

func nativeFixtureBody(t *testing.T, spec protocol.Object) string {
	t.Helper()
	if raw, ok := spec["raw"].(string); ok {
		return raw
	}
	var body strings.Builder
	for _, event := range array(spec["events"]) {
		encoded, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&body, "data: %s\n\n", encoded)
	}
	return body.String()
}

// These framing differences are observed in the original, independently of
// our parser: CCPA joins data lines; AICode's older parser keeps the last line.
func TestNativeInferenceSSEFramingGolden(t *testing.T) {
	fixtures := nativeInferenceCases(t)
	for _, tc := range []struct {
		id       string
		text     string
		wantErr  bool
		wantHTTP int
	}{
		{"framing-raw-then-final", "", false, 0},
		{"framing-raw-error-flat", "", false, 0},
		{"framing-raw-error-wrapped", "", true, 400},
		{"framing-sse-error-flat", "", false, 0},
		{"framing-sse-error-wrapped", "", false, 0},
		{"framing-event-error-flat", "", false, 0},
		{"framing-raw-malformed", "", true, 0},
		{"framing-multiline-valid", "FIXTURE_OK", false, 0},
		{"framing-two-data-lines", "", true, 0},
		{"framing-crlf", "FIXTURE_OK", false, 0},
		{"framing-comment-id-event", "FIXTURE_OK", false, 0},
		{"framing-trailing-no-blank", "FIXTURE_OK", false, 0},
		{"framing-done-after-final", "FIXTURE_OK", true, 0},
		{"aicode-framing-two-data-lines", "SECOND", false, 0},
		{"aicode-raw-error-flat", "", false, 0},
		{"aicode-raw-error-wrapped", "", true, 400},
	} {
		t.Run(tc.id, func(t *testing.T) {
			fixture, ok := fixtures[tc.id]
			if !ok {
				t.Fatal("missing native fixture")
			}
			sequence := array(fixture.FixtureResponse["__wire_sequence__"])
			var text strings.Builder
			err := scanSSE(strings.NewReader(nativeFixtureBody(t, object(sequence[0]))), fixture.Route, func(raw []byte) error {
				chunk, _, err := parseChunk(raw, fixture.Route)
				for _, candidate := range chunk.Candidates {
					for _, part := range candidate.Parts {
						if !truth(part["thought"]) {
							text.WriteString(str(part["text"]))
						}
					}
				}
				return err
			})
			if (err != nil) != tc.wantErr || text.String() != tc.text {
				t.Fatalf("text=%q err=%v; want text=%q error=%v", text.String(), err, tc.text, tc.wantErr)
			}
			if tc.wantHTTP != 0 {
				var remote *protocol.Error
				if !errors.As(err, &remote) || remote.Status != tc.wantHTTP {
					t.Fatalf("want in-band HTTP %d, got %v", tc.wantHTTP, err)
				}
			}
		})
	}
}

// Replays the original service fixtures against one Generate invocation.
// Original executor retries are excluded using its observed label boundary.
func TestNativeInferenceContinuationAndUsageGolden(t *testing.T) {
	fixtures := nativeInferenceCases(t)
	for _, tc := range []struct {
		id      string
		wantErr bool
		finish  string
	}{
		{"usage-cache-exceeds-prompt", false, "STOP"},
		{"usage-total-missing", false, "STOP"},
		{"usage-negative", false, "STOP"},
		{"usage-two-snapshots", false, "STOP"},
		{"usage-only-last", false, "STOP"},
		{"aicode-usage", false, "STOP"},
		{"finish-no-reason", false, ""},
		{"cont-basic", false, "STOP"},
		{"cont-max-token", false, "STOP"},
		{"cont-eof-no-finish", false, ""},
		{"cont-stop-token-repeat", false, "STOP"},
		{"cont-checkpoint-before-finish", false, "STOP"},
		{"cont-truncated-checkpoint", false, "STOP"},
		{"cont-truncated-uncheckpointed", true, ""},
		{"cont-503", false, "STOP"},
		{"cont-429", true, ""},
		{"cont-budget-400", false, "MAX_TOKENS"},
		{"cont-generic-400", true, ""},
		{"cont-output-limit", false, "MAX_TOKENS"},
		{"cont-uncheckpointed-after", false, "MAX_TOKENS"},
		{"cont-no-token-final", false, "MAX_TOKENS"},
		{"cont-initial-no-usage", false, "STOP"},
		{"cont-empty-usage-after-checkpoint", false, "STOP"},
		{"cont-first-usage-late-snapshots", false, "STOP"},
		{"cont-no-initial-usage-three-legs", false, "STOP"},
		{"cont-checkpoint-usage-tail-truncate", false, "STOP"},
		{"cont-suppressed-then-data", false, ""},
		{"cont-suppressed-then-stop", false, "STOP"},
		{"cont-finish-empty-token-next-leg", false, "MAX_TOKENS"},
		{"limit-clean", false, "MAX_TOKENS"},
		{"limit-truncated", true, ""},
		{"retry-initial-503", true, ""},
		{"retry-initial-429", true, ""},
		{"empty-sse", true, ""},
		{"metadata-only", true, ""},
	} {
		t.Run(tc.id, func(t *testing.T) {
			fixture, ok := fixtures[tc.id]
			if !ok {
				t.Fatal("missing native fixture")
			}
			sequence := array(fixture.FixtureResponse["__wire_sequence__"])
			var tokens []any
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				request := decode(t, raw)
				if fixture.Route == "ccpa" {
					request = object(request["request"])
				}
				i := len(tokens)
				tokens = append(tokens, request["continuationToken"])
				if i >= len(sequence) {
					i = len(sequence) - 1
				}
				spec := object(sequence[i])
				body := nativeFixtureBody(t, spec)
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("Connection", "close")
				length := len(body)
				if truth(spec["truncate"]) {
					length += 100000
				}
				w.Header().Set("Content-Length", strconv.Itoa(length))
				status := int(number(spec["status"]))
				if status == 0 {
					status = 200
				}
				w.WriteHeader(status)
				fmt.Fprint(w, body)
			}))
			defer server.Close()
			client := staticClient(server.URL, nil)
			client.opts.MaxRetries = 3
			client.opts.Route = fixture.Route
			client.opts.AICodeURL = server.URL
			finish := ""
			usage, err := client.Generate(context.Background(), testRequest(), func(chunk protocol.Chunk) error {
				for _, candidate := range chunk.Candidates {
					if candidate.FinishReason != "" {
						finish = candidate.FinishReason
					}
				}
				return nil
			})
			if (err != nil) != tc.wantErr || finish != tc.finish {
				t.Fatalf("finish=%q err=%v; want finish=%q error=%v", finish, err, tc.finish, tc.wantErr)
			}
			count := fixture.Observation.FirstAttemptRequests
			if len(tokens) != count || !reflect.DeepEqual(tokens, fixture.Observation.RequestTokens[:count]) {
				t.Fatalf("continuation requests=%v; native=%v", tokens, fixture.Observation.RequestTokens[:count])
			}
			// CLI input is uncached input; OpenAI input includes the cache.
			if native := fixture.Observation.CLIUsage; native != nil && !strings.HasPrefix(tc.id, "retry-initial-") && tc.id != "empty-sse" && tc.id != "metadata-only" {
				want := &protocol.Usage{InputTokens: native["input_tokens"] + native["cache_read_tokens"], CachedTokens: native["cache_read_tokens"], OutputTokens: native["output_tokens"], ReasoningTokens: native["thinking_tokens"]}
				want.TotalTokens = want.InputTokens + want.OutputTokens
				if !reflect.DeepEqual(usage, want) {
					t.Fatalf("usage=%+v; native converted=%+v", usage, want)
				}
			}
		})
	}
}

func TestNativeMissingToolSignatureDefaultGolden(t *testing.T) {
	fixtures := nativeInferenceCases(t)
	for _, id := range []string{"tool-full", "tool-two-unsigned", "tool-second-signed", "tool-message-signed-call-unsigned", "tool-no-thought-circulation", "tool-no-thinking-support", "tool-provider-anthropic", "tool-provider-openai", "aicode-tool-full"} {
		t.Run(id, func(t *testing.T) {
			fixture := fixtures[id]
			spec := object(array(fixture.FixtureResponse["__wire_sequence__"])[0])
			response := object(array(spec["events"])[0])
			if fixture.Route == "ccpa" {
				response = object(response["response"])
			}
			content := object(object(array(response["candidates"])[0])["content"])
			request := testRequest()
			request.Model.ID = "gemini-3-pro-high"
			request.Contents = []protocol.Object{protocol.Clone(content)}
			catalog := object(fixture.FixtureResponse["fetchAvailableModels"])
			if details := object(object(catalog["models"])[request.Model.ID]); details != nil {
				request.Model.Raw = details
				request.Model.SupportsThinking = truth(details["supportsThinking"])
			}
			before := protocol.Clone(request.Contents)
			client := staticClient("http://fixture.invalid", nil)
			client.opts.Route = fixture.Route
			raw, err := client.buildRequest(request, "")
			if err != nil {
				t.Fatal(err)
			}
			encoded := decode(t, raw)
			if fixture.Route == "ccpa" {
				encoded = object(encoded["request"])
			}
			var got []protocol.Object
			for _, value := range array(encoded["contents"]) {
				got = append(got, object(value))
			}
			if !reflect.DeepEqual(got, fixture.Observation.Replay) {
				t.Fatalf("native replay differs: got=%v want=%v", got, fixture.Observation.Replay)
			}
			if !reflect.DeepEqual(before, request.Contents) {
				t.Fatal("request builder mutated caller-owned replay state")
			}
		})
	}
}

func TestRouteSpecificFinishEnumsAndBlockedFeedback(t *testing.T) {
	for _, tc := range []struct{ route, want string }{{"ccpa", "MODEL_ARMOR"}, {"aicode", "IMAGE_SAFETY"}} {
		body := `{"candidates":[{"finishReason":10}]}`
		if tc.route == "ccpa" {
			body = `{"response":` + body + `}`
		}
		chunk, _, err := parseChunk([]byte(body), tc.route)
		if err != nil || len(chunk.Candidates) != 1 || chunk.Candidates[0].FinishReason != tc.want {
			t.Fatalf("route=%s chunk=%+v error=%v", tc.route, chunk, err)
		}
	}
	chunk, _, err := parseChunk([]byte(`{"response":{"promptFeedback":{"blockReason":111}}}`), "ccpa")
	if err != nil || len(chunk.Candidates) != 1 || chunk.Candidates[0].FinishReason != "SAFETY" {
		t.Fatalf("unknown nonzero block reason must remain blocked: %+v %v", chunk, err)
	}
}
