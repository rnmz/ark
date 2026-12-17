package security

import "testing"

func TestKeyError_Error(t *testing.T) {
	tests := []struct {
		name   string
		reason string
		want   string
	}{
		{"empty reason", "", "KeyError: "},
		{"short key", "key must be at least 32 bytes", "KeyError: key must be at least 32 bytes"},
		{"invalid key", "Invalid key", "KeyError: Invalid key"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := &KeyError{Reason: tt.reason}
			if got := err.Error(); got != tt.want {
				t.Fatalf("Error() = %q, want %q", got, tt.want)
			}
		})
	}
}
