package wire

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"github.com/killerprojecte/antigravity-protocol/internal/responses"
)

type nativeAuditRequest struct {
	Model              string          `json:"model"`
	Project            any             `json:"project"`
	ModelEnum          string          `json:"model_enum"`
	GenerationConfig   protocol.Object `json:"generation_config"`
	FirstParameterType any             `json:"first_function_parameters_type"`
}

type nativeCatalogAuditCase struct {
	Name       string               `json:"name"`
	Model      string               `json:"cli_model"`
	Effort     string               `json:"cli_effort"`
	ExitCode   int                  `json:"exit_code"`
	Load       protocol.Object      `json:"load_code_assist_response"`
	Catalog    protocol.Object      `json:"catalog"`
	Metadata   protocol.Object      `json:"native_model_metadata"`
	Limitation string               `json:"limitation"`
	Requests   []nativeAuditRequest `json:"requests"`
}

func readNativeCatalogAudit(t *testing.T, path string) []nativeCatalogAuditCase {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Cases []nativeCatalogAuditCase `json:"cases"`
	}
	if err = json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Cases) == 0 {
		t.Fatal("empty native fixture")
	}
	return fixture.Cases
}

func nativeAuditCatalogClient(t *testing.T, tc nativeCatalogAuditCase, extra []protocol.Model) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1internal:listExperiments":
			_ = json.NewEncoder(w).Encode(protocol.Object{})
		case "/v1internal:loadCodeAssist":
			_ = json.NewEncoder(w).Encode(tc.Load)
		case "/v1internal:fetchAvailableModels":
			_ = json.NewEncoder(w).Encode(tc.Catalog)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	client := NewClient(credentials(), Options{BaseURL: server.URL, MaxRetries: -1, Models: extra})
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func findNativeAuditModel(models []protocol.Model, requested string) (protocol.Model, bool) {
	for _, m := range models {
		if m.ID == requested {
			return m, true
		}
		for _, alias := range m.Aliases {
			if alias == requested {
				return m, true
			}
		}
	}
	return protocol.Model{}, false
}

func assertNativeAuditRequest(t *testing.T, client *Client, model protocol.Model, tc nativeCatalogAuditCase) {
	t.Helper()
	if len(tc.Requests) != 1 {
		t.Fatalf("expected one actual original inference; got %d", len(tc.Requests))
	}
	converted, err := responses.Convert(responses.Request{Model: tc.Model, Input: "fixture", Reasoning: protocol.Object{"effort": tc.Effort}}, responses.ConvertOptions{Model: model})
	if err != nil {
		t.Fatal(err)
	}
	// This minimal schema lets the test check the original whole-message enum
	// mode without retaining any native tools or prompts from the capture.
	converted.Native.Tools = []protocol.Object{{"functionDeclarations": []any{protocol.Object{"name": "fixture_tool", "parameters": protocol.Object{"type": "OBJECT"}}}}}
	raw, err := client.buildRequest(converted.Native, "")
	if err != nil {
		t.Fatal(err)
	}
	outer := decode(t, raw)
	inner := object(outer["request"])
	want := tc.Requests[0]
	if outer["model"] != want.Model || object(inner["labels"])["model_enum"] != want.ModelEnum || !reflect.DeepEqual(inner["generationConfig"], want.GenerationConfig) {
		t.Fatalf("native request mismatch: model=%v enum=%v generation=%v; want=%+v", outer["model"], object(inner["labels"])["model_enum"], inner["generationConfig"], want)
	}
	tools := array(inner["tools"])
	functions := array(object(tools[0])["functionDeclarations"])
	if got := object(object(functions[0])["parameters"])["type"]; !reflect.DeepEqual(got, want.FirstParameterType) {
		t.Fatalf("whole-message enum mode differs: type=%v want=%v", got, want.FirstParameterType)
	}
}

func TestSuppliedModelCatalogAgainstOriginalCLI(t *testing.T) {
	cases := readNativeCatalogAudit(t, "testdata/native-model-catalog-1.5.28.json")
	if len(cases) != 18 {
		t.Fatalf("supplied catalog coverage changed: %d", len(cases))
	}
	inferences, executorRejections := 0, 0
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			client := nativeAuditCatalogClient(t, tc, nil)
			models, err := client.Models(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			model, ok := findNativeAuditModel(models, tc.Model)
			if !ok {
				t.Fatalf("native model %q was lost", tc.Model)
			}
			model, err = ResolveThinkingVariant(model, tc.Model, tc.Effort)
			if err != nil {
				t.Fatal(err)
			}
			if model.ModelEnum != str(tc.Metadata["model"]) || model.MaxOutputTokens != int(number(tc.Metadata["maxOutputTokens"])) || model.MaxInputTokens != int(number(tc.Metadata["maxTokens"])) {
				t.Fatalf("native catalog metadata changed: %+v", model)
			}
			if tc.Limitation != "" {
				if tc.ExitCode == 0 || len(tc.Requests) != 0 {
					t.Fatal("executor rejection incorrectly counted as inference evidence")
				}
				executorRejections++
				t.Log("Metadata checked only: " + tc.Limitation)
				return
			}
			if tc.ExitCode != 0 {
				t.Fatalf("unexpected native failure %d", tc.ExitCode)
			}
			assertNativeAuditRequest(t, client, model, tc)
			inferences++
		})
	}
	if inferences != 17 || executorRejections != 1 {
		t.Fatalf("native evidence accounting: inference=%d rejected executor=%d", inferences, executorRejections)
	}
}

func TestGeneralModelSelectorAgainstOriginalCLI(t *testing.T) {
	for _, tc := range readNativeCatalogAudit(t, "testdata/native-model-selector-1.5.28.json") {
		t.Run(tc.Name, func(t *testing.T) {
			client := nativeAuditCatalogClient(t, tc, nil)
			models, err := client.Models(context.Background())
			if err != nil {
				if tc.ExitCode == 0 {
					t.Fatal(err)
				}
				return
			}
			model, ok := findNativeAuditModel(models, tc.Model)
			if !ok {
				if tc.ExitCode == 0 {
					t.Fatalf("accepted native selection %q was lost", tc.Model)
				}
				return
			}
			selected, err := ResolveThinkingVariant(model, tc.Model, tc.Effort)
			if tc.ExitCode != 0 {
				if err == nil {
					t.Fatalf("original CLI rejected %q effort %q but adapter selected %q", tc.Model, tc.Effort, selected.ID)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			assertNativeAuditRequest(t, client, selected, tc)
		})
	}
}

func TestNativeEffortCapabilityAndExplicitCatalogExtension(t *testing.T) {
	for _, tc := range readNativeCatalogAudit(t, "testdata/native-model-selector-1.5.28.json") {
		if tc.Name != "generic-family-medium" && tc.Name != "flat-flash-high" && tc.Name != "missing-agent-sort" {
			continue
		}
		t.Run(tc.Name, func(t *testing.T) {
			extra := []protocol.Model(nil)
			if tc.Name == "missing-agent-sort" {
				extra = []protocol.Model{{ID: "custom-model", SupportsThinking: true}}
			}
			client := nativeAuditCatalogClient(t, tc, extra)
			models, err := client.Models(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if len(extra) != 0 {
				if len(models) != 1 || models[0].ID != "custom-model" {
					t.Fatalf("explicit custom catalog was swallowed by native filtering: %+v", models)
				}
				if _, err = ResolveThinkingVariant(models[0], models[0].ID, "high"); err != nil {
					t.Fatal("explicit custom scalar extension disappeared:", err)
				}
				return
			}
			model, ok := findNativeAuditModel(models, tc.Model)
			if !ok {
				t.Fatal("model missing")
			}
			if tc.Name == "flat-flash-high" {
				if !model.SupportsThinking || SupportedThinkingEfforts(model) != nil {
					t.Fatal("thinking capability incorrectly advertised adjustable efforts")
				}
				return
			}
			if got := SupportedThinkingEfforts(model); !reflect.DeepEqual(got, []string{"low", "medium", "high", "xhigh"}) {
				t.Fatal(got)
			}
			selected, err := ResolveThinkingVariant(model, tc.Model, "medium")
			if err != nil {
				t.Fatal(err)
			}
			if got := SupportedThinkingEfforts(selected); !reflect.DeepEqual(got, []string{"medium"}) {
				t.Fatal("resolved native variant lost its fixed effort:", got)
			}
		})
	}
}
