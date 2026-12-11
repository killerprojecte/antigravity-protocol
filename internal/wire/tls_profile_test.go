package wire

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"reflect"
	"testing"
	"time"
)

// TestNativeTLSProfile checks bytes emitted by the actual compiled transport.
// The stable toolchain intentionally differs and skips this optional gate.
// scripts/build-native.sh enables it for the pinned native-profile compiler.
func TestNativeTLSProfile(t *testing.T) {
	if os.Getenv("AGP_EXPECT_NATIVE_TLS") != "1" {
		t.Skip("requires the optional pinned native TLS build")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	type captured struct {
		record []byte
		err    error
	}
	result := make(chan captured, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			result <- captured{err: err}
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		header := make([]byte, 5)
		if _, err = io.ReadFull(conn, header); err != nil {
			result <- captured{err: err}
			return
		}
		body := make([]byte, binary.BigEndian.Uint16(header[3:]))
		_, err = io.ReadFull(conn, body)
		result <- captured{record: append(header, body...), err: err}
	}()
	transport, err := NewTransport("")
	if err != nil {
		t.Fatal(err)
	}
	transport.Proxy = nil
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, listener.Addr().String())
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	// The local listener closes after ClientHello; certificate validation and
	// authenticated HTTP are deliberately never reached by this local probe.
	response, _ := client.Get("https://daily-cloudcode-pa.googleapis.com/")
	if response != nil {
		response.Body.Close()
	}
	var record captured
	select {
	case record = <-result:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out capturing local ClientHello")
	}
	if record.err != nil {
		t.Fatal(record.err)
	}
	profile, err := parseClientHelloProfile(record.record)
	if err != nil {
		t.Fatal(err)
	}
	actualJSON, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	wantJSON, err := os.ReadFile("testdata/native-tls-clienthello.json")
	if err != nil {
		t.Fatal(err)
	}
	var actual, want any
	if err = json.Unmarshal(actualJSON, &actual); err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(wantJSON, &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(actual, want) {
		t.Fatalf("compiled TLS profile differs from the original fixture\nactual: %s\nwant: %s", actualJSON, wantJSON)
	}
}

type helloReader struct {
	data []byte
	err  error
}

func (r *helloReader) take(n int) []byte {
	if r.err != nil || n < 0 || len(r.data) < n {
		r.err = fmt.Errorf("truncated ClientHello field (need %d bytes, have %d)", n, len(r.data))
		return make([]byte, max(n, 0))
	}
	value := r.data[:n]
	r.data = r.data[n:]
	return value
}

func (r *helloReader) number8() int  { return int(r.take(1)[0]) }
func (r *helloReader) number16() int { return int(binary.BigEndian.Uint16(r.take(2))) }
func (r *helloReader) vector8() []byte {
	return r.take(r.number8())
}
func (r *helloReader) vector16() []byte {
	return r.take(r.number16())
}

func helloWords(data []byte) []int {
	words := make([]int, 0, len(data)/2)
	for len(data) >= 2 {
		words = append(words, int(binary.BigEndian.Uint16(data)))
		data = data[2:]
	}
	return words
}

func parseClientHelloProfile(record []byte) (map[string]any, error) {
	r := &helloReader{data: record}
	if r.number8() != 22 {
		return nil, fmt.Errorf("expected TLS handshake record")
	}
	result := map[string]any{"record_version": r.number16()}
	body := &helloReader{data: r.vector16()}
	if body.number8() != 1 {
		return nil, fmt.Errorf("expected ClientHello")
	}
	length := body.take(3)
	if int(length[0])<<16|int(length[1])<<8|int(length[2]) != len(body.data) {
		return nil, fmt.Errorf("unsupported fragmented ClientHello")
	}
	result["legacy_version"] = body.number16()
	body.take(32) // random
	result["session_id_length"] = len(body.vector8())
	result["cipher_suites"] = helloWords(body.vector16())
	compression := body.vector8()
	methods := make([]int, len(compression))
	for i, value := range compression {
		methods[i] = int(value)
	}
	result["compression_methods"] = methods
	exts := &helloReader{data: body.vector16()}
	ordered := []map[string]int{}
	for len(exts.data) > 0 && exts.err == nil {
		kind := exts.number16()
		value := &helloReader{data: exts.vector16()}
		ordered = append(ordered, map[string]int{"type": kind, "length": len(value.data)})
		switch kind {
		case 0:
			names := &helloReader{data: value.vector16()}
			var hosts []string
			for len(names.data) > 0 && names.err == nil {
				names.number8()
				hosts = append(hosts, string(names.vector16()))
			}
			result["server_names"] = hosts
		case 10, 13, 50:
			field := map[int]string{10: "groups", 13: "signature_algorithms", 50: "certificate_signature_algorithms"}[kind]
			result[field] = helloWords(value.vector16())
		case 11:
			var formats []int
			for _, format := range value.vector8() {
				formats = append(formats, int(format))
			}
			result["point_formats"] = formats
		case 16:
			protocols := &helloReader{data: value.vector16()}
			var names []string
			for len(protocols.data) > 0 && protocols.err == nil {
				names = append(names, string(protocols.vector8()))
			}
			result["alpn"] = names
		case 43:
			result["supported_versions"] = helloWords(value.vector8())
		case 51:
			shares := &helloReader{data: value.vector16()}
			var keys []map[string]int
			for len(shares.data) > 0 && shares.err == nil {
				group := shares.number16()
				keys = append(keys, map[string]int{"group": group, "length": len(shares.vector16())})
			}
			result["key_shares"] = keys
		case 65037:
			if value.number8() != 0 {
				return nil, fmt.Errorf("expected outer ECH GREASE")
			}
			kdf, aead := value.number16(), value.number16()
			if aead < 1 || aead > 3 {
				return nil, fmt.Errorf("unexpected GREASE AEAD %d", aead)
			}
			value.number8() // randomized config ID
			encapsulated := value.vector16()
			payload := value.vector16()
			result["ech_outer"] = map[string]int{"kdf": kdf, "encapsulated_key_length": len(encapsulated), "payload_length": len(payload)}
		case 5, 18, 23, 35, 45, 65281:
			result[fmt.Sprintf("extension_%d", kind)] = hex.EncodeToString(value.data)
		}
		if value.err != nil {
			return nil, value.err
		}
	}
	result["extensions"] = ordered
	for _, reader := range []*helloReader{r, body, exts} {
		if reader.err != nil {
			return nil, reader.err
		}
		if len(reader.data) != 0 {
			return nil, fmt.Errorf("trailing ClientHello data")
		}
	}
	return result, nil
}
