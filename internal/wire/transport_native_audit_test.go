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
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNativeUnifiedAccountTrackHeaders(t *testing.T) {
	for _, test := range []struct {
		name, track, header string
		unified             bool
	}{
		{"consumer", "consumer", "", false},
		{"unified_consumer", "consumer", "consumer", true},
		{"unified_business", "gcp", "business", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			creds := credentials()
			creds.id.Track, creds.id.Unified = test.track, test.unified
			creds.id.QuotaProject = "imported-project"
			client := NewClient(creds, Options{})
			request, err := http.NewRequest(http.MethodGet, "https://businessaicode.googleapis.com/v1beta/projects/fixture/locations/global:fetchConfig", nil)
			if err != nil {
				t.Fatal(err)
			}
			client.setHeaders(request, "fixture-access")
			if request.Header.Get("X-Aicode-Account-Track") != test.header || request.Header.Get("User-Agent") != nativeUserAgent(test.track) || request.Header.Get("X-Goog-User-Project") != "imported-project" || request.Header.Get("Content-Type") != "" {
				t.Fatal("native account-track, quota, user-agent or GET headers differ")
			}
		})
	}
}

type auditRotatingCredentials struct {
	*testCredentials
	tokenCalls int
}

type auditDrainBody struct {
	reader io.Reader
	closed atomic.Int32
}

func (b *auditDrainBody) Read(p []byte) (int, error) { return b.reader.Read(p) }
func (b *auditDrainBody) Close() error               { b.closed.Add(1); return nil }

type auditBlockedBody struct {
	closed chan struct{}
	once   sync.Once
}

func (b *auditBlockedBody) Read([]byte) (int, error) { <-b.closed; return 0, io.ErrClosedPipe }
func (b *auditBlockedBody) Close() error {
	b.once.Do(func() { close(b.closed) })
	return nil
}

func TestNativeGzipDrainBounds(t *testing.T) {
	reader := bytes.NewReader(bytes.Repeat([]byte{'x'}, 128<<10))
	body := &auditDrainBody{reader: reader}
	drainGzipResponse(context.Background(), body)
	if reader.Len() != 64<<10 || body.closed.Load() != 1 {
		t.Fatalf("gzip drain consumed %d bytes and closed %d times", (128<<10)-reader.Len(), body.closed.Load())
	}
	blocked := &auditBlockedBody{closed: make(chan struct{})}
	defer blocked.Close()
	done := make(chan struct{})
	go func() {
		drainGzipResponse(context.Background(), blocked)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("gzip drain did not close a blocked body after the native 500 ms timeout")
	}
}

func (s *auditRotatingCredentials) Token(context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokenCalls++
	return fmt.Sprintf("fixture-access-%d", s.invalidations), nil
}

func (s *auditRotatingCredentials) InvalidateToken(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if token == fmt.Sprintf("fixture-access-%d", s.invalidations) {
		s.invalidations++
	}
}

// The isolated 1.5.28 capture returns 401 -> 415 -> 401 -> 200. Native gzip
// wraps oauthTransport, so the uncompressed fallback gets a fresh OAuth replay.
func TestNativeGzipFallbackStartsNewOAuthLeg(t *testing.T) {
	raw := []byte(`{"text":"` + strings.Repeat("transport fixture ", 1000) + `"}`)
	statuses := []int{401, 415, 401, 200, 200}
	var encodings, authorizations []string
	var wireBodies [][]byte
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		wireBodies = append(wireBodies, append([]byte(nil), body...))
		encodings = append(encodings, r.Header.Get("Content-Encoding"))
		authorizations = append(authorizations, r.Header.Get("Authorization"))
		if r.Header.Get("Content-Encoding") == "gzip" {
			reader, err := gzip.NewReader(bytes.NewReader(body))
			if err != nil {
				t.Error(err)
				return
			}
			body, err = io.ReadAll(reader)
			_ = reader.Close()
			if err != nil {
				t.Error(err)
				return
			}
		}
		if !bytes.Equal(body, raw) {
			t.Error("transport replay changed the request payload")
		}
		if r.URL.RequestURI() != "/v1internal:streamGenerateContent?alt=sse" || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("User-Agent") != nativeUserAgent("consumer") {
			t.Error("transport replay changed the request path or headers")
		}
		index := len(encodings) - 1
		if index >= len(statuses) {
			t.Error("transport replay exceeded the native retry bounds")
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(statuses[index])
		fmt.Fprint(w, `{}`)
	}))
	defer server.Close()
	target, _ := url.Parse(server.URL)
	httpClient := server.Client()
	httpClient.Transport = rewriteTransport{target: target, next: httpClient.Transport}
	creds := &auditRotatingCredentials{testCredentials: credentials()}
	client := NewClient(creds, Options{HTTPClient: httpClient, GzipMinBytes: gzipOverride(1)})
	for _, host := range []string{"daily-cloudcode-pa.googleapis.com", "DAILY-CLOUDCODE-PA.GOOGLEAPIS.COM"} {
		response, err := client.do(context.Background(), http.MethodPost, "https://"+host+"/v1internal:streamGenerateContent?alt=sse", raw, true)
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("gzip/OAuth fallback stopped at HTTP %d", response.StatusCode)
		}
	}
	if !reflect.DeepEqual(encodings, []string{"gzip", "gzip", "", "", ""}) {
		t.Fatalf("native compression/fallback order differs: %v", encodings)
	}
	if !reflect.DeepEqual(authorizations, []string{"Bearer fixture-access-0", "Bearer fixture-access-1", "Bearer fixture-access-1", "Bearer fixture-access-2", "Bearer fixture-access-2"}) {
		t.Fatalf("native auth leg order differs: %v", authorizations)
	}
	if !bytes.Equal(wireBodies[0], wireBodies[1]) || !bytes.Equal(wireBodies[2], wireBodies[3]) {
		t.Fatal("401 replay changed compressed or uncompressed wire bytes")
	}
	if creds.invalidations != 2 || creds.tokenCalls != 5 {
		t.Fatalf("OAuth legs refreshed/looked up tokens %d/%d times, want 2/5", creds.invalidations, creds.tokenCalls)
	}
}
