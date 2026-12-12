package trace

import (
	"archive/zip"
	"bytes"
	"io"
	"testing"
)

func TestTraceSessionWritesOrderedConnectionFilesAndZIP(t *testing.T) {
	manager, err := NewManager(t.TempDir())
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
	manager, err := NewManager(t.TempDir())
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
