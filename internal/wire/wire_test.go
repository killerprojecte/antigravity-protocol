package wire

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

type testCredentials struct {
	mu            sync.Mutex
	id            protocol.Identity
	token         string
	invalidations int
	failRefresh   bool
}

func (s *testCredentials) Token(context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failRefresh && s.invalidations > 0 {
		return "", fmt.Errorf("refresh failed")
	}
	if s.invalidations > 0 {
		return "new-token", nil
	}
	return s.token, nil
}
func (s *testCredentials) ScopedToken(ctx context.Context, _ []string) (string, error) {
	return s.Token(ctx)
}
func (s *testCredentials) InvalidateToken(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if token == s.token {
		s.invalidations++
	}
}
func (s *testCredentials) Identity() protocol.Identity { s.mu.Lock(); defer s.mu.Unlock(); return s.id }
func (s *testCredentials) UpdateIdentity(_ context.Context, id protocol.Identity) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.id = id
	return nil
}
func credentials() *testCredentials {
	return &testCredentials{id: protocol.Identity{ID: "fixture", Track: "consumer", ProjectID: "fixture-project", UserTier: "standard-tier"}, token: "old-token"}
}
func testModel() protocol.Model {
	return protocol.Model{ID: "gemini-test", IsGemini: true, SupportsThinking: true, ThinkingBudget: 1024, MaxOutputTokens: 8192, ModelEnum: "MODEL_GOOGLE_GEMINI_2_5_PRO"}
}
func testRequest() *protocol.GenerateRequest {
	return &protocol.GenerateRequest{Model: testModel(), Contents: []protocol.Object{{"role": "user", "parts": []any{protocol.Object{"text": "Hello"}}}}, ConversationID: "abc", TrajectoryID: "trajectory", Step: 1, GenerationConfig: protocol.Object{"maxOutputTokens": 8192, "thinkingConfig": protocol.Object{"includeThoughts": true, "thinkingBudget": 1024}}}
}
func staticClient(url string, handler *http.Client) *Client {
	return NewClient(credentials(), Options{BaseURL: url, HTTPClient: handler, SkipDiscovery: true, Models: []protocol.Model{testModel()}, MaxRetries: -1})
}
func decode(t *testing.T, raw []byte) protocol.Object {
	t.Helper()
	var o protocol.Object
	if err := json.Unmarshal(raw, &o); err != nil {
		t.Fatal(err)
	}
	return o
}
func writeEvent(w http.ResponseWriter, data string) {
	fmt.Fprint(w, "data: ", data, "\n\n")
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

func TestSchemaAndNativeIdentity(t *testing.T) {
	if err := loadSchema(); err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{"": "", "abc": "-1792535898324117685", "hello": "-6615550055289275125", "会话": "4464451772146775343", "00000000-0000-0000-0000-000000000000": "8950988243607919089"} {
		if got := HashSessionID(in); got != want {
			t.Errorf("hash %q=%s want%s", in, got, want)
		}
	}
	for _, suffix := range []string{"ABCDEFAB-CDEF-ABCD-EFAB-CDEFABCDEFAB", "ABCDEFABCDEFABCDEFABCDEFABCDEFAB", "UrN:uUiD:ABCDEFAB-CDEF-ABCD-EFAB-CDEFABCDEFAB", "xABCDEFAB-CDEF-ABCD-EFAB-CDEFABCDEFABz"} {
		if got := normalizeConversationID("prefix/" + suffix); got != suffix {
			t.Errorf("UUID acceptance lost %q", suffix)
		}
	}
	if got := ComputeRequestID("agent", "prefix/ABCDEFABCDEFABCDEFABCDEFABCDEFAB", "trajectory", 3, time.UnixMilli(123)); got != "agent/ABCDEFABCDEFABCDEFABCDEFABCDEFAB/123/trajectory/3" {
		t.Fatal(got)
	}
	tpt, err := NewTransport("")
	if err != nil {
		t.Fatal(err)
	}
	if tpt.Protocols.HTTP2() || !tpt.Protocols.HTTP1() || tpt.TLSNextProto == nil || tpt.MaxIdleConnsPerHost != 100 || tpt.ResponseHeaderTimeout != 0 {
		t.Fatal("transport does not match HTTP1 profile")
	}
}

func TestCCPAPresenceEnumsAndToolHistory(t *testing.T) {
	c := staticClient("http://example.invalid", nil)
	req := testRequest()
	req.GenerationConfig = protocol.Object{"maxOutputTokens": 8192, "thinkingConfig": protocol.Object{"includeThoughts": true, "thinkingLevel": 7}}
	req.Tools = []protocol.Object{{"functionDeclarations": []any{protocol.Object{"name": "read", "parameters": protocol.Object{"type": "OBJECT", "properties": protocol.Object{"path": protocol.Object{"type": "STRING"}}}}}}}
	req.Contents = append(req.Contents, protocol.Object{"role": "model", "parts": []any{protocol.Object{"functionCall": protocol.Object{"name": "read", "id": "fixture-call", "args": protocol.Object{"path": "a"}}, "thoughtSignature": "c2ln"}}}, protocol.Object{"role": "model", "parts": []any{protocol.Object{"functionResponse": protocol.Object{"name": "read", "id": "fixture-call", "response": protocol.Object{"output": "file text"}}}}})
	raw, err := c.buildRequest(req, "")
	if err != nil {
		t.Fatal(err)
	}
	o := decode(t, raw)
	inner := object(o["request"])
	if str(o["userAgent"]) != "antigravity" || o["userPromptId"] != nil || inner["serviceAccount"] != nil {
		t.Fatal("wrong envelope")
	}
	if got := object(object(inner["generationConfig"])["thinkingConfig"])["thinkingLevel"]; got != float64(7) {
		t.Fatal(got)
	}
	decl := object(array(object(array(inner["tools"])[0])["functionDeclarations"])[0])
	if object(decl["parameters"])["type"] != float64(6) {
		t.Fatal("global enum numeric option lost")
	}
	contents := array(inner["contents"])
	if str(object(contents[2])["role"]) != "model" {
		t.Fatal("native tool response role changed")
	}
	part := object(array(object(contents[1])["parts"])[0])
	if part["thoughtSignature"] != "c2ln" {
		t.Fatal("opaque signature lost")
	}
	if inner["sessionId"] != "-1792535898324117685" {
		t.Fatal("wrong session ID")
	}
	labels := object(inner["labels"])
	if labels["request_id"] != "trajectory-0" || labels["last_step_index"] != "0" {
		t.Fatal(labels)
	}
	req.GenerationConfig = nil
	req.Model.SupportsThinking = false
	req.Model.MinimumThinkingBudget = 0
	raw, err = c.buildRequest(req, "")
	if err != nil {
		t.Fatal(err)
	}
	thinking := object(object(object(decode(t, raw)["request"])["generationConfig"])["thinkingConfig"])
	if thought, ok := thinking["includeThoughts"]; !ok || thought != false {
		t.Fatal("false optional presence lost")
	}
	if budget, ok := thinking["thinkingBudget"]; !ok || budget != float64(0) {
		t.Fatal("zero optional presence lost")
	}
}

func TestAICodeConversion(t *testing.T) {
	c := staticClient("http://example.invalid", nil)
	c.opts.Route = "aicode"
	req := testRequest()
	req.GenerationConfig["thinkingConfig"] = protocol.Object{"includeThoughts": true, "thinkingLevel": 7}
	req.Tools = []protocol.Object{{"functionDeclarations": []any{protocol.Object{"name": "read", "parameters": protocol.Object{"type": "OBJECT", "properties": protocol.Object{"path": protocol.Object{"type": "STRING", "minLength": "1"}}}}}}}
	req.Labels = map[string]string{"fork_source_cascade_id": "parent", "inbound_edges": "edge", "fork_boundary_step_index": "3"}
	raw, err := c.buildRequest(req, "")
	if err != nil {
		t.Fatal(err)
	}
	o := decode(t, raw)
	if o["request"] != nil || o["project"] != nil || o["model"] != nil || o["requestId"] != nil {
		t.Fatal("CCPA envelope leaked")
	}
	if object(o["aicode"])["experience"] != "chat-gemini-3.1-pro-low" {
		t.Fatal("wrong native experience")
	}
	gen := object(o["generationConfig"])
	if v, ok := gen["responseMimeType"]; !ok || v != "" {
		t.Fatal("AICode empty optional mime presence lost")
	}
	thinking := object(gen["thinkingConfig"])
	if thinking["thinkingLevel"] != nil || thinking["thinkingBudget"] != nil {
		t.Fatal("unsupported AICode level was not cleared")
	}
	decl := object(array(object(array(o["tools"])[0])["functionDeclarations"])[0])
	schema := object(decl["parameters"])
	if schema["type"] != "OBJECT" || schema["minimum"] != float64(0) || schema["minLength"] != "0" || schema["pattern"] != "" {
		t.Fatal(schema)
	}
	if object(object(schema["properties"])["path"])["minLength"] != "1" {
		t.Fatal("constraint lost")
	}
	if object(o["labels"])["inbound_edges"] != nil {
		t.Fatal("AICode deleted labels retained")
	}
}

func TestSSECRLFMultilineAndDoneError(t *testing.T) {
	text := "event: message\r\ndata: {\r\ndata: \"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ok\"}]}}]}}\r\n\r\n: ping\r\n\r\n"
	var chunks []protocol.Chunk
	err := scanSSE(strings.NewReader(text), "ccpa", func(raw []byte) error {
		c, p, err := parseChunk(raw, "ccpa")
		if p {
			chunks = append(chunks, c)
		}
		return err
	})
	if err != nil || len(chunks) != 1 || chunks[0].Candidates[0].Parts[0]["text"] != "ok" {
		t.Fatalf("chunks=%v err=%v", chunks, err)
	}
	if _, _, err = parseChunk([]byte("[DONE]"), "ccpa"); err == nil {
		t.Fatal("[DONE] must fail original ProtoJSON contract")
	}
	if _, present, err := parseChunk([]byte(`{"unknownFutureField":123}`), "ccpa"); err != nil || present {
		t.Fatal("unknown proto-empty response must be skipped")
	}
}

func TestControlPlaneDoubleLoadModelsAndNoQuotaInference(t *testing.T) {
	var mu sync.Mutex
	var loads []protocol.Object
	var quotas []string
	catalogs := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		raw, _ := io.ReadAll(r.Body)
		if r.Header.Get("User-Agent") != nativeUserAgent("consumer") || r.Header.Get("Authorization") != "Bearer old-token" {
			t.Error("wrong headers")
		}
		if r.Header.Get("Accept") != "" || r.Header.Get("X-Goog-Api-Client") != "" {
			t.Error("unexpected SDK headers")
		}
		switch r.URL.Path {
		case "/v1internal:listExperiments":
			fmt.Fprint(w, `{}`)
		case "/v1internal:loadCodeAssist":
			loads = append(loads, decode(t, raw))
			quotas = append(quotas, r.Header.Get("X-Goog-User-Project"))
			if len(loads)%2 == 1 {
				fmt.Fprint(w, `{"cloudaicompanionProject":"new-project","currentTier":{"id":"free-tier"}}`)
			} else {
				fmt.Fprint(w, `{"cloudaicompanionProject":"new-project","currentTier":{"id":"free-tier"},"paidTier":{"id":"paid-tier"}}`)
			}
		case "/v1internal:fetchAvailableModels":
			catalogs++
			body := decode(t, raw)
			if len(body) != 1 || body["project"] != "new-project" {
				t.Errorf("native fetchAvailableModels body must contain only project: %#v", body)
			}
			fmt.Fprint(w, `{"models":{"gemini-test":{"displayName":"Test","supportsThinking":true,"thinkingLevel":3,"maxOutputTokens":8192,"model":"MODEL_GOOGLE_GEMINI_2_5_PRO"}},"agentModelSorts":[{"groups":[{"modelIds":["gemini-test"]}]}],"deprecatedModelIds":{"old":{"newModelId":"gemini-test"}}}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer s.Close()
	auth := credentials()
	// A project persisted by discovery is not an imported native token project.
	// Only QuotaProject records that provenance for the initial request.
	auth.id.ProjectID = "stale-saved-project"
	c := NewClient(auth, Options{BaseURL: s.URL})
	defer c.Close()
	models, err := c.Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].ThinkingLevel != 3 || !models[0].IsGemini || !reflect.DeepEqual(models[0].Aliases, []string{"old"}) {
		t.Fatal(models)
	}
	if _, err = c.Models(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(loads) != 2 || loads[0]["cloudaicompanionProject"] != nil || loads[1]["cloudaicompanionProject"] != "new-project" || quotas[0] != "" || quotas[1] != "" || catalogs != 1 {
		t.Fatalf("loads=%v quotas=%v catalogs=%d", loads, quotas, catalogs)
	}
	// A process restart must not reinterpret the persisted body project as a
	// quota-project authorization choice.
	restarted := NewClient(auth, Options{BaseURL: s.URL})
	defer restarted.Close()
	if restarted.quotaProject != "" {
		t.Fatal("discovered project became quota header")
	}
	if _, err = restarted.Models(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(loads) != 4 || loads[2]["cloudaicompanionProject"] != nil || quotas[2] != "" {
		t.Fatalf("discovered project became a native identity on restart: loads=%v quotas=%v", loads, quotas)
	}
	c.RefreshModels()
	if _, err = c.Models(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(loads) != 6 || catalogs != 3 {
		t.Fatalf("explicit refresh retained stale entitlement: loads=%d catalogs=%d", len(loads), catalogs)
	}
}

func Test401SingleReplay(t *testing.T) {
	for _, failRefresh := range []bool{false, true} {
		t.Run(fmt.Sprint(failRefresh), func(t *testing.T) {
			var bodies [][]byte
			var tokens []string
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				bodies = append(bodies, b)
				tokens = append(tokens, r.Header.Get("Authorization"))
				if len(bodies) == 1 || failRefresh {
					w.WriteHeader(401)
					fmt.Fprint(w, `{"error":{"message":"expired"}}`)
					return
				}
				fmt.Fprint(w, `{}`)
			}))
			defer s.Close()
			auth := credentials()
			auth.failRefresh = failRefresh
			c := NewClient(auth, Options{BaseURL: s.URL})
			resp, err := c.do(context.Background(), http.MethodPost, s.URL+"/v1internal:loadCodeAssist", []byte(`{"metadata":{"ideType":"ANTIGRAVITY"}}`), false)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if failRefresh {
				if resp.StatusCode != 401 || len(bodies) != 1 {
					t.Fatal("must retain original 401")
				}
			} else if resp.StatusCode != 200 || len(bodies) != 2 || !bytes.Equal(bodies[0], bodies[1]) || tokens[0] != "Bearer old-token" || tokens[1] != "Bearer new-token" {
				t.Fatalf("bodies=%v tokens=%v", bodies, tokens)
			}
		})
	}
}

func TestStreamUsageSnapshotsAndAICodeLicenses(t *testing.T) {
	for _, route := range []string{"ccpa", "aicode"} {
		t.Run(route, func(t *testing.T) {
			licenses, loads := 0, 0
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1internal:listExperiments" {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{}`)
					return
				}
				if strings.Contains(r.URL.Path, "fetchLicenses") {
					licenses++
					fmt.Fprint(w, `{"licenses":[{"userTier":"paid-tier"}]}`)
					return
				}
				if strings.Contains(r.URL.Path, "loadCodeAssist") {
					loads++
					fmt.Fprint(w, `{"cloudaicompanionProject":"fixture-project","currentTier":{"id":"standard-tier"},"paidTier":{"id":"standard-tier"}}`)
					return
				}
				if r.URL.Path != "/v1internal:streamGenerateContent" && r.URL.Path != "/v1alpha:streamGenerateContent" {
					t.Errorf("unexpected native endpoint %s", r.URL.Path)
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				for _, data := range []string{`{"candidates":[{"content":{"parts":[{"text":"a"}]}}],"usageMetadata":{"promptTokenCount":10,"cachedContentTokenCount":3,"candidatesTokenCount":1,"thoughtsTokenCount":2}}`, `{"candidates":[{"content":{"parts":[{"text":"b"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"cachedContentTokenCount":3,"candidatesTokenCount":2,"thoughtsTokenCount":2}}`} {
					if route == "ccpa" {
						data = `{"response":` + data + `}`
					}
					writeEvent(w, data)
				}
			}))
			defer s.Close()
			c := NewClient(credentials(), Options{BaseURL: s.URL, AICodeURL: s.URL, Route: route, MaxRetries: -1})
			defer c.Close()
			var snapshots []protocol.Usage
			var logs bytes.Buffer
			ctx := WithRequestLogger(context.Background(), slog.New(slog.NewJSONHandler(&logs, nil)))
			req := testRequest()
			req.Tools = []protocol.Object{{"googleSearch": protocol.Object{}}}
			req.Model.Raw = protocol.Object{"chatModelName": "wire-model"}
			usage, err := c.Generate(ctx, req, func(ch protocol.Chunk) error {
				if ch.Usage != nil {
					snapshots = append(snapshots, *ch.Usage)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if usage.InputTokens != 10 || usage.CachedTokens != 3 || usage.OutputTokens != 4 || usage.ReasoningTokens != 2 || usage.TotalTokens != 14 || len(snapshots) != 2 {
				t.Fatalf("usage=%+v snapshots=%v", usage, snapshots)
			}
			entry := decode(t, logs.Bytes()) // Exactly one summary for both SSE events.
			if entry["search_mode"] != "inline" || entry["route"] != route || entry["total_tokens"] != float64(14) {
				t.Fatalf("wrong inline search usage: %v", entry)
			}
			if route == "ccpa" && entry["model"] != "wire-model" || route == "aicode" && (entry["experience"] != aicodeExperience || entry["model"] != nil || entry["catalog_model"] != nil) {
				t.Fatalf("wrong inline model: %v", entry)
			}
			if route == "aicode" && (licenses != 1 || loads != 0 || c.tier != "paid-tier") {
				t.Fatalf("AICode native eligibility: licenses=%d loads=%d tier=%s", licenses, loads, c.tier)
			}
		})
	}
}

func TestContinuationPreservesInputAndAggregatesUsage(t *testing.T) {
	var requests []protocol.Object
	var finishes []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		requests = append(requests, decode(t, b))
		w.Header().Set("Content-Type", "text/event-stream")
		if len(requests) == 1 {
			writeEvent(w, `{"response":{"candidates":[{"content":{"parts":[{"text":"one"}]},"finishReason":"CONTINUATION","continuationToken":"dG9rZW4="}],"usageMetadata":{"promptTokenCount":10,"cachedContentTokenCount":2,"candidatesTokenCount":2,"thoughtsTokenCount":1}}}`)
		} else {
			writeEvent(w, `{"response":{"candidates":[{"content":{"parts":[{"text":"two"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":99,"cachedContentTokenCount":50,"candidatesTokenCount":3,"thoughtsTokenCount":2}}}`)
		}
	}))
	defer s.Close()
	c := staticClient(s.URL, nil)
	req := testRequest()
	req.SystemInstruction = protocol.Object{"role": "user", "parts": []any{protocol.Object{"text": "System"}}}
	u, err := c.Generate(context.Background(), req, func(ch protocol.Chunk) error {
		for _, cand := range ch.Candidates {
			if cand.FinishReason != "" {
				finishes = append(finishes, cand.FinishReason)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(requests) != 2 || !reflect.DeepEqual(finishes, []string{"STOP"}) {
		t.Fatalf("requests=%d finishes=%v", len(requests), finishes)
	}
	first, second := object(requests[0]["request"]), object(requests[1]["request"])
	if second["continuationToken"] != "dG9rZW4=" || !reflect.DeepEqual(first["contents"], second["contents"]) || !reflect.DeepEqual(first["systemInstruction"], second["systemInstruction"]) || !reflect.DeepEqual(first["generationConfig"], second["generationConfig"]) {
		t.Fatal("continuation request lost history/config")
	}
	if u.InputTokens != 10 || u.CachedTokens != 2 || u.OutputTokens != 8 || u.ReasoningTokens != 3 || u.TotalTokens != 18 {
		t.Fatalf("usage=%+v", u)
	}
}

func TestCancellationAndConsumerErrorStopsStream(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		writeEvent(w, `{"response":{"candidates":[{"content":{"parts":[{"text":"one"}]}}]}}`)
		<-r.Context().Done()
	}))
	defer s.Close()
	c := staticClient(s.URL, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := c.Generate(ctx, testRequest(), func(protocol.Chunk) error { cancel(); return context.Canceled })
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestResponseErrorPreservesGoogleBadRequestDetails(t *testing.T) {
	body := `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"Request contains an invalid argument.","details":[{"@type":"type.googleapis.com/google.rpc.BadRequest","fieldViolations":[{"field":"metadata.ideType","description":"invalid value"}]}]}}`
	resp := &http.Response{StatusCode: 400, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
	err := responseError(resp)
	if err == nil || !strings.Contains(err.Error(), "fieldViolations") || !strings.Contains(err.Error(), "metadata.ideType") {
		t.Fatalf("structured Google error details were lost: %v", err)
	}
}

func TestModelCatalogEntitlementUsesIndependentProviderSource(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/v1internal:listExperiments":
			fmt.Fprint(w, `{}`)
		case "/v1internal:loadCodeAssist":
			fmt.Fprint(w, `{"cloudaicompanionProject":"new-project","currentTier":{"id":"standard-tier"},"paidTier":{"id":"load-paid-tier"}}`)
		case "/v1internal:fetchAvailableModels":
			body := decode(t, raw)
			entitlement := object(body["entitlement"])
			if len(body) != 3 || body["project"] != "new-project" ||
				entitlement["userTier"] != "explicit-provider-tier" || body["location"] != "us-central1" {
				t.Fatalf("catalog entitlement did not use the independent provider source: %#v", body)
			}
			fmt.Fprint(w, `{"models":{"gemini-test":{"displayName":"Test","supportsThinking":true}},"agentModelSorts":[{"groups":[{"modelIds":["gemini-test"]}]}]}`)
		default:
			t.Errorf("unexpected control action %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer s.Close()

	auth := credentials()
	auth.id.Region = "us-central1"
	client := NewClient(auth, Options{BaseURL: s.URL, EntitlementUserTier: "explicit-provider-tier"})
	defer client.Close()
	models, err := client.Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].ID != "gemini-test" {
		t.Fatalf("unexpected models: %#v", models)
	}
}
