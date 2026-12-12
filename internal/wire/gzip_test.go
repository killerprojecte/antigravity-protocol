package wire

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"math/rand"
	"net/url"
	"testing"
)

func gzipOverride(value int64) *int64 { return &value }

func TestNativeGzipCompressionPolicy(t *testing.T) {
	raw := bytes.Repeat([]byte(`{"text":"a compressible model request"}`), 4096)
	noise := make([]byte, 128<<10)
	_, _ = rand.New(rand.NewSource(1)).Read(noise)
	for _, tc := range []struct {
		name, endpoint string
		body           []byte
		threshold      int64
		inference      bool
		compressed     bool
	}{
		{"ccpa", "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse", raw, 1, true, true},
		{"aicode", "https://aicode.googleapis.com/v1alpha:streamGenerateContent?alt=sse", raw, 1, true, true},
		{"at_threshold", "https://daily-cloudcode-pa.googleapis.com/v1internal:generateContent", raw, int64(len(raw)), true, true},
		{"below_threshold", "https://daily-cloudcode-pa.googleapis.com/v1internal:generateContent", raw, int64(len(raw) + 1), true, false},
		{"disabled", "https://daily-cloudcode-pa.googleapis.com/v1internal:generateContent", raw, 0, true, false},
		{"control_plane", "https://daily-cloudcode-pa.googleapis.com/v1internal:fetchAvailableModels", raw, 1, false, false},
		{"non_inference", "https://daily-cloudcode-pa.googleapis.com/v1internal:generateContent", raw, 1, false, false},
		{"empty", "https://daily-cloudcode-pa.googleapis.com/v1internal:generateContent", nil, 1, true, false},
		{"tiny", "https://daily-cloudcode-pa.googleapis.com/v1internal:generateContent", []byte(`{}`), 1, true, false},
		{"incompressible", "https://daily-cloudcode-pa.googleapis.com/v1internal:generateContent", noise, 1, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := NewClient(credentials(), Options{GzipMinBytes: gzipOverride(tc.threshold)})
			u, err := url.Parse(tc.endpoint)
			if err != nil {
				t.Fatal(err)
			}
			out, compressed := client.compression(tc.body, u, tc.inference)
			if compressed != tc.compressed {
				t.Fatalf("compressed = %t, want %t", compressed, tc.compressed)
			}
			if !compressed {
				if !bytes.Equal(out, tc.body) {
					t.Fatal("uncompressed fallback changed the request")
				}
				return
			}
			if len(tc.body)-len(out) < max(len(tc.body)/16, 1) {
				t.Fatal("compressed request did not achieve the native minimum saving")
			}
			assertGzipBody(t, out, tc.body)
		})
	}
}

func TestGzipWriterReuseKeepsRequestsIndependent(t *testing.T) {
	client := NewClient(credentials(), Options{GzipMinBytes: gzipOverride(1)})
	u, _ := url.Parse("https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent")
	for i := 0; i < 16; i++ {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			// A tiny body fills the output limit before the gzip header is written.
			// Returning that writer to the pool must not poison the next request.
			tiny := []byte(`{}`)
			if out, compressed := client.compression(tiny, u, true); compressed || !bytes.Equal(out, tiny) {
				t.Fatal("failed compression did not retain its original body")
			}
			raw := bytes.Repeat([]byte(fmt.Sprintf("request-%d-", i)), 8192)
			out, compressed := client.compression(raw, u, true)
			if !compressed {
				t.Fatal("compression writer was not reusable after a savings-limit failure")
			}
			other := bytes.Repeat([]byte("different request"), 8192)
			if _, ok := client.compression(other, u, true); !ok {
				t.Fatal("subsequent compression failed")
			}
			// Retained output must stay valid after other requests reuse the writer.
			assertGzipBody(t, out, raw)
		})
	}
}

func TestGzipOutputLimitBoundsAllocations(t *testing.T) {
	b := gzipLimitedBuffer{limit: 33}
	for range 33 {
		if _, err := b.Write([]byte{'x'}); err != nil {
			t.Fatal(err)
		}
		if cap(b.data) > b.limit {
			t.Fatal("compression output capacity exceeded its savings limit")
		}
	}
	if n, err := b.Write([]byte{'y'}); n != 0 || err != errGzipSavings {
		t.Fatalf("output overflow = (%d, %v), want no write and savings-limit error", n, err)
	}
	if !bytes.Equal(b.data, bytes.Repeat([]byte{'x'}, 33)) {
		t.Fatal("output overflow changed the accepted bytes")
	}
}

func assertGzipBody(t *testing.T, encoded, want []byte) {
	t.Helper()
	z, err := gzip.NewReader(bytes.NewReader(encoded))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	got, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("gzip round trip changed the request body")
	}
}
