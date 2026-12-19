package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

const (
	minMaxConcurrency   = 1
	maxMaxConcurrency   = 1024
	runtimeSettingsFile = "runtime-settings.json"
)

type runtimeSettings struct {
	MaxConcurrency int `json:"max_concurrency"`
}

func loadMaxConcurrency(stateDir string, fallback int) int {
	if stateDir == "" {
		return fallback
	}
	data, err := os.ReadFile(filepath.Join(stateDir, runtimeSettingsFile))
	if err != nil {
		return fallback
	}
	var rs runtimeSettings
	if err := json.Unmarshal(data, &rs); err != nil {
		return fallback
	}
	if rs.MaxConcurrency < minMaxConcurrency || rs.MaxConcurrency > maxMaxConcurrency {
		return fallback
	}
	return rs.MaxConcurrency
}

func saveMaxConcurrency(stateDir string, limit int) error {
	if stateDir == "" {
		return nil
	}
	if limit < minMaxConcurrency || limit > maxMaxConcurrency {
		return fmt.Errorf("max_concurrency must be between %d and %d", minMaxConcurrency, maxMaxConcurrency)
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(runtimeSettings{MaxConcurrency: limit}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(stateDir, runtimeSettingsFile+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil && !errors.Is(err, os.ErrInvalid) {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	target := filepath.Join(stateDir, runtimeSettingsFile)
	if err := os.Rename(tmpPath, target); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// ConcurrencyStats reports a snapshot of the global model-request concurrency window.
type ConcurrencyStats struct {
	InUse  int `json:"in_use"`
	Limit  int `json:"limit"`
	Queued int `json:"queued"`
}

// concurrencyLimiter enforces a dynamically resizable, strict-FIFO global window
// over active upstream model requests. Callers exceeding the limit wait in order
// until a slot is released or their context is cancelled.
type concurrencyLimiter struct {
	mu      sync.Mutex
	limit   int
	inUse   int
	waiters []chan struct{}
}

func newConcurrencyLimiter(limit int) *concurrencyLimiter {
	if limit < minMaxConcurrency {
		limit = minMaxConcurrency
	}
	if limit > maxMaxConcurrency {
		limit = maxMaxConcurrency
	}
	return &concurrencyLimiter{limit: limit}
}

func (l *concurrencyLimiter) Acquire(ctx context.Context) error {
	l.mu.Lock()
	if l.inUse < l.limit && len(l.waiters) == 0 {
		l.inUse++
		l.mu.Unlock()
		return nil
	}
	ch := make(chan struct{})
	l.waiters = append(l.waiters, ch)
	l.mu.Unlock()

	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		l.mu.Lock()
		for i, w := range l.waiters {
			if w == ch {
				copy(l.waiters[i:], l.waiters[i+1:])
				l.waiters[len(l.waiters)-1] = nil
				l.waiters = l.waiters[:len(l.waiters)-1]
				l.mu.Unlock()
				return ctx.Err()
			}
		}
		// A release or limit increase already handed a slot to ch before we
		// acquired l.mu. Return that slot so waiters keep progressing.
		l.releaseLocked()
		l.mu.Unlock()
		return ctx.Err()
	}
}

func (l *concurrencyLimiter) Release() {
	l.mu.Lock()
	l.releaseLocked()
	l.mu.Unlock()
}

func (l *concurrencyLimiter) releaseLocked() {
	if l.inUse > 0 {
		l.inUse--
	}
	l.wakeLocked()
}

func (l *concurrencyLimiter) wakeLocked() {
	for l.inUse < l.limit && len(l.waiters) > 0 {
		ch := l.waiters[0]
		l.waiters[0] = nil
		l.waiters = l.waiters[1:]
		l.inUse++
		close(ch)
	}
}

func (l *concurrencyLimiter) SetLimit(limit int) error {
	if limit < minMaxConcurrency || limit > maxMaxConcurrency {
		return fmt.Errorf("max_concurrency must be between %d and %d", minMaxConcurrency, maxMaxConcurrency)
	}
	l.mu.Lock()
	l.limit = limit
	l.wakeLocked()
	l.mu.Unlock()
	return nil
}

func (l *concurrencyLimiter) Stats() ConcurrencyStats {
	l.mu.Lock()
	stats := ConcurrencyStats{
		InUse:  l.inUse,
		Limit:  l.limit,
		Queued: len(l.waiters),
	}
	l.mu.Unlock()
	return stats
}
