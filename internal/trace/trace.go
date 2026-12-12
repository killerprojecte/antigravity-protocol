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
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type contextKey struct{}

var (
	ErrInvalidID     = errors.New("invalid trace session id")
	ErrNotFound      = errors.New("trace session was not found")
	ErrActive        = errors.New("stop trace before downloading it")
	ErrPending       = errors.New("trace connections are still finishing")
	sessionIDPattern = regexp.MustCompile(`^\d{8}T\d{6}\.\d{9}Z-[a-f0-9]{16}$`)
)

type Status struct {
	Enabled           bool       `json:"enabled"`
	SessionID         string     `json:"session_id,omitempty"`
	StartedAt         time.Time  `json:"started_at,omitempty"`
	StoppedAt         *time.Time `json:"stopped_at,omitempty"`
	Connections       uint64     `json:"connections"`
	ActiveConnections uint64     `json:"active_connections"`
	Ready             bool       `json:"ready"`
	Error             string     `json:"error,omitempty"`
	Errors            uint64     `json:"errors,omitempty"`
	LastStopped       *Status    `json:"last_stopped,omitempty"`
}

type Manager struct {
	root        string
	mu          sync.Mutex
	active      *session
	lastStopped *session
	sessions    map[string]*session
}

type session struct {
	id        string
	dir       string
	started   time.Time
	stoppedAt time.Time
	next      uint64
	active    uint64
	stopped   bool
	err       string
	errors    uint64
	done      chan struct{}
	doneOnce  sync.Once
}

type Recorder struct {
	mu       sync.Mutex
	file     *os.File
	sequence uint64
	attempt  uint64
	closed   bool
	manager  *Manager
	session  *session
}

func NewManager(stateDir string) (*Manager, error) {
	root := filepath.Join(stateDir, "traces")
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, fmt.Errorf("create trace directory: %w", err)
	}
	m := &Manager{root: root, sessions: map[string]*session{}}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("read trace directory: %w", err)
	}
	// Never resume capture automatically. Retain stopped captures across a
	// restart, including a visibly incomplete capture interrupted by shutdown.
	for _, entry := range entries {
		if !entry.IsDir() || !sessionIDPattern.MatchString(entry.Name()) {
			continue
		}
		current, err := m.loadSession(entry.Name())
		if err != nil {
			return nil, err
		}
		m.sessions[current.id] = current
		if m.lastStopped == nil || current.id > m.lastStopped.id {
			m.lastStopped = current
		}
	}
	return m, nil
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
	if err = m.persistLocked(current); err != nil {
		return Status{}, err
	}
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
	current := m.active
	current.stopped = true
	current.stoppedAt = time.Now().UTC()
	m.active = nil
	m.lastStopped = current
	if current.active == 0 {
		current.doneOnce.Do(func() { close(current.done) })
	}
	if err := m.persistLocked(current); err != nil {
		m.errorLocked(current, err)
	}
	return m.statusLocked(), nil
}

func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.statusLocked()
}

// SessionStatus is also a preflight for an HTTP download: inspect Ready before
// setting ZIP headers so active and missing sessions can return JSON errors.
func (m *Manager) SessionStatus(id string) (Status, error) {
	if !sessionIDPattern.MatchString(id) {
		return Status{}, ErrInvalidID
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	current := m.sessions[id]
	if current == nil {
		return Status{}, ErrNotFound
	}
	return snapshot(current), nil
}

func snapshot(current *session) Status {
	if current == nil {
		return Status{}
	}
	status := Status{
		Enabled: !current.stopped, SessionID: current.id,
		StartedAt: current.started, Connections: current.next,
		ActiveConnections: current.active,
		Ready:             current.stopped && current.active == 0,
		Error:             current.err, Errors: current.errors,
	}
	if !current.stoppedAt.IsZero() {
		t := current.stoppedAt
		status.StoppedAt = &t
	}
	return status
}

func (m *Manager) statusLocked() Status {
	current := m.active
	if current == nil {
		current = m.lastStopped
	}
	status := snapshot(current)
	if m.lastStopped != nil {
		stopped := snapshot(m.lastStopped)
		status.LastStopped = &stopped
	}
	return status
}

func (m *Manager) Begin() *Recorder {
	m.mu.Lock()
	if m.active == nil {
		m.mu.Unlock()
		return nil
	}
	current := m.active
	seq := current.next
	current.next++
	path := filepath.Join(current.dir, fmt.Sprintf("%06d.jsonl", seq))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		m.errorLocked(current, fmt.Errorf("create connection %d: %w", seq, err))
		m.mu.Unlock()
		return nil
	}
	current.active++
	m.mu.Unlock()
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

// NextUpstreamAttempt correlates each actual HTTP send (including OAuth and
// compression retries) with its response, within the same connection file.
func (r *Recorder) NextUpstreamAttempt() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	attempt := r.attempt
	r.attempt++
	return attempt
}

func (r *Recorder) Record(direction string, metadata map[string]any, body []byte) {
	if r == nil {
		return
	}
	event := map[string]any{
		"time":      time.Now().UTC().Format(time.RFC3339Nano),
		"direction": direction, "sequence": r.sequence,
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
		r.recordError(fmt.Errorf("encode connection %d event %s: %w", r.sequence, direction, err))
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.file == nil {
		return
	}
	if _, err := r.file.Write(append(encoded, '\n')); err != nil {
		r.recordError(fmt.Errorf("write connection %d: %w", r.sequence, err))
	}
}

func (r *Recorder) recordError(err error) {
	if r.manager == nil || r.session == nil {
		return
	}
	r.manager.mu.Lock()
	defer r.manager.mu.Unlock()
	r.manager.errorLocked(r.session, err)
}

func (m *Manager) errorLocked(current *session, err error) {
	current.errors++
	if current.err == "" {
		current.err = err.Error()
	}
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
			"direction": "connection_close", "sequence": r.sequence,
		})
		_, writeErr := r.file.Write(append(event, '\n'))
		err := errors.Join(writeErr, r.file.Sync(), r.file.Close())
		if err != nil {
			r.recordError(fmt.Errorf("close connection %d: %w", r.sequence, err))
		}
		r.file = nil
	}
	if r.manager != nil && r.session != nil {
		r.manager.mu.Lock()
		defer r.manager.mu.Unlock()
		if r.session.active > 0 {
			r.session.active--
		}
		if r.session.stopped && r.session.active == 0 {
			if err := r.manager.persistLocked(r.session); err != nil {
				r.manager.errorLocked(r.session, err)
			}
			r.session.doneOnce.Do(func() { close(r.session.done) })
		}
	}
}

func (m *Manager) persistLocked(current *session) error {
	data, err := json.Marshal(snapshot(current))
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(current.dir, ".session-*")
	if err != nil {
		return fmt.Errorf("save trace status: %w", err)
	}
	name := file.Name()
	defer os.Remove(name)
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return fmt.Errorf("save trace status: %w", err)
	}
	if err := os.Rename(name, filepath.Join(current.dir, "session.json")); err != nil {
		return fmt.Errorf("save trace status: %w", err)
	}
	return nil
}

func (m *Manager) loadSession(id string) (*session, error) {
	dir := filepath.Join(m.root, id)
	current := &session{id: id, dir: dir, stopped: true, done: make(chan struct{})}
	current.started, _ = time.Parse("20060102T150405.000000000Z", strings.SplitN(id, "-", 2)[0])
	data, err := os.ReadFile(filepath.Join(dir, "session.json"))
	var stored Status
	if err == nil {
		err = json.Unmarshal(data, &stored)
	}
	if err == nil {
		current.started = stored.StartedAt
		current.next, current.err, current.errors = stored.Connections, stored.Error, stored.Errors
		if stored.StoppedAt != nil {
			current.stoppedAt = *stored.StoppedAt
		}
		if stored.Enabled || stored.ActiveConnections > 0 {
			m.errorLocked(current, errors.New("gateway restarted before trace finished; connection files may be incomplete"))
		}
	} else {
		m.errorLocked(current, errors.New("trace status is unavailable; completeness of older connection files is unknown"))
	}
	names, err := connectionFiles(dir)
	if err != nil {
		return nil, fmt.Errorf("read trace session: %w", err)
	}
	if len(names) > 0 {
		n, _ := connectionNumber(names[len(names)-1])
		if n >= current.next {
			current.next = n + 1
		}
	}
	if current.stoppedAt.IsZero() {
		current.stoppedAt = time.Now().UTC()
	}
	current.doneOnce.Do(func() { close(current.done) })
	if err := m.persistLocked(current); err != nil {
		m.errorLocked(current, err)
	}
	return current, nil
}

func connectionNumber(name string) (uint64, error) {
	if filepath.Ext(name) != ".jsonl" {
		return 0, errors.New("not a connection file")
	}
	return strconv.ParseUint(strings.TrimSuffix(name, ".jsonl"), 10, 64)
}

func connectionFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		if _, err := connectionNumber(entry.Name()); err == nil {
			names = append(names, entry.Name())
		}
	}
	sort.Slice(names, func(i, j int) bool {
		a, _ := connectionNumber(names[i])
		b, _ := connectionNumber(names[j])
		return a < b
	})
	return names, nil
}

func (m *Manager) WriteZIP(id string, dst io.Writer) error {
	return m.WriteZIPContext(context.Background(), id, dst)
}

// WriteZIPContext writes only closed files. Both waiting for in-flight capture
// and copying the archive stop when the download request is cancelled.
func (m *Manager) WriteZIPContext(ctx context.Context, id string, dst io.Writer) error {
	if !sessionIDPattern.MatchString(id) {
		return ErrInvalidID
	}
	m.mu.Lock()
	current := m.sessions[id]
	if current == nil {
		m.mu.Unlock()
		return ErrNotFound
	}
	if !current.stopped {
		m.mu.Unlock()
		return ErrActive
	}
	done, dir := current.done, current.dir
	m.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
	}
	status, err := m.SessionStatus(id)
	if err != nil {
		return err
	}
	names, err := connectionFiles(dir)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(&contextWriter{ctx: ctx, dst: dst})
	for _, name := range names {
		source, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		target, err := zw.Create(name)
		if err == nil {
			_, err = io.Copy(&contextWriter{ctx: ctx, dst: target}, source)
		}
		_ = source.Close()
		if err != nil {
			return err
		}
	}
	manifest, _ := json.MarshalIndent(map[string]any{
		"trace_id": id, "connections": status.Connections,
		"captured_files": len(names), "files": names,
		"started_at": status.StartedAt, "stopped_at": status.StoppedAt,
		"complete": status.Errors == 0 && status.Connections == uint64(len(names)),
		"error":    status.Error, "errors": status.Errors,
	}, "", "  ")
	w, err := zw.Create("manifest.json")
	if err == nil {
		_, err = w.Write(manifest)
	}
	if err != nil {
		return err
	}
	return zw.Close()
}

type contextWriter struct {
	ctx context.Context
	dst io.Writer
}

func (w *contextWriter) Write(data []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.dst.Write(data)
}
