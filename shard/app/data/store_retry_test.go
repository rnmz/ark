package storage

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStoreSave_PublishRetry(t *testing.T) {
	t.Run("retries on duplicate id", func(t *testing.T) {
		dir := t.TempDir()
		store, err := Open(dir)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer store.Close()

		var ids []UID
		var firstPath string
		stored, err := store.save(".txt", strings.NewReader("payload"), func(st Stored) error {
			ids = append(ids, st.ID)
			if len(ids) == 1 {
				firstPath = filepath.Join(dir, st.Folder, string(st.ID)+".txt")
				if _, err := os.Stat(firstPath); err != nil {
					t.Fatalf("published blob missing in callback: %v", err)
				}
				return ErrDuplicateID
			}
			return nil
		})
		if err != nil {
			t.Fatalf("save: %v", err)
		}
		if len(ids) != 2 {
			t.Fatalf("publish attempts = %d, want 2", len(ids))
		}
		if ids[0] == ids[1] {
			t.Fatalf("retry reused id %s", ids[0])
		}
		if _, err := os.Stat(firstPath); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("first published blob still exists: %v", err)
		}
		got, err := os.ReadFile(filepath.Join(dir, stored.Folder, string(stored.ID)+".txt"))
		if err != nil {
			t.Fatalf("read final blob: %v", err)
		}
		if string(got) != "payload" {
			t.Fatalf("final blob = %q, want payload", got)
		}
	})

	t.Run("publish error cleans up and releases slot", func(t *testing.T) {
		dir := t.TempDir()
		store, err := Open(dir)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer store.Close()

		boom := errors.New("database is down")
		if _, err := store.save(".txt", strings.NewReader("payload"), func(Stored) error {
			return boom
		}); !errors.Is(err, boom) {
			t.Fatalf("save err = %v, want %v", err, boom)
		}

		next, err := store.Save(".txt", strings.NewReader("next"))
		if err != nil {
			t.Fatalf("Save: %v", err)
		}
		if next.Folder != "0/0" {
			t.Fatalf("next folder = %q, want 0/0 (slot must be released)", next.Folder)
		}
	})

	t.Run("exhausted attempts return collision", func(t *testing.T) {
		dir := t.TempDir()
		store, err := Open(dir)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer store.Close()

		calls := 0
		_, err = store.save(".txt", strings.NewReader("payload"), func(Stored) error {
			calls++
			return ErrDuplicateID
		})
		if !errors.Is(err, ErrCollision) {
			t.Fatalf("save err = %v, want ErrCollision", err)
		}
		if calls != attempts {
			t.Fatalf("publish calls = %d, want %d", calls, attempts)
		}
	})
}
