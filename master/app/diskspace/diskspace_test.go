package diskspace

import "testing"

func TestAvailable(t *testing.T) {
	dir := t.TempDir()
	avail, err := Available(dir)
	if err != nil {
		t.Fatalf("Available(%q): %v", dir, err)
	}
	if avail == 0 {
		t.Fatalf("Available(%q) = 0, want positive", dir)
	}
}

func TestAvailable_MissingPath(t *testing.T) {
	if _, err := Available("/definitely/not/a/real/path/ark-test"); err == nil {
		t.Fatal("Available succeeded for missing path, want error")
	}
}
