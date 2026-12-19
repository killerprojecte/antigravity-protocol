package state

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Input includes cache reads and reported writes. Output includes reasoning.
// A nil Write means the upstream didn't supply a count, not a cache miss.
type UsageEvent struct {
	ID, Account, Model, Pool       string
	At                             time.Time
	Input, Output, Read, Reasoning int64
	Write                          *int64
}

type usageRecord struct {
	UsageEvent
	Cost     float64
	Version  uint64
	Unpriced string `json:",omitempty"`
}

type UsageMetrics struct {
	Requests  int64   `json:"requests"`
	Input     int64   `json:"input"`
	Output    int64   `json:"output"`
	Read      int64   `json:"read"`
	Write     *int64  `json:"write"`
	Reasoning int64   `json:"reasoning"`
	Cost      float64 `json:"cost"`
	Missing   int64   `json:"missing"`
}

func (m *UsageMetrics) add(v UsageMetrics) {
	m.Requests += v.Requests
	m.Input += v.Input
	m.Output += v.Output
	m.Read += v.Read
	if v.Write != nil {
		if m.Write == nil {
			m.Write = new(int64)
		}
		*m.Write += *v.Write
	}
	m.Reasoning += v.Reasoning
	m.Cost += v.Cost
	m.Missing += v.Missing
}

func (r usageRecord) metrics() UsageMetrics {
	m := UsageMetrics{Requests: 1, Input: r.Input, Output: r.Output, Read: r.Read, Write: r.Write, Reasoning: r.Reasoning, Cost: r.Cost}
	if r.Unpriced != "" {
		m.Missing = 1
	}
	return m
}

type usageAggregate struct {
	Account, Model, Pool string
	UsageMetrics
}

var (
	usageEvents  = []byte("usage.events")
	usageIDs     = []byte("usage.ids")
	usageHours   = []byte("usage.hours")
	usageDays    = []byte("usage.days")
	usagePending = []byte("usage.pending")
	usageMeta    = []byte("usage.meta")
	usagePrices  = []byte("usage.prices")
)

// Buckets are independent of the response retention policy. Indexes expose
// only timestamps, sequences and opaque IDs. Bind ciphertext to its exact slot.
func usageBuckets(tx *bolt.Tx) error {
	for _, name := range [][]byte{usageEvents, usageIDs, usageHours, usageDays, usagePending, usageMeta, usagePrices} {
		if _, err := tx.CreateBucketIfNotExists(name); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) putUsage(tx *bolt.Tx, bucket, key []byte, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	sealed, err := s.Seal(data, string(bucket)+"/"+string(key))
	if err != nil {
		return err
	}
	return tx.Bucket(bucket).Put(key, []byte(sealed))
}

func (s *Store) openUsage(bucket, key, value []byte, target any) error {
	data, err := s.Unseal(string(value), string(bucket)+"/"+string(key))
	if err != nil {
		return err
	}
	return json.Unmarshal(data, target)
}

func usageTime(t time.Time) []byte {
	k := make([]byte, 12, 44)
	binary.BigEndian.PutUint64(k, uint64(t.Unix())^(1<<63))
	binary.BigEndian.PutUint32(k[8:], uint32(t.Nanosecond()))
	return k
}

// RecordUsage commits the deduplication key, encrypted detail and both UTC
// rollups together. No network call or catalog scan occurs on this path.
func (s *Store) RecordUsage(e UsageEvent) error {
	if e.ID == "" || e.Account == "" || e.Model == "" || strings.ContainsRune(e.Account, 0) {
		return errors.New("usage requires an ID, account and model")
	}
	if e.Input < 0 || e.Read < 0 || e.Read > e.Input || e.Reasoning < 0 || e.Output < e.Reasoning ||
		(e.Write != nil && (*e.Write < 0 || *e.Write > e.Input-e.Read)) {
		return errors.New("inconsistent usage counts")
	}
	if e.At.IsZero() {
		e.At = s.opts.Now()
	}
	e.At = e.At.UTC()
	if e.Pool == "" {
		e.Pool = ModelPool(e.Model)
	}
	if e.Pool != "Claude" && e.Pool != "Gemini" && e.Pool != "Unknown" {
		return errors.New("invalid usage pool")
	}
	id := sessionIndexKey(e.Account, e.ID)
	key := append(usageTime(e.At), id...)
	return s.db.Update(func(tx *bolt.Tx) error {
		if err := usageBuckets(tx); err != nil {
			return err
		}
		ids := tx.Bucket(usageIDs)
		if ids.Get(id) != nil {
			return nil
		}
		if err := ids.Put(id, key); err != nil {
			return err
		}
		record := usageRecord{UsageEvent: e}
		if err := s.priceUsage(tx, &record); err != nil {
			return err
		}
		if record.Unpriced != "" {
			b := tx.Bucket(usagePending)
			n, err := b.NextSequence()
			if err != nil {
				return err
			}
			if err := b.Put(binary.BigEndian.AppendUint64(nil, n), key); err != nil {
				return err
			}
			if err := s.adjustPending(tx, 1); err != nil {
				return err
			}
		}
		if err := s.putUsage(tx, usageEvents, key, record); err != nil {
			return err
		}
		return s.rollup(tx, e, record.metrics())
	})
}

func (s *Store) rollup(tx *bolt.Tx, e UsageEvent, delta UsageMetrics) error {
	id := sessionIndexKey(e.Account, e.Pool+"\x00"+e.Model)
	for _, period := range []struct {
		bucket []byte
		width  time.Duration
	}{{usageHours, time.Hour}, {usageDays, 24 * time.Hour}} {
		key := append(usageTime(e.At.Truncate(period.width)), id...)
		row := usageAggregate{Account: e.Account, Model: e.Model, Pool: e.Pool}
		if data := tx.Bucket(period.bucket).Get(key); data != nil {
			if err := s.openUsage(period.bucket, key, data, &row); err != nil {
				return err
			}
		}
		row.add(delta)
		if err := s.putUsage(tx, period.bucket, key, row); err != nil {
			return err
		}
	}
	return nil
}
