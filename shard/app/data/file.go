package storage

import (
	"context"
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
	stored, err := f.store.Save(p.Ext, r)
	if err != nil {
		return File{}, err
	}

	file := File{
		ID:          stored.ID,
		Folder:      stored.Folder,
		Ext:         p.Ext,
		Name:        p.Name,
		ContentType: p.ContentType,
		Size:        stored.Size,
	}
	if err = f.meta.insert(ctx, &file); err != nil {
		if delErr := f.store.Delete(stored.Folder, stored.ID, p.Ext); delErr != nil {
			err = errors.Join(err, fmt.Errorf("rollback blob %s: %w", stored.ID, delErr))
		}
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
	return file, blob, nil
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
