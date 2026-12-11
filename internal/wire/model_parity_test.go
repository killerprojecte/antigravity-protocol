package wire

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

// These fixtures were extracted from fresh runs of the original executable,
// including deliberately misleading model names and a mixed-provider native
// planner/executor trajectory. The historical projection did not retain global
// agentModelSorts/default metadata, so this suite deliberately exercises model
// fields and emitted HTTP requests through an explicit static catalog. The new
// complete native catalog fixtures cover actual HTTP discovery and selection.
func TestNativeModelCatalogAndUsageParity(t *testing.T) {
	var fixture struct {
		Cases []struct {
			Name     string                     `json:"name"`
			Catalog  map[string]protocol.Object `json:"catalog"`
			Requests []struct {
				Model            string            `json:"model"`
				GenerationConfig protocol.Object   `json:"generation_config"`
				ModelUsage       map[string]string `json:"model_usage"`
			} `json:"requests"`
		} `json:"cases"`
	}
	raw, err := os.ReadFile("testdata/native-model-policy.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	for _, test := range fixture.Cases {
		t.Run(test.Name, func(t *testing.T) {
			captured := make(chan protocol.Object, len(test.Requests))
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1internal:streamGenerateContent":
					var body protocol.Object
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
						w.WriteHeader(400)
						return
					}
					captured <- body
					writeEvent(w, `{"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}}`)
				default:
					t.Error(r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer s.Close()
			var catalog []protocol.Model
			for id, metadata := range test.Catalog {
				catalog = append(catalog, modelFromNativeDetails(id, metadata))
			}
			c := NewClient(credentials(), Options{BaseURL: s.URL, MaxRetries: -1, SkipDiscovery: true, Models: catalog})
			models, err := c.Models(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			byID := map[string]protocol.Model{}
			for _, model := range models {
				byID[model.ID] = model
				for _, alias := range model.Aliases {
					byID[alias] = model
				}
			}
			var previous map[string]string
			for i, expected := range test.Requests {
				req := testRequest()
				req.Model, err = ResolveThinkingVariant(byID[expected.Model], expected.Model, "")
				if err != nil {
					t.Fatal(err)
				}
				req.GenerationConfig = nil
				req.Invocation = int32(i)
				req.Labels = ModelUsageLabels(req.Model, previous)
				previous = req.Labels
				if _, err = c.Generate(context.Background(), req, func(protocol.Chunk) error { return nil }); err != nil {
					t.Fatal(err)
				}
				body := <-captured
				inner := object(body["request"])
				if got := object(inner["generationConfig"]); !reflect.DeepEqual(got, expected.GenerationConfig) {
					t.Fatalf("request %d generation config=%v; original=%v", i, got, expected.GenerationConfig)
				}
				labels := object(inner["labels"])
				for key, value := range expected.ModelUsage {
					if labels[key] != value {
						t.Errorf("request %d %s=%v; original=%s", i, key, labels[key], value)
					}
				}
				if body["model"] != expected.Model {
					t.Errorf("model=%v; original=%s", body["model"], expected.Model)
				}
			}
		})
	}
}

func TestNativeModelUsageMissingHistoricalLabels(t *testing.T) {
	google := protocol.Model{Raw: protocol.Object{"apiProvider": "API_PROVIDER_INTERNAL", "modelProvider": "MODEL_PROVIDER_GOOGLE"}}
	fresh := ModelUsageLabels(google, nil)
	for key, value := range fresh {
		if value != "false" {
			t.Errorf("fresh %s=%s", key, value)
		}
	}
	prior := map[string]string{"unrelated": "retained"}
	got := ModelUsageLabels(google, prior)
	if got["used_claude"] != "false" || got["used_claude_conservative"] != "true" || got["used_non_gemini_model"] != "true" {
		t.Fatal(got)
	}
	if len(prior) != 1 || prior["unrelated"] != "retained" {
		t.Fatal("model usage helper mutated historical metadata")
	}
	// Wire enum numbers, including ProtoJSON's numeric form, have identical
	// semantics to the named provider values used by ordinary discovery.
	got = ModelUsageLabels(protocol.Model{Raw: protocol.Object{"apiProvider": float64(26), "modelProvider": float64(3)}}, fresh)
	for key, value := range got {
		if value != "true" {
			t.Errorf("numeric provider %s=%s", key, value)
		}
	}
}

func TestNativeGeminiTargetPolicy(t *testing.T) {
	for _, test := range []struct {
		name, id, api, provider string
		want                    bool
	}{
		{"unspecified", "opaque-model", "API_PROVIDER_UNSPECIFIED", "MODEL_PROVIDER_UNSPECIFIED", true},
		{"internal", "opaque-model", "API_PROVIDER_INTERNAL", "MODEL_PROVIDER_ANTIGRAVITY", true},
		{"vertex", "opaque-model", "API_PROVIDER_GOOGLE_VERTEX", "MODEL_PROVIDER_GOOGLE", true},
		{"gemini", "opaque-model", "API_PROVIDER_GOOGLE_GEMINI", "MODEL_PROVIDER_GOOGLE", true},
		{"evergreen", "opaque-model", "API_PROVIDER_GOOGLE_EVERGREEN", "MODEL_PROVIDER_GOOGLE", true},
		{"anthropic_override", "gemini-looking", "API_PROVIDER_ANTHROPIC_VERTEX", "MODEL_PROVIDER_GOOGLE", false},
		{"openai_override", "gemini-looking", "API_PROVIDER_OPENAI_VERTEX", "MODEL_PROVIDER_GOOGLE", false},
		{"responses_override", "gemini-looking", "API_PROVIDER_OPENAI_RESPONSES_VERTEX", "MODEL_PROVIDER_GOOGLE", false},
		{"non_google_model", "gemini-looking", "API_PROVIDER_INTERNAL", "MODEL_PROVIDER_OPENAI", false},
		{"future_api_provider", "gemini-looking", "99", "4", false},
		{"numeric_google", "opaque-model", "24", "4", true},
		{"name_override", " models/Claude-test ", "API_PROVIDER_INTERNAL", "MODEL_PROVIDER_GOOGLE", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := nativeGeminiTarget(test.id, protocol.Object{"apiProvider": test.api, "modelProvider": test.provider}); got != test.want {
				t.Errorf("target=%t; want %t", got, test.want)
			}
		})
	}
	for _, name := range []string{"fable-v1", "opus-v1", "sonnet-v1", "haiku-v1", "gpt-v1", "o1-v1", "o3-v1", "o4-v1", "glm-v1", "kimi-v1", "anthropic/custom", "root/anthropic/custom", "openai/custom", "root/openai/custom"} {
		if nativeGeminiTarget("gemini-looking", protocol.Object{"chatModelName": name, "modelProvider": "MODEL_PROVIDER_GOOGLE"}) {
			t.Errorf("native provider name exclusion lost for %q", name)
		}
	}
}

func TestNativeDefaultPreservesExplicitMaximum(t *testing.T) {
	req := testRequest()
	req.Model.MaxOutputTokens = 0
	req.GenerationConfig = protocol.Object{"maxOutputTokens": 23}
	if got := object(nativeInner(req)["generationConfig"])["maxOutputTokens"]; number(got) != 23 {
		t.Fatalf("explicit caller maximum overwritten: %v", got)
	}
}

type refreshingQuotaCredentials struct{ *testCredentials }

func (c *refreshingQuotaCredentials) Token(context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.id.ProjectID = ""
	c.id.QuotaProject = ""
	return "refreshed-token", nil
}

func TestNativeQuotaProjectSnapshotSurvivesRefresh(t *testing.T) {
	for _, explicit := range []string{"", "explicit-quota"} {
		t.Run("override="+explicit, func(t *testing.T) {
			headers := make(chan string, 2)
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				headers <- r.Header.Get("X-Goog-User-Project")
				fmt.Fprint(w, `{}`)
			}))
			defer s.Close()
			source := &refreshingQuotaCredentials{credentials()}
			source.id.QuotaProject = "imported-native-project"
			client := NewClient(source, Options{BaseURL: s.URL, QuotaProject: explicit})
			resp, err := client.do(context.Background(), http.MethodPost, s.URL+"/v1internal:loadCodeAssist", []byte(`{}`), false)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			want := "imported-native-project"
			if explicit != "" {
				want = explicit
			}
			if got := <-headers; got != want {
				t.Fatalf("post-refresh quota header=%q; want initial snapshot %q", got, want)
			}
			// New eligibility data is a body project, not an imported quota
			// project. A new provider after this refresh must not resurrect it.
			id := source.Identity()
			id.ProjectID = "discovered-project"
			_ = source.UpdateIdentity(context.Background(), id)
			restarted := NewClient(source, Options{BaseURL: s.URL})
			resp, err = restarted.do(context.Background(), http.MethodPost, s.URL+"/v1internal:loadCodeAssist", []byte(`{}`), false)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if got := <-headers; got != "" {
				t.Fatalf("discovered body project became a quota header: %q", got)
			}
		})
	}
}
