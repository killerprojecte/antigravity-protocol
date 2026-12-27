package state

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

func TestQuotaIntervalsRepriceRestartAndReset(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	start := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	reset := start.Add(4 * time.Hour)
	sample := func(account, pool, bucket, window string, at, until time.Time, used float64) QuotaWindow {
		t.Helper()
		q := QuotaSnapshot{FetchedAt: at, Summary: protocol.Object{"description": "native-quota-metadata"}, Windows: []QuotaWindow{{
			Pool: pool, BucketID: bucket, Window: window, UsedPercent: &used, ResetTime: until.Format(time.RFC3339Nano),
		}}}
		if err := s.SaveQuota(account, q); err != nil {
			t.Fatal(err)
		}
		windows, err := s.EstimateQuota(t.Context(), account, q)
		if err != nil {
			t.Fatal(err)
		}
		return windows[0]
	}
	usage := func(id, account, model string, offset time.Duration, n int64) {
		t.Helper()
		if err := s.RecordUsage(UsageEvent{ID: id, Account: account, Model: model, At: start.Add(offset), Input: n}); err != nil {
			t.Fatal(err)
		}
	}
	assertPending := func(w QuotaWindow, tokens int64) {
		t.Helper()
		if w.Estimated || w.UsedUSD != nil || w.LimitUSD != nil || w.Tokens == nil || *w.Tokens != tokens {
			t.Fatalf("want unvalued, %d tokens: %+v", tokens, w)
		}
	}
	assertEstimate := func(w QuotaWindow, limit, used float64, tokens int64) {
		t.Helper()
		if !w.Estimated || w.LimitUSD == nil || w.UsedUSD == nil || *w.LimitUSD != limit || *w.UsedUSD != used || w.Tokens == nil || *w.Tokens != tokens {
			t.Fatalf("want limit=%v used=%v tokens=%d, got %+v", limit, used, tokens, w)
		}
	}
	const bucket = "quota-bucket-secret"
	assertPending(sample("a", "Claude", bucket, "5h", start, reset, 30), 0)
	usage("before", "a", "claude-test", -15*time.Minute, 500000)
	usage("in", "a", "claude-test", time.Minute, 1000000)
	usage("other-account", "b", "claude-test", time.Minute, 2000000)
	usage("other-pool", "a", "gemini-test", time.Minute, 3000000)
	assertPending(sample("a", "Claude", bucket, "5h", start.Add(2*time.Minute), reset, 30), 1500000)
	at := start.Add(5 * time.Minute)
	assertPending(sample("a", "Claude", bucket, "5h", at, reset, 50), 1500000)
	if _, err := s.InstallPrices([]byte(`{"anthropic":{"models":{"claude-test":{"cost":{"input":2,"output":3}}}},"google":{"models":{"gemini-test":{"cost":{"input":1,"output":4}}}}}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.Reprice(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "responses.db"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(bucket)) || bytes.Contains(data, []byte("native-quota-metadata")) {
		t.Fatal("plaintext quota metadata on disk")
	}
	s, err = Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	latest, err := s.LatestQuota("a")
	if err != nil || !latest.FetchedAt.Equal(at) || latest.Summary["description"] != "native-quota-metadata" {
		t.Fatalf("snapshot after restart: %+v %v", latest, err)
	}
	windows, err := s.EstimateQuota(t.Context(), "a", latest)
	if err != nil {
		t.Fatal(err)
	}
	assertEstimate(windows[0], 10, 3, 1500000)
	usage("unpriced", "a", "claude-other", 6*time.Minute, 1)
	usage("priced", "a", "claude-test", 7*time.Minute, 4000000)
	partial := sample("a", "Claude", bucket, "5h", start.Add(10*time.Minute), reset, 60)
	assertEstimate(partial, 10, 11, 5500001)
	if partial.Missing != 1 {
		t.Fatalf("want one unpriced call, got %d", partial.Missing)
	}
	// A new reset with a higher percentage must not pair across cycles.
	usage("new", "a", "claude-test", 4*time.Hour, 6000000)
	at = reset.Add(time.Minute)
	reset = reset.Add(5 * time.Hour)
	assertEstimate(sample("a", "Claude", bucket, "5h", at, reset, 70), 10, 12, 6000000)
	assertPending(sample("b", "Claude", bucket, "5h", at, reset, 70), 0)
	assertPending(sample("a", "Gemini", bucket, "5h", at.Add(time.Minute), reset, 70), 0)
	// A new bucket or duration has no calibration, but its pool's model
	// calls are still measurable for a unique window.
	other := sample("a", "Claude", "other", "5h", at.Add(2*time.Minute), reset, 70)
	weekly := sample("a", "Claude", bucket, "7d", at.Add(3*time.Minute), reset, 70)
	if other.Estimated || other.LimitUSD != nil || other.UsedUSD == nil || *other.UsedUSD != 12 || other.Tokens == nil || *other.Tokens != 6000000 {
		t.Fatalf("new bucket: %+v", other)
	}
	if weekly.Estimated || weekly.LimitUSD != nil || weekly.UsedUSD == nil || *weekly.UsedUSD != 23 || weekly.Tokens == nil || *weekly.Tokens != 11500001 || weekly.Missing != 1 {
		t.Fatalf("weekly usage: %+v", weekly)
	}
}

func TestQuotaReplenishmentWithinWindow(t *testing.T) {
	s := usageStore(t, t.TempDir())
	if _, err := s.InstallPrices([]byte(usageCatalog)); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	reset := start.Add(5 * time.Hour)
	call := func(id string, minute int, dollars int64) {
		t.Helper()
		recordCalls(t, s, UsageEvent{ID: id, Account: "a", Model: "gemini-3.5-flash",
			At: start.Add(time.Duration(minute) * time.Minute), Input: dollars * 1_000_000})
	}
	check := func(minute int, percent, limit float64) {
		t.Helper()
		at := start.Add(time.Duration(minute) * time.Minute)
		q := QuotaSnapshot{FetchedAt: at, Windows: []QuotaWindow{{Pool: "Gemini", BucketID: "g", Window: "5h",
			UsedPercent: &percent, ResetTime: reset.Format(time.RFC3339Nano)}}}
		if err := s.SaveQuota("a", q); err != nil {
			t.Fatal(err)
		}
		windows, err := s.EstimateQuota(t.Context(), "a", q)
		if err != nil {
			t.Fatal(err)
		}
		w := windows[0]
		total := queryCalls(t, s, UsageQuery{From: reset.Add(-5 * time.Hour), To: at, Step: "hour", Pool: "Gemini", Accounts: []string{"a"}}).Total
		if w.Tokens == nil || *w.Tokens != total.Input+total.Output || w.UsedPercent == nil || *w.UsedPercent != percent {
			t.Fatalf("minute %d: want %d tokens and %v%%, got %+v", minute, total.Input+total.Output, percent, w)
		}
		if total.Requests > 0 && w.UsedUSD == nil {
			t.Fatalf("minute %d: missing model usage", minute)
		}
		if w.UsedUSD != nil && *w.UsedUSD != total.Cost {
			t.Fatalf("minute %d: want USD matching model calls (%v), got %v", minute, total.Cost, *w.UsedUSD)
		}
		if limit == 0 {
			if w.LimitUSD != nil || w.Estimated {
				t.Fatalf("minute %d: no rate available yet", minute)
			}
		} else if !w.Estimated || w.LimitUSD == nil || *w.LimitUSD != limit {
			t.Fatalf("minute %d: want limit %v, got %+v", minute, limit, w)
		}
	}
	call("previous", -1, 30)
	check(1, 0, 0)
	call("first", 2, 80)
	check(5, 80, 100)
	// A low reading is provisional until another distinct snapshot
	// stays below the original high. The rebound is not a rate sample.
	check(10, 0, 100)
	call("second", 10, 1)
	check(15, 10, 180)
	call("during-reset", 16, 4)
	check(20, 0, 180)
	check(21, 0, 190)
	call("third", 22, 9)
	check(25, 10, 190)
	reset = reset.Add(5 * time.Hour)
	call("next", 300, 18)
	check(305, 20, 100)
}

func TestQuotaDipAndDelayedUsageDoNotCreateCapacity(t *testing.T) {
	start := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	reset := start.Add(time.Hour)
	now := start
	s := usageStore(t, t.TempDir())
	s.opts.Now = func() time.Time { return now }
	if _, err := s.InstallPrices([]byte(usageCatalog)); err != nil {
		t.Fatal(err)
	}
	call := func(minute int, dollars int64) {
		t.Helper()
		at := start.Add(time.Duration(minute) * time.Minute)
		recordCalls(t, s, UsageEvent{ID: at.String(), Account: "a", Model: "gemini-3.5-flash", At: at, Input: dollars * 1_000_000})
	}
	read := func(minute int, used float64) QuotaWindow {
		t.Helper()
		at := start.Add(time.Duration(minute) * time.Minute)
		if at.After(now) {
			now = at
		}
		q := QuotaSnapshot{FetchedAt: at, Windows: []QuotaWindow{{Pool: "Gemini", BucketID: "g", Window: "1h",
			UsedPercent: &used, ResetTime: reset.Format(time.RFC3339)}}}
		if err := s.SaveQuota("a", q); err != nil {
			t.Fatal(err)
		}
		windows, err := s.EstimateQuota(t.Context(), "a", q)
		if err != nil {
			t.Fatal(err)
		}
		return windows[0]
	}
	check := func(w QuotaWindow, cost, remaining float64) {
		t.Helper()
		if w.UsedUSD == nil || *w.UsedUSD != cost || w.RemainingUSD == nil || *w.RemainingUSD != remaining ||
			w.BaseUSD == nil || *w.BaseUSD != 100 || w.LimitUSD == nil || *w.LimitUSD != 100 || w.RefillPercent != 0 {
			t.Fatalf("want %v used, %v remaining and no refill: %+v", cost, remaining, w)
		}
	}
	read(0, 0)
	call(1, 30)
	check(read(5, 30), 30, 70)
	for range 2 { // a cache hit must not confirm the drop
		w := read(10, 20)
		check(w, 30, 70)
		if *w.UsedPercent != 20 || w.ConfirmedPercent == nil || *w.ConfirmedPercent != 30 {
			t.Fatalf("lost pending reading: %+v", w)
		}
	}
	call(12, 1)
	w := read(15, 30)
	check(w, 31, 70)
	if w.ConfirmedPercent != nil {
		t.Fatal("recovered reading still marked pending")
	}
	call(18, 50)
	check(read(20, 30), 81, 70)
	check(read(25, 40), 81, 60) // an isolated cost outlier
	call(27, 10)
	check(read(30, 50), 91, 50)
	read(32, 10)
	if err := s.SaveQuota("a", QuotaSnapshot{FetchedAt: start.Add(33 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	w = read(34, 15)
	check(w, 91, 85)
	if w.ConfirmedPercent != nil {
		t.Fatal("disappeared bucket carried a pending dip across a gap")
	}
	call(35, 20)
	call(60, 100)
	now = reset.Add(time.Minute)
	check(read(34, 15), 111, 85) // cached window stops at its exclusive end
}

func TestQuotaAmbiguousBucketsDoNotSplitPool(t *testing.T) {
	s, err := Open(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	at := time.Now().UTC()
	reset := at.Add(time.Hour).Format(time.RFC3339Nano)
	q := QuotaSnapshot{FetchedAt: at, Windows: []QuotaWindow{
		{Pool: "Claude", BucketID: "first", Window: "5h", ResetTime: reset},
		{Pool: "Claude", BucketID: "second", Window: "5h", ResetTime: reset},
		{Pool: "Unknown", BucketID: "unmapped", Window: "5h", ResetTime: reset},
		{Pool: "Gemini", BucketID: "no-reset", Window: "5h"},
	}}
	windows, err := s.EstimateQuota(t.Context(), "a", q)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range windows {
		if w.Tokens != nil || w.Estimated {
			t.Fatalf("ambiguous attribution returned as a known measurement: %+v", w)
		}
	}
}
