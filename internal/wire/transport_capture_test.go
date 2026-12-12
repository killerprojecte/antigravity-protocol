package wire

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// This opt-in helper replays synthetic original-client requests solely for the
// isolated raw HTTP/TLS parity harness. Every target must resolve to loopback.
// It is skipped by ordinary tests and never uses a user's account credentials.
func TestTransportCaptureHelper(t *testing.T) {
	path := os.Getenv("AGP_TRANSPORT_CAPTURE_INPUT")
	if path == "" {
		t.Skip("optional isolated original-client transport capture")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var records []struct {
		Method  string      `json:"method"`
		Path    string      `json:"path"`
		Headers [][2]string `json:"headers"`
		Body    string      `json:"body"`
	}
	if err = json.Unmarshal(data, &records); err != nil {
		t.Fatal(err)
	}
	tr, err := NewTransport("")
	if err != nil {
		t.Fatal(err)
	}
	// Ignore ambient proxies and dial resolved loopback addresses directly. The
	// namespace harness provides a second boundary, but this helper must remain
	// local even when invoked without it or when a fixture redirects a request.
	tr.Proxy = nil
	tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil || len(addresses) == 0 {
			return nil, errors.New("capture target must resolve to loopback")
		}
		for _, address := range addresses {
			if !address.IP.IsLoopback() {
				return nil, errors.New("capture target resolves outside loopback")
			}
		}
		var lastErr error
		for _, address := range addresses {
			conn, err := (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(address.IP.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		return nil, lastErr
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return errors.New("capture replay does not follow redirects")
	}}
	for _, record := range records {
		headers := http.Header{}
		for _, header := range record.Headers {
			headers.Add(header[0], header[1])
		}
		host := headers.Get("Host")
		ua := headers.Get("User-Agent")
		if !strings.HasPrefix(ua, "antigravity-protocol/") && record.Path != "/token" {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		var resp *http.Response
		if record.Path == "/token" {
			req, e := http.NewRequestWithContext(ctx, record.Method, "https://"+host+record.Path, strings.NewReader(record.Body))
			if e != nil {
				cancel()
				t.Fatal(e)
			}
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			resp, err = client.Do(req)
		} else {
			credentials := credentials()
			credentials.token = strings.TrimPrefix(headers.Get("Authorization"), "Bearer ")
			c := NewClient(credentials, Options{HTTPClient: client, QuotaProject: headers.Get("X-Goog-User-Project"), GzipMinBytes: 1})
			resp, err = c.do(ctx, record.Method, "https://"+host+record.Path, []byte(record.Body), strings.Contains(record.Path, "GenerateContent"))
		}
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		_, err = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		cancel()
		if err != nil {
			t.Fatal(err)
		}
	}
}
