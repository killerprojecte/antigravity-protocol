package wire

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

type transportCaptureRecord struct {
	Method  string      `json:"method"`
	Path    string      `json:"path"`
	Headers [][2]string `json:"headers"`
	Body    string      `json:"body"`
}

func nativeCaptureRecords(records []transportCaptureRecord) ([]transportCaptureRecord, error) {
	var selected []transportCaptureRecord
	inferences := 0
	for _, record := range records {
		headers := http.Header{}
		for _, header := range record.Headers {
			headers.Add(header[0], header[1])
		}
		originalCLI := strings.HasPrefix(headers.Get("User-Agent"), "antigravity/cli/")
		oauth := record.Path == "/token" || record.Path == "/oauth2/v2/userinfo"
		if !originalCLI && !oauth {
			continue
		}
		if oauth && headers.Get("User-Agent") != "Go-http-client/1.1" {
			return nil, fmt.Errorf("OAuth capture has an unexpected User-Agent")
		}
		path, _, _ := strings.Cut(record.Path, "?")
		switch path {
		case "/v1internal:streamGenerateContent", "/v1internal:generateContent", "/v1alpha:streamGenerateContent", "/v1alpha:generateContent":
			if originalCLI && record.Method == http.MethodPost {
				inferences++
			}
		}
		selected = append(selected, record)
	}
	if inferences == 0 {
		return nil, errors.New("capture contains no original Antigravity CLI inference requests")
	}
	return selected, nil
}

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
	var records []transportCaptureRecord
	if err = json.Unmarshal(data, &records); err != nil {
		t.Fatal(err)
	}
	records, err = nativeCaptureRecords(records)
	if err != nil {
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
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		var resp *http.Response
		if record.Path == "/token" || record.Path == "/oauth2/v2/userinfo" {
			req, e := http.NewRequestWithContext(ctx, record.Method, "https://"+host+record.Path, strings.NewReader(record.Body))
			if e != nil {
				cancel()
				t.Fatal(e)
			}
			req.Header.Set("User-Agent", "Go-http-client/1.1")
			if record.Path == "/token" {
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			} else {
				req.Header.Set("Authorization", headers.Get("Authorization"))
			}
			resp, err = client.Do(req)
		} else {
			credentials := credentials()
			credentials.token = strings.TrimPrefix(headers.Get("Authorization"), "Bearer ")
			c := NewClient(credentials, Options{HTTPClient: client, QuotaProject: headers.Get("X-Goog-User-Project"), GzipMinBytes: gzipOverride(1)})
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
	t.Logf("replayed %d original CLI/OAuth requests, including native inference", len(records))
}

func TestNativeCaptureRequiresOriginalInference(t *testing.T) {
	native := transportCaptureRecord{Method: http.MethodPost, Path: "/v1internal:streamGenerateContent?alt=sse", Headers: [][2]string{{"User-Agent", "antigravity/cli/1.5.30 (aidev_client)"}}}
	oauth := transportCaptureRecord{Method: http.MethodPost, Path: "/token", Headers: [][2]string{{"User-Agent", "Go-http-client/1.1"}}}
	userinfo := transportCaptureRecord{Method: http.MethodGet, Path: "/oauth2/v2/userinfo", Headers: oauth.Headers}
	foreign := native
	foreign.Headers = [][2]string{{"User-Agent", "unrelated-client/1.0"}}
	for _, records := range [][]transportCaptureRecord{nil, {oauth}, {foreign}, {oauth, foreign}, {userinfo}} {
		if _, err := nativeCaptureRecords(records); err == nil {
			t.Fatal("a capture without original CLI inference must fail before sending requests")
		}
	}
	selected, err := nativeCaptureRecords([]transportCaptureRecord{oauth, foreign, userinfo, native})
	if err != nil || len(selected) != 3 || selected[2].Path != native.Path {
		t.Fatalf("original CLI inference or its separate OAuth requests were not selected: count=%d error=%v", len(selected), err)
	}
}
