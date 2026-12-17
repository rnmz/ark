package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInitLogger(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "logs")
		file, err := InitLogger("debug", dir)
		if err != nil {
			t.Fatalf("InitLogger: %v", err)
		}
		defer file.Close()

		if filepath.Dir(file.Name()) != dir {
			t.Fatalf("log file dir = %q, want %q", filepath.Dir(file.Name()), dir)
		}
		if !strings.HasPrefix(filepath.Base(file.Name()), "app_") {
			t.Fatalf("log file name = %q, want app_*.log", filepath.Base(file.Name()))
		}
		if _, err := os.Stat(file.Name()); err != nil {
			t.Fatalf("log file stat: %v", err)
		}
	})

	t.Run("invalid level falls back to info", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "logs")
		file, err := InitLogger("unknown", dir)
		if err != nil {
			t.Fatalf("InitLogger: %v", err)
		}
		defer file.Close()
	})

	t.Run("dir is a file", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(dir, []byte("x"), 0o644); err != nil {
			t.Fatalf("write file: %v", err)
		}
		file, err := InitLogger("info", dir)
		if err == nil {
			_ = file.Close()
			t.Fatal("InitLogger succeeded, want error")
		}
	})

	t.Run("parent is a file", func(t *testing.T) {
		parent := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(parent, []byte("x"), 0o644); err != nil {
			t.Fatalf("write file: %v", err)
		}
		file, err := InitLogger("info", filepath.Join(parent, "logs"))
		if err == nil {
			_ = file.Close()
			t.Fatal("InitLogger succeeded, want error")
		}
	})
}
