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

// Reuse the original executable's actual catalog inputs as well as its observed
// outcomes, exercising HTTP discovery rather than constructing resolver state.
func TestHydrogenSelectionMatchesOriginalCLI(t *testing.T) {
	testModelSelectionFixture(t, "native-hydrogen-selection-1.5.28.json")
}

func TestFamilyDefaultsMatchOriginalCLI1531(t *testing.T) {
	testModelSelectionFixture(t, "native-family-defaults-1.5.31.json")
}

func testModelSelectionFixture(t *testing.T, filename string) {
	t.Helper()
	var fixture struct {
		Catalog map[string]protocol.Object `json:"catalog_model_metadata"`
		Cases   []struct {
			Name            string          `json:"name"`
			Model           string          `json:"cli_model"`
			Effort          string          `json:"cli_effort"`
			CatalogIDs      []string        `json:"catalog_model_ids"`
			CatalogDefault  string          `json:"catalog_default_agent_model_id"`
			CatalogSorts    []any           `json:"catalog_agent_model_sorts"`
			CatalogGroups   protocol.Object `json:"catalog_grouped_models"`
			CatalogDisabled []string        `json:"catalog_disabled_model_ids"`
			ExitCode        int             `json:"exit_code"`
			Requests        []struct {
				Model            string          `json:"model"`
				ModelEnum        string          `json:"model_enum"`
				GenerationConfig protocol.Object `json:"generationConfig"`
			} `json:"requests"`
		} `json:"cases"`
	}
	data, err := os.ReadFile("testdata/" + filename)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Cases) == 0 {
		t.Fatal("original selection fixtures are empty")
	}
	for _, tc := range fixture.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			catalog := protocol.Object{}
			for _, id := range tc.CatalogIDs {
				metadata, ok := fixture.Catalog[id]
				if !ok {
					t.Fatalf("missing original catalog metadata for %q", id)
				}
				catalog[id] = protocol.Clone(metadata)
			}
			for _, id := range tc.CatalogDisabled {
				object(catalog[id])["disabled"] = true
			}
			body := protocol.Object{"models": catalog, "agentModelSorts": tc.CatalogSorts}
			if tc.CatalogGroups != nil {
				body["groupedModels"] = tc.CatalogGroups
			}
			if tc.CatalogDefault != "" {
				body["defaultAgentModelId"] = tc.CatalogDefault
			}
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/v1internal:listExperiments":
					_ = json.NewEncoder(w).Encode(protocol.Object{})
				case "/v1internal:loadCodeAssist":
					_ = json.NewEncoder(w).Encode(protocol.Object{
						"cloudaicompanionProject": "fixture-project",
						"currentTier":             protocol.Object{"id": "standard-tier", "name": "Fixture", "isDefault": true},
						"allowedTiers":            []any{protocol.Object{"id": "standard-tier", "name": "Fixture", "isDefault": true}},
						"paidTier":                protocol.Object{"id": "g1-pro-tier", "name": "Fixture Pro"},
					})
				case "/v1internal:fetchAvailableModels":
					_ = json.NewEncoder(w).Encode(body)
				default:
					t.Errorf("unexpected control-plane request: %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer upstream.Close()
			client := NewClient(credentials(), Options{BaseURL: upstream.URL})
			defer client.Close()
			models, err := client.Models(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			var model protocol.Model
			for _, m := range models {
				matches := m.ID == tc.Model
				for _, alias := range m.Aliases {
					matches = matches || alias == tc.Model
				}
				if matches {
					model = m
					break
				}
			}
			if model.ID == "" {
				t.Fatalf("public model or native alias %q was lost", tc.Model)
			}
			selected, err := ResolveThinkingVariant(model, tc.Model, tc.Effort)
			if tc.ExitCode != 0 {
				if err == nil {
					t.Fatalf("original CLI rejected this selection, gateway routed to %q", selected.ID)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(tc.Requests) != 1 || selected.ID != tc.Requests[0].Model {
				t.Fatalf("original selection differs: selected=%q requests=%v", selected.ID, tc.Requests)
			}
			converted, err := responses.Convert(responses.Request{
				Model: tc.Model, Input: "fixture", Reasoning: protocol.Object{"effort": tc.Effort},
			}, responses.ConvertOptions{Model: selected})
			if err != nil {
				t.Fatal(err)
			}
			raw, err := client.buildRequest(converted.Native, "")
			if err != nil {
				t.Fatal(err)
			}
			outer := decode(t, raw)
			inner := object(outer["request"])
			want := tc.Requests[0]
			if outer["model"] != want.Model || object(inner["labels"])["model_enum"] != want.ModelEnum || !reflect.DeepEqual(inner["generationConfig"], want.GenerationConfig) {
				t.Fatalf("original request differs: model=%v labels=%v generationConfig=%v", outer["model"], inner["labels"], inner["generationConfig"])
			}
		})
	}
}

func TestHydrogenDeprecatedAliasPreservesSelectedVariant(t *testing.T) {
	low := hydrogenVariant("gemini-4-hydrogen-low", "MODEL_PLACEHOLDER_M527", 1)
	low.Aliases = []string{"legacy-hydrogen-low"}
	models := collapseHydrogenVariants([]protocol.Model{low,
		hydrogenVariant("gemini-4-hydrogen-high", "MODEL_PLACEHOLDER_M525", 3),
	}, "gemini-4-hydrogen-high")
	if len(models) != 1 {
		t.Fatalf("aliases must not create extra public entries: %#v", models)
	}
	for _, requested := range []string{low.ID, low.Aliases[0]} {
		present := false
		for _, alias := range models[0].Aliases {
			present = present || alias == requested
		}
		if !present {
			t.Fatalf("variant alias %q disappeared", requested)
		}
		for _, effort := range []string{"", "low"} {
			selected, err := ResolveThinkingVariant(models[0], requested, effort)
			if err != nil || selected.ID != low.ID || selected.ThinkingLevel != 1 {
				t.Fatalf("alias %q changed the selected variant: %#v error=%v", requested, selected, err)
			}
		}
		if _, err := ResolveThinkingVariant(models[0], requested, "high"); err == nil {
			t.Fatalf("conflicting effort silently rerouted alias %q", requested)
		}
	}
}
