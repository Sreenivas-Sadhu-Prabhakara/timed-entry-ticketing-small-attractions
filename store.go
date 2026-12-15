package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/sreenivas-sadhu-prabhakara/timed-entry-ticketing-small-attractions/internal/tickets"
)

// Store keeps the register in memory and on disk in one plain JSON file, and
// holds the attraction's signing key, which lives in a file of its own.
//
// THE LOCK IS THE CAPACITY GUARD. Write holds an exclusive lock across the
// whole of a write — the caller's function and the save that follows it — so a
// slot's free-places check and the ticket that takes a place are one
// indivisible step. A Go net/http server runs every request in its own
// goroutine, so without this two visitors clicking at the same instant for the
// same last place would both be served. With it, the second one is refused.
//
// This holds for ONE running instance. Two copies of this program pointed at
// the same data file would each hold their own mutex, see their own copy of
// the register, and overwrite each other's save. Run one.
type Store struct {
	mu       sync.RWMutex
	path     string
	keyPath  string
	register *tickets.Register
	key      *tickets.KeyPair
}

// keyFile is the on-disk form of the signing key: the 32-byte seed and the
// fingerprint, which is there only so a person can read the file and know
// which key it is without running anything.
type keyFile struct {
	Seed        string `json:"seed"`
	Fingerprint string `json:"fingerprint"`
	Note        string `json:"note"`
}

const keyFileNote = "This is the attraction's ticket-signing key. The seed is the private half: " +
	"anybody who has it can issue tickets this gate will accept. Keep it on this machine, back it up " +
	"somewhere only you can read, and never put it in a repository or send it to anybody. " +
	"If you replace it, every ticket already issued stops verifying."

// OpenStore loads the data file and the key file, generating a key on first
// run. It does not create the data file until something is saved.
func OpenStore(dataPath, keyPath string) (*Store, error) {
	absData, err := filepath.Abs(dataPath)
	if err != nil {
		return nil, fmt.Errorf("data file %s: %w", dataPath, err)
	}
	absKey, err := filepath.Abs(keyPath)
	if err != nil {
		return nil, fmt.Errorf("key file %s: %w", keyPath, err)
	}
	s := &Store{path: absData, keyPath: absKey, register: tickets.New()}

	raw, err := os.ReadFile(absData)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// nothing yet; an empty register is correct
	case err != nil:
		return nil, fmt.Errorf("could not read the data file %s: %w", absData, err)
	case len(raw) > 0:
		loaded := tickets.New()
		if err := json.Unmarshal(raw, loaded); err != nil {
			return nil, fmt.Errorf("the data file %s is not valid JSON: %w", absData, err)
		}
		loaded.Normalise()
		s.register = loaded
	}

	if err := s.loadOrCreateKey(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) loadOrCreateKey() error {
	raw, err := os.ReadFile(s.keyPath)
	if errors.Is(err, fs.ErrNotExist) {
		key, err := tickets.NewKeyPair()
		if err != nil {
			return err
		}
		s.key = key
		return s.saveKey()
	}
	if err != nil {
		return fmt.Errorf("could not read the key file %s: %w", s.keyPath, err)
	}
	var kf keyFile
	if err := json.Unmarshal(raw, &kf); err != nil {
		return fmt.Errorf("the key file %s is not valid JSON: %w", s.keyPath, err)
	}
	seed, err := base64.StdEncoding.DecodeString(kf.Seed)
	if err != nil {
		return fmt.Errorf("the seed in %s is not base64: %w", s.keyPath, err)
	}
	key, err := tickets.KeyPairFromSeed(seed)
	if err != nil {
		return fmt.Errorf("%s: %w", s.keyPath, err)
	}
	s.key = key
	return nil
}

func (s *Store) saveKey() error {
	kf := keyFile{
		Seed:        base64.StdEncoding.EncodeToString(s.key.Seed()),
		Fingerprint: s.key.Fingerprint(),
		Note:        keyFileNote,
	}
	raw, err := json.MarshalIndent(kf, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomically(s.keyPath, append(raw, '\n'))
}

// Path is where the data file lives, printed at startup and shown in the
// interface so the operator always knows which register they are looking at.
func (s *Store) Path() string { return s.path }

// KeyPath is where the signing key lives.
func (s *Store) KeyPath() string { return s.keyPath }

// Key is the attraction's signing key.
func (s *Store) Key() *tickets.KeyPair { return s.key }

// Read runs fn against the register under a read lock. fn must not keep the
// pointer or change anything behind it.
func (s *Store) Read(fn func(r *tickets.Register)) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	fn(s.register)
}

// Write runs fn against the register under an exclusive lock and saves the
// file if fn succeeds.
//
// Nothing is saved if fn returns an error, and every method on Register
// validates before it appends, so a rejected write leaves memory untouched
// too. Note that fn may append an entry AND return an error — issuing a ticket
// whose payment request could not be built does exactly that — so the save
// happens whenever the ledger grew, and the error is still returned to the
// caller.
func (s *Store) Write(fn func(r *tickets.Register) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	before := len(s.register.Entries)
	fnErr := fn(s.register)
	if fnErr != nil && len(s.register.Entries) == before {
		return fnErr
	}
	if err := s.save(); err != nil {
		return err
	}
	return fnErr
}

// save writes the data file atomically.
func (s *Store) save() error {
	raw, err := json.MarshalIndent(s.register, "", "  ")
	if err != nil {
		return fmt.Errorf("could not encode the register: %w", err)
	}
	return writeFileAtomically(s.path, append(raw, '\n'))
}

// writeFileAtomically writes to a temporary file in the same directory,
// flushes it, and renames it over the target, so a crash, a full disk or a
// closed laptop leaves the previous good file intact rather than half of a new
// one. Files are owner-only: the register holds an attraction's takings and
// the key file holds its signing key.
func writeFileAtomically(path string, raw []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("could not create %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("could not write beside %s: %w", path, err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // harmless once the rename has happened

	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("could not set permissions on %s: %w", tmpName, err)
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return fmt.Errorf("could not write %s: %w", tmpName, err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("could not flush %s: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("could not close %s: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("could not replace %s: %w", path, err)
	}
	return nil
}
