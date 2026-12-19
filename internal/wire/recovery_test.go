package wire

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

type rewriteTransport struct {
	target *url.URL
	next   http.RoundTripper
}

func (r rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	copy := req.Clone(req.Context())
	u := *req.URL
	u.Scheme = r.target.Scheme
	u.Host = r.target.Host
	copy.URL = &u
	return r.next.RoundTrip(copy)
}

func TestGzip415ReplayAndHostDisable(t *testing.T) {
	var bodies [][]byte
	var encodings []string
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		encodings = append(encodings, r.Header.Get("Content-Encoding"))
		if r.Header.Get("Content-Encoding") == "gzip" {
			z, err := gzip.NewReader(bytes.NewReader(raw))
			if err != nil {
				t.Error(err)
				return
			}
			raw, _ = io.ReadAll(z)
			_ = z.Close()
		}
		bodies = append(bodies, raw)
		if len(bodies) == 1 {
			w.WriteHeader(415)
			return
		}
		fmt.Fprint(w, `{}`)
	}))
	defer s.Close()
	target, _ := url.Parse(s.URL)
	client := s.Client()
	client.Transport = rewriteTransport{target: target, next: client.Transport}
	c := NewClient(credentials(), Options{HTTPClient: client, GzipMinBytes: gzipOverride(1)})
	raw := []byte(`{"text":"` + strings.Repeat("a", 50000) + `"}`)
	for i := 0; i < 2; i++ {
		resp, err := c.do(context.Background(), "POST", "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse", raw, true)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatal(resp.StatusCode)
		}
	}
	if !reflect.DeepEqual(encodings, []string{"gzip", "", ""}) {
		t.Fatal(encodings)
	}
	for _, body := range bodies {
		if !bytes.Equal(body, raw) {
			t.Fatal("415 replay changed body")
		}
	}
	for _, target := range []string{"https://oauth2.googleapis.com/v1internal:streamGenerateContent", "https://evil.invalid/v1internal:streamGenerateContent", "http://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent", "https://daily-cloudcode-pa.googleapis.com/v1internal%2fstreamGenerateContent"} {
		u, _ := url.Parse(target)
		if gzipEligible(u) {
			t.Errorf("compressed excluded endpoint %s", target)
		}
	}
}

func TestInitialFailureReturnsToHarness(t *testing.T) {
	requests := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if requests == 1 {
			w.Header().Set("Retry-After", "0.001")
			w.WriteHeader(503)
			fmt.Fprint(w, `{"error":{"status":"UNAVAILABLE","message":"try later"}}`)
			return
		}
		writeEvent(w, `{"response":{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}}`)
	}))
	defer s.Close()
	c := staticClient(s.URL, nil)
	c.opts.MaxRetries = 1
	calls := 0
	_, err := c.Generate(context.Background(), testRequest(), func(protocol.Chunk) error { calls++; return nil })
	if err == nil {
		t.Fatal("initial provider failure must return to the external harness")
	}
	if requests != 1 || calls != 0 {
		t.Fatalf("requests=%d emitted=%d", requests, calls)
	}
}

func TestMidstreamCheckpointResumeAndUncheckpointedGuard(t *testing.T) {
	for _, uncheckpointed := range []bool{false, true} {
		t.Run(fmt.Sprint(uncheckpointed), func(t *testing.T) {
			requests := 0
			var requestBodies []protocol.Object
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				b, _ := io.ReadAll(r.Body)
				requestBodies = append(requestBodies, decode(t, b))
				if requests == 1 {
					w.Header().Set("Content-Length", "100000")
					writeEvent(w, `{"response":{"usageMetadata":{"promptTokenCount":10,"cacheWriteTokensDetails":[{"modality":"TEXT","tokenCount":2},{"modality":"IMAGE","tokenCount":3}]}}}`)
					writeEvent(w, `{"response":{"candidates":[{"content":{"parts":[{"text":"committed"}]},"continuationToken":"dG9rZW4="}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":2,"thoughtsTokenCount":1}}}`)
					if uncheckpointed {
						writeEvent(w, `{"response":{"candidates":[{"content":{"parts":[{"text":"uncommitted"}]}}]}}`)
					}
					return // Content-Length mismatch deliberately produces UnexpectedEOF.
				}
				writeEvent(w, `{"response":{"candidates":[{"content":{"parts":[{"text":"resumed"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":99,"cacheWriteTokensDetails":[{"tokenCount":83}],"candidatesTokenCount":3,"thoughtsTokenCount":2}}}`)
			}))
			defer s.Close()
			c := staticClient(s.URL, nil)
			c.opts.MaxRetries = 3
			var texts []string
			u, err := c.Generate(context.Background(), testRequest(), func(chunk protocol.Chunk) error {
				for _, candidate := range chunk.Candidates {
					for _, part := range candidate.Parts {
						if text := str(part["text"]); text != "" {
							texts = append(texts, text)
						}
					}
				}
				return nil
			})
			if u == nil || u.CacheWriteTokens == nil || *u.CacheWriteTokens != 5 {
				t.Fatalf("lost original prompt writes: %+v", u)
			}
			if uncheckpointed {
				if err == nil || requests != 1 || !reflect.DeepEqual(texts, []string{"committed", "uncommitted"}) {
					t.Fatalf("unsafe retry: requests=%d texts=%v err=%v", requests, texts, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if requests != 2 || !reflect.DeepEqual(texts, []string{"committed", "resumed"}) || object(requestBodies[1]["request"])["continuationToken"] != "dG9rZW4=" {
				t.Fatalf("requests=%d texts=%v", requests, texts)
			}
			if u.InputTokens != 10 || u.OutputTokens != 8 || u.TotalTokens != 18 {
				t.Fatalf("usage=%+v", u)
			}
		})
	}
}

func TestOnboardingOperationAndAnyType(t *testing.T) {
	polls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1internal:onboardUser":
			b, _ := io.ReadAll(r.Body)
			body := decode(t, b)
			if body["tierId"] != "free-tier" || object(body["metadata"])["ideType"] != "ANTIGRAVITY" {
				t.Error(body)
			}
			fmt.Fprint(w, `{"name":"operations/setup","done":false}`)
		case "/v1internal/operations/setup":
			polls++
			if r.Method != "GET" {
				t.Error(r.Method)
			}
			fmt.Fprint(w, `{"name":"operations/setup","done":true,"response":{"@type":"type.googleapis.com/google.internal.cloud.code.v1internal.OnboardUserResponse","cloudaicompanionProject":{"id":"new-project"}}}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer s.Close()
	auth := credentials()
	auth.id.ProjectID = ""
	auth.id.UserTier = ""
	c := NewClient(auth, Options{BaseURL: s.URL})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// This unit test covers the typed operation/poll parser. Complete captured
	// control fixtures separately cover when onboarding runs and the required
	// post-success account reload; operation.response alone is not identity.
	project, err := c.onboard(ctx, "free-tier")
	if err != nil {
		t.Fatal(err)
	}
	if polls != 1 || project != "new-project" || auth.Identity().ProjectID != "" || auth.Identity().UserTier != "" {
		t.Fatal(auth.Identity(), project, polls)
	}
}

func TestStalledConfigReleasesWaitersAndRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		transport := remoteConfigRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			if calls == 1 {
				<-r.Context().Done()
				return nil, r.Context().Err()
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"flags":[{"name":"gzip-request-min-bytes","intValue":"7"}]}`))}, nil
		})
		c := NewClient(credentials(), Options{HTTPClient: &http.Client{Transport: transport}})
		defer c.Close()
		ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
		defer cancel()
		start := time.Now()
		if err := c.ensureRemoteConfig(ctx); err != nil || time.Since(start) != time.Minute {
			t.Fatalf("waiting for stalled first poll: elapsed=%v err=%v", time.Since(start), err)
		}
		synctest.Wait()
		if calls != 2 || c.effectiveGzipMinBytes() != 7 {
			t.Fatalf("poll did not recover: calls=%d threshold=%d", calls, c.effectiveGzipMinBytes())
		}
	})
}

func TestContinuationRequiresOwnCandidate(t *testing.T) {
	for _, metadata := range []string{`{"traceId":"trace-only"}`, `{"response":{"usageMetadata":{"candidatesTokenCount":2}}}`} {
		t.Run(metadata, func(t *testing.T) {
			requests := 0
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				if requests == 1 {
					writeEvent(w, `{"response":{"candidates":[{"content":{"parts":[{"text":"partial"}]},"finishReason":"CONTINUATION","continuationToken":"dG9rZW4="}]}}`)
					return
				}
				writeEvent(w, metadata)
			}))
			defer s.Close()
			c := staticClient(s.URL, nil)
			defer c.Close()
			_, err := c.Generate(t.Context(), testRequest(), nil)
			var pe *protocol.Error
			if requests != 2 || !errors.As(err, &pe) || pe.Code != "EMPTY_UPSTREAM_STREAM" || pe.Status != 502 {
				t.Fatalf("requests=%d err=%v, want a missing candidate on leg 2", requests, err)
			}
		})
	}
}

func TestNativeStreamIdleTiming(t *testing.T) {
	for _, route := range []string{"ccpa", "aicode"} {
		for _, tc := range []struct {
			name                     string
			headers, comment, result time.Duration
			wantTimeoutAt            time.Duration
		}{
			{"waiting_for_headers", 315 * time.Second, 0, 0, 300 * time.Second},
			{"silent_after_comment", 0, 4 * time.Second, 315 * time.Second, 304 * time.Second},
			{"comment_renews_read", 0, 160 * time.Second, 150 * time.Second, 0},
			{"headers_renew_read", 290 * time.Second, 290 * time.Second, 290 * time.Second, 0},
		} {
			t.Run(route+"/"+tc.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					calls, outputs := 0, 0
					transport := remoteConfigRoundTripFunc(func(req *http.Request) (*http.Response, error) {
						calls++
						if err := pause(req.Context(), tc.headers); err != nil {
							return nil, err
						}
						body, writer := io.Pipe()
						go func() {
							defer writer.Close()
							if pause(req.Context(), tc.comment) != nil {
								return
							}
							io.WriteString(writer, ": keep-alive\r\n\r\n")
							if pause(req.Context(), tc.result) != nil {
								return
							}
							data := `{"candidates":[{"content":{"parts":[{"text":"OK"}]},"finishReason":"STOP"}]}`
							if route == "ccpa" {
								data = `{"response":` + data + `}`
							}
							fmt.Fprintf(writer, "data: %s\n\n", data)
						}()
						return &http.Response{StatusCode: 200, Body: body}, nil
					})
					c := NewClient(credentials(), Options{Route: route, SkipDiscovery: true, Models: []protocol.Model{testModel()}, HTTPClient: &http.Client{Transport: transport}})
					defer c.Close()
					start := time.Now()
					_, err := c.Generate(t.Context(), testRequest(), func(chunk protocol.Chunk) error {
						outputs++
						if len(chunk.Candidates) != 1 || chunk.Candidates[0].FinishReason != "STOP" {
							t.Fatalf("unexpected output: %+v", chunk)
						}
						return nil
					})
					if calls != 1 {
						t.Fatalf("sent %d requests, want exactly one inference", calls)
					}
					if tc.wantTimeoutAt != 0 {
						var idle *idleError
						if !errors.As(err, &idle) || !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != tc.wantTimeoutAt || outputs != 0 {
							t.Fatalf("elapsed=%s outputs=%d err=%v, want idle at %s", time.Since(start), outputs, err, tc.wantTimeoutAt)
						}
					} else if err != nil || outputs != 1 {
						t.Fatalf("outputs=%d err=%v, want one completed chunk", outputs, err)
					}
				})
			})
		}
	}
}

func TestIdleTimerMeasuresReadWaitNotConsumerPause(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeEvent(w, `{"response":{"candidates":[{"content":{"parts":[{"text":"first"}]}}]}}`)
		writeEvent(w, `{"response":{"candidates":[{"content":{"parts":[{"text":"last"}]},"finishReason":"STOP"}]}}`)
	}))
	defer s.Close()
	c := staticClient(s.URL, nil)
	c.opts.IdleTimeout = 10 * time.Millisecond
	_, err := c.Generate(context.Background(), testRequest(), func(protocol.Chunk) error { time.Sleep(20 * time.Millisecond); return nil })
	if err != nil {
		t.Fatalf("local consumer time counted as upstream idle: %v", err)
	}
}
