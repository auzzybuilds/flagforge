// Package store persists FlagForge state in a single JSON file using atomic
// temp-file + rename writes. All access is serialized by a mutex.
package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Role is a user's permission level.
type Role string

const (
	RoleAdmin  Role = "admin"
	RoleEditor Role = "editor"
	RoleViewer Role = "viewer"
)

// ValidRole reports whether r is a known role.
func ValidRole(r Role) bool {
	return r == RoleAdmin || r == RoleEditor || r == RoleViewer
}

var (
	// ErrNotFound is returned when a record does not exist.
	ErrNotFound = errors.New("not found")
	// ErrConflict is returned when a unique constraint would be violated.
	ErrConflict = errors.New("conflict")
	// ErrValidation is returned when input fails validation.
	ErrValidation = errors.New("validation failed")
	// ErrLastAdmin is returned when an operation would remove the last admin.
	ErrLastAdmin = errors.New("cannot remove the last admin")
)

// User is an account that can sign in to the dashboard.
type User struct {
	ID           string    `json:"id"`
	Email        string    `json:"email"`
	Name         string    `json:"name"`
	Role         Role      `json:"role"`
	PasswordHash string    `json:"passwordHash"`
	CreatedAt    time.Time `json:"createdAt"`
}

// PublicUser is the JSON shape returned to clients (no password hash).
type PublicUser struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Name      string    `json:"name"`
	Role      Role      `json:"role"`
	CreatedAt time.Time `json:"createdAt"`
}

// Public strips secrets from a user.
func (u User) Public() PublicUser {
	return PublicUser{ID: u.ID, Email: u.Email, Name: u.Name, Role: u.Role, CreatedAt: u.CreatedAt}
}

// Session maps a hashed session token to a user with an expiry.
type Session struct {
	TokenHash string    `json:"tokenHash"`
	UserID    string    `json:"userId"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// APIKey is an SDK credential. Only its hash is stored.
type APIKey struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Prefix    string    `json:"prefix"`
	KeyHash   string    `json:"keyHash"`
	CreatedAt time.Time `json:"createdAt"`
}

// PublicAPIKey is the JSON shape returned to clients after creation.
type PublicAPIKey struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Prefix    string    `json:"prefix"`
	CreatedAt time.Time `json:"createdAt"`
}

// Public strips the key hash.
func (k APIKey) Public() PublicAPIKey {
	return PublicAPIKey{ID: k.ID, Name: k.Name, Prefix: k.Prefix, CreatedAt: k.CreatedAt}
}

// Flag is a feature flag with percentage rollout and user overrides.
type Flag struct {
	Key            string    `json:"key"`
	Name           string    `json:"name"`
	Description    string    `json:"description"`
	Enabled        bool      `json:"enabled"`
	RolloutPercent int       `json:"rolloutPercent"`
	Allow          []string  `json:"allow"`
	Deny           []string  `json:"deny"`
	Version        int       `json:"version"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
	UpdatedBy      string    `json:"updatedBy"`
}

// AuditEntry records a state-changing action.
type AuditEntry struct {
	ID      string    `json:"id"`
	At      time.Time `json:"at"`
	Actor   string    `json:"actor"`
	Action  string    `json:"action"`
	Target  string    `json:"target"`
	Details string    `json:"details"`
}

// data is the on-disk document.
type data struct {
	Users    map[string]*User    `json:"users"`
	Sessions map[string]*Session `json:"sessions"`
	APIKeys  map[string]*APIKey  `json:"apiKeys"`
	Flags    map[string]*Flag    `json:"flags"`
	Audit    []AuditEntry        `json:"audit"`
}

func newData() data {
	return data{
		Users:    map[string]*User{},
		Sessions: map[string]*Session{},
		APIKeys:  map[string]*APIKey{},
		Flags:    map[string]*Flag{},
		Audit:    []AuditEntry{},
	}
}

// Store is a mutex-protected, file-backed state store.
type Store struct {
	mu   sync.RWMutex
	path string
	now  func() time.Time
	d    data
}

// Open loads the store from path, creating an empty store if the file does not
// exist. The parent directory is created when needed.
func Open(path string) (*Store, error) {
	s := &Store{path: path, now: time.Now, d: newData()}
	if path == "" {
		return s, nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read store: %w", err)
	}
	if len(raw) == 0 {
		return s, nil
	}
	var d data
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("decode store: %w", err)
	}
	if d.Users == nil {
		d.Users = map[string]*User{}
	}
	if d.Sessions == nil {
		d.Sessions = map[string]*Session{}
	}
	if d.APIKeys == nil {
		d.APIKeys = map[string]*APIKey{}
	}
	if d.Flags == nil {
		d.Flags = map[string]*Flag{}
	}
	if d.Audit == nil {
		d.Audit = []AuditEntry{}
	}
	s.d = d
	return s, nil
}

// Path returns the backing file path ("" for in-memory stores).
func (s *Store) Path() string { return s.path }

// SetNow overrides the clock. It is intended for tests.
func (s *Store) SetNow(fn func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = fn
}

func (s *Store) persistLocked() error {
	if s.path == "" {
		return nil
	}
	raw, err := json.MarshalIndent(&s.d, "", "  ")
	if err != nil {
		return fmt.Errorf("encode store: %w", err)
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".flagforge-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		return fmt.Errorf("replace store: %w", err)
	}
	return nil
}

func newID(prefix string) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand failing is unrecoverable for ID generation.
		panic("flagforge: crypto/rand failed: " + err.Error())
	}
	return prefix + "_" + hex.EncodeToString(b[:])
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// ValidEmail performs a light syntax check.
func ValidEmail(email string) bool {
	email = strings.TrimSpace(email)
	at := strings.IndexByte(email, '@')
	if at <= 0 || at != strings.LastIndexByte(email, '@') || at == len(email)-1 {
		return false
	}
	if strings.ContainsAny(email, " \t\r\n") || !strings.Contains(email[at+1:], ".") {
		return false
	}
	return true
}

// ValidFlagKey reports whether key matches [a-z0-9-_]{1,64}.
func ValidFlagKey(key string) bool {
	if len(key) == 0 || len(key) > 64 {
		return false
	}
	for _, r := range key {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

// --- Users ---

// CreateUser inserts a new user. PasswordHash must already be hashed.
func (s *Store) CreateUser(email, name string, role Role, passwordHash string) (User, error) {
	email = normalizeEmail(email)
	name = strings.TrimSpace(name)
	if !ValidEmail(email) {
		return User{}, fmt.Errorf("%w: email is invalid", ErrValidation)
	}
	if name == "" {
		return User{}, fmt.Errorf("%w: name is required", ErrValidation)
	}
	if !ValidRole(role) {
		return User{}, fmt.Errorf("%w: role must be admin, editor or viewer", ErrValidation)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.d.Users {
		if u.Email == email {
			return User{}, fmt.Errorf("%w: email already exists", ErrConflict)
		}
	}
	u := &User{
		ID:           newID("usr"),
		Email:        email,
		Name:         name,
		Role:         role,
		PasswordHash: passwordHash,
		CreatedAt:    s.now().UTC(),
	}
	s.d.Users[u.ID] = u
	if err := s.persistLocked(); err != nil {
		delete(s.d.Users, u.ID)
		return User{}, err
	}
	return *u, nil
}

// BootstrapAdmin atomically creates the first admin account. It returns
// ErrConflict if any user already exists.
func (s *Store) BootstrapAdmin(email, name, passwordHash string) (User, error) {
	email = normalizeEmail(email)
	name = strings.TrimSpace(name)
	if !ValidEmail(email) {
		return User{}, fmt.Errorf("%w: email is invalid", ErrValidation)
	}
	if name == "" {
		return User{}, fmt.Errorf("%w: name is required", ErrValidation)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.d.Users) > 0 {
		return User{}, fmt.Errorf("%w: setup is already complete", ErrConflict)
	}
	u := &User{
		ID:           newID("usr"),
		Email:        email,
		Name:         name,
		Role:         RoleAdmin,
		PasswordHash: passwordHash,
		CreatedAt:    s.now().UTC(),
	}
	s.d.Users[u.ID] = u
	if err := s.persistLocked(); err != nil {
		delete(s.d.Users, u.ID)
		return User{}, err
	}
	return *u, nil
}

// UserByEmail looks up a user by case-insensitive email.
func (s *Store) UserByEmail(email string) (User, bool) {
	email = normalizeEmail(email)
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, u := range s.d.Users {
		if u.Email == email {
			return *u, true
		}
	}
	return User{}, false
}

// UserByID looks up a user by ID.
func (s *Store) UserByID(id string) (User, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u, ok := s.d.Users[id]
	if !ok {
		return User{}, false
	}
	return *u, true
}

// ListUsers returns all users sorted by email.
func (s *Store) ListUsers() []PublicUser {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]PublicUser, 0, len(s.d.Users))
	for _, u := range s.d.Users {
		out = append(out, u.Public())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Email < out[j].Email })
	return out
}

// UserCount returns the number of users.
func (s *Store) UserCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.d.Users)
}

// UpdateUserRole changes a user's role while keeping at least one admin.
func (s *Store) UpdateUserRole(id string, role Role) (User, error) {
	if !ValidRole(role) {
		return User{}, fmt.Errorf("%w: role must be admin, editor or viewer", ErrValidation)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.d.Users[id]
	if !ok {
		return User{}, ErrNotFound
	}
	if u.Role == RoleAdmin && role != RoleAdmin && s.adminCountLocked() <= 1 {
		return User{}, ErrLastAdmin
	}
	old := u.Role
	u.Role = role
	if err := s.persistLocked(); err != nil {
		u.Role = old
		return User{}, err
	}
	return *u, nil
}

// DeleteUser removes a user and their sessions.
func (s *Store) DeleteUser(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.d.Users[id]
	if !ok {
		return ErrNotFound
	}
	if u.Role == RoleAdmin && s.adminCountLocked() <= 1 {
		return ErrLastAdmin
	}
	delete(s.d.Users, id)
	for hash, sess := range s.d.Sessions {
		if sess.UserID == id {
			delete(s.d.Sessions, hash)
		}
	}
	if err := s.persistLocked(); err != nil {
		return err
	}
	return nil
}

func (s *Store) adminCountLocked() int {
	n := 0
	for _, u := range s.d.Users {
		if u.Role == RoleAdmin {
			n++
		}
	}
	return n
}

// --- Sessions ---

// CreateSession stores a hashed session token for a user.
func (s *Store) CreateSession(tokenHash, userID string, expiresAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.d.Users[userID]; !ok {
		return ErrNotFound
	}
	s.purgeSessionsLocked()
	s.d.Sessions[tokenHash] = &Session{TokenHash: tokenHash, UserID: userID, ExpiresAt: expiresAt.UTC()}
	if err := s.persistLocked(); err != nil {
		delete(s.d.Sessions, tokenHash)
		return err
	}
	return nil
}

// SessionUser returns the user for a valid, unexpired session token hash.
func (s *Store) SessionUser(tokenHash string) (User, bool) {
	now := s.now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.d.Sessions[tokenHash]
	if !ok {
		return User{}, false
	}
	if !sess.ExpiresAt.After(now) {
		delete(s.d.Sessions, tokenHash)
		_ = s.persistLocked()
		return User{}, false
	}
	u, ok := s.d.Users[sess.UserID]
	if !ok {
		return User{}, false
	}
	return *u, true
}

// DeleteSession removes a session token hash. Missing tokens are ignored.
func (s *Store) DeleteSession(tokenHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.d.Sessions[tokenHash]; !ok {
		return nil
	}
	delete(s.d.Sessions, tokenHash)
	return s.persistLocked()
}

func (s *Store) purgeSessionsLocked() {
	now := s.now().UTC()
	for hash, sess := range s.d.Sessions {
		if !sess.ExpiresAt.After(now) {
			delete(s.d.Sessions, hash)
		}
	}
}

// SessionCount returns the number of stored sessions.
func (s *Store) SessionCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.d.Sessions)
}

// --- API keys ---

// CreateAPIKey stores a hashed SDK key and returns the record.
func (s *Store) CreateAPIKey(name, prefix, keyHash string) (APIKey, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return APIKey{}, fmt.Errorf("%w: name is required", ErrValidation)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k := &APIKey{
		ID:        newID("key"),
		Name:      name,
		Prefix:    prefix,
		KeyHash:   keyHash,
		CreatedAt: s.now().UTC(),
	}
	s.d.APIKeys[k.ID] = k
	if err := s.persistLocked(); err != nil {
		delete(s.d.APIKeys, k.ID)
		return APIKey{}, err
	}
	return *k, nil
}

// ListAPIKeys returns keys sorted by creation time.
func (s *Store) ListAPIKeys() []PublicAPIKey {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]PublicAPIKey, 0, len(s.d.APIKeys))
	for _, k := range s.d.APIKeys {
		out = append(out, k.Public())
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out
}

// APIKeyByHash returns the key record matching a hashed SDK key.
func (s *Store) APIKeyByHash(keyHash string) (APIKey, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, k := range s.d.APIKeys {
		if k.KeyHash == keyHash {
			return *k, true
		}
	}
	return APIKey{}, false
}

// DeleteAPIKey removes an SDK key.
func (s *Store) DeleteAPIKey(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.d.APIKeys[id]; !ok {
		return ErrNotFound
	}
	delete(s.d.APIKeys, id)
	return s.persistLocked()
}

// --- Flags ---

// FlagInput is the validated input for creating a flag.
type FlagInput struct {
	Key            string
	Name           string
	Description    string
	Enabled        bool
	RolloutPercent int
	Allow          []string
	Deny           []string
}

func cleanList(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func validateFlag(in FlagInput) error {
	if !ValidFlagKey(in.Key) {
		return fmt.Errorf("%w: key must match [a-z0-9-_]{1,64}", ErrValidation)
	}
	if strings.TrimSpace(in.Name) == "" {
		return fmt.Errorf("%w: name is required", ErrValidation)
	}
	if len(in.Name) > 120 {
		return fmt.Errorf("%w: name is too long", ErrValidation)
	}
	if len(in.Description) > 2000 {
		return fmt.Errorf("%w: description is too long", ErrValidation)
	}
	if in.RolloutPercent < 0 || in.RolloutPercent > 100 {
		return fmt.Errorf("%w: rolloutPercent must be between 0 and 100", ErrValidation)
	}
	return nil
}

// CreateFlag adds a new flag.
func (s *Store) CreateFlag(in FlagInput, actor string) (Flag, error) {
	in.Key = strings.TrimSpace(in.Key)
	in.Name = strings.TrimSpace(in.Name)
	if err := validateFlag(in); err != nil {
		return Flag{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.d.Flags[in.Key]; exists {
		return Flag{}, fmt.Errorf("%w: flag key already exists", ErrConflict)
	}
	now := s.now().UTC()
	f := &Flag{
		Key:            in.Key,
		Name:           in.Name,
		Description:    in.Description,
		Enabled:        in.Enabled,
		RolloutPercent: in.RolloutPercent,
		Allow:          cleanList(in.Allow),
		Deny:           cleanList(in.Deny),
		Version:        1,
		CreatedAt:      now,
		UpdatedAt:      now,
		UpdatedBy:      actor,
	}
	s.d.Flags[f.Key] = f
	if err := s.persistLocked(); err != nil {
		delete(s.d.Flags, f.Key)
		return Flag{}, err
	}
	return copyFlag(*f), nil
}

// FlagPatch holds optional flag fields to update.
type FlagPatch struct {
	Name           *string
	Description    *string
	Enabled        *bool
	RolloutPercent *int
	Allow          *[]string
	Deny           *[]string
}

// UpdateFlag applies a patch to an existing flag.
func (s *Store) UpdateFlag(key string, patch FlagPatch, actor string) (Flag, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.d.Flags[key]
	if !ok {
		return Flag{}, ErrNotFound
	}
	next := copyFlag(*f)
	if patch.Name != nil {
		next.Name = strings.TrimSpace(*patch.Name)
	}
	if patch.Description != nil {
		next.Description = *patch.Description
	}
	if patch.Enabled != nil {
		next.Enabled = *patch.Enabled
	}
	if patch.RolloutPercent != nil {
		next.RolloutPercent = *patch.RolloutPercent
	}
	if patch.Allow != nil {
		next.Allow = cleanList(*patch.Allow)
	}
	if patch.Deny != nil {
		next.Deny = cleanList(*patch.Deny)
	}
	if err := validateFlag(FlagInput{
		Key: key, Name: next.Name, Description: next.Description, RolloutPercent: next.RolloutPercent,
	}); err != nil {
		return Flag{}, err
	}
	next.Version = f.Version + 1
	next.UpdatedAt = s.now().UTC()
	next.UpdatedBy = actor
	s.d.Flags[key] = &next
	if err := s.persistLocked(); err != nil {
		s.d.Flags[key] = f
		return Flag{}, err
	}
	return copyFlag(next), nil
}

// DeleteFlag removes a flag.
func (s *Store) DeleteFlag(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.d.Flags[key]; !ok {
		return ErrNotFound
	}
	delete(s.d.Flags, key)
	return s.persistLocked()
}

// GetFlag returns a flag by key.
func (s *Store) GetFlag(key string) (Flag, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	f, ok := s.d.Flags[key]
	if !ok {
		return Flag{}, false
	}
	return copyFlag(*f), true
}

// ListFlags returns flags sorted by key.
func (s *Store) ListFlags() []Flag {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Flag, 0, len(s.d.Flags))
	for _, f := range s.d.Flags {
		out = append(out, copyFlag(*f))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// FlagCount returns the number of flags.
func (s *Store) FlagCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.d.Flags)
}

func copyFlag(f Flag) Flag {
	f.Allow = append([]string{}, f.Allow...)
	f.Deny = append([]string{}, f.Deny...)
	return f
}

// --- Audit ---

// AddAudit appends an audit entry.
func (s *Store) AddAudit(actor, action, target, details string) (AuditEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := AuditEntry{
		ID:      newID("aud"),
		At:      s.now().UTC(),
		Actor:   actor,
		Action:  action,
		Target:  target,
		Details: details,
	}
	s.d.Audit = append(s.d.Audit, e)
	if err := s.persistLocked(); err != nil {
		s.d.Audit = s.d.Audit[:len(s.d.Audit)-1]
		return AuditEntry{}, err
	}
	return e, nil
}

// ListAudit returns up to limit entries, newest first.
func (s *Store) ListAudit(limit int) []AuditEntry {
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := len(s.d.Audit)
	if n > limit {
		n = limit
	}
	out := make([]AuditEntry, 0, n)
	for i := len(s.d.Audit) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, s.d.Audit[i])
	}
	return out
}

// AuditCount returns the number of audit entries.
func (s *Store) AuditCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.d.Audit)
}
