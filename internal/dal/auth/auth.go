package auth

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gosuda/dalgona/internal/dal/fsutil"
)

var (
	ErrNoCredential = errors.New("auth: no credential")
	ErrSlotNotFound = errors.New("auth: credential slot not found")
)

type (
	Credential struct {
		ID        string `json:"id,omitempty"`
		Type      string `json:"type"`
		Key       string `json:"key,omitempty"`
		Access    string `json:"access,omitempty"`
		Refresh   string `json:"refresh,omitempty"`
		Expires   string `json:"expires,omitempty"`
		Rotation  int    `json:"rotation,omitempty"`
		Account   string `json:"account,omitempty"`
		Email     string `json:"email,omitempty"`
		AccountID string `json:"account_id,omitempty"`
		OrgID     string `json:"org_id,omitempty"`
		OrgName   string `json:"org_name,omitempty"`
		Source    string `json:"source,omitempty"`
	}
	Store struct {
		mu           sync.Mutex
		dir          string
		slots        map[string][]Credential
		maskOnly     map[string][]Credential
		raw          map[string]jsontext.Value
		authInfo     os.FileInfo
		slotKeyStamp slotKeyStamp
		env          func(string) string
		secrets      map[string]string
		patterns     []pattern
		builtin      bool
		maskErr      error
		secretsDirty bool
		failures     failureLog
		unsaved      map[slotRef]unsavedGrant
	}
)

func (c Credential) IdentityKey() string {
	if c.Type == "api_key" || (c.Key != "" && c.Access == "" && c.Refresh == "") {
		sum := sha256.Sum256([]byte(c.Key))
		return "api_key:" + hex.EncodeToString(sum[:8])
	}
	account := strings.TrimSpace(cmp.Or(c.AccountID, c.Account))
	email := strings.ToLower(strings.TrimSpace(c.Email))
	orgID := strings.TrimSpace(c.OrgID)
	if account != "" || email != "" || orgID != "" {
		return "oauth:" + account + "|" + orgID + "|" + email
	}
	sum := sha256.Sum256([]byte(cmp.Or(c.Refresh, c.Access)))
	return "oauth:tok:" + hex.EncodeToString(sum[:8])
}

const slotIDLength = 16

func newSlotID() string {
	var raw [slotIDLength / 2]byte
	_, _ = rand.Read(raw[:])
	return hex.EncodeToString(raw[:])
}

func isSlotID(text string) bool {
	if len(text) != slotIDLength {
		return false
	}
	for i := range len(text) {
		if !isDigit(text[i]) && (text[i] < 'a' || text[i] > 'f') {
			return false
		}
	}
	return true
}

func slotIDFor(list []Credential, c Credential) string {
	if c.ID != "" && findSlotIndex(list, c.ID) >= 0 {
		return c.ID
	}
	identity := c.IdentityKey()
	for _, item := range list {
		if item.IdentityKey() == identity {
			return item.ID
		}
	}
	return newSlotID()
}

func (c Credential) DisplayLabel(index int) string {
	if label := cmp.Or(c.Email, c.AccountID, c.Account, c.OrgName, c.OrgID); label != "" {
		return label
	}
	if c.Type == "api_key" {
		return fmt.Sprintf("api-key-%d", index+1)
	}
	return fmt.Sprintf("slot-%d", index+1)
}

func Load(ctx context.Context, home string) (*Store, error) {
	return NewWithPatterns(ctx, home, nil)
}

type Option func(*Store)

func WithBuiltinPatterns(enabled bool) Option {
	return func(store *Store) { store.builtin = enabled }
}

func NewWithPatterns(ctx context.Context, home string, patterns []string, options ...Option) (*Store, error) {
	store := &Store{
		dir: home, slots: map[string][]Credential{}, raw: map[string]jsontext.Value{},
		env: os.Getenv, secrets: map[string]string{}, builtin: true,
	}
	for _, option := range options {
		option(store)
	}
	if err := store.AdoptExternalChanges(ctx); err != nil {
		return nil, err
	}
	if err := store.loadSecrets(); err != nil {
		return nil, err
	}
	compiled, err := compilePatterns(patterns)
	if err != nil {
		return nil, err
	}
	store.patterns = compiled
	return store, nil
}

func (s *Store) authPath() string { return filepath.Join(s.dir, "auth.json") }

var errMissingSlotIDs = errors.New("auth: missing slot ids")

var errInvalidSlotID = fmt.Errorf("field \"id\": want %d lowercase hexadecimal digits", slotIDLength)

func (s *Store) loadAuth(ctx context.Context) error {
	return s.readAuth(ctx, func(staged *Store) error {
		return WriteSecure(s.authPath(), staged.encodeAuth)
	})
}

func (s *Store) readAuth(ctx context.Context, persist func(*Store) error) error {
	if err := context.Cause(ctx); err != nil {
		return err
	}
	info, raw, err := readSecureInfo(s.authPath())
	if err != nil {
		return err
	}
	entries := authEntries{slots: map[string][]Credential{}, maskOnly: map[string][]Credential{}, raw: map[string]jsontext.Value{}}
	entries.dir = s.dir
	entries.writable = persist != nil
	if raw != nil {
		err = readObject(raw, entries.add)
	}
	if err != nil {
		return fmt.Errorf("auth.json: %w", err)
	}
	if entries.missing {
		if err = persist(&Store{slots: entries.slots, raw: entries.raw}); err != nil {
			return err
		}
		info, err = os.Lstat(s.authPath())
		if err != nil {
			return fmt.Errorf("inspect migrated auth.json: %w", err)
		}
	}
	s.overlayUnsaved(entries.slots, entries.raw)
	s.slots, s.raw, s.authInfo = entries.slots, entries.raw, info
	s.maskOnly = entries.maskOnly
	s.slotKeyStamp = entries.keyStamp
	return nil
}

type authEntries struct {
	slots    map[string][]Credential
	maskOnly map[string][]Credential
	raw      map[string]jsontext.Value
	dir      string
	key      []byte
	keyStamp slotKeyStamp
	writable bool
	missing  bool
}

func decodeProviderSlots(provider string, value jsontext.Value) ([]Credential, bool, error) {
	decoded, err := decodeCredentialSlots(value, decodeCredential)
	opaque := err != nil && !managedProvider(provider)
	if opaque {
		decoded, err = decodeCredentialSlots(value, decodeOpaqueCredential)
	}
	if err != nil {
		return nil, false, fmt.Errorf("provider %q: %w", provider, err)
	}
	return decoded, opaque, nil
}

func (e *authEntries) add(provider string, value jsontext.Value) error {
	e.raw[provider] = value
	decoded, opaque, err := decodeProviderSlots(provider, value)
	if err != nil {
		return err
	}
	target := e.slots
	if opaque {
		target = e.maskOnly
	}
	if len(decoded) == 0 {
		return nil
	}
	if err = e.assign(provider, value, decoded); err != nil {
		return fmt.Errorf("provider %q: %w", provider, err)
	}
	if duplicateSlotID(decoded) {
		return fmt.Errorf("provider %q: duplicate credential id", provider)
	}
	target[provider] = decoded
	return nil
}

func (e *authEntries) assign(provider string, value jsontext.Value, decoded []Credential) error {
	if !managedProvider(provider) {
		if !slices.ContainsFunc(decoded, func(c Credential) bool { return c.ID == "" }) {
			return nil
		}
		if e.key == nil {
			var err error
			e.key, e.keyStamp, err = loadSlotKey(e.dir)
			if err != nil {
				return err
			}
		}
		return assignUnknownIDs(provider, value, decoded, e.key)
	}
	if !assignMissingSlotIDs(decoded) {
		return nil
	}
	if !e.writable {
		return errMissingSlotIDs
	}
	migrated, err := migrateSlotIDs(value, decoded)
	if err != nil {
		return err
	}
	e.raw[provider] = migrated
	e.missing = true
	return nil
}

type unsavedGrant struct{ stored, held Credential }

func (s *Store) overlayUnsaved(slots map[string][]Credential, rawEntries map[string]jsontext.Value) {
	for key, grant := range s.unsaved {
		index := slices.Index(slots[key.provider], grant.stored)
		if index < 0 {
			delete(s.unsaved, key)
			continue
		}
		slots[key.provider][index] = grant.held
		delete(rawEntries, key.provider)
	}
}

func decodeOpaqueCredential(item jsontext.Value) (Credential, error) {
	var slot Credential
	if item.Kind() != jsontext.KindBeginObject {
		return slot, nil
	}
	err := readObject(item, func(name string, value jsontext.Value) error {
		switch name {
		case "id":
			return assignCredentialField(&slot, name, value)
		case "key", "access", "refresh":
			if value.Kind() == jsontext.KindString {
				return assignCredentialField(&slot, name, value)
			}
		}
		return nil
	})
	return slot, err
}

func migrateSlotIDs(raw jsontext.Value, slots []Credential) (jsontext.Value, error) {
	var buf bytes.Buffer
	encoder := jsontext.NewEncoder(&buf)
	if len(slots) > 1 {
		if err := encoder.WriteToken(jsontext.BeginArray); err != nil {
			return nil, fmt.Errorf("start migrated slots: %w", err)
		}
	}
	err := visitSlots(raw, func(index int, item jsontext.Value) error {
		return writeMigratedSlot(encoder, item, slots[index].ID)
	})
	if err != nil {
		return nil, err
	}
	if len(slots) > 1 {
		if err := encoder.WriteToken(jsontext.EndArray); err != nil {
			return nil, fmt.Errorf("finish migrated slots: %w", err)
		}
	}
	return buf.Bytes(), nil
}

func writeMigratedSlot(encoder *jsontext.Encoder, item jsontext.Value, id string) error {
	if err := encoder.WriteToken(jsontext.BeginObject); err != nil {
		return fmt.Errorf("start migrated slot: %w", err)
	}
	hasID := false
	err := readObject(item, func(name string, value jsontext.Value) error {
		hasID = hasID || name == "id"
		if err := encoder.WriteToken(jsontext.String(name)); err != nil {
			return fmt.Errorf("write slot field: %w", err)
		}
		if err := encoder.WriteValue(value); err != nil {
			return fmt.Errorf("write slot value: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !hasID {
		if err := writeCredentialString(encoder, "id", id); err != nil {
			return err
		}
	}
	if err := encoder.WriteToken(jsontext.EndObject); err != nil {
		return fmt.Errorf("finish migrated slot: %w", err)
	}
	return nil
}

func managedProvider(provider string) bool {
	_, managed := providerEnvRegistry[provider]
	return managed || slices.Contains(RunnerServices(), provider)
}

func duplicateSlotID(list []Credential) bool {
	if len(list) < 2 {
		return false
	}
	seen := make(map[string]bool, len(list))
	for _, slot := range list {
		if slot.ID == "" {
			continue
		}
		if seen[slot.ID] {
			return true
		}
		seen[slot.ID] = true
	}
	return false
}

func assignMissingSlotIDs(list []Credential) bool {
	assigned := false
	for index := range list {
		if list[index].ID == "" {
			list[index].ID = newSlotID()
			assigned = true
		}
	}
	return assigned
}

func (s *Store) AdoptExternalChanges(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reloadAuthContext(ctx)
}

func (s *Store) reloadAuthIfChanged() error {
	return s.reloadAuthContext(context.Background())
}

func (s *Store) reloadAuthContext(ctx context.Context) error {
	if err := context.Cause(ctx); err != nil {
		return err
	}
	info, err := s.authFileInfo()
	if err != nil || sameAuthFile(s.authInfo, info) && s.slotKeyStamp.current(s.dir) {
		return err
	}
	if err = s.readAuth(ctx, nil); !errors.Is(err, errMissingSlotIDs) {
		return err
	}
	unlock, err := s.lockHome(ctx)
	if err != nil {
		return err
	}
	return errors.Join(s.loadAuth(ctx), unlock())
}

func (s *Store) authFileInfo() (os.FileInfo, error) {
	info, err := os.Lstat(s.authPath())
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("inspect auth.json: %w", err)
	}
	return info, nil
}

func (s *Store) lockHome(ctx context.Context) (func() error, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("wait for auth.lock: %w", err)
		}
		unlock, err := tryLockHome(s.dir)
		if err != nil || unlock != nil {
			return unlock, err
		}
		s.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Millisecond):
		}
		s.mu.Lock()
	}
}

func sameAuthFile(previous, current os.FileInfo) bool {
	if previous == nil || current == nil {
		return previous == nil && current == nil
	}
	return os.SameFile(previous, current) && previous.Mode() == current.Mode() &&
		previous.ModTime().Equal(current.ModTime()) && previous.Size() == current.Size()
}

func openAuthLock(dir string) (*os.File, error) {
	if dirErr := ProtectHomeDir(dir); dirErr != nil {
		return nil, fmt.Errorf("create credential directory: %w", dirErr)
	}
	file, err := os.OpenFile(filepath.Join(dir, "auth.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open auth.lock: %w", err)
	}
	return file, nil
}

func (s *Store) updateAuth(apply func()) error {
	return s.updateAuthErr(func() error {
		apply()
		return nil
	})
}

func (s *Store) updateAuthErr(apply func() error) error {
	unlock, err := s.lockHome(context.Background())
	if err != nil {
		return err
	}
	err = s.rewriteAuthErr(apply)
	if err != nil {
		if loadErr := s.loadAuth(context.Background()); loadErr != nil {
			s.authInfo = nil
		}
	}
	return errors.Join(err, unlock())
}

func (s *Store) rewriteAuthErr(apply func() error) error {
	if err := s.loadAuth(context.Background()); err != nil {
		return err
	}
	if err := apply(); err != nil {
		return err
	}
	for provider := range s.maskOnly {
		if s.raw[provider] == nil {
			delete(s.maskOnly, provider)
		}
	}
	if err := WriteSecure(s.authPath(), s.encodeAuth); err != nil {
		return err
	}
	info, err := os.Lstat(s.authPath())
	if err != nil {
		return fmt.Errorf("inspect auth.json: %w", err)
	}
	s.authInfo = info
	s.unsaved = nil
	return nil
}

func (s *Store) loadSecrets() error {
	_, raw, err := readSecureInfo(filepath.Join(s.dir, "secrets.json"))
	if err != nil || raw == nil {
		return err
	}
	err = readObject(raw, func(placeholder string, value jsontext.Value) error {
		secret, decodeErr := jsonString(value)
		if decodeErr != nil {
			return fmt.Errorf("placeholder %q: %w", placeholder, decodeErr)
		}
		s.secrets[placeholder] = secret
		return nil
	})
	if err != nil {
		return fmt.Errorf("secrets.json: %w", err)
	}
	return nil
}

func readObject(raw []byte, visit func(string, jsontext.Value) error) error {
	decoder := jsontext.NewDecoder(bytes.NewReader(raw))
	start, err := decoder.ReadToken()
	if err != nil {
		return fmt.Errorf("read object start: %w", err)
	}
	if start.Kind() != jsontext.KindBeginObject {
		return errors.New("expected a JSON object")
	}
	for decoder.PeekKind() != jsontext.KindEndObject {
		name, err := decoder.ReadToken()
		if err != nil {
			return fmt.Errorf("read object name: %w", err)
		}
		provider := name.String()
		value, err := decoder.ReadValue()
		if err != nil {
			return fmt.Errorf("read object value: %w", err)
		}
		value = bytes.Clone(value)
		if err := visit(provider, value); err != nil {
			return err
		}
	}
	if _, err := decoder.ReadToken(); err != nil {
		return fmt.Errorf("read object end: %w", err)
	}
	if _, err := decoder.ReadToken(); !errors.Is(err, io.EOF) {
		return errors.New("unexpected data after JSON object")
	}
	return nil
}

func decodeCredentialSlots(raw jsontext.Value, decode func(jsontext.Value) (Credential, error)) ([]Credential, error) {
	var slots []Credential
	err := visitSlots(raw, func(_ int, item jsontext.Value) error {
		credential, err := decode(item)
		if err != nil {
			return err
		}
		slots = append(slots, credential)
		return nil
	})
	return slots, err
}

func visitSlots(raw jsontext.Value, visit func(int, jsontext.Value) error) error {
	if raw.Kind() != '[' {
		return visit(0, raw)
	}
	decoder := jsontext.NewDecoder(bytes.NewReader(raw))
	if _, err := decoder.ReadToken(); err != nil {
		return fmt.Errorf("read slots array start: %w", err)
	}
	for index := 0; decoder.PeekKind() != ']'; index++ {
		item, err := decoder.ReadValue()
		if err != nil {
			return fmt.Errorf("read slot %d: %w", index, err)
		}
		if err := visit(index, item); err != nil {
			return fmt.Errorf("slot %d: %w", index, err)
		}
	}
	if _, err := decoder.ReadToken(); err != nil {
		return fmt.Errorf("read slots array end: %w", err)
	}
	if _, err := decoder.ReadToken(); !errors.Is(err, io.EOF) {
		return errors.New("unexpected data after credential array")
	}
	return nil
}

func decodeCredential(raw jsontext.Value) (Credential, error) {
	var c Credential
	err := readObject(raw, func(name string, value jsontext.Value) error {
		return assignCredentialField(&c, name, value)
	})
	return c, err
}

func assignCredentialField(c *Credential, name string, value jsontext.Value) error {
	if name == "rotation" {
		c.Rotation = rotationCount(value)
		return nil
	}
	target := credentialFieldPointer(c, name)
	if target == nil {
		return nil
	}
	text, err := jsonString(value)
	if name == "id" && (err != nil || !isSlotID(text)) {
		return errInvalidSlotID
	}
	if err != nil {
		return fmt.Errorf("field %q: %w", name, err)
	}
	*target = text
	return nil
}

func rotationCount(value jsontext.Value) int {
	rotation, err := strconv.Atoi(string(value))
	if err != nil || rotation < 0 {
		return 0
	}
	return rotation
}

func credentialFieldPointer(c *Credential, name string) *string {
	if target := coreFieldPointer(c, name); target != nil {
		return target
	}
	return metadataFieldPointer(c, name)
}

func coreFieldPointer(c *Credential, name string) *string {
	switch name {
	case "id":
		return &c.ID
	case "type":
		return &c.Type
	case "key":
		return &c.Key
	case "access":
		return &c.Access
	case "refresh":
		return &c.Refresh
	case "expires":
		return &c.Expires
	case "account":
		return &c.Account
	default:
		return nil
	}
}

func metadataFieldPointer(c *Credential, name string) *string {
	switch name {
	case "email":
		return &c.Email
	case "account_id", "accountId":
		return &c.AccountID
	case "org_id", "orgId":
		return &c.OrgID
	case "org_name", "orgName":
		return &c.OrgName
	case "source":
		return &c.Source
	default:
		return nil
	}
}

func jsonString(raw jsontext.Value) (string, error) {
	decoder := jsontext.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.ReadToken()
	if err != nil {
		return "", fmt.Errorf("read string: %w", err)
	}
	if token.Kind() != jsontext.KindString {
		return "", errors.New("expected a JSON string")
	}
	text := token.String()
	if _, err := decoder.ReadToken(); !errors.Is(err, io.EOF) {
		return "", errors.New("unexpected data after JSON string")
	}
	return text, nil
}

func readSecureInfo(path string) (os.FileInfo, []byte, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("inspect %s: %w", filepath.Base(path), err)
	}
	insecure := info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular()
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		insecure = true
	}
	if insecure {
		return nil, nil, fmt.Errorf("%s must be a regular file with mode 0600", filepath.Base(path))
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", filepath.Base(path), err)
	}
	return info, raw, nil
}

func (s *Store) Token(ctx context.Context, provider string) (Credential, error) {
	if err := ctx.Err(); err != nil {
		return Credential{}, fmt.Errorf("read %s credential: %w", provider, err)
	}
	if cred, ok := s.EnvCredential(provider, ""); ok {
		return cred, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reloadAuthContext(ctx); err != nil {
		return Credential{}, fmt.Errorf("read %s credential: %w", provider, err)
	}
	list := s.slots[provider]
	if len(list) == 0 {
		return Credential{}, fmt.Errorf("%w for %s", ErrNoCredential, provider)
	}
	return list[0], nil
}

func (s *Store) TokenWithEnv(ctx context.Context, provider, apiEnv string) (Credential, error) {
	if err := ctx.Err(); err != nil {
		return Credential{}, fmt.Errorf("read %s credential: %w", provider, err)
	}
	if cred, ok := s.EnvCredential(provider, apiEnv); ok {
		return cred, nil
	}
	return s.Token(ctx, provider)
}

func (s *Store) EnvCredential(provider, apiEnv string) (Credential, bool) {
	creds := s.EnvCredentials(provider, apiEnv)
	if len(creds) == 0 {
		return Credential{}, false
	}
	return creds[0], true
}

func (s *Store) EnvCredentials(provider, apiEnv string) []Credential {
	return resolveEnvCredentials(s.env, provider, apiEnv)
}

func resolveEnvCredentials(lookup func(string) string, provider, apiEnv string) []Credential {
	if lookup == nil {
		return nil
	}
	id := strings.ToLower(strings.TrimSpace(provider))
	if id == WorkersAI {
		return workersEnvCredentials(lookup)
	}
	seen := make(map[string]struct{}, 4)
	var out []Credential
	if name := strings.TrimSpace(apiEnv); name != "" {
		out = appendEnvAPIKey(out, seen, lookup, name)
	}
	if spec, ok := providerEnvRegistry[id]; ok {
		for _, name := range spec.oauthEnvs {
			out = appendEnvOAuth(out, seen, lookup, name)
		}
		for _, name := range spec.apiKeyEnvs {
			out = appendEnvAPIKey(out, seen, lookup, name)
		}
		return out
	}
	if id != "" {
		out = appendEnvAPIKey(out, seen, lookup, synthesizedEnvKey(id))
	}
	return out
}

func appendEnvOAuth(out []Credential, seen map[string]struct{}, lookup func(string) string, envName string) []Credential {
	value := strings.TrimSpace(lookup(envName))
	if value == "" {
		return out
	}
	return appendUniqueEnvCred(out, seen, Credential{Type: "oauth", Access: value, Source: "env"})
}

func appendEnvAPIKey(out []Credential, seen map[string]struct{}, lookup func(string) string, envName string) []Credential {
	value := strings.TrimSpace(lookup(envName))
	if value == "" {
		return out
	}
	return appendUniqueEnvCred(out, seen, Credential{Type: "api_key", Key: value, Source: "env"})
}

func appendUniqueEnvCred(out []Credential, seen map[string]struct{}, cred Credential) []Credential {
	key := cred.IdentityKey()
	if _, dup := seen[key]; dup {
		return out
	}
	seen[key] = struct{}{}
	return append(out, cred)
}

func (s *Store) StoredSlots(ctx context.Context, provider string) ([]Credential, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("read %s slots: %w", provider, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reloadAuthContext(ctx); err != nil {
		return nil, fmt.Errorf("read %s slots: %w", provider, err)
	}
	return slices.Clone(s.slots[provider]), nil
}

func (s *Store) SetAPIKey(provider, key string) error {
	return s.SetCredential(provider, Credential{Type: "api_key", Key: key})
}

func (s *Store) SetCredential(provider string, c Credential) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.updateAuth(func() {
		existing := s.slots[provider]
		if len(existing) == 1 {
			c.ID = existing[0].ID
		} else {
			c.ID = slotIDFor(existing, c)
		}
		s.slots[provider] = []Credential{c}
		delete(s.raw, provider)
	})
	if err != nil {
		return fmt.Errorf("store %s credential: %w", provider, err)
	}
	return nil
}

func (s *Store) AddSlot(provider string, c Credential) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.updateAuth(func() {
		existing := slices.Clone(s.slots[provider])
		c.ID = slotIDFor(existing, c)
		if index := findSlotIndex(existing, c.ID); index >= 0 {
			existing[index] = c
		} else {
			existing = append(existing, c)
		}
		s.slots[provider] = existing
		delete(s.raw, provider)
	})
	if err != nil {
		return fmt.Errorf("store %s credential slot: %w", provider, err)
	}
	return nil
}

func (s *Store) RemoveSlot(provider string, index int) error {
	_, err := s.RemoveSlotAt(provider, index)
	return err
}

func (s *Store) RemoveSlotAt(provider string, index int) (Credential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var removed Credential
	err := s.updateAuthErr(func() error {
		existing := s.slots[provider]
		if index < 0 || index >= len(existing) {
			return fmt.Errorf("%w: slot %d out of range for %s", ErrSlotNotFound, index, provider)
		}
		removed = s.deleteSlotAtLocked(provider, index)
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrSlotNotFound) {
			return Credential{}, err
		}
		return Credential{}, fmt.Errorf("remove %s credential slot: %w", provider, err)
	}
	return removed, nil
}

func (s *Store) RemoveSlotByIdentity(provider, slotID string) (Credential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var removed Credential
	err := s.updateAuthErr(func() error {
		idx := findSlotBySelector(provider, s.slots[provider], slotID)
		if idx < 0 {
			return fmt.Errorf("%w: slot %q for %s", ErrSlotNotFound, slotID, provider)
		}
		removed = s.deleteSlotAtLocked(provider, idx)
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrSlotNotFound) {
			return Credential{}, err
		}
		return Credential{}, fmt.Errorf("remove %s credential slot: %w", provider, err)
	}
	return removed, nil
}

func (s *Store) deleteSlotAtLocked(provider string, index int) Credential {
	existing := s.slots[provider]
	removed := existing[index]
	next := slices.Delete(slices.Clone(existing), index, index+1)
	if len(next) == 0 {
		delete(s.slots, provider)
	} else {
		s.slots[provider] = next
	}
	delete(s.raw, provider)
	return removed
}

func findSlotBySelector(provider string, list []Credential, slotID string) int {
	for index, item := range list {
		key := item.IdentityKey()
		if slotID == key || slotID == provider+":"+key {
			return index
		}
	}
	return -1
}

func (s *Store) SetCredentialIfUnchanged(provider string, previous, next Credential) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	written := false
	err := s.updateAuth(func() {
		var current Credential
		if len(s.slots[provider]) > 0 {
			current = s.slots[provider][0]
		}
		previous.ID = cmp.Or(previous.ID, current.ID)
		if current != previous {
			return
		}
		next.ID = current.ID
		if next.ID == "" {
			next.ID = newSlotID()
		}
		updated := slices.Clone(s.slots[provider])
		if len(updated) == 0 {
			updated = []Credential{next}
		} else {
			updated[0] = next
		}
		s.slots[provider] = updated
		delete(s.raw, provider)
		written = true
	})
	if err != nil {
		return false, fmt.Errorf("store %s credential: %w", provider, err)
	}
	return written, nil
}

func (s *Store) RefreshSlotUnderLock(ctx context.Context, provider, slotID string, refresh func(context.Context, Credential) (Credential, bool, error)) (Credential, error) {
	if err := ctx.Err(); err != nil {
		return Credential{}, fmt.Errorf("refresh %s slot: %w", provider, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.lockHome(ctx)
	if err != nil {
		return Credential{}, err
	}
	result, refreshErr := s.refreshSlotLocked(ctx, provider, slotID, refresh)
	return result, errors.Join(refreshErr, unlock())
}

func (s *Store) refreshSlotLocked(ctx context.Context, provider, slotID string, refresh func(context.Context, Credential) (Credential, bool, error)) (Credential, error) {
	if err := s.loadAuth(ctx); err != nil {
		return Credential{}, err
	}
	list := s.slots[provider]
	slotIndex := findSlotIndex(list, slotID)
	if slotIndex < 0 {
		return Credential{}, fmt.Errorf("%w for %s slot %q", ErrNoCredential, provider, slotID)
	}
	next, changed, refreshErr := refresh(ctx, list[slotIndex])
	if !changed {
		return next, refreshErr
	}
	next.ID = list[slotIndex].ID
	next.Rotation = list[slotIndex].Rotation
	if refreshErr == nil {
		next.Rotation++
	}
	updated := slices.Clone(list)
	updated[slotIndex] = next
	s.slots[provider] = updated
	delete(s.raw, provider)
	if err := s.saveRefreshed(slotRef{provider: provider, slotID: slotID}, list[slotIndex], next); err != nil {
		return Credential{}, errors.Join(refreshErr, err)
	}
	return next, refreshErr
}

func (s *Store) saveRefreshed(key slotRef, previous, next Credential) error {
	if err := WriteSecure(s.authPath(), s.encodeAuth); err != nil {
		if pending, ok := s.unsaved[key]; ok {
			previous = pending.stored
		}
		if s.unsaved == nil {
			s.unsaved = make(map[slotRef]unsavedGrant)
		}
		s.unsaved[key] = unsavedGrant{stored: previous, held: next}
		return fmt.Errorf("save refreshed %s credential, which stays in memory: %w", key.provider, err)
	}
	s.unsaved = nil
	if info, statErr := os.Lstat(s.authPath()); statErr == nil {
		s.authInfo = info
	}
	return nil
}

func findSlotIndex(list []Credential, slotID string) int {
	for index, item := range list {
		if item.ID == slotID {
			return index
		}
	}
	return -1
}

func (s *Store) Logout(provider string) error {
	_, err := s.LogoutCredentials(provider)
	return err
}

func (s *Store) LogoutCredentials(provider string) ([]Credential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var removed []Credential
	err := s.updateAuth(func() {
		removed = slices.Clone(s.slots[provider])
		delete(s.slots, provider)
		delete(s.raw, provider)
	})
	if err != nil {
		return nil, fmt.Errorf("remove %s credential: %w", provider, err)
	}
	return removed, nil
}

type ProviderEntry struct {
	ID         string
	Credential Credential
	Slots      []Credential
}

func (s *Store) Entries(ctx context.Context) ([]ProviderEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reloadAuthContext(ctx); err != nil {
		return nil, fmt.Errorf("read credentials: %w", err)
	}
	entries := make([]ProviderEntry, 0, len(s.slots))
	for _, id := range sortedSlotIDs(s.slots) {
		list := slices.Clone(s.slots[id])
		if len(list) == 0 {
			continue
		}
		entries = append(entries, ProviderEntry{ID: id, Credential: list[0], Slots: list})
	}
	return entries, nil
}

func sortedSlotIDs(credentials map[string][]Credential) []string {
	return slices.Sorted(maps.Keys(credentials))
}

func (s *Store) encodeAuth(encoder *jsontext.Encoder) error {
	if err := encoder.WriteToken(jsontext.BeginObject); err != nil {
		return fmt.Errorf("write auth object: %w", err)
	}
	keys := make(map[string]struct{}, len(s.slots)+len(s.raw))
	for id := range s.slots {
		keys[id] = struct{}{}
	}
	for id := range s.raw {
		keys[id] = struct{}{}
	}
	for _, provider := range slices.Sorted(maps.Keys(keys)) {
		if err := encoder.WriteToken(jsontext.String(provider)); err != nil {
			return fmt.Errorf("write provider name: %w", err)
		}
		if err := writeAuthValue(encoder, s.raw[provider], s.slots[provider]); err != nil {
			return fmt.Errorf("write provider %s: %w", provider, err)
		}
	}
	if err := encoder.WriteToken(jsontext.EndObject); err != nil {
		return fmt.Errorf("finish auth object: %w", err)
	}
	return nil
}

func writeAuthValue(encoder *jsontext.Encoder, raw jsontext.Value, list []Credential) error {
	if raw != nil {
		if err := encoder.WriteValue(raw); err != nil {
			return fmt.Errorf("write raw credential: %w", err)
		}
		return nil
	}
	if len(list) == 1 {
		return writeCredential(encoder, list[0])
	}
	return writeCredentialSlots(encoder, list)
}

func writeCredentialSlots(encoder *jsontext.Encoder, list []Credential) error {
	if err := encoder.WriteToken(jsontext.BeginArray); err != nil {
		return fmt.Errorf("write credential slots: %w", err)
	}
	for _, c := range list {
		if err := writeCredential(encoder, c); err != nil {
			return err
		}
	}
	if err := encoder.WriteToken(jsontext.EndArray); err != nil {
		return fmt.Errorf("finish credential slots: %w", err)
	}
	return nil
}

func writeCredentialString(encoder *jsontext.Encoder, name, value string) error {
	if err := encoder.WriteToken(jsontext.String(name)); err != nil {
		return fmt.Errorf("write credential field: %w", err)
	}
	if err := encoder.WriteToken(jsontext.String(value)); err != nil {
		return fmt.Errorf("write credential value: %w", err)
	}
	return nil
}

func writeCredential(encoder *jsontext.Encoder, c Credential) error {
	if err := encoder.WriteToken(jsontext.BeginObject); err != nil {
		return fmt.Errorf("write credential: %w", err)
	}
	fields := []struct{ name, val string }{
		{"id", c.ID},
		{"type", c.Type},
		{"key", c.Key},
		{"access", c.Access},
		{"refresh", c.Refresh},
		{"expires", c.Expires},
		{"account", c.Account},
		{"email", c.Email},
		{"account_id", c.AccountID},
		{"org_id", c.OrgID},
		{"org_name", c.OrgName},
		{"source", c.Source},
	}
	for _, f := range fields {
		if f.val == "" {
			continue
		}
		if err := writeCredentialString(encoder, f.name, f.val); err != nil {
			return err
		}
	}
	if err := writeRotation(encoder, c.Rotation); err != nil {
		return err
	}
	if err := encoder.WriteToken(jsontext.EndObject); err != nil {
		return fmt.Errorf("finish credential: %w", err)
	}
	return nil
}

func writeRotation(encoder *jsontext.Encoder, rotation int) error {
	if rotation == 0 {
		return nil
	}
	if err := errors.Join(
		encoder.WriteToken(jsontext.String("rotation")),
		encoder.WriteToken(jsontext.Int(int64(rotation))),
	); err != nil {
		return fmt.Errorf("write credential rotation: %w", err)
	}
	return nil
}

func publishCredentials(temporary, path string) error {
	return fsutil.ReplaceFile(temporary, path, 0o600)
}

func WriteSecure(path string, encode func(*jsontext.Encoder) error) error {
	return writeSecure(path, func(file *os.File) error {
		return encode(jsontext.NewEncoder(file))
	}, publishCredentials)
}

func writeSecure(path string, write func(*os.File) error, publish func(string, string) error) (err error) {
	dir := filepath.Dir(path)
	if dirErr := ProtectHomeDir(dir); dirErr != nil {
		return fmt.Errorf("create credential directory: %w", dirErr)
	}
	file, err := os.CreateTemp(dir, ".credentials-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary credential file: %w", err)
	}
	temporary := file.Name()
	defer func() {
		if err != nil {
			_ = os.Remove(temporary)
		}
	}()
	if err = file.Chmod(0o600); err != nil {
		return errors.Join(fmt.Errorf("secure temporary credential file: %w", err), file.Close())
	}
	if err = write(file); err != nil {
		return errors.Join(err, file.Close())
	}
	if err = file.Sync(); err != nil {
		return errors.Join(fmt.Errorf("sync credential file: %w", err), file.Close())
	}
	if err = file.Close(); err != nil {
		return fmt.Errorf("close credential file: %w", err)
	}
	if err = publish(temporary, path); err != nil {
		return fmt.Errorf("publish %s: %w", filepath.Base(path), err)
	}
	return syncDir(dir)
}

func syncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	directory, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("open %s: %w", dir, err)
	}
	syncErr := directory.Sync()
	closeErr := directory.Close()
	if syncErr != nil {
		return fmt.Errorf("fsync %s: %w", dir, syncErr)
	}
	return closeErr
}

func (s *Store) Dir() string { return s.dir }
