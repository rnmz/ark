package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/jmoiron/sqlx"
)

// Files is a facade over the blob store (Store) and database metadata.
type Files struct {
	store *Store
	meta  metadata
}

func NewFiles(store *Store, db *sqlx.DB) *Files {
	return &Files{
		store: store,
		meta:  metadata{db: db},
	}
}

type UploadParams struct {
	Name        string
	ContentType string
	Ext         string
}

// Upload stores the file on disk under a new short UID and writes its metadata to the database.
func (f *Files) Upload(ctx context.Context, p UploadParams, r io.Reader) (File, error) {
	var file File
	_, err := f.store.save(p.Ext, r, func(stored Stored) error {
		file = File{
			ID:          stored.ID,
			Folder:      stored.Folder,
			Ext:         p.Ext,
			Name:        p.Name,
			ContentType: p.ContentType,
			Size:        stored.Size,
			Checksum:    stored.Checksum,
		}
		return f.meta.insert(ctx, &file)
	})
	if err != nil {
		return File{}, err
	}
	return file, nil
}

func (f *Files) Stat(ctx context.Context, id UID) (File, error) {
	return f.meta.get(ctx, id)
}

func (f *Files) Open(ctx context.Context, id UID) (File, *os.File, error) {
	file, err := f.meta.get(ctx, id)
	if err != nil {
		return File{}, nil, err
	}
	blob, err := f.store.Open(file.Folder, file.ID, file.Ext)
	if err != nil {
		return File{}, nil, err
	}
	if err := verifyChecksum(blob, file.Checksum); err != nil {
		_ = blob.Close()
		return File{}, nil, fmt.Errorf("%w: %s: %v", ErrCorrupt, id, err)
	}
	return file, blob, nil
}

func verifyChecksum(blob *os.File, expected string) error {
	if expected == "" {
		return nil
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, blob); err != nil {
		return fmt.Errorf("hash blob: %w", err)
	}
	if _, err := blob.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("rewind blob: %w", err)
	}
	actual := hex.EncodeToString(hash.Sum(nil))
	if actual != expected {
		return fmt.Errorf("checksum mismatch: got %s, want %s", actual, expected)
	}
	return nil
}

func (f *Files) Delete(ctx context.Context, id UID) error {
	file, err := f.meta.delete(ctx, id)
	if err != nil {
		return err
	}
	if err = f.store.Delete(file.Folder, file.ID, file.Ext); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("delete blob %s (metadata deleted): %w", id, err)
	}
	return nil
}
