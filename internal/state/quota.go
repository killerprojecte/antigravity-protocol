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
			// Retain the start of a plateau, including costs incurred before
			// the upstream percentage next ticks down.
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

// Walk changes newest first. Read pages outside the cost query so a usage
// scan never nests a bbolt transaction or holds a writer open.
func (s *Store) quotaLimit(ctx context.Context, account string, w QuotaWindow, at time.Time) (*float64, error) {
	prefix := w.historyPrefix(account)
	before := append(prefix, usageTime(at.Add(time.Nanosecond))...)
	var newer quotaSample
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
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
			return nil, err
		}
		for _, older := range page {
			if older.Percent != nil && newer.Percent != nil && older.Reset.Equal(newer.Reset) && *newer.Percent > *older.Percent {
				cost, missing, _, err := s.PoolTotals(account, w.Pool, older.At, newer.At)
				if err != nil {
					return nil, err
				}
				if missing == 0 && cost > 0 {
					limit := cost * 100 / (*newer.Percent - *older.Percent)
					if !math.IsInf(limit, 0) {
						return &limit, nil
					}
				}
			}
			newer = older
		}
		if len(page) < cap(page) {
			return nil, nil
		}
		before = append(prefix, usageTime(newer.At)...)
	}
}

func (s *Store) EstimateQuota(ctx context.Context, account string, q QuotaSnapshot) ([]QuotaWindow, error) {
	windows := make([]QuotaWindow, len(q.Windows))
	copy(windows, q.Windows)
	for i := range windows {
		w := &windows[i]
		if w.Disabled || w.Pool == "Unknown" || q.FetchedAt.IsZero() {
			continue
		}
		// Missing boundaries and ambiguous pool splits are not measured zeroes.
		reset, _ := time.Parse(time.RFC3339Nano, w.ResetTime)
		if d := w.period(); d > 0 && q.unique(*w) && reset.After(q.FetchedAt) && !reset.Add(-d).After(q.FetchedAt) {
			_, _, tokens, err := s.PoolTotals(account, w.Pool, reset.Add(-d), q.FetchedAt)
			if err != nil {
				return nil, err
			}
			w.Tokens = &tokens
		}
		if w.BucketID == "" || w.Window == "" || w.UsedPercent == nil {
			continue
		}
		limit, err := s.quotaLimit(ctx, account, *w, q.FetchedAt)
		if err != nil {
			return nil, err
		}
		if limit != nil {
			used := *limit * (*w.UsedPercent / 100)
			w.LimitUSD, w.UsedUSD, w.Estimated = limit, &used, true
		}
	}
	return windows, nil
}
