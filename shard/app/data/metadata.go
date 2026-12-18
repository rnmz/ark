package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
)

// The files table is created by migrations. The test DDL lives in testSchema in file_test.go.
// CHECK constraints in the schema mirror the UID and ext validation in Go.

// ErrNotFound is returned when file metadata is missing from the database.
var ErrNotFound = errors.New("file not found")

// File holds file metadata. The raw bytes live in Store under (Folder, ID, Ext).
type File struct {
	ID          UID
	Folder      string // relative leaf folder on disk (for example "0/0")
	Ext         string
	Name        string // original client filename; never used in disk paths
	ContentType string
	Size        int64
	Checksum    string // lowercase hex SHA-256 of the raw bytes
	CreatedAt   time.Time
}

type metadata struct {
	db *sqlx.DB
}

// fileRow is the database projection of a files row.
type fileRow struct {
	ID          string    `db:"id"`
	Folder      string    `db:"folder"`
	Ext         string    `db:"ext"`
	Name        string    `db:"name"`
	ContentType string    `db:"content_type"`
	Size        int64     `db:"size"`
	Checksum    string    `db:"checksum"`
	CreatedAt   time.Time `db:"created_at"`
}

func (r fileRow) file() (File, error) {
	id, err := ParseUID(r.ID)
	if err != nil {
		return File{}, fmt.Errorf("parse row id %q: %w", r.ID, err)
	}
	return File{
		ID:          id,
		Folder:      r.Folder,
		Ext:         r.Ext,
		Name:        r.Name,
		ContentType: r.ContentType,
		Size:        r.Size,
		Checksum:    r.Checksum,
		CreatedAt:   r.CreatedAt,
	}, nil
}

// insert stores metadata and fills f.CreatedAt with the server-generated timestamp.
func (m metadata) insert(ctx context.Context, f *File) error {
	if !f.ID.Valid() {
		return ErrInvalidID
	}
	const q = `
		INSERT INTO files (id, folder, ext, name, content_type, size, checksum)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING created_at`

	if err := m.db.GetContext(ctx, &f.CreatedAt, q,
		f.ID.String(), f.Folder, f.Ext, f.Name, f.ContentType, f.Size, f.Checksum); err != nil {
		if isUniqueViolation(err) {
			return fmt.Errorf("%w: insert metadata %s: %v", ErrDuplicateID, f.ID, err)
		}
		return fmt.Errorf("insert metadata %s: %w", f.ID, err)
	}
	return nil
}

// isUniqueViolation reports whether err is a PostgreSQL unique_violation (23505).
func isUniqueViolation(err error) bool {
	var pqErr *pq.Error
	return errors.As(err, &pqErr) && pqErr.Code == "23505"
}

func (m metadata) get(ctx context.Context, id UID) (File, error) {
	if !id.Valid() {
		return File{}, ErrInvalidID
	}
	const q = `SELECT ` + fileColumns + ` FROM files WHERE id = $1`

	var row fileRow
	if err := m.db.GetContext(ctx, &row, q, id.String()); err != nil {
		return File{}, fmt.Errorf("get metadata %s: %w", id, notFound(err))
	}
	return row.file()
}

// delete removes the row and returns it: Folder/ID/Ext are used to locate the blob.
func (m metadata) delete(ctx context.Context, id UID) (File, error) {
	if !id.Valid() {
		return File{}, ErrInvalidID
	}
	const q = `DELETE FROM files WHERE id = $1 RETURNING ` + fileColumns

	var row fileRow
	if err := m.db.GetContext(ctx, &row, q, id.String()); err != nil {
		return File{}, fmt.Errorf("delete metadata %s: %w", id, notFound(err))
	}
	return row.file()
}

// fileColumns defines the column list and order for SELECT and RETURNING.
const fileColumns = `id, folder, ext, name, content_type, size, checksum, created_at`

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
