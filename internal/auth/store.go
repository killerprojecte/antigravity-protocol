package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

const storeMagic = "AGYP-AUTH-1\x00"

var ErrNoAccounts = errors.New("no account is logged in; run auth login")
var ErrAccountNotFound = errors.New("account not found")

// Account is the public account view; it cannot accidentally serialize tokens.
type Account struct {
	protocol.Identity
	Name            string    `json:"name,omitempty"`
	Default         bool      `json:"default"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
	ExpiresAt       time.Time `json:"expires_at,omitempty"`
	HasRefreshToken bool      `json:"has_refresh_token"`
}

type storedAccount struct {
	Identity  protocol.Identity `json:"identity"`
	Name      string            `json:"name,omitempty"`
	Token     Token             `json:"token"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}
type diskStore struct {
	Version   int                      `json:"version"`
	DefaultID string                   `json:"default_id"`
	Accounts  map[string]storedAccount `json:"accounts"`
}

type Manager struct {
	dir       string
	opts      Options
	aead      cipher.AEAD
	storeMu   sync.Mutex
	sourcesMu sync.Mutex
	sources   map[string]*Source
}

// OpenManager uses its own accounts.enc and auth.key files; it never discovers
// or imports tokens from another application without an explicit Import call.
func OpenManager(stateDir string, opts Options) (*Manager, error) {
	if stateDir == "" {
		return nil, errors.New("account state directory is required")
	}
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		return nil, fmt.Errorf("create account directory: %w", err)
	}
	if err := os.Chmod(stateDir, 0700); err != nil {
		return nil, fmt.Errorf("restrict account directory: %w", err)
	}
	m := &Manager{dir: stateDir, opts: opts.defaults(), sources: map[string]*Source{}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	unlock, err := fileLock(ctx, filepath.Join(stateDir, "accounts.lock"))
	if err != nil {
		return nil, err
	}
	defer unlock()
	keyPath := filepath.Join(stateDir, "auth.key")
	key, err := os.ReadFile(keyPath)
	if errors.Is(err, os.ErrNotExist) {
		key = make([]byte, 32)
		if _, err = io.ReadFull(rand.Reader, key); err != nil {
			return nil, err
		}
		if err = atomicWrite(keyPath, key); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, fmt.Errorf("read account encryption key: %w", err)
	}
	if len(key) != 32 {
		return nil, errors.New("account encryption key must contain exactly 32 bytes")
	}
	if err = os.Chmod(keyPath, 0600); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	for i := range key {
		key[i] = 0
	}
	if err != nil {
		return nil, err
	}
	m.aead, err = cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if _, err = m.readStore(); err != nil {
		return nil, err
	}
	return m, nil
}

func atomicWrite(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".auth-write-")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(name, path); err != nil {
		return err
	}
	if dir, e := os.Open(filepath.Dir(path)); e == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

func (m *Manager) readStore() (diskStore, error) {
	s := diskStore{Version: 1, Accounts: map[string]storedAccount{}}
	b, err := os.ReadFile(filepath.Join(m.dir, "accounts.enc"))
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if len(b) < len(storeMagic)+m.aead.NonceSize() || string(b[:len(storeMagic)]) != storeMagic {
		return s, errors.New("unsupported encrypted account store")
	}
	nonce := b[len(storeMagic) : len(storeMagic)+m.aead.NonceSize()]
	plain, err := m.aead.Open(nil, nonce, b[len(storeMagic)+m.aead.NonceSize():], []byte(storeMagic))
	if err != nil {
		return s, errors.New("account store decryption failed; preserve auth.key with accounts.enc")
	}
	defer func() {
		for i := range plain {
			plain[i] = 0
		}
	}()
	if err = json.Unmarshal(plain, &s); err != nil {
		return s, errors.New("invalid decrypted account store")
	}
	if s.Version != 1 || s.Accounts == nil {
		return s, errors.New("unsupported account store version")
	}
	return s, nil
}

func (m *Manager) writeStore(s diskStore) error {
	plain, err := json.Marshal(s)
	if err != nil {
		return err
	}
	defer func() {
		for i := range plain {
			plain[i] = 0
		}
	}()
	nonce := make([]byte, m.aead.NonceSize())
	if _, err = io.ReadFull(rand.Reader, nonce); err != nil {
		return err
	}
	b := append([]byte(storeMagic), nonce...)
	b = m.aead.Seal(b, nonce, plain, []byte(storeMagic))
	return atomicWrite(filepath.Join(m.dir, "accounts.enc"), b)
}

// transaction always rereads disk after acquiring the interprocess lock, so a
// running server observes a CLI login/removal and cannot overwrite other edits.
func (m *Manager) transaction(ctx context.Context, write bool, fn func(*diskStore) error) error {
	m.storeMu.Lock()
	defer m.storeMu.Unlock()
	unlock, err := fileLock(ctx, filepath.Join(m.dir, "accounts.lock"))
	if err != nil {
		return err
	}
	defer unlock()
	s, err := m.readStore()
	if err != nil {
		return err
	}
	if err = fn(&s); err != nil {
		return err
	}
	if write {
		return m.writeStore(s)
	}
	return nil
}

func (a storedAccount) public(defaultID string) Account {
	return Account{Identity: a.Identity, Name: a.Name, Default: a.Identity.ID == defaultID, CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt, ExpiresAt: a.Token.Expiry, HasRefreshToken: a.Token.RefreshToken != ""}
}

func (m *Manager) List() ([]Account, error) {
	var result []Account
	err := m.transaction(context.Background(), false, func(s *diskStore) error {
		for _, a := range s.Accounts {
			result = append(result, a.public(s.DefaultID))
		}
		return nil
	})
	sort.Slice(result, func(i, j int) bool { return result[i].CreatedAt.Before(result[j].CreatedAt) })
	if result == nil {
		result = []Account{}
	}
	return result, err
}

func (m *Manager) DefaultID() (string, error) {
	var id string
	err := m.transaction(context.Background(), false, func(s *diskStore) error {
		id = s.DefaultID
		if id == "" {
			return ErrNoAccounts
		}
		return nil
	})
	return id, err
}

func (m *Manager) SetDefault(id string) error {
	return m.transaction(context.Background(), true, func(s *diskStore) error {
		if _, ok := s.Accounts[id]; !ok {
			return ErrAccountNotFound
		}
		s.DefaultID = id
		return nil
	})
}

func (m *Manager) Remove(id string) error {
	return m.transaction(context.Background(), true, func(s *diskStore) error {
		if _, ok := s.Accounts[id]; !ok {
			return ErrAccountNotFound
		}
		delete(s.Accounts, id)
		if s.DefaultID == id {
			s.DefaultID = ""
			var ids []string
			for key := range s.Accounts {
				ids = append(ids, key)
			}
			sort.Strings(ids)
			if len(ids) > 0 {
				s.DefaultID = ids[0]
			}
		}
		return nil
	})
}

func (m *Manager) account(ctx context.Context, id string) (storedAccount, error) {
	var account storedAccount
	err := m.transaction(ctx, false, func(s *diskStore) error {
		if id == "" {
			id = s.DefaultID
		}
		if id == "" {
			return ErrNoAccounts
		}
		var ok bool
		account, ok = s.Accounts[id]
		if !ok {
			return ErrAccountNotFound
		}
		return nil
	})
	return account, err
}

func (m *Manager) Credentials(id string) (protocol.Credentials, error) {
	a, err := m.account(context.Background(), id)
	if err != nil {
		return nil, err
	}
	m.sourcesMu.Lock()
	defer m.sourcesMu.Unlock()
	source := m.sources[a.Identity.ID]
	if source == nil {
		source = &Source{manager: m, id: a.Identity.ID, gate: make(chan struct{}, 1)}
		m.sources[a.Identity.ID] = source
	}
	return source, nil
}

func (m *Manager) saveAccount(ctx context.Context, a storedAccount, makeDefault bool) (Account, error) {
	var result Account
	err := m.transaction(ctx, true, func(s *diskStore) error {
		if old, ok := s.Accounts[a.Identity.ID]; ok {
			a.CreatedAt = old.CreatedAt
		}
		a.UpdatedAt = m.opts.Now()
		if a.CreatedAt.IsZero() {
			a.CreatedAt = a.UpdatedAt
		}
		s.Accounts[a.Identity.ID] = a
		if makeDefault || s.DefaultID == "" {
			s.DefaultID = a.Identity.ID
		}
		result = a.public(s.DefaultID)
		return nil
	})
	return result, err
}
