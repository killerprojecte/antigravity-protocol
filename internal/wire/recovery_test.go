package wire

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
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
					writeEvent(w, `{"response":{"candidates":[{"content":{"parts":[{"text":"committed"}]},"continuationToken":"dG9rZW4="}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":2,"thoughtsTokenCount":1}}}`)
					if uncheckpointed {
						writeEvent(w, `{"response":{"candidates":[{"content":{"parts":[{"text":"uncommitted"}]}}]}}`)
					}
					return // Content-Length mismatch deliberately produces UnexpectedEOF.
				}
				writeEvent(w, `{"response":{"candidates":[{"content":{"parts":[{"text":"resumed"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":99,"candidatesTokenCount":3,"thoughtsTokenCount":2}}}`)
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
