package gateway

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/config"
	"github.com/killerprojecte/antigravity-protocol/internal/state"
)

func TestUsageAdminFiltersAndPricing(t *testing.T) {
	g := newTestServer(t, nil, config.Defaults(), nil)
	for _, query := range []string{"from=1&to=1", "from=oops", "to=bad", "tz=bad/zone", "step=week", "pool=other"} {
		resp := g.request(t, "GET", "/admin/usage?"+query, nil)
		resp.Body.Close()
		if resp.StatusCode != 400 {
			t.Fatalf("invalid query %q returned %d", query, resp.StatusCode)
		}
	}
	url := "/admin/usage?from=3600&to=10800&step=hour&tz=Asia%2FShanghai"
	empty := objectResponse(t, g.request(t, "GET", url, nil))
	if len(empty["points"].([]any)) != 2 || len(empty["models"].([]any)) != 0 {
		t.Fatalf("empty series: %v", empty)
	}
	for i, model := range []string{"gemini-3.5-flash", "gemini-3.5-flash", "other", "claude-opus-4-6", "gemini-3.5-flash"} {
		if err := g.store.RecordUsage(state.UsageEvent{ID: "id", At: time.Unix(3600, 0), Account: fmt.Sprint(i), Model: model, Input: 100, Read: 25}); err != nil {
			t.Fatal(err)
		}
	}
	result := objectResponse(t, g.request(t, "GET", url+"&account=0&account=1&account=3&pool=Gemini", nil))
	total := result["total"].(map[string]any)
	if total["requests"] != 2.0 || total["input"] != 200.0 || total["write"] != nil || total["missing"] != 2.0 || total["read"] != 50.0 {
		t.Fatalf("filters: %v", result)
	}
	unmapped := objectResponse(t, g.request(t, "GET", url+"&pool=Unknown", nil))
	if unmapped["total"].(map[string]any)["requests"] != 1.0 {
		t.Fatalf("unknown pool: %v", unmapped)
	}
	resp := g.request(t, "POST", "/admin/pricing/reprice", nil)
	resp.Body.Close()
	if resp.StatusCode != 202 {
		t.Fatalf("reprice: %d", resp.StatusCode)
	}
	g.server.workers.Wait()
	status := objectResponse(t, g.request(t, "GET", "/admin/pricing", nil))
	if status["pending"] != 5.0 || status["job"].(map[string]any)["skipped"] != 5.0 || len(status["prices"].([]any)) != 0 {
		t.Fatalf("empty catalog: %v", status)
	}
	catalog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("credentials forwarded to price publisher")
		}
		if r.URL.Path != "/api.json" {
			w.WriteHeader(503)
			return
		}
		fmt.Fprint(w, `{"anthropic":{"models":{"claude-opus-4-6":{"cost":{"input":5,"output":25,"cache_read":0.5}}}},"google":{"models":{"gemini-3.5-flash":{"cost":{"input":1,"output":9,"cache_read":0.1}}}}}`)
	}))
	defer catalog.Close()
	if err := g.server.refreshPrices(catalog.URL + "/api.json"); err != nil {
		t.Fatal(err)
	}
	g.server.workers.Wait()
	if err := g.server.refreshPrices(catalog.URL + "/failed"); err == nil {
		t.Fatal("accepted failed download")
	}
	status = objectResponse(t, g.request(t, "GET", "/admin/pricing", nil))
	if status["pending"] != 1.0 || status["job"].(map[string]any)["priced"] != 4.0 || len(status["prices"].([]any)) != 2 || status["updated_at"].(float64) <= 0 {
		t.Fatalf("stored pricing: %v", status)
	}
	result = objectResponse(t, g.request(t, "GET", url, nil))
	total = result["total"].(map[string]any)
	if total["requests"] != 5.0 || total["cost"].(float64) <= 0 || total["missing"] != 1.0 {
		t.Fatalf("after automatic reprice: %v", total)
	}
}
