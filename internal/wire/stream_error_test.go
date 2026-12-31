package wire

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

// CLI 1.5.31 reports a stream reset after delivering complete SSE frames,
// without trying to decode the unfinished trailing frame as a JSON response.
func TestSSEReadErrorKeepsCompletedFrames(t *testing.T) {
	reset := errors.New("fixture connection reset")
	for _, route := range []string{"ccpa", "aicode"} {
		for _, trailing := range []string{`data: {"partial":`, `data: {"unterminated":true}` + "\n"} {
			t.Run(route+"/"+trailing, func(t *testing.T) {
				input := io.MultiReader(strings.NewReader("data: {\"complete\":true}\n\n"+trailing), iotest.ErrReader(reset))
				var frames []string
				err := scanSSE(input, route, func(data []byte) error {
					frames = append(frames, string(data))
					return nil
				})
				if !errors.Is(err, reset) {
					t.Fatalf("transport failure was replaced or lost: %v", err)
				}
				if len(frames) != 1 || frames[0] != `{"complete":true}` {
					t.Fatalf("completed frame was lost or trailing frame was emitted: %q", frames)
				}
			})
		}
	}
}

func TestCLI164CheckpointTransportRetries(t *testing.T) {
	// net/http wraps both errors in *url.Error, which implements net.Error.
	certErr := &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}
	if _, retry := retryDelay(&url.Error{Op: "Post", Err: certErr}, 1); retry {
		t.Fatal("certificate verification failure must not retry a checkpoint")
	}
	if _, retry := retryDelay(&url.Error{Op: "Post", Err: context.DeadlineExceeded}, 1); !retry {
		t.Fatal("a transport timeout should allow recovery while the caller is active")
	}
}

func TestCLI167LocationRejection(t *testing.T) {
	const detail = `{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"LOCATION_NOT_ELIGIBLE"}`
	const body = `{"error":{"code":503,"status":"UNAVAILABLE","message":"Fixture rejection","details":[` + detail + `]}}`
	const want = "This feature is not available in your location."
	for _, tc := range []struct {
		route      string
		checkpoint bool
	}{{"ccpa", false}, {"aicode", false}, {"ccpa", true}} {
		t.Run(fmt.Sprintf("%s/checkpoint=%t", tc.route, tc.checkpoint), func(t *testing.T) {
			var attempts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempts.Add(1)
				if tc.checkpoint {
					w.Header().Set("Content-Type", "text/event-stream")
					writeEvent(w, `{"response":{"candidates":[{"content":{"parts":[{"text":"partial"}]},"continuationToken":"dG9rZW4="}]}}`)
					fmt.Fprint(w, body+"\n\n")
					return
				}
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusServiceUnavailable)
				fmt.Fprint(w, body)
			}))
			defer server.Close()
			client := NewClient(credentials(), Options{Route: tc.route, BaseURL: server.URL, AICodeURL: server.URL, SkipDiscovery: true, Models: []protocol.Model{testModel()}, MaxRetries: 1})
			defer client.Close()
			_, err := client.Generate(context.Background(), testRequest(), nil)
			var remote *protocol.Error
			if !errors.As(err, &remote) || remote.Status != 503 || remote.Code != "UNAVAILABLE" || remote.Message != want || remote.RetryAfter != "" {
				t.Fatalf("unexpected location rejection: %#v", err)
			}
			if _, retry := retryDelay(err, 1); retry || attempts.Load() != 1 {
				t.Fatalf("location rejection allowed recovery: retry=%t attempts=%d", retry, attempts.Load())
			}
		})
	}
	for _, raw := range []string{
		`{"error":{"code":503,"message":"User location is not supported for the API use."}}`,
		`{"error":{"code":503,"details":[{"reason":"LOCATION_NOT_ELIGIBLE"}]}}`,
	} {
		if _, retry := retryDelay(inBandError([]byte(raw)), 1); !retry {
			t.Fatalf("untyped rejection blocked transient recovery: %s", raw)
		}
	}
}

func TestCLI132HardQuotaStopsCheckpointRecovery(t *testing.T) {
	for _, tc := range []struct {
		message  string
		attempts int32
	}{
		{"third-party quota reached", 1},
		{"Provider: THIRD-PARTY QUOTA REACHED. Try after reset.", 1},
		{"temporary upstream outage", 2},
	} {
		t.Run(tc.message, func(t *testing.T) {
			var attempts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				if attempts.Add(1) == 1 {
					writeEvent(w, `{"response":{"candidates":[{"content":{"parts":[{"text":"partial"}]},"continuationToken":"dG9rZW4="}]}}`)
					// No HTTP error status or structured code: inBandError
					// reports 502, which normally allows checkpoint recovery.
					fmt.Fprintf(w, "{\"error\":{\"message\":%q}}\n\n", tc.message)
					return
				}
				writeEvent(w, `{"response":{"candidates":[{"content":{"parts":[{"text":"done"}]},"finishReason":"STOP"}]}}`)
			}))
			defer server.Close()
			client := NewClient(credentials(), Options{BaseURL: server.URL, SkipDiscovery: true, Models: []protocol.Model{testModel()}, MaxRetries: 1})
			defer client.Close()
			_, err := client.Generate(context.Background(), testRequest(), nil)
			if attempts.Load() != tc.attempts {
				t.Fatalf("quota classification made %d requests, want %d", attempts.Load(), tc.attempts)
			}
			if tc.attempts == 1 {
				var remote *protocol.Error
				if !errors.As(err, &remote) || remote.Status != 502 || remote.Code != "" || remote.Message != tc.message {
					t.Fatalf("hard quota error was replaced or swallowed: %v", err)
				}
			} else if err != nil {
				t.Fatalf("transient checkpoint recovery regressed: %v", err)
			}
		})
	}
}
