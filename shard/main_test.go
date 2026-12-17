package main

import (
	"net/url"
	"testing"

	"ark/shard/app/config"
)

func TestPostgresDSN(t *testing.T) {
	tests := []struct {
		name     string
		cfg      config.DB
		wantHost string
		wantUser string
		wantPass string
		wantPath string
	}{
		{
			name:     "simple",
			cfg:      config.DB{DB: "shard", Host: "localhost:5432", Username: "user", Password: "pass"},
			wantHost: "localhost:5432",
			wantUser: "user",
			wantPass: "pass",
			wantPath: "/shard",
		},
		{
			name:     "special characters in password",
			cfg:      config.DB{DB: "shard", Host: "db.local", Username: "user", Password: "p@ss:word/?#"},
			wantHost: "db.local",
			wantUser: "user",
			wantPass: "p@ss:word/?#",
			wantPath: "/shard",
		},
		{
			name:     "empty database name",
			cfg:      config.DB{Host: "localhost", Username: "u", Password: "p"},
			wantHost: "localhost",
			wantUser: "u",
			wantPass: "p",
			wantPath: "/",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u, err := url.Parse(postgresDSN(tt.cfg))
			if err != nil {
				t.Fatalf("url.Parse: %v", err)
			}
			if u.Scheme != "postgres" {
				t.Fatalf("Scheme = %q, want postgres", u.Scheme)
			}
			if u.Host != tt.wantHost || u.Path != tt.wantPath {
				t.Fatalf("Host/Path = %q/%q, want %q/%q", u.Host, u.Path, tt.wantHost, tt.wantPath)
			}
			if u.User.Username() != tt.wantUser {
				t.Fatalf("Username = %q, want %q", u.User.Username(), tt.wantUser)
			}
			pass, _ := u.User.Password()
			if pass != tt.wantPass {
				t.Fatalf("Password = %q, want %q", pass, tt.wantPass)
			}
			if u.Query().Get("sslmode") != "disable" {
				t.Fatalf("sslmode = %q, want disable", u.Query().Get("sslmode"))
			}
		})
	}
}
