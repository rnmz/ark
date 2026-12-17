package storage

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	openFlags = os.O_WRONLY | os.O_CREATE | os.O_EXCL
	attempts  = 5
	tmpPrefix = ".tmp-"

	// MaxFilesPerFolder is the maximum number of files in a single folder (2^16).
	MaxFilesPerFolder = 1 << 16
)

// Store keeps file bytes on disk in folders 0, 1, 2, ...
// Each folder contains files named <uid><ext>. When a folder is full,
// the next folder is created.
type Store struct {
	root     *os.Root
	maxFiles int

	mu      sync.Mutex
	folders []folder
}

type folder struct {
	index int
	name  string
	count int
}

// Stored is the result of saving a file into Store.
type Stored struct {
	ID     UID
	Folder string
	Size   int64
}

// Option configures Store.
type Option func(*Store)

// WithMaxFilesPerFolder sets the maximum number of files per folder.
// MaxFilesPerFolder (2^16) is used by default.
func WithMaxFilesPerFolder(n int) Option {
	return func(s *Store) {
		if n > 0 {
			s.maxFiles = n
		}
	}
}

func Open(dir string, opts ...Option) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("creating store dir: %w", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("opening store root: %w", err)
	}

	s := &Store{root: root, maxFiles: MaxFilesPerFolder}
	for _, opt := range opts {
		opt(s)
	}
	if err := s.loadFolders(); err != nil {
		_ = root.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.root.Close() }

// loadFolders reads existing folders and file counts from disk.
func (s *Store) loadFolders() error {
	entries, err := fs.ReadDir(s.root.FS(), ".")
	if err != nil {
		return fmt.Errorf("reading store root: %w", err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		idx, err := strconv.Atoi(e.Name())
		if err != nil || idx < 0 || strconv.Itoa(idx) != e.Name() {
			continue
		}
		files, err := fs.ReadDir(s.root.FS(), e.Name())
		if err != nil {
			return fmt.Errorf("reading folder %q: %w", e.Name(), err)
		}
		s.folders = append(s.folders, folder{index: idx, name: e.Name(), count: len(files)})
	}
	sort.Slice(s.folders, func(i, j int) bool { return s.folders[i].index < s.folders[j].index })
	return nil
}

// reserveFolder reserves a slot in the first available folder or creates a new one.
func (s *Store) reserveFolder() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i := range s.folders {
		if s.folders[i].count < s.maxFiles {
			s.folders[i].count++
			return s.folders[i].name, nil
		}
	}

	next := 0
	if n := len(s.folders); n > 0 {
		next = s.folders[n-1].index + 1
	}
	name := strconv.Itoa(next)
	if err := s.root.Mkdir(name, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", fmt.Errorf("creating storage folder %q: %w", name, err)
	}
	s.folders = append(s.folders, folder{index: next, name: name, count: 1})
	return name, nil
}

func (s *Store) releaseFolder(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.folders {
		if s.folders[i].name == name {
			if s.folders[i].count > 0 {
				s.folders[i].count--
			}
			return
		}
	}
}

// Save writes the stream into a new folder/file and returns its location and size.
func (s *Store) Save(ext string, r io.Reader) (Stored, error) {
	if !validExt(ext) {
		return Stored{}, fmt.Errorf("%w: %q", ErrBadExt, ext)
	}

	tmpName, size, err := s.writeTemp(r)
	if err != nil {
		return Stored{}, err
	}
	defer func() { _ = s.root.Remove(tmpName) }()

	folderName, err := s.reserveFolder()
	if err != nil {
		return Stored{}, err
	}

	for range attempts {
		id := NewUID()
		rel := filepath.Join(folderName, string(id)+ext)
		err = s.root.Link(tmpName, rel)
		switch {
		case err == nil:
			return Stored{ID: id, Folder: folderName, Size: size}, nil
		case errors.Is(err, fs.ErrExist):
			continue
		default:
			s.releaseFolder(folderName)
			return Stored{}, fmt.Errorf("publishing %s: %w", rel, err)
		}
	}
	s.releaseFolder(folderName)
	return Stored{}, ErrCollision
}

func (s *Store) Open(folderName string, id UID, ext string) (*os.File, error) {
	rel, err := s.path(folderName, id, ext)
	if err != nil {
		return nil, err
	}
	f, err := s.root.Open(rel)
	if err != nil {
		return nil, fmt.Errorf("opening file %s: %w", rel, err)
	}
	return f, nil
}

func (s *Store) Delete(folderName string, id UID, ext string) error {
	rel, err := s.path(folderName, id, ext)
	if err != nil {
		return err
	}
	if err := s.root.Remove(rel); err != nil {
		return fmt.Errorf("deleting file %s: %w", rel, err)
	}
	s.releaseFolder(folderName)
	return nil
}

func (s *Store) writeTemp(r io.Reader) (string, int64, error) {
	tmp, tmpName, err := s.createTemp()
	if err != nil {
		return "", 0, err
	}
	remove := true
	defer func() {
		if tmp != nil {
			_ = tmp.Close()
		}
		if remove {
			_ = s.root.Remove(tmpName)
		}
	}()

	size, err := io.Copy(tmp, r)
	if err != nil {
		return "", 0, fmt.Errorf("writing temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return "", 0, fmt.Errorf("syncing temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		tmp = nil
		return "", 0, fmt.Errorf("closing temp file: %w", err)
	}
	tmp = nil
	remove = false
	return tmpName, size, nil
}

func (s *Store) createTemp() (*os.File, string, error) {
	for range attempts {
		name := tmpPrefix + string(NewUID())
		f, err := s.root.OpenFile(name, openFlags, 0o644)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return nil, "", fmt.Errorf("creating temp file: %w", err)
		}
		return f, name, nil
	}
	return nil, "", ErrCollision
}

func (s *Store) path(folderName string, id UID, ext string) (string, error) {
	if !id.Valid() {
		return "", ErrInvalidID
	}
	if !validFolder(folderName) {
		return "", fmt.Errorf("%w: %q", ErrBadFolder, folderName)
	}
	if !validExt(ext) {
		return "", fmt.Errorf("%w: %q", ErrBadExt, ext)
	}
	return filepath.Join(folderName, string(id)+ext), nil
}

func validFolder(name string) bool {
	if name == "" {
		return false
	}
	for i := range len(name) {
		if name[i] < '0' || name[i] > '9' {
			return false
		}
	}
	return true
}

func validExt(ext string) bool {
	if ext == "" {
		return true
	}
	if len(ext) < 2 || len(ext) > 9 || ext[0] != '.' {
		return false
	}
	for i := 1; i < len(ext); i++ {
		c := ext[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func (s *Store) CleanTmp(olderThan time.Duration) error {
	ents, err := fs.ReadDir(s.root.FS(), ".")
	if err != nil {
		return fmt.Errorf("reading store root: %w", err)
	}
	var errs []error
	for _, e := range ents {
		if !e.Type().IsRegular() || !strings.HasPrefix(e.Name(), tmpPrefix) {
			continue
		}
		info, err := e.Info()
		if err != nil || time.Since(info.ModTime()) <= olderThan {
			continue
		}
		if err := s.root.Remove(e.Name()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, fmt.Errorf("removing orphan temp %s: %w", e.Name(), err))
		}
	}
	return errors.Join(errs...)
}
