package info

import (
	"testing"
	"time"

	"ark/shard/app/config"
)

func TestGetInfo(t *testing.T) {
	tests := []struct {
		name     string
		server   string
		wantName string
	}{
		{"custom name", "shard-1", "shard-1"},
		{"empty name", "", ""},
		{"another name", "node-eu", "node-eu"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := time.Now()
			got := GetInfo(config.App{Name: tt.server})
			after := time.Now()

			if got.Name != tt.wantName {
				t.Fatalf("Name = %q, want %q", got.Name, tt.wantName)
			}
			if got.FreeSpace <= 0 || got.FullSpace <= 0 || got.Memory <= 0 {
				t.Fatalf("resource fields = %d/%d/%d, want positive", got.FreeSpace, got.FullSpace, got.Memory)
			}
			if got.Uptime < before.Sub(timeStart) || got.Uptime > after.Sub(timeStart)+time.Millisecond {
				t.Fatalf("Uptime = %v, want within [%v, %v]", got.Uptime, before.Sub(timeStart), after.Sub(timeStart))
			}
			if got.DisksSMART == nil {
				t.Fatal("DisksSMART is nil")
			}
		})
	}
}
