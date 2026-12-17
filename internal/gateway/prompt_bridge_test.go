package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/config"
	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

const (
	bridgeOpenCodeIntro = "You are an AI agent running in OpenCode, a coding agent harness. Help the user accomplish their goals using the tools you have available."
	bridgePiIntro       = "You are a coding assistant running inside pi, a coding agent harness. Help users inspect files, run commands, and modify code."
	bridgeOMPIntro      = "You are omp's trusted coding assistant."
	bridgeDSHIntro      = "You are an AI agent powered by DeepSeek Harness."
	bridgeCodexIntro    = "You are Codex, based on GPT-5. You are running as a coding agent in the Codex CLI on a user's computer."
	bridgeClaudeIntro   = "You are Claude Code."
)

var bridgeHarnessFixtures = []struct{ name, intro string }{
	{"opencode", bridgeOpenCodeIntro}, {"pi", bridgePiIntro}, {"ohmypi", bridgeOMPIntro},
	{"deepseek-harness", bridgeDSHIntro}, {"codex", bridgeCodexIntro}, {"claude-code", bridgeClaudeIntro},
}

func bridgeJSONEqual(a, b any) bool {
	x, ex := json.Marshal(a)
	y, ey := json.Marshal(b)
	return ex == nil && ey == nil && string(x) == string(y)
}

func bridgeNativeParts(t *testing.T, content protocol.Object) []protocol.Object {
	t.Helper()
	data, err := json.Marshal(content["parts"])
	if err != nil {
		t.Fatal(err)
	}
	var parts []protocol.Object
	if err = json.Unmarshal(data, &parts); err != nil {
		t.Fatal(err)
	}
	return parts
}

func bridgeText(content protocol.Object) string {
	data, _ := json.Marshal(content)
	return string(data)
}

func bridgeCallerTexts(t *testing.T, content protocol.Object) []string {
	t.Helper()
	parts := bridgeNativeParts(t, content)
	if content["role"] != "user" || len(parts) < 3 || parts[0]["text"] != "<OPERATING_INSTRUCTIONS>\n" || parts[len(parts)-1]["text"] != "\n</OPERATING_INSTRUCTIONS>" {
		t.Fatalf("not a generated caller prefix: %#v", content)
	}
	var texts []string
	for _, part := range parts[1 : len(parts)-1] {
		text, ok := part["text"].(string)
		if !ok || len(part) != 1 {
			t.Fatal("caller prefix contains non-text data")
		}
		texts = append(texts, text)
	}
	return texts
}

func bridgeAssertRewritten(t *testing.T, text, intro string, preserved ...string) {
	t.Helper()
	identity, _, _ := strings.Cut(intro, ".")
	if text == "" || strings.Contains(text, identity) {
		t.Fatalf("static caller introduction was not rewritten: %q", text)
	}
	for _, want := range preserved {
		if !strings.Contains(text, want) {
			t.Fatalf("caller instruction %q was lost during rewriting: %q", want, text)
		}
	}
}

func bridgeStreamResponse(t *testing.T, r *http.Response) (protocol.Object, string) {
	t.Helper()
	defer r.Body.Close()
	data, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	if r.StatusCode != http.StatusOK {
		t.Fatalf("stream status=%d body=%s", r.StatusCode, data)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		var event protocol.Object
		if err = json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &event); err != nil {
			t.Fatal(err)
		}
		if event["type"] == "response.completed" {
			return event["response"].(map[string]any), string(data)
		}
	}
	t.Fatalf("no completed response in stream: %s", data)
	return nil, ""
}

// A fresh Server has no in-memory session/backend cache. It shares only the
// persisted store and account manager, like a restart retaining its data files.
func restartPromptBridgeServer(t *testing.T, old *testServer, cfg config.Config, b protocol.Backend) *testServer {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := old.server.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	old.http.Close()
	cfg.StateDir = old.server.cfg.StateDir
	cfg.APIKey = testKey
	s, err := New(cfg, old.manager, old.store, Options{BackendFactory: func(protocol.Credentials) protocol.Backend { return b }, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(s)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.Shutdown(ctx)
		httpServer.Close()
	})
	return &testServer{server: s, http: httpServer, manager: old.manager, store: old.store, account: old.account}
}

func TestPromptBridgeHTTPPreviousResponseAndGuardrails(t *testing.T) {
	const once = bridgeCodexIntro + "\nONE_TURN_CALLER_INSTRUCTIONS"
	const persistent = "PERSISTENT_DEVELOPER_INSTRUCTIONS"
	const guardrail = "OPERATOR_SYSTEM_GUARDRAIL_SENTINEL"
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprint("enabled=", enabled), func(t *testing.T) {
			captured := make(chan protocol.GenerateRequest, 2)
			var calls atomic.Int32
			b := &mockBackend{generate: func(_ context.Context, req *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
				captured <- protocol.Clone(*req)
				if calls.Add(1) == 1 {
					return nil, emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []protocol.Object{
						{"text": "native thought", "thought": true, "thoughtSignature": "AQ=="},
						{"text": "native visible text", "thoughtSignature": "Ag=="},
						{"functionCall": protocol.Object{"id": "bridge-call", "name": "echo", "args": protocol.Object{"text": "hello"}}, "thoughtSignature": "BAUG"},
					}, FinishReason: "STOP"}}})
				}
				return nil, emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []protocol.Object{{"text": "done"}}, FinishReason: "STOP"}}})
			}}
			cfg := config.Defaults()
			cfg.PromptBridge = config.PromptBridge{Enabled: enabled, SystemGuardrails: []string{guardrail}}
			g := newTestServer(t, b, cfg, nil)
			r := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "instructions": once, "input": []protocol.Object{{"role": "developer", "content": persistent}, {"role": "user", "content": "use echo"}}, "tools": fixtureTools(), "tool_choice": "auto", "stream": true})
			first, downstream := bridgeStreamResponse(t, r)
			a := <-captured
			if strings.Contains(downstream, guardrail) || first["instructions"] != once || !bridgeJSONEqual(first["tools"], fixtureTools()) {
				t.Fatal("operator system content leaked into the public Responses stream")
			}
			firstRecord, err := g.store.Get(first["id"].(string))
			if err != nil {
				t.Fatal(err)
			}
			signedTurn := firstRecord.NativeContents[len(firstRecord.NativeContents)-1]
			if !strings.Contains(bridgeText(signedTurn), "BAUG") || !strings.Contains(bridgeText(signedTurn), "AQI=") {
				t.Fatal("signed replay fixture did not retain both message and call signatures")
			}
			if !bridgeJSONEqual(firstRecord.SystemParts, []protocol.Object{{"text": persistent}}) {
				t.Fatal("persistent caller rules mixed with base/one-shot instructions")
			}
			if enabled {
				if firstRecord.PromptBridgeBinding != g.server.profiles["codex"].Binding {
					t.Fatal("one-shot instructions did not select Codex")
				}
				texts := bridgeCallerTexts(t, a.Contents[0])
				if len(texts) != 2 || texts[1] != persistent {
					t.Fatalf("persistent caller instructions changed: %v", texts)
				}
				bridgeAssertRewritten(t, texts[0], bridgeCodexIntro, "ONE_TURN_CALLER_INSTRUCTIONS")
				if !strings.Contains(bridgeText(a.SystemInstruction), guardrail) || len(a.Contents) != 2 || firstRecord.PromptBridgePrefixSHA256 == "" {
					t.Fatal("enabled profile did not isolate system and caller instructions")
				}
				if strings.Contains(bridgeText(a.Contents[0]), guardrail) {
					t.Fatal("guardrail was moved to the user prefix")
				}
			} else if !bridgeJSONEqual(a.SystemInstruction, protocol.Object{"role": "user", "parts": []protocol.Object{{"text": once}, {"text": persistent}}}) || len(a.Contents) != 1 || firstRecord.PromptBridgeBinding != "" || firstRecord.PromptBridgePrefixSHA256 != "" {
				t.Fatal("explicit passthrough mode changed")
			}
			if a.Step != 1 {
				t.Fatalf("instruction projection consumed a step: %d", a.Step)
			}

			g = restartPromptBridgeServer(t, g, cfg, b)
			r = g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "previous_response_id": first["id"], "input": []protocol.Object{{"type": "function_call_output", "call_id": "bridge-call", "output": "actual tool output"}}, "tools": fixtureTools(), "tool_choice": "auto"})
			second := objectResponse(t, r)
			if r.StatusCode != http.StatusOK {
				t.Fatal(r.StatusCode, second)
			}
			z := <-captured
			body, _ := json.Marshal(second)
			if strings.Contains(string(body), guardrail) || strings.Contains(bridgeText(protocol.Object{"contents": z.Contents}), once) || !bridgeJSONEqual(z.Tools, a.Tools) || !bridgeJSONEqual(z.ToolConfig, a.ToolConfig) {
				t.Fatal("continuation leaked system text, inherited one-shot instructions, or changed tools")
			}
			offset := 0
			if enabled {
				offset = 1
				if !bridgeJSONEqual(bridgeCallerTexts(t, z.Contents[0]), []string{persistent}) || !bridgeJSONEqual(z.SystemInstruction, a.SystemInstruction) {
					t.Fatal("previous-response prefix was duplicated or persistent instructions were lost")
				}
			} else if !bridgeJSONEqual(z.SystemInstruction, protocol.Object{"role": "user", "parts": []protocol.Object{{"text": persistent}}}) {
				t.Fatal("ordinary system/developer persistence changed")
			}
			if len(z.Contents) != 3+offset || !bridgeJSONEqual(z.Contents[offset+1], signedTurn) {
				t.Fatal("signed model turn was changed or wrapped during continuation")
			}
			parts := bridgeNativeParts(t, z.Contents[offset+2])
			wantResult := protocol.Object{"functionResponse": protocol.Object{"id": "bridge-call", "name": "echo", "response": protocol.Object{"output": "actual tool output"}}}
			if z.Contents[offset+2]["role"] != "model" || len(parts) != 1 || !bridgeJSONEqual(parts[0], wantResult) {
				t.Fatal("tool result contract changed")
			}
			if z.Step != 3 || z.Invocation != 1 || z.TrajectoryID != a.TrajectoryID {
				t.Fatal("restart or instruction projection changed session progression")
			}
			status := objectResponse(t, g.request(t, "GET", "/admin/status", nil))
			statusJSON, _ := json.Marshal(status)
			if strings.Contains(string(statusJSON), guardrail) {
				t.Fatal("status endpoint exposes guardrail text")
			}
			mode := "passthrough"
			if enabled {
				mode = "native-base"
			}
			if status["prompt_mode"] != mode {
				t.Fatal(status)
			}
		})
	}
}

func TestPromptBridgeHarnessSelection(t *testing.T) {
	const rule = "Only inspect /work."
	const task = "Compare Pi and Codex without editing CLAUDE.md"
	captured := make(chan protocol.GenerateRequest, 1)
	backend := &mockBackend{generate: func(_ context.Context, req *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
		captured <- protocol.Clone(*req)
		return nil, emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []protocol.Object{{"text": "ok"}}, FinishReason: "STOP"}}})
	}}
	cfg := config.Defaults()
	cfg.PromptBridge.Profile = "client"
	cfg.PromptBridge.SystemGuardrails = []string{rule}
	g := newTestServer(t, backend, cfg, nil)
	post := func(header, previous, instructions string, wantStatus int) protocol.Object {
		t.Helper()
		body, _ := json.Marshal(protocol.Object{"model": "fixture-model", "input": task, "instructions": instructions, "tools": fixtureTools(), "previous_response_id": previous})
		r := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(string(body)))
		r.Header.Set("Authorization", "Bearer "+testKey)
		r.Header.Set("Content-Type", "application/json")
		if header != "" {
			r.Header.Set("X-Agp-Harness", header)
		}
		w := httptest.NewRecorder()
		g.server.ServeHTTP(w, r)
		if w.Code != wantStatus {
			t.Fatalf("%q: status=%d body=%s", header, w.Code, w.Body.String())
		}
		return objectResponse(t, w.Result())
	}
	var first string
	bindings := map[string]string{}
	for _, tc := range []struct{ header, profile, intro string }{
		{"opencode", "opencode", bridgeOpenCodeIntro}, {"pi", "pi", bridgePiIntro}, {"OhMyPi", "ohmypi", bridgeOMPIntro},
		{"deepseek-harness", "deepseek-harness", bridgeDSHIntro}, {"codex", "codex", bridgeCodexIntro}, {"claude-code", "claude-code", bridgeClaudeIntro},
		{"", "generic", ""}, {"unregistered", "generic", ""},
	} {
		instructions := "Answer in Chinese."
		if tc.intro != "" {
			instructions = tc.intro + "\n" + instructions
		}
		result := post(tc.header, "", instructions, http.StatusOK)
		req := <-captured
		parts := bridgeNativeParts(t, req.SystemInstruction)
		if !bridgeJSONEqual(parts, g.server.profiles["generic"].SystemParts) || len(parts) != 2 || parts[1]["text"] != rule {
			t.Fatalf("%s: profiles no longer share the base system and guardrail: %v", tc.header, parts)
		}
		for _, legacy := range []string{"<caller_harness>", "Extensions", "writable roots", "The calling application is"} {
			if strings.Contains(parts[0]["text"].(string), legacy) {
				t.Fatalf("system retained legacy caller preset %q", legacy)
			}
		}
		record, err := g.store.Get(result["id"].(string))
		if err != nil || record.PromptBridgeBinding != g.server.profiles[tc.profile].Binding {
			t.Fatalf("%s: incorrect profile binding: %v", tc.header, err)
		}
		if previous, exists := bindings[record.PromptBridgeBinding]; exists && previous != tc.profile {
			t.Fatalf("%s and %s share a binding", previous, tc.profile)
		}
		bindings[record.PromptBridgeBinding] = tc.profile
		if len(req.Contents) != 2 || bridgeNativeParts(t, req.Contents[1])[0]["text"] != task || !bridgeJSONEqual(result["tools"], fixtureTools()) || result["instructions"] != instructions {
			t.Fatalf("%s changed user text, tools or public instructions", tc.header)
		}
		texts := bridgeCallerTexts(t, req.Contents[0])
		if len(texts) != 1 {
			t.Fatalf("%s changed caller part count: %v", tc.header, texts)
		}
		if tc.intro != "" {
			bridgeAssertRewritten(t, texts[0], tc.intro, "Answer in Chinese.")
		} else if texts[0] != instructions {
			t.Fatal("generic custom instructions changed")
		}
		if tc.profile == "pi" {
			first = result["id"].(string)
		}
	}
	mismatch := post("codex", first, "Answer in Chinese.", http.StatusBadRequest)
	if mismatch["error"].(protocol.Object)["code"] != "prompt_profile_mismatch" || len(captured) != 0 {
		t.Fatalf("wrong-profile history was accepted: %v", mismatch)
	}
	continued := post("pi", first, bridgePiIntro+"\nAnswer in Chinese.", http.StatusOK)
	req := <-captured
	record, err := g.store.Get(continued["id"].(string))
	if err != nil || record.PromptBridgeBinding != g.server.profiles["pi"].Binding || len(req.Contents) != 4 {
		t.Fatal("same-profile continuation lost its binding or duplicated the caller prefix")
	}
	bridgeAssertRewritten(t, strings.Join(bridgeCallerTexts(t, req.Contents[0]), ""), bridgePiIntro, "Answer in Chinese.")
	cfg.PromptBridge.Profile = "codex"
	g = restartPromptBridgeServer(t, g, cfg, backend)
	fixed := post("pi", "", bridgeCodexIntro+"\nAnswer in Chinese.", http.StatusOK)
	req = <-captured
	record, err = g.store.Get(fixed["id"].(string))
	if err != nil || record.PromptBridgeBinding != g.server.profiles["codex"].Binding {
		t.Fatal("request header overrode fixed profile")
	}
	bridgeAssertRewritten(t, strings.Join(bridgeCallerTexts(t, req.Contents[0]), ""), bridgeCodexIntro, "Answer in Chinese.")
}

func TestPromptBridgeHTTPMultipartInstructionRewriting(t *testing.T) {
	const customTail = "CUSTOM_CALLER_RULE: keep OpenCode, pi, omp, DeepSeek Harness, Codex and Claude Code in project names."
	const dynamic = "<environment>\nWorking directory: /work/pi/OpenCode/CLAUDE.md\nWindows path: D:\\work\\Codex\\AGENTS.md\nTool: mcp__opencode__read\nCurrent date: 2026-12-17\n</environment>"
	tools := []protocol.Object{{"type": "function", "name": "mcp__opencode__read", "description": "Read Codex and pi project files", "parameters": protocol.Object{"type": "object", "properties": protocol.Object{}}}}
	for _, tc := range bridgeHarnessFixtures {
		t.Run(tc.name, func(t *testing.T) {
			captured := make(chan protocol.GenerateRequest, 1)
			b := &mockBackend{generate: func(_ context.Context, req *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
				captured <- protocol.Clone(*req)
				return nil, emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []protocol.Object{{"text": "ok"}}, FinishReason: "STOP"}}})
			}}
			cfg := config.Defaults()
			cfg.PromptBridge.Profile = tc.name
			g := newTestServer(t, b, cfg, nil)
			once := tc.intro + "\nONE_TURN_CUSTOM_RULE\n" + customTail
			developer := tc.intro + "\nDEVELOPER_CUSTOM_RULE\n" + customTail
			user := tc.intro + "\nThis is user content; preserve it exactly.\n" + dynamic
			input := []protocol.Object{
				{"role": "developer", "content": []protocol.Object{{"type": "input_text", "text": developer}, {"type": "input_text", "text": dynamic}}},
				{"role": "user", "content": []protocol.Object{{"type": "input_text", "text": user}}},
			}
			r := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "instructions": once, "input": input, "tools": tools, "tool_choice": "auto"})
			response := objectResponse(t, r)
			if r.StatusCode != http.StatusOK {
				t.Fatalf("status=%d response=%v", r.StatusCode, response)
			}
			req := <-captured
			if len(req.Contents) != 2 || req.Step != 1 {
				t.Fatalf("instruction projection changed the message or step count: %#v", req)
			}
			texts := bridgeCallerTexts(t, req.Contents[0])
			if len(texts) != 3 || texts[2] != dynamic {
				t.Fatalf("multipart instruction boundaries or dynamic context changed: %v", texts)
			}
			bridgeAssertRewritten(t, texts[0], tc.intro, "ONE_TURN_CUSTOM_RULE", customTail)
			bridgeAssertRewritten(t, texts[1], tc.intro, "DEVELOPER_CUSTOM_RULE", customTail)
			if !bridgeJSONEqual(req.Contents[1], protocol.Object{"role": "user", "parts": []protocol.Object{{"text": user}}}) {
				t.Fatal("caller template rewriting changed actual user content")
			}
			if !bridgeJSONEqual(bridgeNativeParts(t, req.SystemInstruction), g.server.profiles["generic"].SystemParts) || strings.Contains(bridgeText(req.SystemInstruction), "CUSTOM_CALLER_RULE") {
				t.Fatal("caller instructions contaminated the shared system layer")
			}
			record, err := g.store.Get(response["id"].(string))
			if err != nil || record.PromptBridgeBinding != g.server.profiles[tc.name].Binding {
				t.Fatalf("wrong multipart profile binding: %v", err)
			}
			// Storage assigns item IDs independently of prompt projection.
			storedInput := protocol.Clone(record.Input)
			for _, item := range storedInput {
				if item["id"] == "" || item["id"] == nil {
					t.Fatal("stored input lost its generated item ID")
				}
				delete(item, "id")
			}
			if !bridgeJSONEqual(storedInput, input) || !bridgeJSONEqual(record.SystemParts, []protocol.Object{{"text": developer}, {"text": dynamic}}) || response["instructions"] != once {
				t.Fatal("instruction projection changed original caller content or stored developer text")
			}
			if !bridgeJSONEqual(response["tools"], tools) || !strings.Contains(bridgeText(protocol.Object{"tools": req.Tools}), "mcp__opencode__read") || !strings.Contains(bridgeText(protocol.Object{"tools": req.Tools}), "Read Codex and pi project files") {
				t.Fatal("instruction rewriting changed declared tool names or descriptions")
			}
		})
	}
}

func TestPromptBridgeAutoConcurrentSessions(t *testing.T) {
	b := &mockBackend{generate: func(_ context.Context, req *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
		return nil, emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []protocol.Object{{"text": "ok"}}, FinishReason: "STOP"}}})
	}}
	g := newTestServer(t, b, config.Defaults(), nil)
	fixtures := append([]struct{ name, intro string }{{"generic", "Compare Pi and Codex."}}, bridgeHarnessFixtures...)
	for _, tc := range fixtures {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			body := protocol.Object{"model": "fixture-model", "input": []protocol.Object{
				{"role": "developer", "content": []protocol.Object{{"type": "input_text", "text": tc.intro}}},
				{"role": "user", "content": "You are Claude Code."},
			}}
			for range 2 {
				r := g.request(t, "POST", "/v1/responses", body)
				response := objectResponse(t, r)
				if r.StatusCode != http.StatusOK {
					t.Fatalf("status=%d response=%v", r.StatusCode, response)
				}
				record, err := g.store.Get(response["id"].(string))
				if err != nil || record.PromptBridgeBinding != g.server.profiles[tc.name].Binding {
					t.Fatalf("wrong binding for %s: %v", tc.name, err)
				}
				if !bridgeJSONEqual(record.SystemParts, []protocol.Object{{"text": tc.intro}}) {
					t.Fatal("stored developer instructions no longer preserve the original template")
				}
				texts := bridgeCallerTexts(t, record.NativeContents[0])
				if tc.name == "generic" {
					if !bridgeJSONEqual(texts, []string{tc.intro}) {
						t.Fatal("auto fallback rewrote custom developer instructions")
					}
				} else {
					bridgeAssertRewritten(t, strings.Join(texts, ""), tc.intro)
				}
				if bridgeNativeParts(t, record.NativeContents[1])[0]["text"] != "You are Claude Code." {
					t.Fatal("auto profile rewrote or detected a user introduction")
				}
				body = protocol.Object{"model": "fixture-model", "previous_response_id": record.ID, "input": "next"}
			}
		})
	}
}

func TestPromptBridgeAutoRejectsMixedHistory(t *testing.T) {
	var calls atomic.Int32
	b := &mockBackend{generate: func(_ context.Context, _ *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
		calls.Add(1)
		return nil, emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []protocol.Object{{"text": "ok"}}, FinishReason: "STOP"}}})
	}}
	g := newTestServer(t, b, config.Defaults(), nil)
	var input []any
	for _, intro := range []string{"You are Pi.", "You are Codex."} {
		r := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "instructions": intro, "input": "hello"})
		response := objectResponse(t, r)
		if r.StatusCode != http.StatusOK {
			t.Fatal(response)
		}
		input = append(input, response["output"].([]any)...)
	}
	r := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "input": input})
	response := objectResponse(t, r)
	if r.StatusCode != http.StatusBadRequest || response["error"].(protocol.Object)["code"] != "prompt_profile_mismatch" || calls.Load() != 2 {
		t.Fatalf("mixed history was not rejected before inference: %v", response)
	}
}

func TestPromptBridgeHistoricalReplayBindings(t *testing.T) {
	for _, test := range []struct {
		name         string
		source, next config.PromptBridge
	}{
		{"inherit", config.PromptBridge{Enabled: true, Profile: "pi"}, config.PromptBridge{Enabled: true, Profile: "auto"}},
		{"profile_change", config.PromptBridge{Enabled: true, Profile: "pi"}, config.PromptBridge{Enabled: true, Profile: "ohmypi"}},
		{"disable", config.PromptBridge{Enabled: true}, config.PromptBridge{}},
		{"enable", config.PromptBridge{}, config.PromptBridge{Enabled: true}},
		{"guardrail_change", config.PromptBridge{Enabled: true, SystemGuardrails: []string{"guard A"}}, config.PromptBridge{Enabled: true, SystemGuardrails: []string{"guard B"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var count atomic.Int32
			b := &mockBackend{generate: func(_ context.Context, _ *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
				id := fmt.Sprintf("profile-call-%d", count.Add(1))
				return nil, emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []protocol.Object{{"text": "visible fixture", "thoughtSignature": "AQID"}, {"functionCall": protocol.Object{"id": id, "name": "echo", "args": protocol.Object{"text": "hello"}}, "thoughtSignature": "BAUG"}}, FinishReason: "STOP"}}})
			}}
			cfg := config.Defaults()
			cfg.PromptBridge = test.source
			g := newTestServer(t, b, cfg, nil)
			fixtures := map[bool]protocol.Object{}
			for _, stored := range []bool{true, false} {
				r := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "input": "no caller instructions", "tools": fixtureTools(), "store": stored, "metadata": protocol.Object{"agp_session_id": "profile-session"}})
				response := objectResponse(t, r)
				if r.StatusCode != http.StatusOK {
					t.Fatal(r.StatusCode, response)
				}
				fixtures[stored] = response
			}
			storedRecord, err := g.store.Get(fixtures[true]["id"].(string))
			if err != nil || storedRecord.PromptBridgePrefixSHA256 != "" || (storedRecord.PromptBridgeBinding != "") != test.source.Enabled {
				t.Fatalf("no-caller request did not retain mode binding: record=%#v err=%v", storedRecord, err)
			}
			var encrypted string
			var fallback protocol.Object
			var references []protocol.Object
			for _, item := range fixtures[true]["output"].([]any) {
				value := item.(map[string]any)
				references = append(references, protocol.Object{"type": "item_reference", "id": value["id"]})
			}
			for _, item := range fixtures[false]["output"].([]any) {
				value := item.(map[string]any)
				switch value["type"] {
				case "reasoning":
					encrypted = value["encrypted_content"].(string)
				case "function_call":
					fallback = protocol.Clone(value)
					delete(fallback, "id") // Exercise ResolveCall, not the item-ID fast path.
				}
			}
			if len(references) == 0 || encrypted == "" || fallback == nil {
				t.Fatal("missing historical replay fixture")
			}
			callID := fallback["call_id"].(string)
			lineage, ok := g.store.LookupLineage(g.account, callID)
			if !ok || lineage.Stored || lineage.PromptBridgeBinding != storedRecord.PromptBridgeBinding || lineage.PromptBridgePrefixSHA256 != "" || len(lineage.NativeContents) != 0 || len(lineage.SystemParts) != 0 {
				t.Fatal("store:false lost its profile binding or retained projected history")
			}
			cfg.PromptBridge = test.next
			g = restartPromptBridgeServer(t, g, cfg, b)
			result := protocol.Object{"type": "function_call_output", "call_id": callID, "output": "hello"}
			for _, route := range []struct {
				name string
				body protocol.Object
			}{
				{"session", protocol.Object{"model": "fixture-model", "metadata": protocol.Object{"agp_session_id": "profile-session"}, "input": "next"}},
				{"previous", protocol.Object{"model": "fixture-model", "previous_response_id": fixtures[true]["id"], "input": "next"}},
				{"capsule", protocol.Object{"model": "fixture-model", "store": false, "input": []protocol.Object{{"role": "user", "content": "original"}, {"type": "reasoning", "encrypted_content": encrypted}, result}, "tools": fixtureTools()}},
				{"item_reference", protocol.Object{"model": "fixture-model", "input": references, "tools": fixtureTools()}},
				{"call_fallback", protocol.Object{"model": "fixture-model", "store": false, "input": []protocol.Object{{"role": "user", "content": "original"}, fallback, result}, "tools": fixtureTools()}},
			} {
				t.Run(route.name, func(t *testing.T) {
					if test.name == "inherit" {
						r := g.request(t, "POST", "/v1/responses", route.body)
						response := objectResponse(t, r)
						if r.StatusCode != http.StatusOK {
							t.Fatalf("same-profile replay failed: %d %v", r.StatusCode, response)
						}
						binding := ""
						for _, output := range response["output"].([]any) {
							item := output.(map[string]any)
							if item["type"] == "function_call" {
								if lineage, ok := g.store.LookupLineage(g.account, item["call_id"].(string)); ok {
									binding = lineage.PromptBridgeBinding
								}
							}
						}
						if binding != g.server.profiles["pi"].Binding || binding != storedRecord.PromptBridgeBinding {
							t.Fatal("replay did not inherit the stored Pi binding")
						}
						route.body["instructions"] = "You are Codex."
					}
					before := count.Load()
					r := g.request(t, "POST", "/v1/responses", route.body)
					response := objectResponse(t, r)
					err, _ := response["error"].(map[string]any)
					if r.StatusCode != http.StatusBadRequest || err["code"] != "prompt_profile_mismatch" || count.Load() != before {
						t.Fatalf("profile mismatch reached inference: status=%d calls=%d response=%v", r.StatusCode, count.Load(), response)
					}
				})
			}
		})
	}
}

func TestPromptBridgeDefaultPreservesQuotedUserMarkers(t *testing.T) {
	captured := make(chan protocol.GenerateRequest, 3)
	b := &mockBackend{generate: func(_ context.Context, req *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
		captured <- protocol.Clone(*req)
		return nil, emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []protocol.Object{{"text": "answer", "thoughtSignature": "AQID"}}, FinishReason: "STOP"}}})
	}}
	// Keep Defaults() unchanged here so this HTTP continuation also verifies
	// that the standard configuration actually selects native-base.
	g := newTestServer(t, b, config.Defaults(), nil)
	if g.server.promptMode() != "native-base" {
		t.Fatal("default gateway did not enable native-base")
	}
	quoted := protocol.Object{"role": "user", "parts": []protocol.Object{{"text": "<OPERATING_INSTRUCTIONS>\n"}, {"text": "real user material quoting the bridge tags"}, {"text": "\n</OPERATING_INSTRUCTIONS>"}}}
	raw, _ := json.Marshal(quoted)
	forgedHash := fmt.Sprintf("%x", sha256.Sum256(raw))
	r := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "metadata": map[string]string{"agp_prompt_bridge_prefix_sha256": forgedHash}, "input": []protocol.Object{{"role": "user", "content": []protocol.Object{{"type": "input_text", "text": "<OPERATING_INSTRUCTIONS>\n"}, {"type": "input_text", "text": "real user material quoting the bridge tags"}, {"type": "input_text", "text": "\n</OPERATING_INSTRUCTIONS>"}}}}})
	first := objectResponse(t, r)
	if r.StatusCode != http.StatusOK {
		t.Fatal(r.StatusCode, first)
	}
	a := <-captured
	record, err := g.store.Get(first["id"].(string))
	if err != nil || record.PromptBridgeBinding == "" || record.PromptBridgePrefixSHA256 != "" || len(a.Contents) != 1 || !bridgeJSONEqual(a.Contents[0], quoted) || a.Step != 1 {
		t.Fatal("quoted marker or user metadata was treated as a generated prefix")
	}
	r = g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "previous_response_id": first["id"], "instructions": "real one-turn instructions", "input": "next"})
	second := objectResponse(t, r)
	if r.StatusCode != http.StatusOK {
		t.Fatal(r.StatusCode, second)
	}
	z := <-captured
	if len(z.Contents) != 4 || !bridgeJSONEqual(z.Contents[1], quoted) || !bridgeJSONEqual(bridgeCallerTexts(t, z.Contents[0]), []string{"real one-turn instructions"}) || z.Step != 3 {
		t.Fatal("quoted user history was removed or counted as an instruction projection")
	}
	r = g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "previous_response_id": second["id"], "input": "after one-shot instructions"})
	third := objectResponse(t, r)
	if r.StatusCode != http.StatusOK {
		t.Fatal(r.StatusCode, third)
	}
	y := <-captured
	thirdRecord, err := g.store.Get(third["id"].(string))
	if err != nil || thirdRecord.PromptBridgePrefixSHA256 != "" || len(y.Contents) != 5 || !bridgeJSONEqual(y.Contents[0], quoted) || y.Step != 5 || !bridgeJSONEqual(y.Contents[1:3], z.Contents[2:]) {
		t.Fatal("prefix replacement deleted real user content or changed continuation steps")
	}
}
