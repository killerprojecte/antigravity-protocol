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
	"sync"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

type nativeControlExchange struct {
	Method   string          `json:"method"`
	Path     string          `json:"path"`
	Body     protocol.Object `json:"body"`
	Status   int             `json:"response_status"`
	Response protocol.Object `json:"response"`
}

type nativeControlAuditCase struct {
	Name     string `json:"name"`
	ExitCode int    `json:"exit_code"`
	Identity struct {
		Project string `json:"project_id"`
		Tier    string `json:"user_tier"`
	} `json:"imported_identity"`
	Prefix   []nativeControlExchange `json:"asserted_control_prefix"`
	Requests []nativeAuditRequest    `json:"requests"`
}

func readNativeControlAudit(t *testing.T) []nativeControlAuditCase {
	t.Helper()
	data, err := os.ReadFile("testdata/native-control-plane-1.5.28.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Cases []nativeControlAuditCase `json:"cases"`
	}
	if err = json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Cases) == 0 {
		t.Fatal("empty control fixture")
	}
	return fixture.Cases
}

// Replies are taken from the native trace, not regenerated from the adapter.
// Only the documented discovery/eligibility prefix is asserted; later native
// UI status refreshes are deliberately not represented as protocol necessities.
// The newly implemented Mendel lookup is allowed only after that exact prefix.
func nativeControlReplayServer(t *testing.T, tc nativeControlAuditCase) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	seen := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if seen == len(tc.Prefix) && r.Method == http.MethodPost && r.URL.Path == "/v1internal:listExperiments" {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{}`)
			return
		}
		if seen >= len(tc.Prefix) {
			t.Errorf("extra control request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		want := tc.Prefix[seen]
		seen++
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		var body protocol.Object
		if len(data) != 0 {
			if err = json.Unmarshal(data, &body); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
		}
		if r.Method != want.Method || r.URL.Path != want.Path || !reflect.DeepEqual(body, want.Body) {
			t.Errorf("control request %d differs: %s %s body=%v; original=%s %s body=%v", seen, r.Method, r.URL.Path, body, want.Method, want.Path, want.Body)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(want.Status)
		_ = json.NewEncoder(w).Encode(want.Response)
	}))
	t.Cleanup(func() {
		server.Close()
		mu.Lock()
		defer mu.Unlock()
		if seen != len(tc.Prefix) {
			t.Errorf("control prefix incomplete: got %d requests, original requires %d", seen, len(tc.Prefix))
		}
	})
	return server
}

func TestControlPlaneAgainstOriginalCLI(t *testing.T) {
	for _, tc := range readNativeControlAudit(t) {
		t.Run(tc.Name, func(t *testing.T) {
			server := nativeControlReplayServer(t, tc)
			creds := credentials()
			creds.id.ProjectID = tc.Identity.Project
			creds.id.QuotaProject = tc.Identity.Project
			creds.id.UserTier = tc.Identity.Tier
			creds.id.EntitlementUserTier = tc.Identity.Tier
			client := NewClient(creds, Options{BaseURL: server.URL, MaxRetries: -1})
			t.Cleanup(func() { _ = client.Close() })
			models, err := client.Models(context.Background())
			if tc.ExitCode != 0 {
				if err == nil {
					t.Fatal("native eligibility failed but gateway would allow inference")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(tc.Requests) != 0 {
				want := tc.Requests[0]
				model, ok := findNativeAuditModel(models, want.Model)
				if !ok {
					t.Fatalf("model %q missing after eligibility", want.Model)
				}
				selected, err := ResolveThinkingVariant(model, want.Model, "")
				if err != nil {
					t.Fatal(err)
				}
				req := testRequest()
				req.Model = selected
				raw, err := client.buildRequest(req, "")
				if err != nil {
					t.Fatal(err)
				}
				if got := decode(t, raw)["project"]; !reflect.DeepEqual(got, want.Project) {
					t.Fatalf("post-control inference project=%v, original=%v", got, want.Project)
				}
			}
			// load/current/paid tier and discovered project must not promote
			// themselves into native imported provenance for a later instance.
			id := creds.Identity()
			if id.QuotaProject != tc.Identity.Project || id.EntitlementUserTier != tc.Identity.Tier {
				t.Fatalf("discovery changed imported provenance: quota=%q entitlement=%q", id.QuotaProject, id.EntitlementUserTier)
			}
		})
	}
}

type nativeContextRefreshingCredentials struct {
	*testCredentials
	cleared bool
}

func (c *nativeContextRefreshingCredentials) Token(context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.cleared {
		c.id.ProjectID, c.id.QuotaProject, c.id.UserTier = "", "", ""
		c.id.EntitlementUserTier, c.id.Region = "", ""
		c.cleared = true
	}
	return "fixture-refreshed-access", nil
}

func TestImportedControlContextSurvivesRefreshOnlyInExistingInstance(t *testing.T) {
	cases := readNativeControlAudit(t)
	var cached, fresh nativeControlAuditCase
	for _, tc := range cases {
		if tc.Name == "control-cached-free" {
			cached = tc
		}
		if tc.Name == "control-fresh-free" {
			fresh = tc
		}
	}
	if cached.Name == "" || fresh.Name == "" {
		t.Fatal("native cached/fresh matrix missing")
	}
	creds := &nativeContextRefreshingCredentials{testCredentials: credentials()}
	creds.id.QuotaProject = "fixture-project"
	creds.id.EntitlementUserTier = "standard-tier"
	server := nativeControlReplayServer(t, cached)
	client := NewClient(creds, Options{BaseURL: server.URL, QuotaProject: "explicit-header-only", MaxRetries: -1})
	t.Cleanup(func() { _ = client.Close() })
	if _, err := client.Models(context.Background()); err != nil {
		t.Fatal(err)
	}
	if client.quotaProject != "explicit-header-only" || client.providerProject != "fixture-project" || client.entitlementTier != "standard-tier" {
		t.Fatal("header override or token refresh altered native provider snapshots")
	}
	if id := creds.Identity(); id.ProjectID != "fixture-project" || id.QuotaProject != "" || id.EntitlementUserTier != "" {
		t.Fatalf("discovery resurrected cleared native source metadata: %s", fmt.Sprint(id))
	}
	// Persisted discovered ProjectID remains useful for explicit static mode,
	// but a new native provider has no imported project/entitlement snapshot.
	server2 := nativeControlReplayServer(t, fresh)
	client2 := NewClient(creds, Options{BaseURL: server2.URL, MaxRetries: -1})
	t.Cleanup(func() { _ = client2.Close() })
	if _, err := client2.Models(context.Background()); err != nil {
		t.Fatal(err)
	}
	if client2.providerProject != "" || client2.entitlementTier != "" || client2.quotaProject != "" {
		t.Fatal("new instance reused metadata cleared by the earlier refresh")
	}
}
