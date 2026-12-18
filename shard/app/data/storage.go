package storage

import (
	"crypto/sha256"
	"encoding/hex"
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

	// MaxFilesPerFolder is the maximum number of files in a leaf folder (2^16).
	MaxFilesPerFolder = 1 << 16
	// MaxFolders is the maximum number of folders per level (2^16): top-level
	// folders in the root and subfolders in each top-level folder.
	MaxFolders = 1 << 16
)

// Store keeps file bytes on disk in a two-level folder hierarchy:
//
//	<root>/<top>/<sub>/<uid><ext>
//
// The root holds at most MaxFolders top-level folders, each top-level folder
// holds at most MaxFolders subfolders, and each subfolder holds at most
// MaxFilesPerFolder files. Files are stored only in leaf subfolders.
type Store struct {
	root       *os.Root
	maxFiles   int
	maxFolders int

	mu   sync.Mutex
	tops []topFolder
}

type topFolder struct {
	index int
	name  string
	subs  []subFolder
}

type subFolder struct {
	index int
	name  string
	count int
}

// Stored is the result of saving a file into Store.
// Folder is the relative leaf folder path "top/sub".
type Stored struct {
	ID       UID
	Folder   string
	Size     int64
	Checksum string // lowercase hex SHA-256 of the stored bytes
}

// Option configures Store.
type Option func(*Store)

// WithMaxFilesPerFolder sets the maximum number of files per leaf folder.
// MaxFilesPerFolder (2^16) is used by default.
func WithMaxFilesPerFolder(n int) Option {
	return func(s *Store) {
		if n > 0 {
			s.maxFiles = n
		}
	}
}

// WithMaxFolders sets the maximum number of folders per level: top-level
// folders in the root and subfolders in each top-level folder.
// MaxFolders (2^16) is used by default.
func WithMaxFolders(n int) Option {
	return func(s *Store) {
		if n > 0 {
			s.maxFolders = n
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

	s := &Store{
		root:       root,
		maxFiles:   MaxFilesPerFolder,
		maxFolders: MaxFolders,
	}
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

// loadFolders reads the two-level folder tree and file counts from disk.
func (s *Store) loadFolders() error {
	entries, err := fs.ReadDir(s.root.FS(), ".")
	if err != nil {
		return fmt.Errorf("reading store root: %w", err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		idx, ok := parseFolderIndex(e.Name())
		if !ok || idx >= s.maxFolders {
			continue
		}
		subs, err := s.loadSubFolders(e.Name())
		if err != nil {
			return err
		}
		s.tops = append(s.tops, topFolder{index: idx, name: e.Name(), subs: subs})
	}
	sort.Slice(s.tops, func(i, j int) bool { return s.tops[i].index < s.tops[j].index })
	return nil
}

func (s *Store) loadSubFolders(topName string) ([]subFolder, error) {
	entries, err := fs.ReadDir(s.root.FS(), topName)
	if err != nil {
		return nil, fmt.Errorf("reading folder %q: %w", topName, err)
	}
	var subs []subFolder
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		idx, ok := parseFolderIndex(e.Name())
		if !ok || idx >= s.maxFolders {
			continue
		}
		rel := folderPath(topName, e.Name())
		files, err := fs.ReadDir(s.root.FS(), rel)
		if err != nil {
			return nil, fmt.Errorf("reading folder %q: %w", rel, err)
		}
		subs = append(subs, subFolder{index: idx, name: e.Name(), count: len(files)})
	}
	sort.Slice(subs, func(i, j int) bool { return subs[i].index < subs[j].index })
	return subs, nil
}

// reserveFolder reserves a file slot in the first available leaf folder,
// creating a subfolder or a top-level folder when the current level is full.
func (s *Store) reserveFolder() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for ti := range s.tops {
		top := &s.tops[ti]

		for si := range top.subs {
			if top.subs[si].count < s.maxFiles {
				top.subs[si].count++
				return folderPath(top.name, top.subs[si].name), nil
			}
		}

		subIdx, ok := nextFreeIndex(subIndexes(top.subs), s.maxFolders)
		if !ok {
			continue
		}
		subName := strconv.Itoa(subIdx)
		rel := filepath.Join(top.name, subName)
		if err := s.root.Mkdir(rel, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return "", fmt.Errorf("creating storage folder %q: %w", rel, err)
		}
		top.subs = append(top.subs, subFolder{index: subIdx, name: subName, count: 1})
		sort.Slice(top.subs, func(i, j int) bool { return top.subs[i].index < top.subs[j].index })
		return folderPath(top.name, subName), nil
	}

	topIdx, ok := nextFreeIndex(topIndexes(s.tops), s.maxFolders)
	if !ok {
		return "", ErrNoSpace
	}
	topName := strconv.Itoa(topIdx)
	subName := "0"
	rel := filepath.Join(topName, subName)
	if err := s.root.MkdirAll(rel, 0o755); err != nil {
		return "", fmt.Errorf("creating storage folder %q: %w", rel, err)
	}
	s.tops = append(s.tops, topFolder{
		index: topIdx,
		name:  topName,
		subs:  []subFolder{{index: 0, name: subName, count: 1}},
	})
	sort.Slice(s.tops, func(i, j int) bool { return s.tops[i].index < s.tops[j].index })
	return folderPath(topName, subName), nil
}

func (s *Store) releaseFolder(folderName string) {
	topName, subName, ok := strings.Cut(folderName, "/")
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for ti := range s.tops {
		if s.tops[ti].name != topName {
			continue
		}
		for si := range s.tops[ti].subs {
			if s.tops[ti].subs[si].name == subName {
				if s.tops[ti].subs[si].count > 0 {
					s.tops[ti].subs[si].count--
				}
				return
			}
		}
		return
	}
}

// Save writes the stream into a new folder/file and returns its location and size.
func (s *Store) Save(ext string, r io.Reader) (Stored, error) {
	return s.save(ext, r, nil)
}

// save writes r into a temp file, publishes it under a fresh UID, and calls publish
// (when non-nil) while the temp file still exists. If publish returns ErrDuplicateID,
// the published blob is removed and another UID is tried without re-reading r.
func (s *Store) save(ext string, r io.Reader, publish func(Stored) error) (Stored, error) {
	if !validExt(ext) {
		return Stored{}, fmt.Errorf("%w: %q", ErrBadExt, ext)
	}

	tmpName, size, checksum, err := s.writeTemp(r)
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
		rel := filepath.Join(filepath.FromSlash(folderName), string(id)+ext)
		err = s.root.Link(tmpName, rel)
		switch {
		case err == nil:
			stored := Stored{ID: id, Folder: folderName, Size: size, Checksum: checksum}
			if publish == nil {
				return stored, nil
			}
			if pubErr := publish(stored); pubErr != nil {
				_ = s.root.Remove(rel)
				if errors.Is(pubErr, ErrDuplicateID) {
					continue
				}
				s.releaseFolder(folderName)
				return Stored{}, pubErr
			}
			return stored, nil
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

func (s *Store) writeTemp(r io.Reader) (string, int64, string, error) {
	tmp, tmpName, err := s.createTemp()
	if err != nil {
		return "", 0, "", err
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

	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(tmp, hash), r)
	if err != nil {
		return "", 0, "", fmt.Errorf("writing temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return "", 0, "", fmt.Errorf("syncing temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		tmp = nil
		return "", 0, "", fmt.Errorf("closing temp file: %w", err)
	}
	tmp = nil
	remove = false
	return tmpName, size, hex.EncodeToString(hash.Sum(nil)), nil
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
	return filepath.Join(filepath.FromSlash(folderName), string(id)+ext), nil
}

func folderPath(top, sub string) string {
	return top + "/" + sub
}

func validFolder(name string) bool {
	top, sub, ok := strings.Cut(name, "/")
	if !ok {
		return false
	}
	_, okTop := parseFolderIndex(top)
	_, okSub := parseFolderIndex(sub)
	return okTop && okSub
}

func parseFolderIndex(name string) (int, bool) {
	idx, err := strconv.Atoi(name)
	if err != nil || idx < 0 || idx >= MaxFolders || strconv.Itoa(idx) != name {
		return 0, false
	}
	return idx, true
}

func nextFreeIndex(indexes []int, limit int) (int, bool) {
	next := 0
	for _, idx := range indexes {
		if idx == next {
			next++
		} else if idx > next {
			break
		}
	}
	if next >= limit {
		return 0, false
	}
	return next, true
}

func topIndexes(tops []topFolder) []int {
	indexes := make([]int, len(tops))
	for i := range tops {
		indexes[i] = tops[i].index
	}
	return indexes
}

func subIndexes(subs []subFolder) []int {
	indexes := make([]int, len(subs))
	for i := range subs {
		indexes[i] = subs[i].index
	}
	return indexes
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
