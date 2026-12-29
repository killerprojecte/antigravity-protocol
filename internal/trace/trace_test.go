package trace

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/testutil"
)

func TestTraceSessionWritesOrderedConnectionFilesAndZIP(t *testing.T) {
	manager, err := NewManager(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	started, err := manager.Start()
	if err != nil {
		t.Fatal(err)
	}
	if !started.Enabled || started.SessionID == "" {
		t.Fatalf("bad trace status: %#v", started)
	}
	first := manager.Begin()
	second := manager.Begin()
	if first == nil || second == nil {
		t.Fatal("expected recorders while trace is enabled")
	}
	first.Record("responses_request", map[string]any{"method": "POST"}, []byte(`{"model":"m"}`))
	first.Record("gemini_request", nil, []byte(`{"contents":[]}`))
	second.Record("responses_request", nil, []byte(`{"model":"n"}`))
	first.Close()
	second.Close()
	stopped, err := manager.Stop()
	if err != nil {
		t.Fatal(err)
	}
	if stopped.Connections != 2 {
		t.Fatalf("connections=%d, want 2", stopped.Connections)
	}
	var archive bytes.Buffer
	if err := manager.WriteZIP(stopped.SessionID, &archive); err != nil {
		t.Fatal(err)
	}
	reader, err := zip.NewReader(bytes.NewReader(archive.Bytes()), int64(archive.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if len(reader.File) != 3 {
		t.Fatalf("zip entries=%d, want two connections and manifest", len(reader.File))
	}
	if reader.File[0].Name != "000000.jsonl" || reader.File[1].Name != "000001.jsonl" {
		t.Fatalf("wrong ordered files: %s, %s", reader.File[0].Name, reader.File[1].Name)
	}
	file, err := reader.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	content, err := io.ReadAll(file)
	_ = file.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(content, []byte("responses_request")) || !bytes.Contains(content, []byte("gemini_request")) {
		t.Fatalf("trace events missing: %s", content)
	}
	if manager.Status().Enabled {
		t.Fatal("trace should be disabled after stop")
	}
}

func TestTraceZIPRejectsActiveSession(t *testing.T) {
	manager, err := NewManager(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	status, err := manager.Start()
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if err := manager.WriteZIP(status.SessionID, &archive); err == nil {
		t.Fatal("active trace must not be downloadable")
	}
}

func TestTraceStopRetainsSessionUntilConnectionsFinish(t *testing.T) {
	manager, err := NewManager(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	started, err := manager.Start()
	if err != nil {
		t.Fatal(err)
	}
	recorder := manager.Begin()
	stopped, err := manager.Stop()
	if err != nil {
		t.Fatal(err)
	}
	if stopped.Enabled || stopped.Ready || stopped.ActiveConnections != 1 || stopped.SessionID != started.SessionID {
		t.Fatalf("stopped status = %#v", stopped)
	}
	if manager.Begin() != nil {
		t.Fatal("stop accepted a new connection")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := manager.WriteZIPContext(ctx, started.SessionID, io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled download = %v", err)
	}
	next, err := manager.Start()
	if err != nil {
		t.Fatal(err)
	}
	if next.LastStopped == nil || next.LastStopped.SessionID != started.SessionID || next.LastStopped.Ready {
		t.Fatalf("prior session lost: %#v", next)
	}
	recorder.Record("gemini_response_packet", nil, []byte(`{"tail":true}`))
	recorder.Close()
	recorder.Close()
	status := manager.Status()
	if !status.Enabled || status.LastStopped == nil || !status.LastStopped.Ready || status.LastStopped.ActiveConnections != 0 {
		t.Fatalf("finished previous capture status = %#v", status)
	}
	var archive bytes.Buffer
	if err := manager.WriteZIPContext(context.Background(), started.SessionID, &archive); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Stop(); err != nil {
		t.Fatal(err)
	}
	if manager.Status().SessionID != next.SessionID || !manager.Status().Ready {
		t.Fatal("latest stopped session disappeared")
	}
}

func TestTraceRestoresStoppedAndInterruptedCaptures(t *testing.T) {
	for _, interrupted := range []bool{false, true} {
		t.Run(fmt.Sprint(interrupted), func(t *testing.T) {
			stateDir := testutil.TempDir(t)
			manager, err := NewManager(stateDir)
			if err != nil {
				t.Fatal(err)
			}
			started, err := manager.Start()
			if err != nil {
				t.Fatal(err)
			}
			recorder := manager.Begin()
			recorder.Record("responses_request", nil, []byte("test"))
			recorder.Close()
			if !interrupted {
				if _, err := manager.Stop(); err != nil {
					t.Fatal(err)
				}
			}
			restored, err := NewManager(stateDir)
			if err != nil {
				t.Fatal(err)
			}
			status := restored.Status()
			if status.Enabled || !status.Ready || status.Connections != 1 || status.SessionID != started.SessionID {
				t.Fatalf("restored status = %#v", status)
			}
			if (status.Error != "") != interrupted {
				t.Fatalf("interruption flag = %#v", status)
			}
			if err := restored.WriteZIPContext(context.Background(), started.SessionID, io.Discard); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestTraceFileFailuresAreVisibleAndArchiveMarksIncomplete(t *testing.T) {
	manager, err := NewManager(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	started, err := manager.Start()
	if err != nil {
		t.Fatal(err)
	}
	recorder := manager.Begin()
	if err := recorder.file.Close(); err != nil {
		t.Fatal(err)
	}
	recorder.Record("responses_request", nil, []byte(`{"input":"cannot be written"}`))
	recorder.Close()
	if manager.Status().Error == "" {
		t.Fatal("write error was hidden")
	}
	if _, err := manager.Stop(); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if err := manager.WriteZIP(started.SessionID, &archive); err != nil {
		t.Fatal(err)
	}
	reader, err := zip.NewReader(bytes.NewReader(archive.Bytes()), int64(archive.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range reader.File {
		if file.Name == "manifest.json" {
			f, err := file.Open()
			if err != nil {
				t.Fatal(err)
			}
			var manifest map[string]any
			err = json.NewDecoder(f).Decode(&manifest)
			_ = f.Close()
			if err != nil {
				t.Fatal(err)
			}
			if manifest["complete"] != false || manifest["error"] == "" {
				t.Fatalf("manifest hid failure: %#v", manifest)
			}
			return
		}
	}
	t.Fatal("manifest missing")
}

func TestTraceConnectionsOrderNumericallyBeyondPadding(t *testing.T) {
	manager, err := NewManager(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	started, err := manager.Start()
	if err != nil {
		t.Fatal(err)
	}
	manager.active.next = 999999
	manager.Begin().Close()
	manager.Begin().Close()
	if _, err := manager.Stop(); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if err := manager.WriteZIP(started.SessionID, &archive); err != nil {
		t.Fatal(err)
	}
	reader, err := zip.NewReader(bytes.NewReader(archive.Bytes()), int64(archive.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if reader.File[0].Name != "999999.jsonl" || reader.File[1].Name != "1000000.jsonl" {
		t.Fatal("ZIP is lexically rather than numerically ordered")
	}
}

func TestTraceConcurrentConnectionsAndInvalidDownloads(t *testing.T) {
	manager, err := NewManager(testutil.TempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	started, err := manager.Start()
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			recorder := manager.Begin()
			if recorder == nil {
				t.Error("missing concurrent recorder")
				return
			}
			recorder.Record("responses_request", nil, []byte("test"))
			recorder.Close()
		}()
	}
	wg.Wait()
	if _, err := manager.Stop(); err != nil {
		t.Fatal(err)
	}
	if status := manager.Status(); status.Connections != 64 || status.ActiveConnections != 0 || !status.Ready || status.Error != "" {
		t.Fatalf("concurrent status = %#v", status)
	}
	for _, id := range []string{"", ".", "..", "../x", "x/y", `x\y`} {
		if _, err := manager.SessionStatus(id); !errors.Is(err, ErrInvalidID) {
			t.Fatalf("invalid ID accepted: %q", id)
		}
	}
	if err := manager.WriteZIP(started.SessionID, io.Discard); err != nil {
		t.Fatal(err)
	}
}
