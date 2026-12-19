package state

import (
	"context"
	"encoding/binary"

	bolt "go.etcd.io/bbolt"
)

type RepriceJob struct {
	Running   bool   `json:"running"`
	Processed int64  `json:"processed"`
	Priced    int64  `json:"priced"`
	Skipped   int64  `json:"skipped"`
	Error     string `json:"error,omitempty"`
}

type priceProgress struct {
	RepriceJob
	Cursor, Limit uint64
}

type PricingStatus struct {
	UpdatedAt int64        `json:"updated_at"`
	Prices    []ModelPrice `json:"prices"`
	Pending   int64        `json:"pending"`
	Job       RepriceJob   `json:"job"`
}

func (s *Store) usageMetaValue(tx *bolt.Tx, name string, dest any) error {
	b := tx.Bucket(usageMeta)
	if b == nil {
		return nil
	}
	key := []byte(name)
	if v := b.Get(key); v != nil {
		return s.openUsage(usageMeta, key, v, dest)
	}
	return nil
}

func (s *Store) Pricing() (PricingStatus, error) {
	status := PricingStatus{Prices: []ModelPrice{}}
	err := s.db.View(func(tx *bolt.Tx) error {
		if err := s.usageMetaValue(tx, "updated", &status.UpdatedAt); err != nil {
			return err
		}
		if err := s.usageMetaValue(tx, "pending", &status.Pending); err != nil {
			return err
		}
		if err := s.usageMetaValue(tx, "job", &status.Job); err != nil {
			return err
		}
		if b := tx.Bucket(usagePrices); b != nil && b.Sequence() > 0 {
			return s.usageMetaValue(tx, string(versionKey(b.Sequence())), &status.Prices)
		}
		return nil
	})
	return status, err
}

func (s *Store) adjustPending(tx *bolt.Tx, delta int64) error {
	var n int64
	if err := s.usageMetaValue(tx, "pending", &n); err != nil {
		return err
	}
	return s.putUsage(tx, usageMeta, []byte("pending"), n+delta)
}

func (s *Store) beginReprice(tx *bolt.Tx, newVersion bool) error {
	if !newVersion {
		var job priceProgress
		if err := s.usageMetaValue(tx, "job", &job); err != nil {
			return err
		}
		if job.Running {
			return nil
		}
	}
	b := tx.Bucket(usagePending)
	k, _ := b.Cursor().First()
	if k == nil && newVersion {
		return nil
	}
	job := priceProgress{Limit: b.Sequence()}
	job.Running = k != nil
	return s.putUsage(tx, usageMeta, []byte("job"), job)
}

// Reprice resumes the durable job, or starts one when requested explicitly.
// On shutdown leave the cursor in place. Installing new prices starts a new
// pass over the remaining pending index, including previously skipped calls.
func (s *Store) Reprice(ctx context.Context, start bool) error {
	if start {
		if err := s.db.Update(func(tx *bolt.Tx) error {
			if err := usageBuckets(tx); err != nil {
				return err
			}
			return s.beginReprice(tx, false)
		}); err != nil {
			return err
		}
	}
	for ctx.Err() == nil {
		more, err := s.repriceBatch(64)
		if err != nil || !more {
			return err
		}
	}
	return ctx.Err()
}

// A pending row's sequence, not its timestamp, bounds a pass. Late events
// cannot prolong the job. Cost and missing-count deltas are the only changes
// to the rollups; a retry must never count a request or its tokens twice.
func (s *Store) repriceBatch(limit int) (more bool, err error) {
	err = s.db.Update(func(tx *bolt.Tx) error {
		var job priceProgress
		if err := s.usageMetaValue(tx, "job", &job); err != nil || !job.Running {
			return err
		}
		b := tx.Bucket(usagePending)
		cursor := b.Cursor()
		var priced int64
		for range limit {
			seq, key := cursor.Seek(binary.BigEndian.AppendUint64(nil, job.Cursor+1))
			if seq == nil || binary.BigEndian.Uint64(seq) > job.Limit {
				job.Running = false
				break
			}
			job.Cursor = binary.BigEndian.Uint64(seq)
			var record usageRecord
			if err := s.openUsage(usageEvents, key, tx.Bucket(usageEvents).Get(key), &record); err != nil {
				return err
			}
			previous := record.Unpriced
			if err := s.priceUsage(tx, &record); err != nil {
				return err
			}
			if previous != record.Unpriced {
				if err := s.putUsage(tx, usageEvents, key, record); err != nil {
					return err
				}
			}
			job.Processed++
			if record.Unpriced == "" {
				if err := s.rollup(tx, record.UsageEvent, UsageMetrics{Cost: record.Cost, Missing: -1}); err != nil {
					return err
				}
				if err := b.Delete(seq); err != nil {
					return err
				}
				priced++
				job.Priced++
			} else {
				job.Skipped++
			}
			if job.Cursor == job.Limit {
				job.Running = false
				break
			}
		}
		if priced > 0 {
			if err := s.adjustPending(tx, -priced); err != nil {
				return err
			}
		}
		more = job.Running
		return s.putUsage(tx, usageMeta, []byte("job"), job)
	})
	return more, err
}
