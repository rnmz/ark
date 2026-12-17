package storage

import (
	"database/sql"
	"errors"
	"testing"
)

func TestFileRow_File(t *testing.T) {
	tests := []struct {
		name    string
		row     fileRow
		wantErr bool
	}{
		{
			name: "success",
			row: fileRow{
				ID:          "0123456789AB",
				Folder:      "0",
				Ext:         ".txt",
				Name:        "greeting.txt",
				ContentType: "text/plain",
				Size:        5,
			},
		},
		{
			name:    "short id",
			row:     fileRow{ID: "short"},
			wantErr: true,
		},
		{
			name:    "invalid character",
			row:     fileRow{ID: "0123456789AI"},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file, err := tt.row.file()
			if tt.wantErr {
				if !errors.Is(err, ErrInvalidID) {
					t.Fatalf("file() err = %v, want ErrInvalidID", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("file(): %v", err)
			}
			if file.ID != UID(tt.row.ID) || file.Folder != tt.row.Folder || file.Name != tt.row.Name {
				t.Fatalf("file() = %+v, want row %+v", file, tt.row)
			}
		})
	}
}

func TestNotFound(t *testing.T) {
	boom := errors.New("boom")
	tests := []struct {
		name string
		err  error
		want error
	}{
		{"sql no rows", sql.ErrNoRows, ErrNotFound},
		{"wrapped sql no rows", errors.Join(errors.New("query"), sql.ErrNoRows), ErrNotFound},
		{"other error", boom, boom},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := notFound(tt.err)
			if tt.want == ErrNotFound {
				if !errors.Is(got, ErrNotFound) {
					t.Fatalf("notFound(%v) = %v, want ErrNotFound", tt.err, got)
				}
				return
			}
			if !errors.Is(got, tt.want) {
				t.Fatalf("notFound(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}
