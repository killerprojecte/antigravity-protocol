package wire

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

// NewTransport reproduces the pinned CLI's application transport: HTTP/1 only,
// up to 100 idle connections per host and no response-header deadline. A caller
// deadline still limits connection establishment/control-plane requests.
func NewTransport(proxyURL string) (*http.Transport, error) {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.MaxIdleConnsPerHost = 100
	t.ResponseHeaderTimeout = 0
	t.ForceAttemptHTTP2 = false
	t.Protocols = new(http.Protocols)
	t.Protocols.SetHTTP1(true)
	t.Protocols.SetHTTP2(false)
	t.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	if t.TLSClientConfig == nil {
		t.TLSClientConfig = new(tls.Config)
	} else {
		t.TLSClientConfig = t.TLSClientConfig.Clone()
	}
	protos := make([]string, 0, len(t.TLSClientConfig.NextProtos))
	for _, p := range t.TLSClientConfig.NextProtos {
		if !strings.EqualFold(p, "h2") {
			protos = append(protos, p)
		}
	}
	t.TLSClientConfig.NextProtos = protos
	if proxyURL != "" {
		p, err := url.Parse(proxyURL)
		if err != nil {
			return nil, err
		}
		if p.Scheme != "http" && p.Scheme != "https" && p.Scheme != "socks5" && p.Scheme != "socks5h" {
			return nil, fmt.Errorf("unsupported proxy scheme")
		}
		t.Proxy = http.ProxyURL(p)
	}
	return t, nil
}

func (c *Client) setHeaders(req *http.Request, token string) {
	id := c.credentials.Identity()
	ua := c.opts.UserAgent
	if ua == "" {
		ua = nativeUserAgent(id.Track)
	}
	req.Header.Set("User-Agent", ua)
	if req.Method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if c.opts.RequestReason != "" {
		req.Header.Set("X-Goog-Request-Reason", c.opts.RequestReason)
	}
	if id.Unified && id.Track != "" {
		req.Header.Set("X-Aicode-Account-Track", id.Track)
	}
	if c.quotaProject != "" {
		req.Header.Set("X-Goog-User-Project", c.quotaProject)
	}
}

func gzipEligible(u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	if !strings.HasSuffix(h, ".googleapis.com") || strings.Contains(h, "..") {
		return false
	}
	if h == "oauth2.googleapis.com" || h == "sts.googleapis.com" || h == "www.googleapis.com" {
		return false
	}
	escaped := strings.ToLower(u.EscapedPath())
	if strings.Contains(escaped, "%2f") || strings.Contains(escaped, "%5c") || strings.Contains(u.Path, "\\") {
		return false
	}
	for _, part := range strings.Split(u.Path, "/") {
		if part == "." || part == ".." || part == "upload" {
			return false
		}
	}
	p := u.Path
	return p == "/v1internal:streamGenerateContent" || p == "/v1internal:generateContent" || p == "/v1alpha:streamGenerateContent" || p == "/v1alpha:generateContent"
}

func (c *Client) compression(raw []byte, u *url.URL, inference bool) ([]byte, bool) {
	if !inference || c.opts.GzipMinBytes <= 0 || int64(len(raw)) < c.opts.GzipMinBytes || len(raw) > 128<<20 || !gzipEligible(u) {
		return raw, false
	}
	c.gzipMu.Lock()
	disabled := c.gzipDisabled[u.Host]
	c.gzipMu.Unlock()
	if disabled {
		return raw, false
	}
	var out bytes.Buffer
	z := gzip.NewWriter(&out)
	_, _ = z.Write(raw)
	_ = z.Close()
	minimum := len(raw) / 16
	if minimum < 1 {
		minimum = 1
	}
	if len(raw)-out.Len() < minimum {
		return raw, false
	}
	return out.Bytes(), true
}

// do keeps OAuth 401 replay and gzip 415 replay separate from model retries.
// Bodies always have GetBody through bytes.Reader; each layer can replay once.
func (c *Client) do(ctx context.Context, method, target string, raw []byte, inference bool) (*http.Response, error) {
	if c.initErr != nil {
		return nil, c.initErr
	}
	token, err := c.credentials.Token(ctx)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(target)
	if err != nil {
		return nil, err
	}
	encoded, compressed := c.compression(raw, u, inference)
	refreshed, decompressed := false, false
	for {
		req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(encoded))
		if err != nil {
			return nil, err
		}
		if method == http.MethodGet {
			req.Body = nil
			req.GetBody = nil
		}
		c.setHeaders(req, token)
		if compressed {
			req.Header.Set("Content-Encoding", "gzip")
		}
		resp, err := c.httpClient.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusUnauthorized && !refreshed && ctx.Err() == nil {
			refreshed = true
			c.credentials.InvalidateToken(token)
			newToken, tokenErr := c.credentials.Token(ctx)
			if tokenErr == nil && newToken != "" && newToken != token {
				_, _ = io.CopyN(io.Discard, resp.Body, 4096)
				_ = resp.Body.Close()
				token = newToken
				continue
			}
			return resp, nil
		}
		if resp.StatusCode == http.StatusUnsupportedMediaType && compressed && !decompressed && ctx.Err() == nil {
			_, _ = io.CopyN(io.Discard, resp.Body, 4096)
			_ = resp.Body.Close()
			c.gzipMu.Lock()
			c.gzipDisabled[u.Host] = true
			c.gzipMu.Unlock()
			encoded = raw
			compressed = false
			decompressed = true
			continue
		}
		return resp, nil
	}
}

func responseError(resp *http.Response) error {
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var payload protocol.Object
	_ = json.Unmarshal(raw, &payload)
	errBody := object(payload["error"])
	msg := str(errBody["message"])
	if msg == "" {
		msg = "upstream returned HTTP " + strconv.Itoa(resp.StatusCode)
	}
	// Preserve Google's structured BadRequest diagnostics. The previous
	// implementation discarded error.details, hiding fieldViolations and
	// making account/model discovery failures impossible to localize.
	if details := array(errBody["details"]); len(details) > 0 {
		if encoded, err := json.Marshal(details); err == nil {
			const maxDetails = 4096
			if len(encoded) > maxDetails {
				encoded = encoded[:maxDetails]
			}
			msg += " (details: " + string(encoded) + ")"
		}
	}
	if len(msg) > 8192 {
		msg = msg[:8192]
	}
	return &protocol.Error{Status: resp.StatusCode, Code: str(errBody["status"]), Message: msg, RetryAfter: resp.Header.Get("Retry-After")}
}

func retryDelay(err error, attempt int) (time.Duration, bool) {
	var e *protocol.Error
	server := time.Duration(0)
	if errors.As(err, &e) {
		if e.Status != 408 && e.Status != 429 && e.Status != 500 && e.Status != 502 && e.Status != 503 && e.Status != 504 {
			return 0, false
		}
		if e.RetryAfter != "" {
			if n, x := strconv.ParseFloat(e.RetryAfter, 64); x == nil {
				server = time.Duration(n * float64(time.Second))
			} else if t, x := http.ParseTime(e.RetryAfter); x == nil {
				server = time.Until(t)
			}
		}
	} else {
		var n net.Error
		if !errors.As(err, &n) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return 0, false
		}
	}
	if server > 60*time.Second {
		return 0, false
	}
	shift := attempt - 1
	if shift < 0 {
		shift = 0
	}
	if shift > 6 {
		shift = 6
	}
	cap := 100 * time.Millisecond * time.Duration(1<<shift)
	if cap > 5*time.Second {
		cap = 5 * time.Second
	}
	delay := cap/2 + time.Duration(rand.Int64N(int64(cap/2)))
	if server > delay {
		delay = server
	}
	return delay, true
}

func pause(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

type idleReader struct {
	io.ReadCloser
	idle     time.Duration
	mu       sync.Mutex
	timedOut bool
}

func (r *idleReader) Read(p []byte) (int, error) {
	t := time.AfterFunc(r.idle, func() { r.mu.Lock(); r.timedOut = true; r.mu.Unlock(); _ = r.ReadCloser.Close() })
	n, err := r.ReadCloser.Read(p)
	t.Stop()
	r.mu.Lock()
	timedOut := r.timedOut
	r.mu.Unlock()
	if timedOut {
		return n, &idleError{}
	}
	return n, err
}

type idleError struct{}

func (*idleError) Error() string   { return "upstream stream idle timeout" }
func (*idleError) Timeout() bool   { return true }
func (*idleError) Temporary() bool { return true }
