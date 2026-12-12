package wire

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

type nativeQuotaCase struct {
	Name     string          `json:"name"`
	Response protocol.Object `json:"upstream_response"`
	Native   protocol.Object `json:"native_command_data"`
	ExitCode int             `json:"exit_code"`
	Stderr   string          `json:"stderr"`
	Requests []struct {
		Method  string            `json:"method"`
		Path    string            `json:"path"`
		Body    protocol.Object   `json:"body"`
		Headers map[string]string `json:"headers"`
	} `json:"quota_requests"`
}

// Expected data comes from the unmodified 1.5.28 executable's usage --json
// output, not a second implementation of the quota parser.
func TestQuotaMatchesOriginalExecutable(t *testing.T) {
	raw, err := os.ReadFile("testdata/native-quota-summary-1.5.28.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Cases []nativeQuotaCase `json:"cases"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Cases) != 9 {
		t.Fatal("native quota fixture is incomplete")
	}
	for _, tc := range fixture.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			if len(tc.Requests) == 0 {
				t.Fatal("case did not dispatch an original quota request")
			}
			wantRequest := tc.Requests[len(tc.Requests)-1]
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body protocol.Object
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if r.Method != wantRequest.Method || r.URL.Path != wantRequest.Path || !reflect.DeepEqual(body, wantRequest.Body) {
					t.Errorf("quota request differs: %s %s body=%#v", r.Method, r.URL.Path, body)
				}
				for _, key := range []string{"content-type", "x-goog-user-project"} {
					if got := r.Header.Get(key); got != wantRequest.Headers[key] {
						t.Errorf("native header %s=%q, want %q", key, got, wantRequest.Headers[key])
					}
				}
				if got := r.Header.Get("user-agent"); got != gatewayUserAgent("consumer") {
					t.Errorf("gateway User-Agent=%q, want its transparent identity %q", got, gatewayUserAgent("consumer"))
				}
				if r.Header.Get("Authorization") != "Bearer fixture-access-antigravity" {
					t.Error("quota request did not use this account's credentials")
				}
				_ = json.NewEncoder(w).Encode(tc.Response)
			}))
			defer server.Close()
			auth := credentials()
			auth.token = "fixture-access-antigravity"
			auth.id.QuotaProject = "fixture-project"
			client := NewClient(auth, Options{BaseURL: server.URL, SkipDiscovery: true, Models: []protocol.Model{testModel()}})
			quota, err := client.Quota(context.Background())
			if tc.Name == "both" {
				if tc.ExitCode == 0 || !strings.Contains(tc.Stderr, "oneof") || err == nil || !strings.Contains(err.Error(), "oneof") {
					t.Fatalf("fraction/count oneof must fail like the native CLI: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.Name == "legacy-buckets" {
				if len(array(quota["groups"])) != 0 {
					t.Fatal("native CLI does not promote deprecated top-level buckets to groups")
				}
				return
			}
			assertNativeQuotaData(t, quota, tc.Native)
			if _, err := time.Parse(time.RFC3339Nano, str(quota["fetched_at"])); err != nil {
				t.Fatalf("invalid fetch time: %v", err)
			}
			if tc.Name == "normal" {
				first := object(array(object(array(quota["groups"])[0])["buckets"])[0])
				if first["remaining_percent_display"] != "97.99" {
					t.Fatalf("TUI uses two decimal places, got %#v", first)
				}
			}
			if tc.Name == "meta" {
				if !reflect.DeepEqual(quota["modelAvailabilities"], tc.Response["modelAvailabilities"]) || !reflect.DeepEqual(quota["bankedResets"], tc.Response["bankedResets"]) {
					t.Fatal("typed native model availability or banked-reset data was lost")
				}
			}
		})
	}
}

func assertNativeQuotaData(t *testing.T, got, native protocol.Object) {
	t.Helper()
	if str(got["description"]) != str(native["description"]) {
		t.Fatalf("summary description differs: got %#v native %#v", got, native)
	}
	groups, wantGroups := array(got["groups"]), array(native["groups"])
	if len(groups) != len(wantGroups) {
		t.Fatalf("group count got=%d native=%d", len(groups), len(wantGroups))
	}
	for i, rawGroup := range groups {
		group, want := object(rawGroup), object(wantGroups[i])
		if str(group["display_name"]) != str(want["name"]) || str(group["description"]) != str(want["description"]) {
			t.Fatalf("group %d differs: got %#v native %#v", i, group, want)
		}
		buckets, wantBuckets := array(group["buckets"]), array(want["buckets"])
		if len(buckets) != len(wantBuckets) {
			t.Fatalf("group %d bucket count got=%d native=%d", i, len(buckets), len(wantBuckets))
		}
		for j, rawBucket := range buckets {
			bucket, wantBucket := object(rawBucket), object(wantBuckets[j])
			for _, pair := range [][2]string{{"id", "id"}, {"display_name", "name"}, {"description", "description"}, {"window", "window"}, {"reset_time", "reset_time"}} {
				if str(bucket[pair[0]]) != str(wantBucket[pair[1]]) {
					t.Errorf("group %d bucket %d %s got=%#v native=%#v", i, j, pair[0], bucket[pair[0]], wantBucket[pair[1]])
				}
			}
			if truth(bucket["disabled"]) != truth(wantBucket["disabled"]) {
				t.Error("native disabled state changed")
			}
			fraction, hasFraction := bucket["remaining_fraction"]
			wantFraction, nativeHasFraction := wantBucket["remaining_fraction"]
			if hasFraction != nativeHasFraction || !reflect.DeepEqual(fraction, wantFraction) {
				t.Errorf("fraction presence/value got=%v (%v) native=%v (%v)", fraction, hasFraction, wantFraction, nativeHasFraction)
			}
			amount, hasAmount := bucket["remaining_amount"]
			wantAmount, nativeHasAmount := wantBucket["remaining_amount"]
			if hasAmount != nativeHasAmount || (hasAmount && fmt.Sprint(amount) != fmt.Sprint(wantAmount)) {
				t.Errorf("count presence/value got=%v (%v) native=%v (%v)", amount, hasAmount, wantAmount, nativeHasAmount)
			}
			if _, ok := bucket["remaining_percent"]; ok != nativeHasFraction {
				t.Errorf("percent must only exist for native fraction buckets: %#v", bucket)
			}
			if _, exists := bucket["ambiguous"]; exists {
				t.Error("the native CLI keeps duplicate window labels independently")
			}
		}
	}
}

func TestQuotaCacheAccountIsolationAndNativeTTL(t *testing.T) {
	var calls atomic.Int32
	var fail atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if fail.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, `{"error":{"message":"quota temporarily unavailable"}}`)
			return
		}
		_ = json.NewEncoder(w).Encode(protocol.Object{"groups": []any{protocol.Object{
			"displayName": r.Header.Get("Authorization"),
			"buckets":     []any{protocol.Object{"remainingFraction": 0.5}},
		}}})
	}))
	defer server.Close()
	first := staticClient(server.URL, server.Client())
	secondAuth := credentials()
	secondAuth.token = "second-account-token"
	second := NewClient(secondAuth, Options{BaseURL: server.URL, SkipDiscovery: true, Models: []protocol.Model{testModel()}})
	data, err := first.Quota(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	object(array(data["groups"])[0])["display_name"] = "caller mutation"
	first.quotaMu.Lock()
	first.quotaAt = time.Now().Add(-4 * time.Minute)
	first.quotaMu.Unlock()
	cached, err := first.Quota(context.Background())
	if err != nil || calls.Load() != 1 || object(array(cached["groups"])[0])["display_name"] != "Bearer old-token" {
		t.Fatalf("native 300-second cache or clone broken: calls=%d data=%v err=%v", calls.Load(), cached, err)
	}
	other, err := second.Quota(context.Background())
	if err != nil || object(array(other["groups"])[0])["display_name"] != "Bearer second-account-token" || calls.Load() != 2 {
		t.Fatalf("account quota not isolated: %v %v", other, err)
	}
	first.quotaMu.Lock()
	first.quotaAt = time.Now().Add(-6 * time.Minute)
	first.quotaMu.Unlock()
	if _, err := first.Quota(context.Background()); err != nil || calls.Load() != 3 {
		t.Fatalf("expired quota did not refresh: %v calls=%d", err, calls.Load())
	}
	if _, err := first.RefreshQuota(context.Background()); err != nil || calls.Load() != 4 {
		t.Fatalf("manual refresh did not bypass cache: %v calls=%d", err, calls.Load())
	}
	fail.Store(true)
	if data, err := first.RefreshQuota(context.Background()); err == nil || data != nil {
		t.Fatalf("failed quota fetch must be an error, never 0%%: data=%v err=%v", data, err)
	}
}

type observedQuotaWait struct {
	context.Context
	entered chan struct{}
	once    sync.Once
}

func (c *observedQuotaWait) Done() <-chan struct{} {
	c.once.Do(func() { close(c.entered) })
	return c.Context.Done()
}

func TestQuotaConcurrentRefreshCoalescesAndWaiterCanCancel(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
		}
		fmt.Fprint(w, `{"groups":[{"displayName":"one fetch","buckets":[{"remainingFraction":0.7}]}]}`)
	}))
	defer server.Close()
	client := staticClient(server.URL, server.Client())
	first := make(chan error, 1)
	go func() { _, err := client.RefreshQuota(context.Background()); first <- err }()
	<-entered
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	waitCtx := &observedQuotaWait{Context: ctx, entered: make(chan struct{})}
	canceled := make(chan error, 1)
	go func() { _, err := client.RefreshQuota(waitCtx); canceled <- err }()
	<-waitCtx.entered
	cancel()
	select {
	case err := <-canceled:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("waiting refresh ignored cancellation: %v", err)
		}
	case <-time.After(time.Second):
		t.Error("waiting refresh remained blocked on the network mutex")
	}
	joinedCtx := &observedQuotaWait{Context: context.Background(), entered: make(chan struct{})}
	joined := make(chan error, 1)
	go func() { _, err := client.RefreshQuota(joinedCtx); joined <- err }()
	<-joinedCtx.entered
	close(release)
	for _, err := range []error{<-first, <-joined} {
		if err != nil {
			t.Error(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("concurrent forced refreshes made %d upstream calls", calls.Load())
	}
}
