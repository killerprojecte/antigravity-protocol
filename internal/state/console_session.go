package state

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	bolt "go.etcd.io/bbolt"
)

var consoleBucket = []byte("console")
var consoleKey = []byte("sessions")

// Keep the small set of browser logins in one sealed record. Neither the key
// fingerprint nor session digests appear in plaintext bbolt indexes.
type consoleSessions struct {
	KeyVersion [sha256.Size]byte `json:"key_version"`
	Expires    map[string]int64  `json:"expires"`
}

func (s *Store) readConsoleSessions(tx *bolt.Tx) (consoleSessions, error) {
	var sessions consoleSessions
	b := tx.Bucket(consoleBucket)
	if b == nil || b.Get(consoleKey) == nil {
		return sessions, nil
	}
	data, err := s.Unseal(string(b.Get(consoleKey)), "console/sessions")
	if err != nil {
		return sessions, err
	}
	err = json.Unmarshal(data, &sessions)
	return sessions, err
}

// BindConsoleKey runs on every gateway start, even if no browser connects.
// Rotating back to an earlier key must not revive its old sessions.
func (s *Store) BindConsoleKey(key string) error {
	return s.updateConsoleSessions(key, nil)
}

func (s *Store) updateConsoleSessions(key string, change func(map[string]int64)) error {
	version := sha256.Sum256([]byte(key))
	return s.db.Update(func(tx *bolt.Tx) error {
		sessions, err := s.readConsoleSessions(tx)
		if err != nil {
			return err
		}
		if sessions.KeyVersion != version {
			if change != nil {
				return errors.New("console key has changed")
			}
			sessions = consoleSessions{KeyVersion: version, Expires: make(map[string]int64)}
		}
		now := s.opts.Now().Unix()
		for digest, expiry := range sessions.Expires {
			if expiry <= now {
				delete(sessions.Expires, digest)
			}
		}
		if change != nil {
			change(sessions.Expires)
		}
		data, err := json.Marshal(sessions)
		if err != nil {
			return err
		}
		sealed, err := s.Seal(data, "console/sessions")
		if err != nil {
			return err
		}
		b, err := tx.CreateBucketIfNotExists(consoleBucket)
		if err != nil {
			return err
		}
		return b.Put(consoleKey, []byte(sealed))
	})
}

// Cookies do not distinguish ports. Bind the secret to its issuing origin.
func consoleDigest(origin, token string) string {
	digest := sha256.Sum256([]byte(origin + "\x00" + token))
	return hex.EncodeToString(digest[:])
}

// ReplaceConsoleSession atomically revokes a previous login and optionally
// installs a fresh one. An empty next token means logout.
func (s *Store) ReplaceConsoleSession(key, origin, previous, next string, ttl time.Duration) (time.Time, error) {
	expiry := s.opts.Now().Add(ttl)
	err := s.updateConsoleSessions(key, func(sessions map[string]int64) {
		if previous != "" {
			delete(sessions, consoleDigest(origin, previous))
		}
		if next != "" {
			sessions[consoleDigest(origin, next)] = expiry.Unix()
		}
	})
	return expiry, err
}

func (s *Store) ConsoleSessionValid(key, origin, token string) bool {
	var valid bool
	err := s.db.View(func(tx *bolt.Tx) error {
		sessions, err := s.readConsoleSessions(tx)
		if err != nil {
			return err
		}
		valid = sessions.KeyVersion == sha256.Sum256([]byte(key)) &&
			sessions.Expires[consoleDigest(origin, token)] > s.opts.Now().Unix()
		return nil
	})
	return err == nil && valid
}
