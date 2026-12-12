package wire

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRemoteConfigCoalescesCredentialWakeWhileManualFetchIsStale(t *testing.T) {
	for _, changes := range []int{1, 2} {
		t.Run(fmt.Sprintf("token_changes_%d", changes), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			manualEntered, releaseManual := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(releaseManual) })
			defer release()
			extraRequest := make(chan struct{}, 1)
			var requests atomic.Int64
			wantToken := fmt.Sprintf("Bearer rotated-fixture-token-%d", changes)
			server := newRemoteConfigServer(t, func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/v1internal:listExperiments" {
					return false
				}
				_, _ = io.Copy(io.Discard, r.Body)
				switch requests.Add(1) {
				case 1:
					fmt.Fprint(w, `{"flags":[{"name":"gzip-request-min-bytes","intValue":"1"}]}`)
				case 2:
					if r.Header.Get("Authorization") != "Bearer old-token" {
						t.Error("manual refresh did not start with the old credentials")
					}
					close(manualEntered)
					select {
					case <-releaseManual:
						fmt.Fprint(w, `{"flags":[{"name":"gzip-request-min-bytes","intValue":"9000"}]}`)
					case <-r.Context().Done():
					}
				default:
					if requests.Load() > 3 {
						select {
						case extraRequest <- struct{}{}:
						default:
						}
					}
					if r.Header.Get("Authorization") != wantToken {
						t.Errorf("pending refresh token = %q, want latest token %q", r.Header.Get("Authorization"), wantToken)
					}
					fmt.Fprint(w, `{"flags":[{"name":"gzip-request-min-bytes","intValue":"7"}]}`)
				}
				return true
			})
			creds := credentials()
			client := newRemoteConfigClient(t, server, creds, Options{Context: ctx})
			if err := client.RefreshRemoteConfig(ctx); err != nil {
				t.Fatal(err)
			}
			manualResult := make(chan error, 1)
			go func() { manualResult <- client.RefreshRemoteConfig(ctx) }()
			select {
			case <-manualEntered:
			case <-ctx.Done():
				t.Fatal("manual refresh did not reach the fixture")
			}
			for i := 1; i <= changes; i++ {
				creds.mu.Lock()
				creds.token = fmt.Sprintf("rotated-fixture-token-%d", i)
				creds.mu.Unlock()
				if _, _, err := client.tokenForRequest(ctx); err != nil {
					t.Fatal(err)
				}
				if i == 1 {
					// The loop has consumed the first wake and is now waiting
					// for the gated manual fetch. A stale-completion wake must
					// not queue another poll behind the pending one.
					remoteConfigWait(t, "worker to consume the first credential wake", func() bool { return len(client.remote.wake) == 0 })
				} else if len(client.remote.wake) != 1 {
					t.Fatal("second credential change was not queued while the worker waited")
				}
			}
			release()
			select {
			case err := <-manualResult:
				if !errors.Is(err, errRemoteConfigStale) {
					t.Fatalf("old manual response error = %v, want stale epoch", err)
				}
			case <-ctx.Done():
				t.Fatal("manual refresh did not finish")
			}
			remoteConfigWait(t, "one pending refresh to publish the latest snapshot", func() bool {
				client.remote.mu.Lock()
				idle := client.remote.inFlight == nil
				client.remote.mu.Unlock()
				return idle && client.effectiveGzipMinBytes() == 7
			})
			// The normal ticker is one hour in this helper, so any fourth
			// request is an incorrectly duplicated pending refresh.
			select {
			case <-extraRequest:
				t.Fatal("stale/manual completion or queued credential changes duplicated the pending refresh")
			case <-time.After(100 * time.Millisecond):
			}
			if got := requests.Load(); got != 3 {
				t.Fatalf("remote requests = %d, want initial + stale manual + one pending refresh", got)
			}
		})
	}
}
