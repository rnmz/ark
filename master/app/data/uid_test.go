package data

import (
	"errors"
	"testing"
)

func TestNewUID(t *testing.T) {
	t.Run("length", func(t *testing.T) {
		if got := len(NewUID()); got != uidLen {
			t.Fatalf("len(NewUID()) = %d, want %d", got, uidLen)
		}
	})

	t.Run("valid characters", func(t *testing.T) {
		if id := NewUID(); !id.Valid() {
			t.Fatalf("NewUID() = %q is not valid", id)
		}
	})

	t.Run("unique", func(t *testing.T) {
		seen := make(map[UID]struct{}, 100)
		for range 100 {
			id := NewUID()
			if _, ok := seen[id]; ok {
				t.Fatalf("duplicate UID %q", id)
			}
			seen[id] = struct{}{}
		}
	})
}

func TestParseUID(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    UID
		wantErr bool
	}{
		{"success", "0123456789ABCDEF", UID("0123456789ABCDEF"), false},
		{"short", "ABC", "", true},
		{"invalid character", "0123456789ABCDEI", "", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseUID(tt.in)
			if tt.wantErr {
				if !errors.Is(err, ErrInvalidID) {
					t.Fatalf("ParseUID(%q) err = %v, want ErrInvalidID", tt.in, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseUID(%q): %v", tt.in, err)
			}
			if got != tt.want {
				t.Fatalf("ParseUID(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestUID_Valid(t *testing.T) {
	tests := []struct {
		name string
		id   UID
		want bool
	}{
		{"valid", UID("0123456789ABCDEF"), true},
		{"empty", UID(""), false},
		{"lowercase", UID("0123456789abcdef"), false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.id.Valid(); got != tt.want {
				t.Fatalf("Valid() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestUID_String(t *testing.T) {
	tests := []struct {
		name string
		id   UID
		want string
	}{
		{"valid", UID("0123456789ABCDEF"), "0123456789ABCDEF"},
		{"empty", UID(""), ""},
		{"invalid", UID("bad"), "bad"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.id.String(); got != tt.want {
				t.Fatalf("String() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestValidExt(t *testing.T) {
	tests := []struct {
		name string
		ext  string
		want bool
	}{
		{"empty", "", true},
		{"simple", ".txt", true},
		{"max length", ".abcdef12", true},
		{"too long", ".abcdef123", false},
		{"missing dot", "txt", false},
		{"uppercase", ".TXT", false},
		{"dot only", ".", false},
		{"bad char", ".t-t", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ValidExt(tt.ext); got != tt.want {
				t.Fatalf("ValidExt(%q) = %v, want %v", tt.ext, got, tt.want)
			}
		})
	}
}
