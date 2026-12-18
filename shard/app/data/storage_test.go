package storage_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"ark/shard/app/data"
)

// ---------- helpers ----------

var errBoom = errors.New("boom")

type failReader struct{}

func (failReader) Read([]byte) (int, error) { return 0, errBoom }

func openTestStore(t *testing.T, opts ...storage.Option) (*storage.Store, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := storage.Open(dir, opts...)
	require.NoError(t, err, "Open")
	t.Cleanup(func() { _ = store.Close() })
	return store, dir
}

func listFiles(t *testing.T, dir string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			rel, err := filepath.Rel(dir, p)
			if err != nil {
				return err
			}
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	require.NoError(t, err)
	return files
}

func noTmpFiles(t *testing.T, dir string) {
	t.Helper()
	for _, f := range listFiles(t, dir) {
		assert.False(t, strings.HasPrefix(filepath.Base(f), ".tmp-"), "leftover temp file %s", f)
	}
}

func mustSave(t *testing.T, s *storage.Store, ext, content string) storage.Stored {
	t.Helper()
	stored, err := s.Save(ext, strings.NewReader(content))
	require.NoError(t, err, "Save")
	return stored
}

func readFile(t *testing.T, s *storage.Store, stored storage.Stored, ext string) []byte {
	t.Helper()
	f, err := s.Open(stored.Folder, stored.ID, ext)
	require.NoError(t, err, "Open(%s/%s%s)", stored.Folder, stored.ID, ext)
	defer f.Close()
	b, err := io.ReadAll(f)
	require.NoError(t, err, "ReadAll")
	return b
}

func diskPath(dir, folder string, id storage.UID, ext string) string {
	return filepath.Join(dir, filepath.FromSlash(folder), id.String()+ext)
}

// ---------- Save ----------

var (
	layoutTxt   = regexp.MustCompile(`^0/0/[0-9A-HJKMNP-TV-Z]{16}\.txt$`)
	layoutNoExt = regexp.MustCompile(`^0/0/[0-9A-HJKMNP-TV-Z]{16}$`)
)

func TestSave_RoundTripAndLayout(t *testing.T) {
	store, dir := openTestStore(t)

	const payload = "hello go 1.27"
	stored := mustSave(t, store, ".txt", payload)

	require.Equal(t, "0/0", stored.Folder)
	require.Equal(t, int64(len(payload)), stored.Size)
	sum := sha256.Sum256([]byte(payload))
	require.Equal(t, hex.EncodeToString(sum[:]), stored.Checksum)
	require.Equal(t, payload, string(readFile(t, store, stored, ".txt")))

	files := listFiles(t, dir)
	require.Len(t, files, 1)
	require.Regexp(t, layoutTxt, files[0])
	assert.Equal(t, stored.ID.String()+".txt", filepath.Base(files[0]), "file name must be <uid><ext>")
	noTmpFiles(t, dir)
}

func TestSave_EmptyExt(t *testing.T) {
	store, dir := openTestStore(t)

	stored := mustSave(t, store, "", "no extension")
	require.Equal(t, "no extension", string(readFile(t, store, stored, "")))

	files := listFiles(t, dir)
	require.Len(t, files, 1)
	require.Regexp(t, layoutNoExt, files[0])
}

func TestSave_EmptyContent(t *testing.T) {
	store, _ := openTestStore(t)

	stored := mustSave(t, store, ".txt", "")
	require.Zero(t, stored.Size)
	require.Empty(t, readFile(t, store, stored, ".txt"))
}

func TestSave_ExtBoundary(t *testing.T) {
	store, _ := openTestStore(t)

	for _, ext := range []string{".a", ".abcdefgh", ".jpg", ".tar0"} { // 1..8 characters
		t.Run("ok"+ext, func(t *testing.T) {
			stored := mustSave(t, store, ext, "x")
			require.Equal(t, "x", string(readFile(t, store, stored, ext)))
		})
	}
}

func TestSave_BadExt(t *testing.T) {
	bad := []string{
		"jpg", ".", ".JPG", ".jp g", ".a/b", ".a\\b", "../evil", "/etc/passwd",
		".a.b", ".abcdefghi", ".é", "..", ".\x00",
	}
	for _, ext := range bad {
		t.Run(fmt.Sprintf("%q", ext), func(t *testing.T) {
			store, dir := openTestStore(t)

			_, err := store.Save(ext, strings.NewReader("x"))
			require.ErrorIs(t, err, storage.ErrBadExt)
			require.Empty(t, listFiles(t, dir), "files created despite bad ext")
		})
	}
}

func TestSave_ReaderError(t *testing.T) {
	store, dir := openTestStore(t)

	_, err := store.Save(".txt", failReader{})
	require.ErrorIs(t, err, errBoom)
	require.Empty(t, listFiles(t, dir), "files left after failed upload")
}

func TestSave_PartialReadLeavesNothing(t *testing.T) {
	store, dir := openTestStore(t)

	r := io.MultiReader(strings.NewReader("partial data"), failReader{})
	_, err := store.Save(".txt", r)
	require.ErrorIs(t, err, errBoom)
	require.Empty(t, listFiles(t, dir), "files left after partial upload")
}

func TestSave_LargePayload(t *testing.T) {
	store, _ := openTestStore(t)

	payload := bytes.Repeat([]byte("0123456789abcdef"), 3<<16) // 3 MiB
	stored, err := store.Save(".bin", bytes.NewReader(payload))
	require.NoError(t, err, "Save")

	got := readFile(t, store, stored, ".bin")
	require.True(t, bytes.Equal(got, payload), "payload mismatch: got %d bytes, want %d", len(got), len(payload))
	require.Equal(t, int64(len(payload)), stored.Size)
}

func TestSave_UniqueIDsSequential(t *testing.T) {
	store, dir := openTestStore(t)

	n := 200
	if testing.Short() {
		n = 20
	}
	seen := make(map[storage.UID]struct{}, n)
	for i := range n {
		stored := mustSave(t, store, ".txt", fmt.Sprintf("payload-%d", i))
		require.NotContains(t, seen, stored.ID, "duplicate ID %s", stored.ID)
		seen[stored.ID] = struct{}{}
	}
	require.Len(t, listFiles(t, dir), n)
	noTmpFiles(t, dir)
}

func TestSave_Concurrent(t *testing.T) {
	store, dir := openTestStore(t)

	const n = 32
	stored := make([]storage.Stored, n)
	errs := make([]error, n)

	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			stored[i], errs[i] = store.Save(".txt", strings.NewReader(fmt.Sprintf("payload-%d", i)))
		})
	}
	wg.Wait()

	seen := make(map[storage.UID]struct{}, n)
	for i := range n {
		require.NoError(t, errs[i], "save %d", i)
		require.NotContains(t, seen, stored[i].ID, "duplicate ID %s", stored[i].ID)
		seen[stored[i].ID] = struct{}{}

		assert.Equal(t, fmt.Sprintf("payload-%d", i), string(readFile(t, store, stored[i], ".txt")), "save %d", i)
	}
	noTmpFiles(t, dir)
}

func TestSave_AfterClose(t *testing.T) {
	store, _ := openTestStore(t)

	require.NoError(t, store.Close(), "Close")
	_, err := store.Save(".txt", strings.NewReader("x"))
	require.Error(t, err, "Save on closed store must return an error")
}

func TestFolderLimitsDefault(t *testing.T) {
	assert.Equal(t, 1<<16, storage.MaxFilesPerFolder)
	assert.Equal(t, 1<<16, storage.MaxFolders)
}

// ---------- Folder rollover ----------

func TestSave_SubfolderRollover(t *testing.T) {
	store, dir := openTestStore(t, storage.WithMaxFilesPerFolder(2))

	perFolder := map[string]int{}
	for i := range 5 {
		stored := mustSave(t, store, ".txt", fmt.Sprintf("payload-%d", i))
		perFolder[stored.Folder]++
		require.Equal(t, fmt.Sprintf("payload-%d", i), string(readFile(t, store, stored, ".txt")))
	}

	assert.Equal(t, map[string]int{"0/0": 2, "0/1": 2, "0/2": 1}, perFolder)
	require.Len(t, listFiles(t, dir), 5)
	noTmpFiles(t, dir)
}

func TestSave_TopFolderRollover(t *testing.T) {
	store, dir := openTestStore(t,
		storage.WithMaxFilesPerFolder(2),
		storage.WithMaxFolders(2),
	)

	perFolder := map[string]int{}
	for i := range 5 {
		stored := mustSave(t, store, ".txt", fmt.Sprintf("payload-%d", i))
		perFolder[stored.Folder]++
	}

	assert.Equal(t, map[string]int{"0/0": 2, "0/1": 2, "1/0": 1}, perFolder)
	require.Len(t, listFiles(t, dir), 5)
	noTmpFiles(t, dir)
}

func TestSave_NoSpace(t *testing.T) {
	store, dir := openTestStore(t,
		storage.WithMaxFilesPerFolder(1),
		storage.WithMaxFolders(1),
	)

	stored := mustSave(t, store, ".txt", "only")
	require.Equal(t, "0/0", stored.Folder)

	_, err := store.Save(".txt", strings.NewReader("overflow"))
	require.ErrorIs(t, err, storage.ErrNoSpace)
	require.Len(t, listFiles(t, dir), 1, "failed save must not leave files")
}

func TestSave_ReusesFreeSlotAfterDelete(t *testing.T) {
	store, _ := openTestStore(t, storage.WithMaxFilesPerFolder(2))

	a := mustSave(t, store, ".txt", "a")
	b := mustSave(t, store, ".txt", "b")
	require.Equal(t, "0/0", a.Folder)
	require.Equal(t, "0/0", b.Folder)

	require.NoError(t, store.Delete(a.Folder, a.ID, ".txt"))

	c := mustSave(t, store, ".txt", "c")
	assert.Equal(t, "0/0", c.Folder, "freed slot must be reused")
	assert.Equal(t, "b", string(readFile(t, store, b, ".txt")), "other file damaged")
	assert.Equal(t, "c", string(readFile(t, store, c, ".txt")))
}

func TestSave_ReopenLoadsExistingFolders(t *testing.T) {
	dir := t.TempDir()
	opts := []storage.Option{
		storage.WithMaxFilesPerFolder(2),
		storage.WithMaxFolders(2),
	}

	first, err := storage.Open(dir, opts...)
	require.NoError(t, err, "Open first")
	want := []string{"0/0", "0/0", "0/1", "0/1"}
	for i, wantFolder := range want {
		stored := mustSave(t, first, ".txt", fmt.Sprintf("first-%d", i))
		require.Equal(t, wantFolder, stored.Folder)
	}
	require.NoError(t, first.Close(), "Close first")

	second, err := storage.Open(dir, opts...)
	require.NoError(t, err, "Open second")
	defer second.Close()

	stored := mustSave(t, second, ".txt", "fifth")
	assert.Equal(t, "1/0", stored.Folder, "full folders must be detected after reopen")
	assert.Equal(t, "fifth", string(readFile(t, second, stored, ".txt")))
}

// ---------- Open ----------

func TestOpen_NotFound(t *testing.T) {
	store, _ := openTestStore(t)

	_, err := store.Open("0/0", storage.NewUID(), ".txt")
	pe, ok := errors.AsType[*fs.PathError](err)
	require.True(t, ok, "expected *fs.PathError, got %v", err)
	assert.ErrorIs(t, pe.Err, fs.ErrNotExist)
}

func TestOpen_WrongExt(t *testing.T) {
	store, _ := openTestStore(t)

	stored := mustSave(t, store, ".txt", "x")
	_, err := store.Open(stored.Folder, stored.ID, ".png")
	require.ErrorIs(t, err, fs.ErrNotExist)
}

func TestOpen_InvalidArgs(t *testing.T) {
	store, _ := openTestStore(t)

	_, err := store.Open("0/0", "", ".txt")
	assert.ErrorIs(t, err, storage.ErrInvalidID, "zero ID")

	_, err = store.Open("0/0", storage.NewUID(), "../x")
	assert.ErrorIs(t, err, storage.ErrBadExt, "bad ext")

	_, err = store.Open("../0", storage.NewUID(), ".txt")
	assert.ErrorIs(t, err, storage.ErrBadFolder, "bad folder")

	_, err = store.Open("0", storage.NewUID(), ".txt")
	assert.ErrorIs(t, err, storage.ErrBadFolder, "single-level folder")

	_, err = store.Open("0/0/0", storage.NewUID(), ".txt")
	assert.ErrorIs(t, err, storage.ErrBadFolder, "too deep folder")
}

func TestOpen_SymlinkEscapeBlocked(t *testing.T) {
	store, dir := openTestStore(t)

	outside := filepath.Join(t.TempDir(), "secret.txt")
	require.NoError(t, os.WriteFile(outside, []byte("secret"), 0o644))

	stored := mustSave(t, store, ".txt", "x")
	p := diskPath(dir, stored.Folder, stored.ID, ".txt")
	require.NoError(t, os.Remove(p))
	if err := os.Symlink(outside, p); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	f, err := store.Open(stored.Folder, stored.ID, ".txt")
	if err == nil {
		_ = f.Close()
	}
	require.Error(t, err, "Open must not follow a symlink out of the store root")
}

// ---------- Delete ----------

func TestDelete_RemovesFile(t *testing.T) {
	store, dir := openTestStore(t)

	stored := mustSave(t, store, ".txt", "x")
	require.NoError(t, store.Delete(stored.Folder, stored.ID, ".txt"), "Delete")

	_, err := os.Stat(diskPath(dir, stored.Folder, stored.ID, ".txt"))
	assert.ErrorIs(t, err, fs.ErrNotExist, "file still on disk")

	_, err = store.Open(stored.Folder, stored.ID, ".txt")
	assert.ErrorIs(t, err, fs.ErrNotExist, "Open after delete")
}

func TestDelete_NotFound(t *testing.T) {
	store, _ := openTestStore(t)

	require.ErrorIs(t, store.Delete("0/0", storage.NewUID(), ".txt"), fs.ErrNotExist)

	stored := mustSave(t, store, ".txt", "x")
	require.NoError(t, store.Delete(stored.Folder, stored.ID, ".txt"))
	require.ErrorIs(t, store.Delete(stored.Folder, stored.ID, ".txt"), fs.ErrNotExist, "second delete")
}

func TestDelete_InvalidArgs(t *testing.T) {
	store, _ := openTestStore(t)

	assert.ErrorIs(t, store.Delete("0/0", "", ".txt"), storage.ErrInvalidID, "zero ID")
	assert.ErrorIs(t, store.Delete("0/0", storage.NewUID(), "txt"), storage.ErrBadExt, "bad ext")
	assert.ErrorIs(t, store.Delete("bad", storage.NewUID(), ".txt"), storage.ErrBadFolder, "bad folder")
}

func TestDelete_WrongExtKeepsFile(t *testing.T) {
	store, _ := openTestStore(t)

	stored := mustSave(t, store, ".txt", "keep me")
	require.ErrorIs(t, store.Delete(stored.Folder, stored.ID, ".png"), fs.ErrNotExist)
	require.Equal(t, "keep me", string(readFile(t, store, stored, ".txt")), "file damaged")
}

func TestDelete_OtherFilesUntouched(t *testing.T) {
	store, _ := openTestStore(t)

	a := mustSave(t, store, ".txt", "a")
	b := mustSave(t, store, ".txt", "b")
	require.NoError(t, store.Delete(a.Folder, a.ID, ".txt"))
	require.Equal(t, "b", string(readFile(t, store, b, ".txt")), "other file damaged")
}

func TestDelete_KeepsFolderDir(t *testing.T) {
	store, dir := openTestStore(t)

	stored := mustSave(t, store, ".txt", "x")
	require.NoError(t, store.Delete(stored.Folder, stored.ID, ".txt"))

	fi, err := os.Stat(filepath.Dir(diskPath(dir, stored.Folder, stored.ID, ".txt")))
	require.NoError(t, err, "folder must remain")
	assert.True(t, fi.IsDir())
}

func TestDelete_SymlinkNotFollowed(t *testing.T) {
	store, dir := openTestStore(t)

	outside := filepath.Join(t.TempDir(), "secret.txt")
	require.NoError(t, os.WriteFile(outside, []byte("secret"), 0o644))

	stored := mustSave(t, store, ".txt", "x")
	p := diskPath(dir, stored.Folder, stored.ID, ".txt")
	require.NoError(t, os.Remove(p))
	if err := os.Symlink(outside, p); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	require.NoError(t, store.Delete(stored.Folder, stored.ID, ".txt"), "Delete")

	_, err := os.Lstat(p)
	assert.ErrorIs(t, err, fs.ErrNotExist, "symlink must be removed")

	got, err := os.ReadFile(outside)
	require.NoError(t, err, "file outside the root was touched")
	assert.Equal(t, "secret", string(got))
}

// ---------- CleanTmp ----------

func touchOld(t *testing.T, path string) {
	t.Helper()
	past := time.Now().Add(-2 * time.Hour)
	require.NoError(t, os.Chtimes(path, past, past))
}

func TestCleanTmp_RemovesOldKeepsFresh(t *testing.T) {
	store, dir := openTestStore(t)

	oldPath := filepath.Join(dir, ".tmp-OLD")
	freshPath := filepath.Join(dir, ".tmp-FRESH")
	for _, p := range []string{oldPath, freshPath} {
		require.NoError(t, os.WriteFile(p, []byte("x"), 0o644))
	}
	touchOld(t, oldPath)

	require.NoError(t, store.CleanTmp(time.Hour), "CleanTmp")

	_, err := os.Stat(oldPath)
	assert.ErrorIs(t, err, fs.ErrNotExist, "old temp must be removed")
	_, err = os.Stat(freshPath)
	assert.NoError(t, err, "fresh temp must stay")
}

func TestCleanTmp_RemovesAllOld(t *testing.T) {
	store, dir := openTestStore(t)

	for i := range 3 {
		p := filepath.Join(dir, fmt.Sprintf(".tmp-OLD%d", i))
		require.NoError(t, os.WriteFile(p, []byte("x"), 0o644))
		touchOld(t, p)
	}
	require.NoError(t, store.CleanTmp(time.Hour), "CleanTmp")
	require.Empty(t, listFiles(t, dir), "orphans left")
}

func TestCleanTmp_IgnoresNonTmp(t *testing.T) {
	store, dir := openTestStore(t)

	stored := mustSave(t, store, ".txt", "published")
	touchOld(t, diskPath(dir, stored.Folder, stored.ID, ".txt"))

	keep := filepath.Join(dir, "keep.txt")
	require.NoError(t, os.WriteFile(keep, []byte("x"), 0o644))
	touchOld(t, keep)

	tmpDir := filepath.Join(dir, ".tmp-DIR")
	require.NoError(t, os.Mkdir(tmpDir, 0o755))
	touchOld(t, tmpDir)

	require.NoError(t, store.CleanTmp(time.Hour), "CleanTmp")

	assert.Equal(t, "published", string(readFile(t, store, stored, ".txt")), "published file damaged")

	_, err := os.Stat(keep)
	assert.NoError(t, err, "non-tmp file removed")

	fi, err := os.Stat(tmpDir)
	if assert.NoError(t, err, "tmp-prefixed directory removed") {
		assert.True(t, fi.IsDir())
	}
}

func TestCleanTmp_EmptyStore(t *testing.T) {
	store, _ := openTestStore(t)

	require.NoError(t, store.CleanTmp(time.Hour), "CleanTmp on empty store")
}

// ---------- Open (store) ----------

func TestOpenStore_CreatesDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "b", "store")
	store, err := storage.Open(dir)
	require.NoError(t, err, "Open(%q)", dir)
	defer store.Close()

	fi, err := os.Stat(dir)
	require.NoError(t, err, "store dir not created")
	assert.True(t, fi.IsDir())
}

func TestOpenStore_PathIsFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(p, []byte("x"), 0o644))

	store, err := storage.Open(p)
	if err == nil {
		_ = store.Close()
	}
	require.Error(t, err, "Open on a regular file must fail")
}
