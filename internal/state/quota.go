package state

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	bolt "go.etcd.io/bbolt"
)

var (
	quotaLatest  = []byte("quota.latest")
	quotaHistory = []byte("quota.history")
)

// QuotaSnapshot stores the native response, including count-only and disabled
// buckets. Derived costs are deliberately not cached: repricing changes them.
type QuotaSnapshot struct {
	FetchedAt time.Time
	Summary   protocol.Object
	Bindings  map[string]string
	Windows   []QuotaWindow
}

type QuotaWindow struct {
	Pool            string   `json:"pool"`
	Window          string   `json:"window"`
	BucketID        string   `json:"bucket_id"`
	DisplayName     string   `json:"display_name"`
	UsedPercent     *float64 `json:"used_percent"`
	ResetTime       string   `json:"reset_time"`
	UsedUSD         *float64 `json:"used_usd"`
	LimitUSD        *float64 `json:"limit_usd"`
	Tokens          *int64   `json:"tokens"`
	Missing         int64    `json:"missing,omitempty"`
	Estimated       bool     `json:"estimated"`
	RemainingAmount string   `json:"remaining_amount,omitempty"`
	Disabled        bool     `json:"disabled,omitempty"`
}

// A nil percentage breaks a series (e.g. a disabled or ambiguous bucket).
type quotaSample struct {
	At      time.Time
	Reset   time.Time
	Percent *float64
}

func (w QuotaWindow) historyPrefix(account string) []byte {
	identity, _ := json.Marshal([3]string{w.Pool, w.Window, w.BucketID})
	return sessionIndexKey(account, string(identity))
}

func (w QuotaWindow) period() time.Duration {
	switch w.Window {
	case "7d":
		return 7 * 24 * time.Hour
	case "1d":
		return 24 * time.Hour
	case "5h":
		return 5 * time.Hour
	case "1h":
		return time.Hour
	}
	return 0
}

// PoolTotals has no finer attribution than a pool. Never charge the entire
// pool multiple times when it has distinct active buckets of the same period.
func (q QuotaSnapshot) unique(w QuotaWindow) bool {
	if w.Disabled || (w.Pool != "Claude" && w.Pool != "Gemini") {
		return false
	}
	n := 0
	for _, other := range q.Windows {
		if !other.Disabled && w.Pool == other.Pool && w.Window == other.Window {
			n++
		}
	}
	return n == 1
}

func (q QuotaSnapshot) sample(w QuotaWindow) quotaSample {
	reset, _ := time.Parse(time.RFC3339Nano, w.ResetTime)
	sample := quotaSample{At: q.FetchedAt, Reset: reset}
	if q.unique(w) && w.BucketID != "" && w.Window != "" && reset.After(q.FetchedAt) &&
		(w.period() == 0 || !q.FetchedAt.Before(reset.Add(-w.period()))) {
		sample.Percent = w.UsedPercent
	}
	return sample
}

func (s *Store) LatestQuota(account string) (QuotaSnapshot, error) {
	var latest QuotaSnapshot
	err := s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(quotaLatest)
		if b == nil {
			return nil
		}
		key := sessionIndexKey(account, "quota")
		if v := b.Get(key); v != nil {
			return s.openUsage(quotaLatest, key, v, &latest)
		}
		return nil
	})
	return latest, err
}

// SaveQuota atomically updates the last good snapshot and its change points.
// Cached fetches share a timestamp; late completions cannot rewind the series.
func (s *Store) SaveQuota(account string, q QuotaSnapshot) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		latest, err := tx.CreateBucketIfNotExists(quotaLatest)
		if err != nil {
			return err
		}
		history, err := tx.CreateBucketIfNotExists(quotaHistory)
		if err != nil {
			return err
		}
		key := sessionIndexKey(account, "quota")
		var prev QuotaSnapshot
		if v := latest.Get(key); v != nil {
			if err := s.openUsage(quotaLatest, key, v, &prev); err != nil {
				return err
			}
			if !q.FetchedAt.After(prev.FetchedAt) {
				return nil
			}
		}
		// A disappearing bucket (including a changed or lost pool binding)
		// ends its interval even if the same ID and reset later reappear.
		for _, old := range prev.Windows {
			if old.BucketID == "" || old.Pool == "Unknown" || prev.sample(old).Percent == nil {
				continue
			}
			present := false
			for _, w := range q.Windows {
				if old.Pool == w.Pool && old.Window == w.Window && old.BucketID == w.BucketID {
					present = true
					break
				}
			}
			if !present {
				k := append(old.historyPrefix(account), usageTime(q.FetchedAt)...)
				if err := s.putUsage(tx, quotaHistory, k, quotaSample{At: q.FetchedAt}); err != nil {
					return err
				}
			}
		}
		for _, w := range q.Windows {
			if w.BucketID == "" || w.Pool == "Unknown" {
				continue
			}
			prefix := w.historyPrefix(account)
			point := q.sample(w)
			// Keep the first sample on a plateau so the next increase
			// includes all usage since the previous change.
			c := history.Cursor()
			k := append(prefix, usageTime(q.FetchedAt)...)
			c.Seek(k)
			if oldKey, old := c.Prev(); bytes.HasPrefix(oldKey, prefix) {
				var last quotaSample
				if err := s.openUsage(quotaHistory, oldKey, old, &last); err != nil {
					return err
				}
				if last.Reset.Equal(point.Reset) && (last.Percent == nil && point.Percent == nil ||
					last.Percent != nil && point.Percent != nil && *last.Percent == *point.Percent) {
					continue
				}
			}
			if err := s.putUsage(tx, quotaHistory, k, point); err != nil {
				return err
			}
		}
		return s.putUsage(tx, quotaLatest, key, q)
	})
}

// Weight each fully priced increase by its percentage change. A drop can
// replenish the bucket without changing Reset: skip that interval, not the
// earlier increases. Only fall back to a prior cycle if this one has no rate.
func (s *Store) quotaRate(ctx context.Context, account string, w QuotaWindow, at time.Time) (float64, error) {
	prefix := w.historyPrefix(account)
	before := append(prefix, usageTime(at.Add(time.Nanosecond))...)
	var newer quotaSample
	var cost, points float64
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		page := make([]quotaSample, 0, 32)
		err := s.db.View(func(tx *bolt.Tx) error {
			b := tx.Bucket(quotaHistory)
			if b == nil {
				return nil
			}
			c := b.Cursor()
			c.Seek(before)
			for k, v := c.Prev(); len(page) < cap(page) && bytes.HasPrefix(k, prefix); k, v = c.Prev() {
				var point quotaSample
				if err := s.openUsage(quotaHistory, k, v, &point); err != nil {
					return err
				}
				page = append(page, point)
			}
			return nil
		})
		if err != nil {
			return 0, err
		}
		for _, older := range page {
			if !older.Reset.Equal(newer.Reset) && points > 0 {
				return cost / points, nil
			}
			if older.Percent != nil && newer.Percent != nil && older.Reset.Equal(newer.Reset) && *newer.Percent > *older.Percent {
				total, err := s.poolUsage(ctx, account, w.Pool, older.At, newer.At)
				if err != nil {
					return 0, err
				}
				if total.Missing == 0 && total.Cost > 0 {
					cost += total.Cost
					points += *newer.Percent - *older.Percent
				}
			}
			newer = older
		}
		if len(page) < cap(page) {
			if points == 0 {
				return 0, nil
			}
			return cost / points, nil
		}
		before = append(prefix, usageTime(newer.At)...)
	}
}

func (s *Store) EstimateQuota(ctx context.Context, account string, q QuotaSnapshot) ([]QuotaWindow, error) {
	windows := make([]QuotaWindow, len(q.Windows))
	copy(windows, q.Windows)
	for i := range windows {
		w := &windows[i]
		if q.FetchedAt.IsZero() || !q.unique(*w) {
			continue
		}
		// Use the same [start, snapshot) and pricing as the model report.
		// The upstream percentage is instantaneous, not a cumulative meter.
		point := q.sample(*w)
		if d := w.period(); d > 0 && point.Reset.After(q.FetchedAt) && !point.Reset.Add(-d).After(q.FetchedAt) {
			total, err := s.poolUsage(ctx, account, w.Pool, point.Reset.Add(-d), q.FetchedAt)
			if err != nil {
				return nil, err
			}
			tokens := total.Input + total.Output
			w.Tokens, w.Missing = &tokens, total.Missing
			if total.Requests > total.Missing {
				w.UsedUSD = &total.Cost
			}
		}
		if point.Percent == nil {
			continue
		}
		rate, err := s.quotaRate(ctx, account, *w, q.FetchedAt)
		if err != nil {
			return nil, err
		}
		if rate > 0 {
			limit := rate * 100
			if w.UsedUSD != nil {
				// A refill adds capacity to this cycle. Incomplete local history
				// should not make a full bucket look smaller than its calibration.
				limit = max(limit, *w.UsedUSD+rate*(100-*point.Percent))
			}
			if !math.IsInf(limit, 0) {
				w.LimitUSD, w.Estimated = &limit, true
			}
		}
	}
	return windows, nil
}
