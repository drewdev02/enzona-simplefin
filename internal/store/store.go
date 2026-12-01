package store

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/drewdev02/enzona-simplefin/internal/enzona"
)

var ErrNotFound = errors.New("not found")

// SetupToken represents a one-time SimpleFIN setup token waiting to be claimed.
type SetupToken struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	CreatedAt int64  `json:"created_at"`
}

// AccessClient represents an authorized SimpleFIN client holding HTTP Basic credentials.
type AccessClient struct {
	Username     string `json:"username"`
	PasswordHash string `json:"password_hash"`
	Label        string `json:"label"`
	CreatedAt    int64  `json:"created_at"`
	LastUsedAt   int64  `json:"last_used_at,omitempty"`
}

// StoredTransaction represents a deduplicated transaction cached from EnZona.
type StoredTransaction struct {
	ID          string `json:"id"`
	Posted      int64  `json:"posted"`
	AmountMinor int64  `json:"amount_minor"`
	Description string `json:"description"`
	Payee       string `json:"payee,omitempty"`
	Memo        string `json:"memo,omitempty"`
}

// StoredAccount represents an EnZona card/account snapshot and its accumulated history.
type StoredAccount struct {
	ID             string                       `json:"id"`
	Name           string                       `json:"name"`
	Last4          string                       `json:"last4"`
	BankCode       string                       `json:"bank_code"`
	BankName       string                       `json:"bank_name"`
	Currency       string                       `json:"currency"`
	IsPrimary      bool                         `json:"is_primary"`
	BalanceMinor   *int64                       `json:"balance_minor,omitempty"`
	AvailableMinor *int64                       `json:"available_minor,omitempty"`
	BalanceDate    int64                        `json:"balance_date"`
	Transactions   map[string]StoredTransaction `json:"transactions"`
}

type stateData struct {
	EnzonaTokens  *enzona.TokenSet        `json:"enzona_tokens,omitempty"`
	SetupTokens   map[string]SetupToken   `json:"setup_tokens"`
	AccessClients map[string]AccessClient `json:"access_clients"`
	Accounts      map[string]StoredAccount `json:"accounts"`
	LastSyncAt    int64                   `json:"last_sync_at,omitempty"`
}

// Store persists OAuth tokens, SimpleFIN credentials, and cached account history in a 0600 JSON file.
type Store struct {
	path string
	mu   sync.RWMutex
	data stateData
}

// Open loads an existing state file or initializes an empty one in memory.
func Open(path string) (*Store, error) {
	s := &Store{
		path: path,
		data: newEmptyState(),
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, fmt.Errorf("read state file: %w", err)
	}
	if len(raw) == 0 {
		return s, nil
	}
	if err := json.Unmarshal(raw, &s.data); err != nil {
		return nil, fmt.Errorf("decode state file: %w", err)
	}
	s.ensureMaps()
	return s, nil
}

func newEmptyState() stateData {
	return stateData{
		SetupTokens:   make(map[string]SetupToken),
		AccessClients: make(map[string]AccessClient),
		Accounts:      make(map[string]StoredAccount),
	}
}

func (s *Store) ensureMaps() {
	if s.data.SetupTokens == nil {
		s.data.SetupTokens = make(map[string]SetupToken)
	}
	if s.data.AccessClients == nil {
		s.data.AccessClients = make(map[string]AccessClient)
	}
	if s.data.Accounts == nil {
		s.data.Accounts = make(map[string]StoredAccount)
	}
}

func (s *Store) saveLocked() error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create state dir: %w", err)
	}
	encoded, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal state: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".state-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp state: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp state: %w", err)
	}
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp state: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp state: %w", err)
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		return fmt.Errorf("rename state: %w", err)
	}
	cleanup = false
	return nil
}

func (s *Store) GetTokens() (enzona.TokenSet, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.data.EnzonaTokens == nil {
		return enzona.TokenSet{}, false
	}
	return *s.data.EnzonaTokens, true
}

func (s *Store) SaveTokens(tokens enzona.TokenSet) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := tokens
	s.data.EnzonaTokens = &cp
	return s.saveLocked()
}

func (s *Store) ClearTokens() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.EnzonaTokens = nil
	return s.saveLocked()
}

func (s *Store) CreateSetupToken(label string) (SetupToken, error) {
	id, err := randomHex(16)
	if err != nil {
		return SetupToken{}, err
	}
	tok := SetupToken{
		ID:        id,
		Label:     label,
		CreatedAt: time.Now().UTC().Unix(),
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.SetupTokens[id] = tok
	if err := s.saveLocked(); err != nil {
		return SetupToken{}, err
	}
	return tok, nil
}

// ClaimSetupToken exchanges a one-time setup token for a persistent AccessClient and plaintext secret.
func (s *Store) ClaimSetupToken(id string) (AccessClient, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	setup, ok := s.data.SetupTokens[id]
	if !ok {
		return AccessClient{}, "", ErrNotFound
	}
	username, err := randomHex(12)
	if err != nil {
		return AccessClient{}, "", err
	}
	password, err := randomHex(24)
	if err != nil {
		return AccessClient{}, "", err
	}
	client := AccessClient{
		Username:     username,
		PasswordHash: hashSecret(password),
		Label:        setup.Label,
		CreatedAt:    time.Now().UTC().Unix(),
	}
	delete(s.data.SetupTokens, id)
	s.data.AccessClients[username] = client
	if err := s.saveLocked(); err != nil {
		return AccessClient{}, "", err
	}
	return client, password, nil
}

func (s *Store) AuthenticateBasic(username, password string) (AccessClient, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	client, ok := s.data.AccessClients[username]
	if !ok {
		return AccessClient{}, false
	}
	wantHash, err := hex.DecodeString(client.PasswordHash)
	if err != nil {
		return AccessClient{}, false
	}
	gotSum := sha256.Sum256([]byte(password))
	if subtle.ConstantTimeCompare(wantHash, gotSum[:]) != 1 {
		return AccessClient{}, false
	}
	client.LastUsedAt = time.Now().UTC().Unix()
	s.data.AccessClients[username] = client
	_ = s.saveLocked()
	return client, true
}

func (s *Store) ListClients() []AccessClient {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]AccessClient, 0, len(s.data.AccessClients))
	for _, c := range s.data.AccessClients {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt < out[j].CreatedAt
	})
	return out
}

func (s *Store) ListSetupTokens() []SetupToken {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]SetupToken, 0, len(s.data.SetupTokens))
	for _, t := range s.data.SetupTokens {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt < out[j].CreatedAt
	})
	return out
}

func (s *Store) RevokeClient(username string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.data.AccessClients[username]; !ok {
		return ErrNotFound
	}
	delete(s.data.AccessClients, username)
	return s.saveLocked()
}

// UpsertAccountSnapshot merges a freshly synced card snapshot into the stored history without losing older transactions.
func (s *Store) UpsertAccountSnapshot(acc StoredAccount, txs []StoredTransaction) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	existing, ok := s.data.Accounts[acc.ID]
	merged := make(map[string]StoredTransaction)
	if ok && existing.Transactions != nil {
		for k, v := range existing.Transactions {
			merged[k] = v
		}
	}
	for _, tx := range txs {
		merged[tx.ID] = tx
	}
	acc.Transactions = merged
	// Keep previously known balances if this sync omitted them.
	if acc.BalanceMinor == nil && ok {
		acc.BalanceMinor = existing.BalanceMinor
	}
	if acc.AvailableMinor == nil && ok {
		acc.AvailableMinor = existing.AvailableMinor
	}
	s.data.Accounts[acc.ID] = acc
	s.data.LastSyncAt = time.Now().UTC().Unix()
	return s.saveLocked()
}

func (s *Store) ListAccounts() []StoredAccount {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]StoredAccount, 0, len(s.data.Accounts))
	for _, a := range s.data.Accounts {
		cp := a
		cp.Transactions = make(map[string]StoredTransaction, len(a.Transactions))
		for k, v := range a.Transactions {
			cp.Transactions[k] = v
		}
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsPrimary != out[j].IsPrimary {
			return out[i].IsPrimary
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (s *Store) LastSyncAt() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data.LastSyncAt
}

func hashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func randomHex(numBytes int) (string, error) {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
