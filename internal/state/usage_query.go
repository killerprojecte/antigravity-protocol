package state

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"sort"
	"time"

	bolt "go.etcd.io/bbolt"
)

type UsageQuery struct {
	From, To   time.Time
	Accounts   []string
	Pool, Step string
	Location   *time.Location
}

type UsagePoint struct {
	At int64 `json:"at"`
	UsageMetrics
}

type ModelUsage struct {
	Model string `json:"model"`
	Pool  string `json:"pool"`
	UsageMetrics
}

type UsageReport struct {
	Total  UsageMetrics `json:"total"`
	Points []UsagePoint `json:"points"`
	Models []ModelUsage `json:"models"`
}

// Greedily cover [from,to) with complete UTC days, hours and finally
// individual calls at the edges. A local day need not be 24 hours long.
func (s *Store) scanUsage(ctx context.Context, tx *bolt.Tx, from, to time.Time, visit func(usageAggregate)) error {
	if tx.Bucket(usageEvents) == nil {
		return nil
	}
	for from.Before(to) {
		if err := ctx.Err(); err != nil {
			return err
		}
		hour, day := from.Truncate(time.Hour), from.Truncate(24*time.Hour)
		bucket, end := usageEvents, hour.Add(time.Hour)
		switch {
		case from.Equal(day) && !day.Add(24*time.Hour).After(to):
			bucket, end = usageDays, to.Truncate(24*time.Hour)
		case from.Equal(hour) && !hour.Add(time.Hour).After(to):
			bucket, end = usageHours, to.Truncate(time.Hour)
			if midnight := day.Add(24 * time.Hour); midnight.Before(end) {
				end = midnight
			}
		case end.After(to):
			end = to
		}
		cursor, limit := tx.Bucket(bucket).Cursor(), usageTime(end)
		for k, v := cursor.Seek(usageTime(from)); k != nil && bytes.Compare(k, limit) < 0; k, v = cursor.Next() {
			if err := ctx.Err(); err != nil {
				return err
			}
			var row usageAggregate
			if bytes.Equal(bucket, usageEvents) {
				var r usageRecord
				if err := s.openUsage(bucket, k, v, &r); err != nil {
					return err
				}
				row = usageAggregate{r.Account, r.Model, r.Pool, r.metrics()}
			} else if err := s.openUsage(bucket, k, v, &row); err != nil {
				return err
			}
			visit(row)
		}
		from = end
	}
	return nil
}

// PoolTotals includes tokens from unpriced calls; missing counts those calls.
func (s *Store) PoolTotals(account, pool string, from, to time.Time) (cost float64, missing, tokens int64, err error) {
	var total UsageMetrics
	err = s.db.View(func(tx *bolt.Tx) error {
		var scanErr error
		total, scanErr = s.poolUsageTx(context.Background(), tx, account, pool, from, to)
		return scanErr
	})
	return total.Cost, total.Missing, total.Input + total.Output, err
}

func (s *Store) poolUsageTx(ctx context.Context, tx *bolt.Tx, account, pool string, from, to time.Time) (UsageMetrics, error) {
	var total UsageMetrics
	err := s.scanUsage(ctx, tx, from, to, func(row usageAggregate) {
		if row.Account == account && row.Pool == pool {
			total.add(row.UsageMetrics)
		}
	})
	return total, err
}

// At a midnight jump, time.Date may normalize the missing midnight back
// into the previous evening. Use the transition itself in that case.
func usageMidnight(day time.Time) time.Time {
	y, m, d := day.Date()
	midnight := time.Date(y, m, d, 0, 0, 0, 0, day.Location())
	if midnight.YearDay() != day.YearDay() {
		_, transition := midnight.ZoneBounds()
		return transition
	}
	return midnight
}

func usageWindow(t time.Time, step string) (start, end time.Time) {
	if step == "day" {
		y, m, d := t.Date()
		next := time.Date(y, m, d+1, 12, 0, 0, 0, t.Location())
		return usageMidnight(t), usageMidnight(next)
	}
	// Use elapsed time within this particular hour: the two occurrences of
	// 01:00 at a fall-back transition must have different Unix timestamps.
	start = t.Add(-time.Duration(t.Minute())*time.Minute - time.Duration(t.Second())*time.Second - time.Duration(t.Nanosecond()))
	end = start.Add(time.Hour)
	zoneStart, zoneEnd := t.ZoneBounds()
	if zoneStart.After(start) {
		start = zoneStart
	}
	if !zoneEnd.IsZero() && zoneEnd.Before(end) {
		end = zoneEnd
	}
	return start, end
}

func (s *Store) QueryUsage(ctx context.Context, q UsageQuery) (UsageReport, error) {
	out := UsageReport{Points: []UsagePoint{}, Models: []ModelUsage{}}
	if q.Location == nil {
		q.Location = time.UTC
	}
	if q.Step != "hour" && q.Step != "day" || !q.From.Before(q.To) {
		return out, errors.New("invalid usage interval")
	}
	models := make(map[[2]string]*ModelUsage)
	err := s.db.View(func(tx *bolt.Tx) error {
		for from := q.From.In(q.Location); from.Before(q.To); {
			start, end := usageWindow(from, q.Step)
			if end.After(q.To) {
				end = q.To
			}
			if !end.After(from) {
				return errors.New("invalid local time boundary")
			}
			point := UsagePoint{At: start.Unix()}
			err := s.scanUsage(ctx, tx, from, end, func(row usageAggregate) {
				if q.Pool != "" && row.Pool != q.Pool || len(q.Accounts) > 0 && !slices.Contains(q.Accounts, row.Account) {
					return
				}
				point.add(row.UsageMetrics)
				key := [2]string{row.Model, row.Pool}
				if models[key] == nil {
					models[key] = &ModelUsage{Model: row.Model, Pool: row.Pool}
				}
				models[key].add(row.UsageMetrics)
			})
			if err != nil {
				return err
			}
			out.Total.add(point.UsageMetrics)
			out.Points = append(out.Points, point)
			from = end
		}
		return nil
	})
	if err != nil {
		return UsageReport{}, err
	}
	for _, model := range models {
		out.Models = append(out.Models, *model)
	}
	sort.Slice(out.Models, func(i, j int) bool {
		a, b := out.Models[i], out.Models[j]
		if (a.Missing == a.Requests) != (b.Missing == b.Requests) {
			return a.Missing < a.Requests
		}
		if a.Cost != b.Cost {
			return a.Cost > b.Cost
		}
		if a.Model != b.Model {
			return a.Model < b.Model
		}
		return a.Pool < b.Pool
	})
	return out, nil
}
