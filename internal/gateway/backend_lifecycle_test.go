package gateway

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/config"
	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

type lifecycleBackend struct {
	mockBackend
	closes     atomic.Int32
	onClose    func()
	mu         sync.Mutex
	order      []string
	refreshErr error
}

func (b *lifecycleBackend) record(action string) {
	b.mu.Lock()
	b.order = append(b.order, action)
	b.mu.Unlock()
}

func (b *lifecycleBackend) Models(ctx context.Context) ([]protocol.Model, error) {
	b.record("models")
	return b.mockBackend.Models(ctx)
}

func (b *lifecycleBackend) RefreshModels() { b.record("invalidate_models") }

func (b *lifecycleBackend) RefreshRemoteConfig(context.Context) error {
	b.record("refresh_remote_config")
	return b.refreshErr
}

func (b *lifecycleBackend) Close() error {
	b.closes.Add(1)
	if b.onClose != nil {
		b.onClose()
	}
	return nil
}

type lifecycleCredentials struct {
	protocol.Credentials
	identity protocol.Identity
}

func (c lifecycleCredentials) Identity() protocol.Identity { return c.identity }

func installLifecycleFactory(t *testing.T, g *testServer) *[]*lifecycleBackend {
	t.Helper()
	var created []*lifecycleBackend
	g.server.factory = func(protocol.Credentials) protocol.Backend {
		backend := &lifecycleBackend{onClose: func() {
			// A real Close waits for a background HTTP request to exit. It must
			// not hold the gateway mutex while doing so.
			if !g.server.mu.TryLock() {
				t.Error("backend closed while holding the gateway mutex")
				return
			}
			g.server.mu.Unlock()
		}}
		created = append(created, backend)
		return backend
	}
	return &created
}

func TestAccountBackendReplacementAndRemovalCloseWorkers(t *testing.T) {
	g := newTestServer(t, &mockBackend{}, config.Defaults(), nil)
	created := installLifecycleFactory(t, g)
	credentials, err := g.manager.Credentials(g.account)
	if err != nil {
		t.Fatal(err)
	}
	first := g.server.backend(credentials).(*lifecycleBackend)
	if g.server.backend(credentials) != first || len(*created) != 1 {
		t.Fatal("cached account backend was recreated")
	}
	identity := credentials.Identity()
	identity.Unified = !identity.Unified
	changed := lifecycleCredentials{Credentials: credentials, identity: identity}
	current := g.server.backend(changed).(*lifecycleBackend)
	if current == first || first.closes.Load() != 1 || current.closes.Load() != 0 {
		t.Fatal("authentication change did not retire exactly the old worker")
	}
	other, err := g.manager.Import(context.Background(), strings.NewReader(`{"id_token_email":"second@example.test","token":{"access_token":"second-fixture-access","refresh_token":"second-fixture-refresh","expiry":"2099-01-01T00:00:00Z"}}`), false)
	if err != nil {
		t.Fatal(err)
	}
	otherCredentials, err := g.manager.Credentials(other.ID)
	if err != nil {
		t.Fatal(err)
	}
	otherBackend := g.server.backend(otherCredentials).(*lifecycleBackend)
	response := g.request(t, http.MethodDelete, "/admin/accounts/"+g.account, nil)
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("account deletion status = %d", response.StatusCode)
	}
	if current.closes.Load() != 1 || first.closes.Load() != 1 || otherBackend.closes.Load() != 0 {
		t.Fatal("account removal closed the wrong workers")
	}
	// A request may already hold credentials when the account is removed.
	// It must not retain a newly created polling worker after removal.
	late := g.server.backend(credentials).(*lifecycleBackend)
	if late.closes.Load() != 1 {
		t.Fatal("late request left a removed account worker running")
	}
	g.server.mu.Lock()
	remaining := len(g.server.backends)
	g.server.mu.Unlock()
	if remaining != 1 {
		t.Fatalf("remaining backends = %d, want only the other account", remaining)
	}
}

func TestShutdownClosesBackendsAndDiscardsLateClients(t *testing.T) {
	g := newTestServer(t, &mockBackend{}, config.Defaults(), nil)
	created := installLifecycleFactory(t, g)
	credentials, err := g.manager.Credentials(g.account)
	if err != nil {
		t.Fatal(err)
	}
	first := g.server.backend(credentials).(*lifecycleBackend)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := g.server.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if first.closes.Load() != 1 || g.server.ctx.Err() == nil {
		t.Fatal("shutdown did not cancel server lifetime and close its backend")
	}
	late := g.server.backend(credentials).(*lifecycleBackend)
	if len(*created) != 2 || late.closes.Load() != 1 {
		t.Fatal("late backend was retained after shutdown")
	}
	if err := g.server.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if first.closes.Load() != 1 || late.closes.Load() != 1 {
		t.Fatal("repeated shutdown closed a backend twice")
	}
}

func TestShutdownDeadlineDoesNotWaitForUncooperativeBackendClose(t *testing.T) {
	entered, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	releaseClose := sync.OnceFunc(func() { close(release) })
	defer releaseClose()
	backend := &lifecycleBackend{onClose: func() {
		close(entered)
		<-release
		close(finished)
	}}
	g := newTestServer(t, backend, config.Defaults(), nil)
	credentials, err := g.manager.Credentials(g.account)
	if err != nil {
		t.Fatal(err)
	}
	g.server.backend(credentials)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- g.server.Shutdown(ctx) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("shutdown did not attempt backend cleanup")
	}
	select {
	case err := <-result:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("shutdown error = %v, want deadline exceeded", err)
		}
	case <-time.After(time.Second):
		t.Error("backend Close prevented shutdown from respecting its deadline")
	}
	releaseClose()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("background cleanup did not finish after backend release")
	}
}

func TestModelRefreshAttemptsRemoteConfigWithoutMakingFailureFatal(t *testing.T) {
	for _, remoteErr := range []error{nil, errors.New("synthetic remote-config failure")} {
		name := "success"
		if remoteErr != nil {
			name = "remote_failure"
		}
		t.Run(name, func(t *testing.T) {
			backend := &lifecycleBackend{refreshErr: remoteErr}
			g := newTestServer(t, backend, config.Defaults(), nil)
			response := g.request(t, http.MethodPost, "/admin/models/refresh", nil)
			body := objectResponse(t, response)
			if response.StatusCode != http.StatusOK || body["models"] == nil {
				t.Fatalf("remote config failure prevented catalog refresh: status=%d body=%v", response.StatusCode, body)
			}
			backend.mu.Lock()
			order := strings.Join(backend.order, ",")
			backend.mu.Unlock()
			if order != "invalidate_models,refresh_remote_config,models" {
				t.Fatalf("unexpected refresh order: %s", order)
			}
		})
	}
}
