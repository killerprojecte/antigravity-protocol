package state

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"slices"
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
	Pool             string   `json:"pool"`
	Window           string   `json:"window"`
	BucketID         string   `json:"bucket_id"`
	DisplayName      string   `json:"display_name"`
	UsedPercent      *float64 `json:"used_percent"`
	ConfirmedPercent *float64 `json:"confirmed_percent,omitempty"`
	Conflict         bool     `json:"conflict,omitempty"`
	BaseUSD          *float64 `json:"base_usd,omitempty"`
	RefillPercent    float64  `json:"refill_percent,omitempty"`
	RefillUSD        *float64 `json:"refill_usd,omitempty"`
	RemainingUSD     *float64 `json:"remaining_usd,omitempty"`
	ResetTime        string   `json:"reset_time"`
	UsedUSD          *float64 `json:"used_usd"`
	LimitUSD         *float64 `json:"limit_usd"`
	Tokens           *int64   `json:"tokens"`
	Missing          int64    `json:"missing,omitempty"`
	Estimated        bool     `json:"estimated"`
	RemainingAmount  string   `json:"remaining_amount,omitempty"`
	Disabled         bool     `json:"disabled,omitempty"`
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
	if !w.Conflict && q.unique(w) && w.BucketID != "" && w.Window != "" && reset.After(q.FetchedAt) &&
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
			// Keep the start of each plateau for billing. After a drop only,
			// retain a second independent reading to distinguish it from a dip.
			c := history.Cursor()
			k := append(prefix, usageTime(q.FetchedAt)...)
			c.Seek(k)
			if oldKey, old := c.Prev(); bytes.HasPrefix(oldKey, prefix) {
				var last quotaSample
				if err := s.openUsage(quotaHistory, oldKey, old, &last); err != nil {
					return err
				}
				if last.Reset.Equal(point.Reset) {
					if last.Percent == nil && point.Percent == nil {
						continue
					}
					if last.Percent != nil && point.Percent != nil && *last.Percent == *point.Percent {
						priorKey, priorValue := c.Prev()
						if !bytes.HasPrefix(priorKey, prefix) {
							continue
						}
						var prior quotaSample
						if err := s.openUsage(quotaHistory, priorKey, priorValue, &prior); err != nil {
							return err
						}
						if !prior.Reset.Equal(last.Reset) || prior.Percent == nil || *prior.Percent <= *last.Percent {
							continue
						}
					}
				}
			}
			if err := s.putUsage(tx, quotaHistory, k, point); err != nil {
				return err
			}
		}
		return s.putUsage(tx, quotaLatest, key, q)
	})
}

// Replay change points in observation order. The upstream percentage is
// always preserved. A lower reading needs a second independent observation
// below the previous level before it can add capacity to this cycle.
type quotaCycle struct {
	pending *float64
	refill  float64
	rates   []float64
}

func (s *Store) analyzeCycle(ctx context.Context, tx *bolt.Tx, account, pool string, points []quotaSample) (quotaCycle, error) {
	var cycle quotaCycle
	var anchor, dip quotaSample
	for _, point := range points {
		if point.Percent == nil || anchor.Percent == nil {
			anchor, dip = point, quotaSample{}
			continue
		}
		used, previous := *point.Percent, *anchor.Percent
		if dip.Percent != nil {
			// Never price the rebound: its increase can be a correction.
			if used < previous {
				cycle.refill += previous - *dip.Percent
				if used <= *dip.Percent {
					// On a repeated low, retain the first reading so calls
					// during the plateau count towards the next increase.
					anchor, dip = dip, quotaSample{}
					if used < *anchor.Percent {
						dip = point
					}
					continue
				}
			}
			anchor, dip = point, quotaSample{}
			continue
		}
		if used < previous {
			dip = point
			continue
		}
		if used == previous {
			continue
		}
		total, err := s.poolUsageTx(ctx, tx, account, pool, anchor.At, point.At)
		if err != nil {
			return quotaCycle{}, err
		}
		if total.Missing == 0 && total.Cost > 0 {
			cycle.rates = append(cycle.rates, total.Cost/(used-previous))
		}
		anchor = point
	}
	if dip.Percent != nil {
		cycle.pending = anchor.Percent
	}
	return cycle, nil
}

// Keep the previous median when there is an even number of observations:
// a single expensive or cheap interval must not decide between two rates.
func (c quotaCycle) rate() float64 {
	rates := c.rates
	if len(rates) == 0 {
		return 0
	}
	if len(rates)%2 == 0 {
		rates = rates[:len(rates)-1]
	}
	slices.Sort(rates)
	return rates[len(rates)/2]
}

// Read one cycle at a time, newest first. A previous cycle may supply a
// baseline, never an outstanding drop or a refill. Keep all usage scans in
// the same read transaction so repricing cannot change half the estimate.
func (s *Store) quotaBaseline(ctx context.Context, tx *bolt.Tx, account string, w *QuotaWindow, current quotaSample) (float64, error) {
	history := tx.Bucket(quotaHistory)
	if history == nil {
		return 0, nil
	}
	prefix := w.historyPrefix(account)
	cursor := history.Cursor()
	cursor.Seek(append(prefix, usageTime(current.At.Add(time.Nanosecond))...))
	k, v := cursor.Prev()
	var points []quotaSample
	var provisional float64
	for latest := true; bytes.HasPrefix(k, prefix); latest = false {
		points = points[:0]
		for bytes.HasPrefix(k, prefix) {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			var point quotaSample
			if err := s.openUsage(quotaHistory, k, v, &point); err != nil {
				return 0, err
			}
			if len(points) > 0 && !point.Reset.Equal(points[0].Reset) {
				break
			}
			points = append(points, point)
			k, v = cursor.Prev()
		}
		slices.Reverse(points)
		cycle, err := s.analyzeCycle(ctx, tx, account, w.Pool, points)
		if err != nil {
			return 0, err
		}
		// An older segment may have the same reset time after a bucket
		// disappears and returns. Never carry its pending dip into this one.
		if latest && points[0].Reset.Equal(current.Reset) {
			w.ConfirmedPercent, w.RefillPercent = cycle.pending, cycle.refill
			if len(cycle.rates) < 3 {
				provisional = cycle.rate()
				continue
			}
		}
		if len(cycle.rates) > 0 {
			return cycle.rate(), nil
		}
	}
	return provisional, nil
}

func (s *Store) EstimateQuota(ctx context.Context, account string, q QuotaSnapshot) ([]QuotaWindow, error) {
	windows := slices.Clone(q.Windows)
	now := s.opts.Now()
	if now.Before(q.FetchedAt) {
		now = q.FetchedAt
	}
	err := s.db.View(func(tx *bolt.Tx) error {
		for i := range windows {
			w := &windows[i]
			if q.FetchedAt.IsZero() || !q.unique(*w) {
				continue
			}
			point := q.sample(*w)
			// A cached snapshot describes a window, not the ledger cutoff.
			// Never include calls from the next window in a stale response.
			if d := w.period(); d > 0 && point.Reset.After(q.FetchedAt) && !point.Reset.Add(-d).After(q.FetchedAt) {
				end := now
				if end.After(point.Reset) {
					end = point.Reset
				}
				total, err := s.poolUsageTx(ctx, tx, account, w.Pool, point.Reset.Add(-d), end)
				if err != nil {
					return err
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
			rate, err := s.quotaBaseline(ctx, tx, account, w, point)
			if err != nil {
				return err
			}
			if rate > 0 {
				used := *point.Percent
				if w.ConfirmedPercent != nil {
					used = *w.ConfirmedPercent
				}
				base, refill := 100*rate, w.RefillPercent*rate
				limit, remaining := base+refill, (100-used)*rate
				if !math.IsInf(limit, 0) {
					w.BaseUSD, w.RefillUSD = &base, &refill
					w.LimitUSD, w.RemainingUSD, w.Estimated = &limit, &remaining, true
				}
			}
		}
		return nil
	})
	return windows, err
}
