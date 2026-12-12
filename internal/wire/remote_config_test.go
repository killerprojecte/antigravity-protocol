package wire

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

type nativeRemoteReply struct {
	Status int             `json:"status"`
	JSON   json.RawMessage `json:"json"`
}

type nativeRemoteFixture struct {
	Cases []struct {
		ID              string `json:"id"`
		FixtureResponse struct {
			Sequences struct {
				List []nativeRemoteReply `json:"listExperiments"`
			} `json:"__response_sequences__"`
		} `json:"fixture_response"`
		Thresholds []int64 `json:"expected_thresholds"`
		Errors     []bool  `json:"expected_errors"`
	} `json:"cases"`
	Migration struct {
		List   json.RawMessage `json:"listExperiments"`
		Config json.RawMessage `json:"fetchConfig"`
	} `json:"migration_fixture"`
}

func readNativeRemoteFixture(t *testing.T) nativeRemoteFixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/native-remote-config-1.5.30.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture nativeRemoteFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Cases) == 0 {
		t.Fatal("missing original remote configuration observations")
	}
	return fixture
}

// All control and inference services in these tests terminate in this server.
// The default account responses avoid testing unrelated onboarding branches.
func newRemoteConfigServer(t *testing.T, handle func(http.ResponseWriter, *http.Request) bool) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if handle != nil && handle(w, r) {
			return
		}
		switch r.URL.Path {
		case "/v1internal:loadCodeAssist":
			fmt.Fprint(w, `{"cloudaicompanionProject":"fixture-project","currentTier":{"id":"standard-tier"},"paidTier":{"id":"paid-tier"}}`)
		case "/v1alpha:fetchLicenses":
			fmt.Fprint(w, `{"licenses":[{"userTier":"paid-tier"}]}`)
		case "/v1internal:fetchAvailableModels":
			fmt.Fprint(w, `{"models":{"gemini-test":{"displayName":"Fixture","model":"MODEL_GOOGLE_GEMINI_2_5_PRO","apiProvider":"API_PROVIDER_INTERNAL","modelProvider":"MODEL_PROVIDER_GOOGLE","maxTokens":1048576,"maxOutputTokens":8192}},"defaultAgentModelId":"gemini-test","agentModelSorts":[{"groups":[{"modelIds":["gemini-test"]}]}]}`)
		default:
			t.Errorf("unexpected remote configuration request: %s %s", r.Method, r.URL)
			http.Error(w, `{"error":{"message":"unhandled fixture route"}}`, http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func newRemoteConfigClient(t *testing.T, server *httptest.Server, creds *testCredentials, opts Options) *Client {
	t.Helper()
	if creds == nil {
		creds = credentials()
	}
	opts.BaseURL, opts.AICodeURL = server.URL, server.URL
	client := NewClient(creds, opts)
	client.remote.interval = time.Hour
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Error(err)
		}
	})
	return client
}

func remoteConfigWait(t *testing.T, description string, condition func() bool) {
	t.Helper()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for !condition() {
		select {
		case <-deadline.C:
			t.Fatal("timed out waiting for " + description)
		case <-ticker.C:
		}
	}
}

func TestNativeRemoteConfigSnapshotEvidence(t *testing.T) {
	fixture := readNativeRemoteFixture(t)
	for _, test := range fixture.Cases {
		t.Run(test.ID, func(t *testing.T) {
			replies := test.FixtureResponse.Sequences.List
			if len(replies) != len(test.Thresholds) || len(replies) != len(test.Errors) {
				t.Fatal("incomplete original snapshot fixture")
			}
			var calls atomic.Int64
			server := newRemoteConfigServer(t, func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/v1internal:listExperiments" {
					return false
				}
				index := min(int(calls.Add(1))-1, len(replies)-1)
				w.WriteHeader(replies[index].Status)
				_, _ = w.Write(replies[index].JSON)
				return true
			})
			client := newRemoteConfigClient(t, server, nil, Options{})
			raw := bytes.Repeat([]byte(`{"text":"fixture request with repeated content"}`), 512)
			endpoint, _ := url.Parse("https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent")
			for i, expected := range test.Thresholds {
				err := client.RefreshRemoteConfig(context.Background())
				if (err != nil) != test.Errors[i] {
					t.Fatalf("refresh %d error=%v, expected_error=%t", i, err, test.Errors[i])
				}
				if got := client.effectiveGzipMinBytes(); got != expected {
					t.Fatalf("refresh %d threshold=%d, original=%d", i, got, expected)
				}
				_, compressed := client.compression(raw, endpoint, true)
				if want := expected > 0 && expected <= int64(len(raw)); compressed != want {
					t.Fatalf("refresh %d did not apply the remote threshold to inference compression", i)
				}
			}
			if got := calls.Load(); got != int64(len(replies)) {
				t.Fatalf("manual refresh count=%d, want %d", got, len(replies))
			}
		})
	}
}

func TestRemoteConfigRequestProjectAndHeaders(t *testing.T) {
	for _, test := range []struct {
		name, route, saved, discovered, headerOverride string
		wantProject, wantHeader                        string
	}{
		{"saved_ccpa", "ccpa", "saved-project", "different-discovered-project", "header-only-project", "saved-project", "header-only-project"},
		{"fresh_ccpa", "ccpa", "", "discovered-project", "", "discovered-project", ""},
		{"saved_aicode", "aicode", "saved-project", "unused-project", "", "saved-project", "saved-project"},
		{"fresh_aicode", "aicode", "", "unused-project", "", "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int64
			server := newRemoteConfigServer(t, func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path == "/v1internal:loadCodeAssist" {
					if test.route == "aicode" {
						t.Error("AICode remote configuration must not invent CCPA account discovery")
					}
					_ = json.NewEncoder(w).Encode(protocol.Object{"cloudaicompanionProject": test.discovered, "currentTier": protocol.Object{"id": "standard-tier"}, "paidTier": protocol.Object{"id": "paid-tier"}})
					return true
				}
				if r.URL.Path != "/v1internal:listExperiments" {
					return false
				}
				calls.Add(1)
				var body protocol.Object
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				want := protocol.Object{}
				if test.wantProject != "" {
					want["project"] = test.wantProject
				}
				if !reflect.DeepEqual(body, want) {
					t.Errorf("native experiment body=%#v, want %#v", body, want)
				}
				if r.Method != http.MethodPost || r.URL.RawQuery != "" || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Content-Encoding") != "" {
					t.Error("listExperiments must be a plain JSON POST without query parameters")
				}
				if r.UserAgent() != nativeUserAgent("consumer") || r.Header.Get("Authorization") != "Bearer old-token" || r.Header.Get("X-Goog-User-Project") != test.wantHeader {
					t.Error("native experiment authentication, UA, or independent quota-project header changed")
				}
				fmt.Fprint(w, `{"flags":[{"name":"gzip-request-min-bytes","intValue":"1"}]}`)
				return true
			})
			creds := credentials()
			creds.id.ProjectID, creds.id.QuotaProject = test.saved, test.saved
			client := newRemoteConfigClient(t, server, creds, Options{Route: test.route, QuotaProject: test.headerOverride})
			if err := client.RefreshRemoteConfig(context.Background()); err != nil {
				t.Fatal(err)
			}
			if calls.Load() != 1 || client.effectiveGzipMinBytes() != 1 {
				t.Fatal("remote configuration was not loaded once for the prepared account")
			}
		})
	}
}

func TestRemoteConfigInitialFailureDoesNotBlockModels(t *testing.T) {
	server := newRemoteConfigServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/v1internal:listExperiments" {
			return false
		}
		http.Error(w, `{"error":{"message":"fixture temporary failure"}}`, http.StatusServiceUnavailable)
		return true
	})
	client := newRemoteConfigClient(t, server, nil, Options{})
	models, err := client.Models(context.Background())
	if err != nil || len(models) == 0 {
		t.Fatalf("failed initial remote configuration blocked the native catalog: %v", err)
	}
	if client.effectiveGzipMinBytes() != 0 {
		t.Fatal("failed first load must retain the native zero default")
	}
	if err := client.RefreshRemoteConfig(context.Background()); err == nil {
		t.Fatal("explicit manual refresh must report its remote failure")
	}
}

func TestRemoteConfigConcurrentInitialLoad(t *testing.T) {
	var calls atomic.Int64
	entered, release := make(chan struct{}, 1), make(chan struct{})
	server := newRemoteConfigServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/v1internal:listExperiments" {
			return false
		}
		calls.Add(1)
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-release:
			fmt.Fprint(w, `{"flags":[{"name":"gzip-request-min-bytes","intValue":"1"}]}`)
		case <-r.Context().Done():
		}
		return true
	})
	client := newRemoteConfigClient(t, server, nil, Options{})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	const count = 16
	results := make(chan error, count)
	var start sync.WaitGroup
	start.Add(1)
	for range count {
		go func() {
			start.Wait()
			results <- client.prepare(ctx)
		}()
	}
	start.Done()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("initial remote fetch did not start")
	}
	close(release)
	for range count {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 || client.effectiveGzipMinBytes() != 1 {
		t.Fatalf("concurrent startup duplicated remote configuration: calls=%d", calls.Load())
	}
}

func TestRemoteConfigWaiterCancellationDoesNotCancelSharedFetch(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	server := newRemoteConfigServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/v1internal:listExperiments" {
			return false
		}
		once.Do(func() { close(entered) })
		select {
		case <-release:
			fmt.Fprint(w, `{"flags":[{"name":"gzip-request-min-bytes","intValue":"1"}]}`)
		case <-r.Context().Done():
		}
		return true
	})
	client := newRemoteConfigClient(t, server, nil, Options{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- client.prepare(ctx) }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("shared fetch did not start")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled caller returned %v", err)
	}
	close(release)
	if err := client.prepare(context.Background()); err != nil || client.effectiveGzipMinBytes() != 1 {
		t.Fatalf("one cancelled waiter cancelled the account's shared refresh: %v", err)
	}
}

func TestRemoteConfigPeriodicUpdateAndOwnerCancellation(t *testing.T) {
	var calls, value atomic.Int64
	value.Store(1)
	blocked, stopped := make(chan struct{}), make(chan struct{})
	abort := make(chan struct{})
	defer close(abort)
	var block atomic.Bool
	var once sync.Once
	server := newRemoteConfigServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/v1internal:listExperiments" {
			return false
		}
		calls.Add(1)
		if block.Load() {
			// Consume the POST body so net/http can observe a peer disconnect
			// while the handler waits for the simulated remote response.
			_, _ = io.Copy(io.Discard, r.Body)
			once.Do(func() { close(blocked) })
			select {
			case <-r.Context().Done():
				close(stopped)
			case <-abort:
			}
			return true
		}
		fmt.Fprintf(w, `{"flags":[{"name":"gzip-request-min-bytes","intValue":"%d"}]}`, value.Load())
		return true
	})
	owner, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := newRemoteConfigClient(t, server, nil, Options{Context: owner})
	client.remote.interval = 10 * time.Millisecond
	if err := client.RefreshRemoteConfig(context.Background()); err != nil {
		t.Fatal(err)
	}
	value.Store(0)
	remoteConfigWait(t, "periodic remote update", func() bool { return client.effectiveGzipMinBytes() == 0 })
	block.Store(true)
	select {
	case <-blocked:
	case <-time.After(2 * time.Second):
		t.Fatal("next background refresh did not start")
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("owner cancellation did not cancel the in-flight remote request")
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	before := calls.Load()
	time.Sleep(30 * time.Millisecond)
	if calls.Load() != before {
		t.Fatal("remote worker continued fetching after Close")
	}
}

func TestRemoteConfigOfflineAndExplicitOverrides(t *testing.T) {
	t.Run("offline", func(t *testing.T) {
		var calls atomic.Int64
		server := newRemoteConfigServer(t, func(w http.ResponseWriter, r *http.Request) bool {
			calls.Add(1)
			fmt.Fprint(w, `{}`)
			return true
		})
		client := newRemoteConfigClient(t, server, nil, Options{SkipDiscovery: true, Models: []protocol.Model{testModel()}})
		if err := client.RefreshRemoteConfig(context.Background()); err != nil {
			t.Fatal(err)
		}
		if models, err := client.Models(context.Background()); err != nil || len(models) == 0 {
			t.Fatalf("offline model catalog failed: %v", err)
		}
		if calls.Load() != 0 || client.effectiveGzipMinBytes() != 0 {
			t.Fatal("offline discovery started remote configuration or invented a native default")
		}
	})
	for _, override := range []int64{0, 4096} {
		t.Run(fmt.Sprintf("override_%d", override), func(t *testing.T) {
			var calls atomic.Int64
			server := newRemoteConfigServer(t, func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/v1internal:listExperiments" {
					return false
				}
				calls.Add(1)
				fmt.Fprint(w, `{"flags":[{"name":"gzip-request-min-bytes","intValue":"1"}]}`)
				return true
			})
			client := newRemoteConfigClient(t, server, nil, Options{GzipMinBytes: gzipOverride(override)})
			if err := client.RefreshRemoteConfig(context.Background()); err != nil {
				t.Fatal(err)
			}
			if calls.Load() != 1 || client.effectiveGzipMinBytes() != override {
				t.Fatal("explicit local override must win without disabling the remote configuration path")
			}
		})
	}
}

func TestRemoteConfigAICodeHandoffHeadersAndUnknownFields(t *testing.T) {
	fixture := readNativeRemoteFixture(t)
	for _, devProject := range []string{"", "fixture-dev-project"} {
		t.Run("dev_project="+devProject, func(t *testing.T) {
			t.Setenv("AICODE_DEV_PROJECT", devProject)
			var ccpa, aicode atomic.Int64
			server := newRemoteConfigServer(t, func(w http.ResponseWriter, r *http.Request) bool {
				switch r.URL.Path {
				case "/v1internal:listExperiments":
					ccpa.Add(1)
					_, _ = w.Write(fixture.Migration.List)
				case "/v1alpha:fetchConfig":
					aicode.Add(1)
					body, err := io.ReadAll(r.Body)
					if err != nil || len(body) != 0 || r.Method != http.MethodGet || r.URL.RawQuery != "" {
						t.Error("AICode config request must be GET with no body or query")
					}
					if r.Header.Get("Content-Type") != "" || r.Header.Get("Content-Encoding") != "" || r.Header.Get("X-Goog-User-Project") != devProject {
						t.Error("AICode config inherited request encoding or the ordinary quota-project header")
					}
					if r.UserAgent() != nativeUserAgent("consumer") || r.Header.Get("Authorization") != "Bearer old-token" {
						t.Error("AICode config lost native application authentication")
					}
					_, _ = w.Write(fixture.Migration.Config)
				default:
					return false
				}
				return true
			})
			client := newRemoteConfigClient(t, server, nil, Options{QuotaProject: "must-not-reach-fetch-config"})
			if err := client.RefreshRemoteConfig(context.Background()); err != nil {
				t.Fatal(err)
			}
			if ccpa.Load() != 1 || aicode.Load() != 1 || client.effectiveGzipMinBytes() != 0 {
				t.Fatalf("initial handoff did not apply the original AICode snapshot: ccpa=%d aicode=%d threshold=%d", ccpa.Load(), aicode.Load(), client.effectiveGzipMinBytes())
			}
		})
	}
}

func TestRemoteConfigAICodeCacheForceRefreshAndFallback(t *testing.T) {
	var ccpa, aicode, threshold, status atomic.Int64
	threshold.Store(1)
	status.Store(http.StatusOK)
	var migrate atomic.Bool
	migrate.Store(true)
	server := newRemoteConfigServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch r.URL.Path {
		case "/v1internal:listExperiments":
			ccpa.Add(1)
			fmt.Fprintf(w, `{"flags":[{"name":"use-aicode-mendel","boolValue":%t},{"name":"gzip-request-min-bytes","intValue":"17"}]}`, migrate.Load())
		case "/v1alpha:fetchConfig":
			aicode.Add(1)
			w.WriteHeader(int(status.Load()))
			if status.Load() != http.StatusOK {
				fmt.Fprint(w, `{"error":{"message":"synthetic config failure"}}`)
				return true
			}
			fmt.Fprintf(w, `{"experimentConfig":{"experimentFlags":[{"name":"use-aicode-mendel","boolValue":%t},{"name":"gzip-request-min-bytes","intValue":"%d"}]}}`, migrate.Load(), threshold.Load())
		default:
			return false
		}
		return true
	})
	client := newRemoteConfigClient(t, server, nil, Options{})
	if err := client.RefreshRemoteConfig(context.Background()); err != nil {
		t.Fatal(err)
	}
	threshold.Store(4096)
	if err := client.pollRemoteConfig(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if aicode.Load() != 1 || client.effectiveGzipMinBytes() != 1 {
		t.Fatal("ordinary polling ignored the native 30-second AICode config cache")
	}
	if err := client.RefreshRemoteConfig(context.Background()); err != nil {
		t.Fatal(err)
	}
	if aicode.Load() != 2 || ccpa.Load() != 1 || client.effectiveGzipMinBytes() != 4096 {
		t.Fatal("manual refresh did not bypass the AICode cache")
	}
	status.Store(http.StatusInternalServerError)
	if err := client.RefreshRemoteConfig(context.Background()); err != nil {
		t.Fatalf("successful CCPA fallback should recover AICode failure: %v", err)
	}
	if aicode.Load() != 3 || ccpa.Load() != 2 || client.effectiveGzipMinBytes() != 17 {
		t.Fatal("AICode failure did not fall back once, or triggered a second handoff in the same poll")
	}
	status.Store(http.StatusOK)
	migrate.Store(false)
	if err := client.RefreshRemoteConfig(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := client.RefreshRemoteConfig(context.Background()); err != nil {
		t.Fatal(err)
	}
	if aicode.Load() != 4 || ccpa.Load() != 3 || client.effectiveGzipMinBytes() != 17 {
		t.Fatal("clearing the migration flag did not restore the CCPA configuration route")
	}
}

func TestRemoteConfigAICodeHandoffFailureKeepsCCPAAndScopeCooldown(t *testing.T) {
	for _, scopeMissing := range []bool{false, true} {
		t.Run(fmt.Sprintf("missing_scope=%t", scopeMissing), func(t *testing.T) {
			var ccpa, aicode atomic.Int64
			server := newRemoteConfigServer(t, func(w http.ResponseWriter, r *http.Request) bool {
				switch r.URL.Path {
				case "/v1internal:listExperiments":
					ccpa.Add(1)
					fmt.Fprint(w, `{"flags":[{"name":"use-aicode-mendel","boolValue":true},{"name":"gzip-request-min-bytes","intValue":"1"}]}`)
				case "/v1alpha:fetchConfig":
					aicode.Add(1)
					if scopeMissing {
						w.WriteHeader(http.StatusForbidden)
						fmt.Fprint(w, `{"error":{"code":403,"details":[{"reason":"ACCESS_TOKEN_SCOPE_INSUFFICIENT"}]}}`)
					} else {
						w.WriteHeader(http.StatusInternalServerError)
						fmt.Fprint(w, `{"error":{"message":"fixture failure"}}`)
					}
				default:
					return false
				}
				return true
			})
			client := newRemoteConfigClient(t, server, nil, Options{})
			for range 2 {
				if err := client.RefreshRemoteConfig(context.Background()); err != nil {
					t.Fatal(err)
				}
				if client.effectiveGzipMinBytes() != 1 {
					t.Fatal("failed handoff discarded the successful CCPA response")
				}
			}
			wantAICode := int64(2)
			if scopeMissing {
				wantAICode = 1
			}
			if ccpa.Load() != 2 || aicode.Load() != wantAICode {
				t.Fatalf("fallback/cooldown requests: ccpa=%d aicode=%d, want 2/%d", ccpa.Load(), aicode.Load(), wantAICode)
			}
		})
	}
}

func TestRemoteConfigMigrationIsConsumerOnly(t *testing.T) {
	server := newRemoteConfigServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/v1internal:listExperiments" {
			return false
		}
		fmt.Fprint(w, `{"flags":[{"name":"use-aicode-mendel","boolValue":true},{"name":"gzip-request-min-bytes","intValue":"1"}]}`)
		return true
	})
	creds := credentials()
	creds.id.Track = "gcp"
	client := newRemoteConfigClient(t, server, creds, Options{})
	if err := client.RefreshRemoteConfig(context.Background()); err != nil {
		t.Fatal(err)
	}
	if client.effectiveGzipMinBytes() != 1 {
		t.Fatal("business account lost its CCPA configuration")
	}
}

type remoteConfigRoundTripFunc func(*http.Request) (*http.Response, error)

func (f remoteConfigRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestRemoteConfigAICodeRequestDeadlines(t *testing.T) {
	var ccpa atomic.Int64
	server := newRemoteConfigServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/v1internal:listExperiments" {
			return false
		}
		ccpa.Add(1)
		fmt.Fprint(w, `{"flags":[{"name":"use-aicode-mendel","boolValue":true},{"name":"gzip-request-min-bytes","intValue":"1"}]}`)
		return true
	})
	deadlines := make(chan time.Duration, 2)
	next := server.Client().Transport
	if next == nil {
		next = http.DefaultTransport
	}
	httpClient := &http.Client{Transport: remoteConfigRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/v1alpha:fetchConfig" {
			return next.RoundTrip(r)
		}
		deadline, ok := r.Context().Deadline()
		if !ok {
			t.Error("AICode configuration request has no native time budget")
		}
		deadlines <- time.Until(deadline)
		return nil, context.DeadlineExceeded
	})}
	client := newRemoteConfigClient(t, server, nil, Options{HTTPClient: httpClient})
	for range 2 {
		if err := client.RefreshRemoteConfig(context.Background()); err != nil {
			t.Fatal("successful CCPA response must survive an AICode timeout:", err)
		}
	}
	first, second := <-deadlines, <-deadlines
	if first <= 0 || first > 1500*time.Millisecond {
		t.Fatalf("initial handoff budget=%v, want the remaining portion of 1.5s", first)
	}
	if second <= 8*time.Second || second > 10*time.Second {
		t.Fatalf("established AICode timeout=%v, want 10s", second)
	}
	if ccpa.Load() != 2 || client.effectiveGzipMinBytes() != 1 {
		t.Fatal("bounded AICode attempts did not retain their successful CCPA fallback")
	}
}

func TestRemoteConfigCredentialChangeFencesOldReplies(t *testing.T) {
	for _, test := range []struct {
		name, oldPath string
		oldScopeError bool
	}{
		{"ccpa_success", "/v1internal:listExperiments", false},
		{"aicode_success", "/v1alpha:fetchConfig", false},
		{"aicode_scope_error", "/v1alpha:fetchConfig", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			migrate := test.oldPath == "/v1alpha:fetchConfig"
			var ccpa, aicode, newCCPA, newAICode atomic.Int64
			entered, release := make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			releaseReply := func() { releaseOnce.Do(func() { close(release) }) }
			defer releaseReply()
			writeFlags := func(w http.ResponseWriter, isAICode bool, threshold int64) {
				flags := []protocol.Object{
					{"name": "gzip-request-min-bytes", "intValue": fmt.Sprint(threshold)},
					{"name": "use-aicode-mendel", "boolValue": migrate},
					{"name": "use-aicode-preprod-endpoint", "boolValue": true},
					{"name": "enable-inference-traffic-migration", "boolValue": true},
					{"name": "disable-ccpa-admin-controls", "boolValue": true},
				}
				body := protocol.Object{"flags": flags}
				if isAICode {
					body = protocol.Object{"experimentConfig": protocol.Object{"experimentFlags": flags}}
				}
				_ = json.NewEncoder(w).Encode(body)
			}
			server := newRemoteConfigServer(t, func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path == "/identity-ping" {
					fmt.Fprint(w, `{}`)
					return true
				}
				var count int64
				switch r.URL.Path {
				case "/v1internal:listExperiments":
					count = ccpa.Add(1)
				case "/v1alpha:fetchConfig":
					count = aicode.Add(1)
				default:
					return false
				}
				isAICode := r.URL.Path == "/v1alpha:fetchConfig"
				isNew := r.Header.Get("Authorization") == "Bearer rotated-fixture-token"
				if isNew {
					if isAICode {
						newAICode.Add(1)
					} else {
						newCCPA.Add(1)
					}
				}
				if r.URL.Path == test.oldPath && count == 2 && !isNew {
					_, _ = io.Copy(io.Discard, r.Body)
					close(entered)
					select {
					case <-release:
					case <-r.Context().Done():
						return true
					}
					if test.oldScopeError {
						w.WriteHeader(http.StatusForbidden)
						fmt.Fprint(w, `{"error":{"code":403,"details":[{"reason":"ACCESS_TOKEN_SCOPE_INSUFFICIENT"}]}}`)
					} else {
						writeFlags(w, isAICode, 9000)
					}
					return true
				}
				value := int64(1)
				if isNew {
					value = 17
				}
				writeFlags(w, isAICode, value)
				return true
			})
			creds := credentials()
			client := newRemoteConfigClient(t, server, creds, Options{})
			if err := client.RefreshRemoteConfig(context.Background()); err != nil {
				t.Fatal(err)
			}
			oldRefresh := make(chan error, 1)
			go func() { oldRefresh <- client.RefreshRemoteConfig(context.Background()) }()
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				t.Fatal("old-credential refresh did not reach the response gate")
			}
			creds.mu.Lock()
			creds.token = "rotated-fixture-token"
			creds.mu.Unlock()
			// Observe a real concurrent authenticated request while the old
			// remote-config response is still held by the fixture server.
			response, err := client.do(context.Background(), http.MethodGet, server.URL+"/identity-ping", nil, false)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, response.Body)
			_ = response.Body.Close()
			snapshot := client.remote.snapshot.Load()
			if client.effectiveGzipMinBytes() != 1 || !snapshot.enabled("use-aicode-preprod-endpoint") {
				t.Fatal("credential fencing discarded unrelated gzip or preproduction configuration")
			}
			for _, name := range []string{"use-aicode-mendel", "enable-inference-traffic-migration", "disable-ccpa-admin-controls"} {
				if _, exists := snapshot.flags[name]; exists {
					t.Fatalf("credential-sensitive flag survived token rotation: %s", name)
				}
			}
			releaseReply()
			select {
			case <-oldRefresh:
			case <-time.After(2 * time.Second):
				t.Fatal("fenced refresh did not finish")
			}
			// A fresh CCPA fallback may already have produced 17. The stale
			// old-token response's 9000 must never replace either valid value.
			if got := client.effectiveGzipMinBytes(); got != 1 && !(got == 17 && newCCPA.Load() > 0) {
				t.Fatalf("old-credential response changed the effective threshold to %d", got)
			}
			if err := client.RefreshRemoteConfig(context.Background()); err != nil {
				t.Fatal(err)
			}
			if client.effectiveGzipMinBytes() != 17 {
				t.Fatal("fresh credentials could not install a new configuration snapshot")
			}
			if migrate && newAICode.Load() == 0 {
				t.Fatal("old-credential response or scope error blocked AICode for the new credentials")
			}
		})
	}
}

func TestRemoteConfigOAuthReplayAcceptsTheReplacementToken(t *testing.T) {
	var oldRequests, newRequests atomic.Int64
	server := newRemoteConfigServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/v1internal:listExperiments" {
			return false
		}
		if r.Header.Get("Authorization") == "Bearer old-token" {
			oldRequests.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":{"message":"fixture token expired"}}`)
			return true
		}
		if r.Header.Get("Authorization") != "Bearer new-token" {
			t.Error("OAuth replay sent an unexpected token")
		}
		newRequests.Add(1)
		fmt.Fprint(w, `{"flags":[{"name":"gzip-request-min-bytes","intValue":"23"}]}`)
		return true
	})
	client := newRemoteConfigClient(t, server, nil, Options{})
	if err := client.RefreshRemoteConfig(context.Background()); err != nil {
		t.Fatalf("valid replacement-token response was fenced as stale: %v", err)
	}
	if oldRequests.Load() != 1 || newRequests.Load() == 0 || client.effectiveGzipMinBytes() != 23 {
		t.Fatalf("OAuth replay did not install its successful snapshot: old=%d new=%d threshold=%d", oldRequests.Load(), newRequests.Load(), client.effectiveGzipMinBytes())
	}
}

type delayedRemoteTokenCredentials struct {
	*testCredentials
	delayNext atomic.Bool
	entered   chan struct{}
	release   chan struct{}
}

func (c *delayedRemoteTokenCredentials) Token(ctx context.Context) (string, error) {
	token, err := c.testCredentials.Token(ctx)
	if !c.delayNext.CompareAndSwap(true, false) {
		return token, err
	}
	close(c.entered)
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-c.release:
		return token, err
	}
}

func TestRemoteConfigLateTokenResultDoesNotRevertCredentialEpoch(t *testing.T) {
	for _, test := range []struct {
		name       string
		initialize bool
	}{
		{"first_binding", false},
		{"previously_bound", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			testRemoteConfigLateTokenResult(t, test.initialize)
		})
	}
}

func testRemoteConfigLateTokenResult(t *testing.T, initialize bool) {
	t.Helper()
	lateHeader := make(chan string, 1)
	server := newRemoteConfigServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch r.URL.Path {
		case "/v1internal:listExperiments":
			fmt.Fprint(w, `{"flags":[{"name":"gzip-request-min-bytes","intValue":"1"}]}`)
		case "/fresh-ping":
			fmt.Fprint(w, `{}`)
		case "/delayed-ping":
			lateHeader <- r.Header.Get("Authorization")
			fmt.Fprint(w, `{}`)
		default:
			return false
		}
		return true
	})
	creds := &delayedRemoteTokenCredentials{testCredentials: credentials(), entered: make(chan struct{}), release: make(chan struct{})}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(creds.release) }) }
	defer release()
	client := NewClient(creds, Options{BaseURL: server.URL, AICodeURL: server.URL})
	client.remote.interval = time.Hour
	t.Cleanup(func() { _ = client.Close() })
	if initialize {
		if err := client.RefreshRemoteConfig(context.Background()); err != nil {
			t.Fatal(err)
		}
	} else if client.remote.token != "" || client.remote.authEpoch != 0 {
		t.Fatal("first-binding case must begin without an observed token or remote configuration")
	}
	request := func(path string) error {
		response, err := client.do(context.Background(), http.MethodGet, server.URL+path, nil, false)
		if err != nil {
			return err
		}
		_, _ = io.Copy(io.Discard, response.Body)
		return response.Body.Close()
	}
	creds.delayNext.Store(true)
	delayed := make(chan error, 1)
	go func() { delayed <- request("/delayed-ping") }()
	select {
	case <-creds.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("delayed Token call did not reach the gate")
	}
	creds.mu.Lock()
	creds.token = "rotated-fixture-token"
	creds.mu.Unlock()
	if err := request("/fresh-ping"); err != nil {
		t.Fatal(err)
	}
	client.remote.mu.Lock()
	newEpoch := client.remote.authEpoch
	client.remote.mu.Unlock()
	release()
	select {
	case err := <-delayed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("late Token result did not finish")
	}
	if got := <-lateHeader; got != "Bearer rotated-fixture-token" {
		t.Fatalf("late Token result reverted the outbound credential: %q", got)
	}
	client.remote.mu.Lock()
	currentEpoch, currentToken := client.remote.authEpoch, client.remote.token
	client.remote.mu.Unlock()
	if currentEpoch != newEpoch || currentToken != "rotated-fixture-token" {
		t.Fatal("late old-token result reset the credential epoch after a newer token had been observed")
	}
}

func TestRemoteConfigDefaultIntervalsMatchNativeEvidence(t *testing.T) {
	// These constants come from the original constructor and the independent
	// 60-second live update capture, not from the shortened test ticker above.
	if nativeMendelInterval != time.Minute || nativeAICodeConfigTTL != 30*time.Second {
		t.Fatal("remote configuration no longer uses the observed native intervals")
	}
}
