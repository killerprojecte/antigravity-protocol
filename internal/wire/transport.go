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
	"github.com/killerprojecte/antigravity-protocol/internal/trace"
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
	req.Header.Set("User-Agent", nativeUserAgent(id.Track))
	if req.Method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if c.opts.RequestReason != "" {
		req.Header.Set("X-Goog-Request-Reason", c.opts.RequestReason)
	}
	if id.Unified && id.Track != "" {
		track := id.Track
		if track == "gcp" {
			track = "business"
		}
		req.Header.Set("X-Aicode-Account-Track", track)
	}
	if c.quotaProject != "" {
		req.Header.Set("X-Goog-User-Project", c.quotaProject)
	}
	// AICode config uses its own developer-project context, independent of
	// the CCPA provider's imported quota project. An empty override removes it.
	if project, ok := req.Context().Value(aicodeConfigQuotaKey{}).(string); ok {
		if project == "" {
			req.Header.Del("X-Goog-User-Project")
		} else {
			req.Header.Set("X-Goog-User-Project", project)
		}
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

// CLI 1.5.31's gziphttp writer pool uses gzip.DefaultCompression (-1, flate
// level 6). Keep the level fixed and reuse the compressor just as the CLI does.
var requestGzipWriters = sync.Pool{New: func() any { return gzip.NewWriter(io.Discard) }}

var errGzipSavings = errors.New("gzip request does not meet the native savings threshold")

// Stop compressing once the output cannot save max(input/16, 1) bytes. The
// native limitedBuffer also bounds both its length and capacity by this limit.
type gzipLimitedBuffer struct {
	data  []byte
	limit int
}

func (b *gzipLimitedBuffer) Write(p []byte) (int, error) {
	if len(p) > b.limit-len(b.data) {
		return 0, errGzipSavings
	}
	if size := len(b.data) + len(p); size > cap(b.data) {
		grown := make([]byte, len(b.data), min(b.limit, max(size, 2*cap(b.data))))
		copy(grown, b.data)
		b.data = grown
	}
	b.data = append(b.data, p...)
	return len(p), nil
}

func (c *Client) compression(raw []byte, u *url.URL, inference bool) ([]byte, bool) {
	threshold := c.effectiveGzipMinBytes()
	if !inference || threshold <= 0 || int64(len(raw)) < threshold || len(raw) > 128<<20 || !gzipEligible(u) {
		return raw, false
	}
	c.gzipMu.Lock()
	disabled := c.gzipDisabled[strings.ToLower(u.Host)]
	c.gzipMu.Unlock()
	if disabled {
		return raw, false
	}
	limit := len(raw) - max(len(raw)/16, 1)
	out := gzipLimitedBuffer{data: make([]byte, 0, min(limit, max(len(raw)/3, 64))), limit: limit}
	z := requestGzipWriters.Get().(*gzip.Writer)
	z.Reset(&out)
	_, err := z.Write(raw)
	if err == nil {
		err = z.Close()
	}
	// Detach request memory before returning the writer to the shared pool,
	// including after a savings-limit error. Reset also clears its error state.
	z.Reset(io.Discard)
	requestGzipWriters.Put(z)
	if err != nil {
		return raw, false
	}
	return out.data, true
}

// do wraps OAuth transport in the native gzip fallback. Each compressed or
// uncompressed leg gets its own single OAuth replay; a 415 starts a new leg.
func (c *Client) do(ctx context.Context, method, target string, raw []byte, inference bool) (*http.Response, error) {
	if c.initErr != nil {
		return nil, c.initErr
	}
	u, err := url.Parse(target)
	if err != nil {
		return nil, err
	}
	if inference && trace.FromContext(ctx) != nil {
		ctx = context.WithValue(ctx, inferenceTraceKey{}, raw)
	}
	encoded, compressed := c.compression(raw, u, inference)
	resp, err := c.doOAuth(ctx, method, target, encoded, compressed)
	if err != nil || !compressed || resp.StatusCode != http.StatusUnsupportedMediaType {
		return resp, err
	}
	drainGzipResponse(ctx, resp.Body)
	c.gzipMu.Lock()
	c.gzipDisabled[strings.ToLower(u.Host)] = true
	c.gzipMu.Unlock()
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return c.doOAuth(ctx, method, target, raw, false)
}

// The native gzip wrapper drains at most 64 KiB for 500 ms before closing a
// rejected compressed response. OAuth's separate 401 path uses a 4 KiB drain.
func drainGzipResponse(ctx context.Context, body io.ReadCloser) {
	if body == nil {
		return
	}
	closeBody := sync.OnceFunc(func() { _ = body.Close() })
	defer closeBody()
	if ctx.Err() != nil {
		return
	}
	drainCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	stop := context.AfterFunc(drainCtx, closeBody)
	defer stop()
	_, _ = io.CopyN(io.Discard, body, 64<<10)
}

// Bodies have GetBody through bytes.Reader, so the native OAuth retry is safe
// here. Token lookup happens for each transport leg, including the 415 fallback.
func (c *Client) doOAuth(ctx context.Context, method, target string, encoded []byte, compressed bool) (*http.Response, error) {
	token, epoch, err := c.tokenForRequest(ctx)
	if err != nil {
		return nil, err
	}
	refreshed := false
	for {
		if requestEpoch, ok := ctx.Value(remoteRequestEpochKey{}).(*uint64); ok {
			*requestEpoch = epoch
		}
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
		recorder, metadata := c.traceRequest(req, encoded)
		resp, err := c.httpClient.Do(req)
		if err != nil {
			if recorder != nil {
				failed := cloneTraceMetadata(metadata)
				failed["error"] = err.Error()
				recorder.Record("gemini_transport_error", failed, nil)
			}
			return nil, err
		}
		if recorder != nil {
			responseMetadata := cloneTraceMetadata(metadata)
			// These lengths describe the request payload. Response byte counts
			// are recorded independently as the response body is consumed.
			delete(responseMetadata, "body_bytes")
			delete(responseMetadata, "wire_body_bytes")
			responseMetadata["status"] = resp.StatusCode
			responseMetadata["content_type"] = resp.Header.Get("Content-Type")
			responseMetadata["content_encoding"] = resp.Header.Get("Content-Encoding")
			responseMetadata["uncompressed"] = resp.Uncompressed
			recorder.Record("gemini_response", responseMetadata, nil)
			resp.Body = &traceResponseBody{ReadCloser: resp.Body, recorder: recorder, metadata: responseMetadata}
		}
		if resp.StatusCode == http.StatusUnauthorized && !refreshed && ctx.Err() == nil {
			refreshed = true
			c.credentials.InvalidateToken(token)
			newToken, newEpoch, tokenErr := c.tokenForRequest(ctx)
			if tokenErr == nil && newToken != "" && newToken != token {
				_, _ = io.CopyN(io.Discard, resp.Body, 4096)
				_ = resp.Body.Close()
				token = newToken
				epoch = newEpoch
				continue
			}
			return resp, nil
		}
		return resp, nil
	}
}

// CLI 1.6.7 treats this typed reason as permanent even after a checkpoint.
// A plain message mentioning the user's location is not sufficient.
func locationRejection(status int, code string, details []any) *protocol.Error {
	for _, raw := range details {
		detail := object(raw)
		if detail["@type"] == "type.googleapis.com/google.rpc.ErrorInfo" && detail["reason"] == "LOCATION_NOT_ELIGIBLE" {
			return &protocol.Error{Status: status, Code: code, NonRetryable: true, Message: "This feature is not available in your location."}
		}
	}
	return nil
}

func responseError(resp *http.Response) error {
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if errors.Is(err, context.DeadlineExceeded) {
		return err
	}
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
		if rejection := locationRejection(resp.StatusCode, str(errBody["status"]), details); rejection != nil {
			return rejection
		}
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
		if e.NonRetryable {
			return 0, false
		}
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
		// A certificate rejection is permanent even when wrapped in a net.Error.
		var certErr *tls.CertificateVerificationError
		if errors.As(err, &certErr) {
			return 0, false
		}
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
	idle  time.Duration
	timer *time.Timer
}

func (r *idleReader) Read(p []byte) (int, error) {
	// The timer is stopped between reads, including during downstream callbacks.
	r.timer.Reset(r.idle)
	n, err := r.ReadCloser.Read(p)
	if !r.timer.Stop() {
		return n, &idleError{}
	}
	return n, err
}

type idleError struct{}

func (*idleError) Error() string   { return "upstream stream idle timeout" }
func (*idleError) Unwrap() error   { return context.DeadlineExceeded }
func (*idleError) Timeout() bool   { return true }
func (*idleError) Temporary() bool { return true }
