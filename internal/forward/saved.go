package forward

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/SeptBlast/spar/internal/apierr"
)

const (
	savedFile    = "forwards.json"
	savedVersion = 1
	// maxSaved caps the saved forwards.
	maxSaved = 256
)

// Entry is a saved forward as stored. Like the cluster guard tags it is bound
// to a kubeconfig file and context name, not to a cluster ID, which depends on
// the order of the sources.
type Entry struct {
	ID        string `json:"id"`
	File      string `json:"file"`
	Context   string `json:"context"`
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Port      string `json:"port"`
	LocalPort int    `json:"localPort"`
}

// Saved is a saved forward as the UI sees it. Cluster is the current ID of
// its context, empty while that context is not loaded.
type Saved struct {
	Entry
	Cluster string `json:"cluster"`
}

type savedDoc struct {
	Version  int     `json:"version"`
	Forwards []Entry `json:"forwards"`
}

// Store reads and writes ~/.spar/forwards.json. Every call reads the file, so
// nothing is cached.
type Store struct {
	dir string
	mu  sync.Mutex
}

// NewStore keeps saved forwards in dir.
func NewStore(dir string) *Store { return &Store{dir: dir} }

// List returns the saved forwards in the order they were saved.
func (s *Store) List() ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.load()
}

// Get returns the saved forward id.
func (s *Store) Get(id string) (Entry, error) {
	all, err := s.List()
	if err != nil {
		return Entry{}, err
	}
	if i := slices.IndexFunc(all, func(e Entry) bool { return e.ID == id }); i >= 0 {
		return all[i], nil
	}
	return Entry{}, apierr.New(apierr.NotFound, "saved forward %s not found", id)
}

// Add saves e under a new ID. An identical saved forward is returned instead.
func (s *Store) Add(e Entry) (Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.load()
	if err != nil {
		return Entry{}, err
	}
	for _, have := range all {
		e.ID = have.ID
		if have == e {
			return have, nil
		}
	}
	if len(all) >= maxSaved {
		return Entry{}, apierr.New(apierr.Invalid, "%s", TooManySaved)
	}
	if e.ID, err = newID(); err != nil {
		return Entry{}, err
	}
	return e, s.save(append(all, e))
}

// Delete removes the saved forward id.
func (s *Store) Delete(id string) (Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.load()
	if err != nil {
		return Entry{}, err
	}
	i := slices.IndexFunc(all, func(e Entry) bool { return e.ID == id })
	if i < 0 {
		return Entry{}, apierr.New(apierr.NotFound, "saved forward %s not found", id)
	}
	e := all[i]
	return e, s.save(slices.Delete(all, i, i+1))
}

// Rename moves the saved forwards of a renamed context to its new name,
// replacing any left over from an earlier context of that name. sameFile
// reports whether an entry's file is the edited one.
func (s *Store) Rename(sameFile func(string) bool, oldName, newName string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.load()
	if err != nil {
		return err
	}
	moving := map[string]bool{}
	for _, e := range all {
		if e.Context == oldName && sameFile(e.File) {
			moving[e.File] = true
		}
	}
	if len(moving) == 0 {
		return nil
	}
	all = slices.DeleteFunc(all, func(e Entry) bool { return e.Context == newName && moving[e.File] })
	for i := range all {
		if all[i].Context == oldName && moving[all[i].File] {
			all[i].Context = newName
		}
	}
	return s.save(all)
}

// load reads the file. One that cannot be read or comes from a newer Spar is
// an error, so it is never overwritten.
func (s *Store) load() ([]Entry, error) {
	b, err := os.ReadFile(filepath.Join(s.dir, savedFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, apierr.New(apierr.Internal, "read saved forwards: %v", err)
	}
	var d savedDoc
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, apierr.New(apierr.Invalid, "%s is not valid JSON; fix or remove it", savedFile)
	}
	if d.Version > savedVersion {
		return nil, apierr.New(apierr.Invalid, "%s was written by a newer version of Spar", savedFile)
	}
	return d.Forwards, nil
}

// save writes the file atomically, mode 0600, in a 0700 directory.
func (s *Store) save(all []Entry) error {
	b, err := json.MarshalIndent(savedDoc{Version: savedVersion, Forwards: all}, "", "  ")
	if err != nil {
		return apierr.New(apierr.Internal, "encode saved forwards: %v", err)
	}
	fail := func(err error) error { return apierr.New(apierr.Internal, "write saved forwards: %v", err) }
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fail(err)
	}
	if err := os.Chmod(s.dir, 0o700); err != nil { //nolint:gosec // a directory needs the execute bit; 0700 is owner-only
		return fail(err)
	}
	tmp, err := os.CreateTemp(s.dir, savedFile+".tmp-*") // created 0600
	if err != nil {
		return fail(err)
	}
	_, err = tmp.Write(b)
	if err == nil {
		err = tmp.Sync()
	}
	err = errors.Join(err, tmp.Close())
	if err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(s.dir, savedFile))
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return fail(err)
	}
	return nil
}
