package config

import "testing"

func TestAppConfigError_Error(t *testing.T) {
	tests := []struct {
		name   string
		reason string
		want   string
	}{
		{"empty reason", "", "Config error: "},
		{"port error", "Port must be between 1025 and 65535: 80", "Config error: Port must be between 1025 and 65535: 80"},
		{"db error", "[DB] invalid config: missing credentials", "Config error: [DB] invalid config: missing credentials"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := AppConfigError{Reason: tt.reason}
			if got := err.Error(); got != tt.want {
				t.Fatalf("Error() = %q, want %q", got, tt.want)
			}
		})
	}
}
