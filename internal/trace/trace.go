package trace

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
	"unicode/utf8"
)

type contextKey struct{}

type Status struct {
	Enabled     bool      `json:"enabled"`
	SessionID   string    `json:"session_id,omitempty"`
	StartedAt   time.Time `json:"started_at,omitempty"`
	Connections uint64    `json:"connections"`
}

type Manager struct {
	root     string
	mu       sync.Mutex
	active   *session
	sessions map[string]*session
}

type session struct {
	id       string
	dir      string
	started  time.Time
	next     uint64
	active   uint64
	stopped  bool
	done     chan struct{}
	doneOnce sync.Once
}

type Recorder struct {
	mu       sync.Mutex
	file     *os.File
	sequence uint64
	closed   bool
	manager  *Manager
	session  *session
}

func NewManager(stateDir string) (*Manager, error) {
	root := filepath.Join(stateDir, "traces")
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, fmt.Errorf("create trace directory: %w", err)
	}
	return &Manager{root: root, sessions: map[string]*session{}}, nil
}

func newID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return time.Now().UTC().Format("20060102T150405.000000000Z") + "-" + hex.EncodeToString(b[:]), nil
}

func (m *Manager) Start() (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active != nil {
		return Status{}, errors.New("trace is already enabled")
	}
	id, err := newID()
	if err != nil {
		return Status{}, err
	}
	dir := filepath.Join(m.root, id)
	if err = os.Mkdir(dir, 0700); err != nil {
		return Status{}, err
	}
	current := &session{id: id, dir: dir, started: time.Now().UTC(), done: make(chan struct{})}
	m.active = current
	m.sessions[id] = current
	return m.statusLocked(), nil
}

func (m *Manager) Stop() (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active == nil {
		return Status{}, errors.New("trace is not enabled")
	}
	status := m.statusLocked()
	current := m.active
	current.stopped = true
	m.active = nil
	if current.active == 0 {
		current.doneOnce.Do(func() { close(current.done) })
	}
	return status, nil
}

func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.statusLocked()
}

func (m *Manager) statusLocked() Status {
	if m.active == nil {
		return Status{}
	}
	return Status{
		Enabled:     true,
		SessionID:   m.active.id,
		StartedAt:   m.active.started,
		Connections: m.active.next,
	}
}

func (m *Manager) Begin() *Recorder {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active == nil {
		return nil
	}
	current := m.active
	seq := current.next
	current.next++
	path := filepath.Join(current.dir, fmt.Sprintf("%06d.jsonl", seq))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil
	}
	current.active++
	r := &Recorder{file: f, sequence: seq, manager: m, session: current}
	r.Record("connection_open", map[string]any{"sequence": seq}, nil)
	return r
}

func WithRecorder(ctx context.Context, recorder *Recorder) context.Context {
	if recorder == nil {
		return ctx
	}
	return context.WithValue(ctx, contextKey{}, recorder)
}

func FromContext(ctx context.Context) *Recorder {
	if ctx == nil {
		return nil
	}
	recorder, _ := ctx.Value(contextKey{}).(*Recorder)
	return recorder
}

func (r *Recorder) Record(direction string, metadata map[string]any, body []byte) {
	if r == nil {
		return
	}
	event := map[string]any{
		"time":      time.Now().UTC().Format(time.RFC3339Nano),
		"direction": direction,
		"sequence":  r.sequence,
	}
	if metadata != nil {
		event["metadata"] = metadata
	}
	if body != nil {
		event["body_base64"] = base64.StdEncoding.EncodeToString(body)
		event["body_bytes"] = len(body)
		if utf8.Valid(body) {
			event["body_text"] = string(body)
		}
	}
	encoded, err := json.Marshal(event)
	if err != nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.file == nil {
		return
	}
	_, _ = r.file.Write(append(encoded, '\n'))
}

func (r *Recorder) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.closed = true
	if r.file != nil {
		event, _ := json.Marshal(map[string]any{
			"time":      time.Now().UTC().Format(time.RFC3339Nano),
			"direction": "connection_close",
			"sequence":  r.sequence,
		})
		_, _ = r.file.Write(append(event, '\n'))
		_ = r.file.Sync()
		_ = r.file.Close()
		r.file = nil
	}
	if r.manager != nil && r.session != nil {
		r.manager.mu.Lock()
		if r.session.active > 0 {
			r.session.active--
		}
		if r.session.stopped && r.session.active == 0 {
			r.session.doneOnce.Do(func() { close(r.session.done) })
		}
		r.manager.mu.Unlock()
	}
}

func (m *Manager) WriteZIP(id string, dst io.Writer) error {
	if id == "" || filepath.Base(id) != id {
		return errors.New("invalid trace session id")
	}
	m.mu.Lock()
	if m.active != nil && m.active.id == id {
		m.mu.Unlock()
		return errors.New("stop trace before downloading it")
	}
	current := m.sessions[id]
	dir := filepath.Join(m.root, id)
	m.mu.Unlock()
	if current != nil {
		<-current.done
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() && filepath.Ext(entry.Name()) == ".jsonl" {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	zw := zip.NewWriter(dst)
	for _, name := range names {
		source, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			_ = zw.Close()
			return err
		}
		target, err := zw.Create(name)
		if err == nil {
			_, err = io.Copy(target, source)
		}
		_ = source.Close()
		if err != nil {
			_ = zw.Close()
			return err
		}
	}
	manifest, _ := json.MarshalIndent(map[string]any{
		"trace_id":    id,
		"connections": len(names),
		"files":       names,
	}, "", "  ")
	w, err := zw.Create("manifest.json")
	if err == nil {
		_, err = w.Write(manifest)
	}
	if err != nil {
		_ = zw.Close()
		return err
	}
	return zw.Close()
}
