// Package state persists response chains and opaque native tool signatures.
// Records are encrypted before entering bbolt; secondary indexes contain IDs only.
package state

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	bolt "go.etcd.io/bbolt"
)

var ErrNotFound = errors.New("response not found or expired")
var records = []byte("responses")
var items = []byte("items")
var calls = []byte("calls")
var expiry = []byte("expiry")
var pending = []byte("pending")
var sessions = []byte("sessions")

type Options struct {
	TTL        time.Duration
	MaxRecords int
	Now        func() time.Time
}

// Record is immutable once returned. Stored=false keeps only encrypted tool
// replay metadata, never the full input, response, or native conversation.
type Record struct {
	ID                       string                     `json:"id"`
	AccountID                string                     `json:"account_id"`
	ModelID                  string                     `json:"model_id"`
	CreatedAt                int64                      `json:"created_at"`
	ExpiresAt                int64                      `json:"expires_at"`
	Stored                   bool                       `json:"stored"`
	Response                 protocol.Object            `json:"response,omitempty"`
	Input                    []protocol.Object          `json:"input,omitempty"`
	NativeContents           []protocol.Object          `json:"native_contents,omitempty"`
	NativeTurn               []protocol.Object          `json:"native_turn,omitempty"`
	SystemParts              []protocol.Object          `json:"system_parts,omitempty"`
	Calls                    map[string]protocol.Object `json:"calls,omitempty"`
	ConversationID           string                     `json:"conversation_id"`
	TrajectoryID             string                     `json:"trajectory_id"`
	RootCascadeID            string                     `json:"root_cascade_id"`
	ParentCascadeID          string                     `json:"parent_cascade_id,omitempty"`
	SubagentType             string                     `json:"subagent_type,omitempty"`
	Step                     int32                      `json:"step"`
	Invocation               int32                      `json:"invocation"`
	ModelUsage               map[string]string          `json:"model_usage,omitempty"`
	PromptBridgeBinding      string                     `json:"prompt_bridge_binding,omitempty"`
	PromptBridgePrefixSHA256 string                     `json:"prompt_bridge_prefix_sha256,omitempty"`
	ItemIDs                  []string                   `json:"item_ids,omitempty"`
	ClientSessionID          string                     `json:"client_session_id,omitempty"`
	Events                   []protocol.Object          `json:"events,omitempty"`
}

type Store struct {
	db   *bolt.DB
	aead cipher.AEAD
	opts Options
}

func Open(dir string, opts Options) (*Store, error) {
	if opts.TTL == 0 {
		opts.TTL = 24 * time.Hour
	}
	if opts.TTL < 0 {
		return nil, errors.New("response TTL must be positive")
	}
	if opts.MaxRecords == 0 {
		opts.MaxRecords = 10000
	}
	if opts.MaxRecords < 1 {
		return nil, errors.New("max response records must be positive")
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	key, err := loadKey(filepath.Join(dir, "response.key"))
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	db, err := bolt.Open(filepath.Join(dir, "responses.db"), 0600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return nil, fmt.Errorf("open response state (only one server may use this directory): %w", err)
	}
	s := &Store{db: db, aead: aead, opts: opts}
	if err := db.Update(func(tx *bolt.Tx) error {
		for _, b := range [][]byte{records, items, calls, expiry, pending, sessions} {
			if _, e := tx.CreateBucketIfNotExists(b); e != nil {
				return e
			}
		}
		return nil
	}); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.Prune(); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.recoverInterrupted(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func loadKey(path string) ([]byte, error) {
	if b, e := os.ReadFile(path); e == nil {
		if len(b) != 32 {
			return nil, errors.New("invalid response encryption key")
		}
		return b, nil
	} else if !errors.Is(e, os.ErrNotExist) {
		return nil, e
	}
	b := make([]byte, 32)
	if _, e := rand.Read(b); e != nil {
		return nil, e
	}
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(e, os.ErrExist) {
		return loadKey(path)
	}
	if e != nil {
		return nil, e
	}
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	return b, e
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Seal(data []byte, context string) (string, error) {
	nonce := make([]byte, s.aead.NonceSize())
	if _, e := rand.Read(nonce); e != nil {
		return "", e
	}
	sealed := s.aead.Seal(nonce, nonce, data, []byte(context))
	return "ag1." + base64.RawURLEncoding.EncodeToString(sealed), nil
}

func (s *Store) Unseal(value string, context string) ([]byte, error) {
	if len(value) < 4 || value[:4] != "ag1." {
		return nil, errors.New("unsupported opaque reasoning envelope")
	}
	b, e := base64.RawURLEncoding.DecodeString(value[4:])
	if e != nil || len(b) < s.aead.NonceSize()+s.aead.Overhead() {
		return nil, errors.New("invalid opaque reasoning envelope")
	}
	n := s.aead.NonceSize()
	plain, e := s.aead.Open(nil, b[:n], b[n:], []byte(context))
	if e != nil {
		return nil, errors.New("opaque reasoning envelope belongs to another account or was modified")
	}
	return plain, nil
}

func (s *Store) encode(v any, id string) ([]byte, error) {
	b, e := json.Marshal(v)
	if e != nil {
		return nil, e
	}
	if len(b) > 128<<20 {
		return nil, errors.New("response state exceeds 128 MiB; compact the conversation")
	}
	v2, e := s.Seal(b, "record/"+id)
	return []byte(v2), e
}
func (s *Store) decode(b []byte, id string) (*Record, error) {
	if b == nil {
		return nil, ErrNotFound
	}
	data, e := s.Unseal(string(b), "record/"+id)
	if e != nil {
		return nil, e
	}
	var r Record
	e = json.Unmarshal(data, &r)
	return &r, e
}

func indexKey(account, id string) []byte { return []byte(account + "\x00" + id) }

// sessionIndexKey stores only a digest of the caller-provided session ID in the
// secondary index; the actual identifier remains inside the encrypted record.
func sessionIndexKey(account, sessionID string) []byte {
	sum := sha256.Sum256([]byte(account + "\x00" + sessionID))
	return sum[:]
}

// LookupSession returns the most recently stored response record associated
// with an explicit gateway session ID. Cache-affinity hints are never indexed.
func (s *Store) LookupSession(account, sessionID string) (*Record, error) {
	if account == "" || sessionID == "" {
		return nil, ErrNotFound
	}
	var record *Record
	err := s.db.View(func(tx *bolt.Tx) error {
		id := tx.Bucket(sessions).Get(sessionIndexKey(account, sessionID))
		if id == nil {
			return ErrNotFound
		}
		var err error
		record, err = s.getTx(tx, string(id))
		if err == nil && (!record.Stored || record.AccountID != account || record.ClientSessionID != sessionID || record.TrajectoryID == "") {
			return ErrNotFound
		}
		return err
	})
	return record, err
}
func expiryKey(r *Record) []byte {
	k := make([]byte, 8+len(r.ID))
	binary.BigEndian.PutUint64(k, uint64(r.ExpiresAt))
	copy(k[8:], r.ID)
	return k
}

func (s *Store) Save(r *Record) error {
	copy := protocol.Clone(*r)
	if copy.ID == "" || copy.AccountID == "" {
		return errors.New("response ID and account are required")
	}
	if copy.CreatedAt == 0 {
		copy.CreatedAt = s.opts.Now().Unix()
	}
	if copy.ExpiresAt == 0 {
		copy.ExpiresAt = s.opts.Now().Add(s.opts.TTL).Unix()
	}
	copy.ItemIDs = nil
	outputIDs := map[string]bool{}
	if !copy.Stored {
		copy.Response = nil
		copy.Input = nil
		copy.NativeContents = nil
		copy.NativeTurn = nil
		copy.SystemParts = nil
		copy.PromptBridgePrefixSHA256 = ""
		copy.Events = nil
		copy.ClientSessionID = ""
	} else {
		seen := map[string]bool{}
		for i, item := range copy.Input {
			id, _ := item["id"].(string)
			if id == "" {
				id = fmt.Sprintf("item_%s_%d", copy.ID, i)
				item["id"] = id
			}
			if !seen[id] {
				copy.ItemIDs = append(copy.ItemIDs, id)
				seen[id] = true
			}
		}
		if output, ok := copy.Response["output"].([]any); ok {
			for _, v := range output {
				if item, ok := v.(map[string]any); ok {
					if id, _ := item["id"].(string); id != "" {
						outputIDs[id] = true
						if !seen[id] {
							copy.ItemIDs = append(copy.ItemIDs, id)
							seen[id] = true
						}
					}
				}
			}
		}
	}
	encoded, e := s.encode(copy, copy.ID)
	if e != nil {
		return e
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		if old := tx.Bucket(records).Get([]byte(copy.ID)); old != nil {
			prev, e := s.decode(old, copy.ID)
			if e != nil {
				return e
			}
			if e = s.deleteTx(tx, prev); e != nil {
				return e
			}
		}
		if e := tx.Bucket(records).Put([]byte(copy.ID), encoded); e != nil {
			return e
		}
		// A fresh queued request has no committed trajectory. It must not
		// establish a session or consume an invocation if cancelled locally.
		if copy.ClientSessionID != "" && copy.TrajectoryID != "" {
			key := sessionIndexKey(copy.AccountID, copy.ClientSessionID)
			latestID := tx.Bucket(sessions).Get(key)
			update := true
			if latestID != nil {
				latest, err := s.getTx(tx, string(latestID))
				if err != nil && !errors.Is(err, ErrNotFound) {
					return err
				}
				// Parallel responses may finish in a different order from their
				// dispatch. Keep the newest native invocation as the restart seed.
				if err == nil && latest.ConversationID == copy.ConversationID && latest.Invocation > copy.Invocation {
					update = false
				}
			}
			if update {
				if e := tx.Bucket(sessions).Put(key, []byte(copy.ID)); e != nil {
					return e
				}
			}
		}
		for _, id := range copy.ItemIDs {
			key := indexKey(copy.AccountID, id)
			if previous := tx.Bucket(items).Get(key); previous != nil && !outputIDs[id] {
				origin, err := s.getTx(tx, string(previous))
				if err != nil && !errors.Is(err, ErrNotFound) {
					return err
				}
				// A full-history replay contains earlier output IDs as input.
				// Preserve their original response owner, whose NativeTurn has
				// the matching signatures and complete output projection.
				if err == nil && origin.Stored {
					continue
				}
			}
			if e := tx.Bucket(items).Put(key, []byte(copy.ID)); e != nil {
				return e
			}
		}
		for id := range copy.Calls {
			if e := tx.Bucket(calls).Put(indexKey(copy.AccountID, id), []byte(copy.ID)); e != nil {
				return e
			}
		}
		if e := tx.Bucket(expiry).Put(expiryKey(&copy), []byte(copy.ID)); e != nil {
			return e
		}
		if e := tx.Bucket(expiry).SetSequence(tx.Bucket(expiry).Sequence() + 1); e != nil {
			return e
		}
		status, _ := copy.Response["status"].(string)
		if copy.Stored && (status == "queued" || status == "in_progress") {
			if e := tx.Bucket(pending).Put([]byte(copy.ID), []byte{1}); e != nil {
				return e
			}
		}
		return s.pruneTx(tx)
	})
}

func (s *Store) getTx(tx *bolt.Tx, id string) (*Record, error) {
	r, e := s.decode(tx.Bucket(records).Get([]byte(id)), id)
	if e != nil {
		return nil, e
	}
	if r.ExpiresAt <= s.opts.Now().Unix() {
		return nil, ErrNotFound
	}
	return r, nil
}
func (s *Store) Get(id string) (*Record, error) {
	var r *Record
	e := s.db.View(func(tx *bolt.Tx) error {
		var err error
		r, err = s.getTx(tx, id)
		if err == nil && !r.Stored {
			return ErrNotFound
		}
		return err
	})
	return r, e
}

func (s *Store) LookupItem(account, id string) (protocol.Object, bool) {
	var result protocol.Object
	_ = s.db.View(func(tx *bolt.Tx) error {
		key := tx.Bucket(items).Get(indexKey(account, id))
		if key == nil {
			return nil
		}
		r, e := s.getTx(tx, string(key))
		if e != nil || !r.Stored {
			return e
		}
		if out, ok := r.Response["output"].([]any); ok {
			for _, v := range out {
				if obj, ok := v.(map[string]any); ok && obj["id"] == id {
					result = obj
					break
				}
			}
		}
		if result == nil {
			for _, item := range r.Input {
				if item["id"] == id {
					result = item
					break
				}
			}
		}
		return nil
	})
	return result, result != nil
}
func (s *Store) LookupCall(account, id string) (protocol.Object, bool) {
	var result protocol.Object
	_ = s.db.View(func(tx *bolt.Tx) error {
		key := tx.Bucket(calls).Get(indexKey(account, id))
		if key == nil {
			return nil
		}
		r, e := s.getTx(tx, string(key))
		if e != nil {
			return e
		}
		result = r.Calls[id]
		return nil
	})
	return result, result != nil
}

// LookupLineage restores session identity when a stateless client replays only a
// function call or output item. It never returns state from another account.
func (s *Store) LookupLineage(account, id string) (*Record, bool) {
	var result *Record
	_ = s.db.View(func(tx *bolt.Tx) error {
		key := tx.Bucket(calls).Get(indexKey(account, id))
		if key == nil {
			key = tx.Bucket(items).Get(indexKey(account, id))
		}
		if key == nil {
			return nil
		}
		r, e := s.getTx(tx, string(key))
		if e != nil {
			return e
		}
		result = r
		return nil
	})
	return result, result != nil
}

func (s *Store) deleteTx(tx *bolt.Tx, r *Record) error {
	if e := tx.Bucket(pending).Delete([]byte(r.ID)); e != nil {
		return e
	}
	for _, id := range r.ItemIDs {
		k := indexKey(r.AccountID, id)
		if bytes.Equal(tx.Bucket(items).Get(k), []byte(r.ID)) {
			if e := tx.Bucket(items).Delete(k); e != nil {
				return e
			}
		}
	}
	for id := range r.Calls {
		k := indexKey(r.AccountID, id)
		if bytes.Equal(tx.Bucket(calls).Get(k), []byte(r.ID)) {
			if e := tx.Bucket(calls).Delete(k); e != nil {
				return e
			}
		}
	}
	if r.ClientSessionID != "" {
		k := sessionIndexKey(r.AccountID, r.ClientSessionID)
		if bytes.Equal(tx.Bucket(sessions).Get(k), []byte(r.ID)) {
			if e := tx.Bucket(sessions).Delete(k); e != nil {
				return e
			}
		}
	}
	if e := tx.Bucket(expiry).Delete(expiryKey(r)); e != nil {
		return e
	}
	if n := tx.Bucket(expiry).Sequence(); n > 0 {
		if e := tx.Bucket(expiry).SetSequence(n - 1); e != nil {
			return e
		}
	}
	return tx.Bucket(records).Delete([]byte(r.ID))
}
func (s *Store) Delete(id string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		r, e := s.getTx(tx, id)
		if e != nil {
			return e
		}
		return s.deleteTx(tx, r)
	})
}
func (s *Store) pruneTx(tx *bolt.Tx) error {
	b := tx.Bucket(expiry)
	count := int(b.Sequence())
	now := uint64(s.opts.Now().Unix())
	c := b.Cursor()
	for k, v := c.First(); k != nil; k, v = c.First() {
		if len(k) < 8 {
			return errors.New("invalid response expiry index")
		}
		if binary.BigEndian.Uint64(k) > now && count <= s.opts.MaxRecords {
			break
		}
		r, e := s.decode(tx.Bucket(records).Get(v), string(v))
		if e != nil {
			return e
		}
		if e = s.deleteTx(tx, r); e != nil {
			return e
		}
		count--
	}
	return nil
}
func (s *Store) Prune() error { return s.db.Update(s.pruneTx) }

func (s *Store) recoverInterrupted() error {
	return s.db.Update(func(tx *bolt.Tx) error {
		var ids []string
		if e := tx.Bucket(pending).ForEach(func(k, v []byte) error { ids = append(ids, string(k)); return nil }); e != nil {
			return e
		}
		for _, id := range ids {
			r, e := s.decode(tx.Bucket(records).Get([]byte(id)), id)
			if e != nil {
				return e
			}
			if r.Response == nil {
				r.Response = protocol.Object{}
			}
			r.Response["status"] = "failed"
			r.Response["error"] = protocol.Object{"code": "server_error", "message": "The gateway restarted before this background response completed. Submit a new request."}
			r.Events = nil
			encoded, e := s.encode(r, id)
			if e != nil {
				return e
			}
			if e = tx.Bucket(records).Put([]byte(id), encoded); e != nil {
				return e
			}
			if e = tx.Bucket(pending).Delete([]byte(id)); e != nil {
				return e
			}
		}
		return nil
	})
}
