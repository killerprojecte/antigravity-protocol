package state

import (
	"bytes"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"
)

const usageCatalog = `{
 "anthropic":{"models":{"claude-opus-4-6":{"cost":{"input":5,"output":25,"cache_read":0.5,"cache_write":6.25}}}},
 "google":{"models":{
    "gemini-3.1-pro-preview":{"cost":{"input":2,"output":12,"cache_read":0.2,
        "tiers":[{"tier":{"type":"context","size":200000},"input":4,"output":18,"cache_read":0.4}]}},
    "gemini-3.5-flash":{"cost":{"input":1,"output":9,"cache_read":0.1}},
    "claude-opus-4-6":{"cost":{"input":80,"output":90}}
 }},
 "another":{"models":{"gemini-3.5-flash":{"cost":{"input":800,"output":900}}}}
}`

func usageStore(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(dir, Options{TTL: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func recordCalls(t *testing.T, s *Store, events ...UsageEvent) {
	t.Helper()
	for _, e := range events {
		if err := s.RecordUsage(e); err != nil {
			t.Fatal(err)
		}
	}
}

func queryCalls(t *testing.T, s *Store, q UsageQuery) UsageReport {
	t.Helper()
	u, err := s.QueryUsage(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestUsageAtomicRepriceRestart(t *testing.T) {
	dir := t.TempDir()
	s := usageStore(t, dir)
	start := time.Date(2025, 2, 3, 0, 0, 0, 0, time.UTC)
	write := int64(20)
	a := UsageEvent{Account: "private-account-A", Model: "claude-opus-4.6-thinking", ID: "private-request-one", At: start.Add(time.Minute), Input: 100, Output: 40, Reasoning: 11, Read: 10, Write: &write}
	b := UsageEvent{Account: "B", Model: "chat-gemini-3.1-pro-low", ID: a.ID, At: start.Add(time.Hour), Input: 200001, Output: 30, Reasoning: 10, Read: 1000}
	c := UsageEvent{Account: a.Account, Model: "unmapped-model", ID: "other", At: b.At, Input: 20}
	recordCalls(t, s, a, b, c)
	a.At = start.Add(10 * time.Hour)
	recordCalls(t, s, a) // a redelivery with a different time is still the same call
	if changed, err := s.InstallPrices([]byte(usageCatalog)); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if more, err := s.repriceBatch(1); err != nil || !more {
		t.Fatal(more, err)
	}
	status, err := s.Pricing()
	if err != nil || status.Pending != 2 || status.Job.Processed != 1 || !status.Job.Running {
		t.Fatalf("first batch: %+v %v", status, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "responses.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{a.Account, a.ID, a.Model, b.Model, c.Model, "gemini-3.1-pro-preview"} {
		if bytes.Contains(data, []byte(secret)) {
			t.Fatalf("plaintext in usage store: %s", secret)
		}
	}
	s = usageStore(t, dir)
	if err := s.Reprice(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	status, err = s.Pricing()
	if err != nil || status.Pending != 1 || status.Job != (RepriceJob{Processed: 3, Priced: 2, Skipped: 1}) {
		t.Fatalf("resume: %+v %v", status, err)
	}
	q := UsageQuery{From: start, To: start.Add(24 * time.Hour), Step: "day"}
	claude := (70*5 + 10*0.5 + 20*6.25 + 40*25) / 1e6
	gemini := (199001*4 + 1000*0.4 + 30*18) / 1e6
	day := queryCalls(t, s, q)
	if day.Total.Requests != 3 || day.Total.Missing != 1 || day.Total.Input != 200121 || day.Total.Read != 1010 || day.Total.Reasoning != 21 || day.Total.Write == nil || *day.Total.Write != 20 || math.Abs(day.Total.Cost-claude-gemini) > 1e-10 || len(day.Models) != 3 || day.Models[0].Model != b.Model || day.Models[2].Pool != "Unknown" {
		t.Fatalf("day: %+v", day)
	}
	q.Step = "hour"
	hours := queryCalls(t, s, q)
	if len(hours.Points) != 24 || hours.Points[0].Cost != claude || hours.Points[1].Cost != gemini || hours.Points[1].Write != nil || hours.Points[2].Requests != 0 {
		t.Fatalf("hours: %+v", hours)
	}
	q.Pool = "Unknown"
	if got := queryCalls(t, s, q); got.Total.Requests != 1 || got.Total.Missing != 1 || got.Models[0].Model != c.Model {
		t.Fatalf("unassigned: %+v", got)
	}
	cost, missing, tokens, err := s.PoolTotals("B", "Gemini", b.At, b.At.Add(time.Nanosecond))
	if err != nil || cost != gemini || missing != 0 || tokens != 200031 {
		t.Fatalf("exact boundary: %v %v %v %v", cost, missing, tokens, err)
	}
	_, _, tokens, err = s.PoolTotals("B", "Gemini", start, b.At)
	if err != nil || tokens != 0 {
		t.Fatalf("exclusive end: %v %v", tokens, err)
	}
	if changed, err := s.InstallPrices([]byte(usageCatalog)); err != nil || changed {
		t.Fatalf("same catalog: %v %v", changed, err)
	}
	updated := strings.Replace(usageCatalog, `"input":5`, `"input":100`, 1)
	if changed, err := s.InstallPrices([]byte(updated)); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if err := s.Reprice(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	status, err = s.Pricing()
	if err != nil || status.Job != (RepriceJob{Processed: 1, Skipped: 1}) {
		t.Fatalf("retry: %+v %v", status, err)
	}
	cost, _, _, err = s.PoolTotals(a.Account, "Claude", start, q.To)
	if err != nil || cost != claude {
		t.Fatalf("already priced call changed: %v %v", cost, err)
	}
}

func TestUsageCacheRatesAndContextBoundary(t *testing.T) {
	s := usageStore(t, t.TempDir())
	if _, err := s.InstallPrices([]byte(usageCatalog)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`{}`, strings.Replace(usageCatalog, `"input":5`, `"input":-1`, 1), strings.Replace(usageCatalog, `"size":200000`, `"size":0`, 1)} {
		if _, err := s.InstallPrices([]byte(bad)); err == nil {
			t.Fatal("invalid price version committed")
		}
	}
	at := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	write := int64(1)
	a := UsageEvent{Account: "A", Model: "gemini-pro-agent", ID: "one", At: at, Input: 200000, Read: 1000, Output: 100}
	b := a
	b.ID, b.Write = "two", &write
	c := UsageEvent{Account: "B", Model: "gemini-3-flash-agent", ID: "three", At: at, Input: 100, Write: new(int64)}
	recordCalls(t, s, a, b, c)
	q := UsageQuery{From: at, To: at.Add(time.Hour), Step: "hour", Accounts: []string{"A", "B", "A"}}
	got := queryCalls(t, s, q)
	if got.Total.Requests != 3 || got.Total.Missing != 1 || got.Models[0].Model != a.Model || got.Models[0].Cost != (199000*2+1000*0.2+100*12)/1e6 || got.Models[1].Cost != 100.0/1e6 || got.Total.Write == nil || *got.Total.Write != 1 {
		t.Fatalf("base tier and partial price ordering: %+v", got)
	}
	replacement := strings.Replace(usageCatalog, `"cache_read":0.2`, `"cache_read":0.2,"cache_write":0`, 1)
	if _, err := s.InstallPrices([]byte(replacement)); err != nil {
		t.Fatal(err)
	}
	if err := s.Reprice(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	got = queryCalls(t, s, q)
	if got.Total.Missing != 0 || got.Total.Requests != 3 || math.Abs(got.Models[0].Cost-(399400+399398)/1e6) > 1e-10 {
		t.Fatalf("reported zero rate: %+v", got)
	}
}

func TestUsageLocalDayAndRepeatedHour(t *testing.T) {
	s := usageStore(t, t.TempDir())
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	day := time.Date(2025, 11, 2, 0, 0, 0, 0, zone)
	for i, id := range []string{"before", "after", "next day"} {
		at := day.Add(time.Duration(i+1)*time.Hour + time.Minute)
		if i == 2 {
			at = day.AddDate(0, 0, 1)
		}
		recordCalls(t, s, UsageEvent{Account: "one", Model: "gemini-3-flash", ID: id, At: at, Input: 10})
	}
	q := UsageQuery{From: day, To: day.AddDate(0, 0, 1), Location: zone, Step: "hour"}
	got := queryCalls(t, s, q)
	if len(got.Points) != 25 || got.Points[1].Requests != 1 || got.Points[2].Requests != 1 || got.Points[2].At-got.Points[1].At != 3600 {
		t.Fatalf("fall back: %+v", got.Points)
	}
	q.Step = "day"
	got = queryCalls(t, s, q)
	if len(got.Points) != 1 || got.Points[0].At != day.Unix() || got.Total.Requests != 2 {
		t.Fatalf("local day: %+v", got)
	}
	saoPaulo, err := time.LoadLocation("America/Sao_Paulo")
	if err != nil {
		t.Fatal(err)
	}
	noon := time.Date(2018, 11, 4, 12, 0, 0, 0, saoPaulo)
	start, end := usageWindow(noon, "day")
	if start.Hour() != 1 || start.Day() != 4 || end.Sub(start) != 23*time.Hour {
		t.Fatalf("midnight jump: %s to %s", start, end)
	}
	q.Location = time.FixedZone("fractional", 5*3600+45*60)
	q.Step = "hour"
	got = queryCalls(t, s, q)
	if got.Total.Requests != 2 || got.Points[0].At != day.Add(-45*time.Minute).Unix() {
		t.Fatalf("fractional hour: %+v", got)
	}
}
