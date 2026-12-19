package gateway

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/config"
	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

func TestConcurrencyLimiterFIFOAndResize(t *testing.T) {
	l := newConcurrencyLimiter(1)
	if err := l.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s := l.Stats(); s.InUse != 1 || s.Limit != 1 || s.Queued != 0 {
		t.Fatalf("unexpected stats: %+v", s)
	}

	var mu sync.Mutex
	order := []int{}
	started := make(chan int, 3)
	for i := 1; i <= 3; i++ {
		id := i
		go func() {
			if err := l.Acquire(context.Background()); err != nil {
				t.Errorf("waiter %d acquire failed: %v", id, err)
				return
			}
			mu.Lock()
			order = append(order, id)
			mu.Unlock()
			started <- id
		}()
		// Wait until this waiter is registered in the FIFO queue before launching the next.
		deadline := time.Now().Add(time.Second)
		for l.Stats().Queued < id {
			if time.Now().After(deadline) {
				t.Fatalf("waiter %d did not enqueue", id)
			}
			time.Sleep(time.Millisecond)
		}
	}

	// Increasing the limit from 1 to 2 wakes waiter 1 immediately in FIFO order.
	if err := l.SetLimit(2); err != nil {
		t.Fatal(err)
	}
	if got := <-started; got != 1 {
		t.Fatalf("expected waiter 1 first, got %d", got)
	}
	if s := l.Stats(); s.InUse != 2 || s.Limit != 2 || s.Queued != 2 {
		t.Fatalf("unexpected stats after resize: %+v", s)
	}

	// Release hands slots to waiter 2 then waiter 3.
	l.Release()
	if got := <-started; got != 2 {
		t.Fatalf("expected waiter 2 second, got %d", got)
	}
	l.Release()
	if got := <-started; got != 3 {
		t.Fatalf("expected waiter 3 third, got %d", got)
	}
	l.Release()
	l.Release()
	if s := l.Stats(); s.InUse != 0 || s.Queued != 0 {
		t.Fatalf("expected idle stats, got %+v", s)
	}
	mu.Lock()
	if len(order) != 3 || order[0] != 1 || order[1] != 2 || order[2] != 3 {
		t.Fatalf("expected FIFO order [1 2 3], got %v", order)
	}
	mu.Unlock()
}

func TestConcurrencyLimiterCancellationDoesNotLeakSlot(t *testing.T) {
	l := newConcurrencyLimiter(1)
	if err := l.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- l.Acquire(ctx)
	}()
	deadline := time.Now().Add(time.Second)
	for l.Stats().Queued != 1 {
		if time.Now().After(deadline) {
			t.Fatal("waiter did not enqueue")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err := <-done; err != context.Canceled {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if s := l.Stats(); s.InUse != 1 || s.Queued != 0 {
		t.Fatalf("cancelled waiter leaked state: %+v", s)
	}
	l.Release()
	if s := l.Stats(); s.InUse != 0 || s.Queued != 0 {
		t.Fatalf("expected 0 in use after release, got %+v", s)
	}
}

func TestAdminConcurrencyEndpointAndStatus(t *testing.T) {
	g := newTestServer(t, &mockBackend{}, config.Defaults(), nil)
	r := g.request(t, "GET", "/admin/concurrency", nil)
	body := objectResponse(t, r)
	if r.StatusCode != http.StatusOK || body["limit"] != float64(8) || body["in_use"] != float64(0) || body["queued"] != float64(0) {
		t.Fatalf("unexpected default concurrency stats: status=%d body=%v", r.StatusCode, body)
	}

	r = g.request(t, "POST", "/admin/concurrency", protocol.Object{"max_concurrency": 3})
	body = objectResponse(t, r)
	if r.StatusCode != http.StatusOK || body["limit"] != float64(3) {
		t.Fatalf("failed to update concurrency: status=%d body=%v", r.StatusCode, body)
	}

	r = g.request(t, "GET", "/admin/status", nil)
	status := objectResponse(t, r)
	if r.StatusCode != http.StatusOK || status["max_concurrency"] != float64(3) {
		t.Fatalf("status did not reflect updated max_concurrency: %v", status)
	}
	conc, _ := status["concurrency"].(map[string]any)
	if conc["limit"] != float64(3) || conc["in_use"] != float64(0) || conc["queued"] != float64(0) {
		t.Fatalf("unexpected status concurrency object: %v", conc)
	}

	r = g.request(t, "POST", "/admin/concurrency", protocol.Object{"max_concurrency": 0})
	if r.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid max_concurrency, got %d", r.StatusCode)
	}
	_ = r.Body.Close()
}

func TestConcurrencySettingPersistsAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	if err := saveMaxConcurrency(dir, 5); err != nil {
		t.Fatal(err)
	}
	if got := loadMaxConcurrency(dir, 8); got != 5 {
		t.Fatalf("expected persisted max_concurrency 5, got %d", got)
	}
	if got := loadMaxConcurrency(t.TempDir(), 8); got != 8 {
		t.Fatalf("expected fallback 8 when missing, got %d", got)
	}
}
