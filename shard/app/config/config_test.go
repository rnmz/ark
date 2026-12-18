package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

const validConfigJSON = `{
  "mode": "DEBUG",
  "log_level": "DEBUG",
  "log_dir": "./logs",
  "name": "shard",
  "port": 9090,
  "allowed_hosts": ["localhost"],
  "max_range_size": 10,
  "secret_key": "0123456789abcdef0123456789abcdef",
  "path": "./storage",
  "max_file_size": 1048576,
  "block_size": 4096,
  "allowed_file_types": [".txt"],
  "db": "shard",
  "host": "localhost",
  "username": "user",
  "password": "pass"
}`

func writeTempConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func TestReadConfig(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(t *testing.T) string
		wantErr bool
	}{
		{
			name: "success",
			prepare: func(t *testing.T) string {
				return writeTempConfig(t, validConfigJSON)
			},
		},
		{
			name: "missing file",
			prepare: func(t *testing.T) string {
				return filepath.Join(t.TempDir(), "missing.json")
			},
			wantErr: true,
		},
		{
			name: "invalid json",
			prepare: func(t *testing.T) string {
				return writeTempConfig(t, `{`)
			},
			wantErr: true,
		},
		{
			name: "validation error",
			prepare: func(t *testing.T) string {
				return writeTempConfig(t, `{
                  "port": 80,
                  "max_range_size": 10,
                  "block_size": 4096,
                  "secret_key": "0123456789abcdef0123456789abcdef",
                  "path": "./storage",
                  "max_file_size": 1024,
                  "db": "shard",
                  "host": "localhost",
                  "username": "user",
                  "password": "pass"
                }`)
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := ReadConfig(tt.prepare(t))
			if tt.wantErr {
				if err == nil {
					t.Fatal("ReadConfig succeeded, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("ReadConfig: %v", err)
			}
			if cfg.Mode != "debug" || cfg.LogLevel != "debug" {
				t.Fatalf("Mode/LogLevel = %q/%q, want debug/debug", cfg.Mode, cfg.LogLevel)
			}
			if cfg.Port != 9090 || cfg.Name != "shard" {
				t.Fatalf("Port/Name = %d/%q, want 9090/shard", cfg.Port, cfg.Name)
			}
			if len(cfg.AllowedHosts) != 1 || cfg.AllowedHosts[0] != "localhost" {
				t.Fatalf("AllowedHosts = %v, want [localhost]", cfg.AllowedHosts)
			}
			if len(cfg.AllowedFileTypes) != 1 || cfg.AllowedFileTypes[0] != ".txt" {
				t.Fatalf("AllowedFileTypes = %v, want [.txt]", cfg.AllowedFileTypes)
			}
		})
	}
}

func TestApplyDefaults(t *testing.T) {
	tests := []struct {
		name string
		in   AppConfig
		want AppConfig
	}{
		{
			name: "all empty",
			in:   AppConfig{},
			want: AppConfig{
				App: App{Mode: "debug", LogLevel: "info", LogDir: "./logs"},
				Server: Server{
					AllowedHosts: []string{"localhost", "127.0.0.1"},
				},
				File: File{AllowedFileTypes: []string{"*"}},
			},
		},
		{
			name: "valid values preserved",
			in: AppConfig{
				App:    App{Mode: "RELEASE", LogLevel: "WARN", LogDir: "/var/log"},
				Server: Server{AllowedHosts: []string{"example.com"}},
				File:   File{AllowedFileTypes: []string{".png"}},
			},
			want: AppConfig{
				App:    App{Mode: "release", LogLevel: "warn", LogDir: "/var/log"},
				Server: Server{AllowedHosts: []string{"example.com"}},
				File:   File{AllowedFileTypes: []string{".png"}},
			},
		},
		{
			name: "invalid mode and log level",
			in:   AppConfig{App: App{Mode: "test", LogLevel: "trace"}},
			want: AppConfig{
				App: App{Mode: "debug", LogLevel: "info", LogDir: "./logs"},
				Server: Server{
					AllowedHosts: []string{"localhost", "127.0.0.1"},
				},
				File: File{AllowedFileTypes: []string{"*"}},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.in
			applyDefaults(&got)
			if got.Mode != tt.want.Mode || got.LogLevel != tt.want.LogLevel || got.LogDir != tt.want.LogDir {
				t.Fatalf("App = %+v, want %+v", got.App, tt.want.App)
			}
			if len(got.AllowedHosts) != len(tt.want.AllowedHosts) || got.AllowedHosts[0] != tt.want.AllowedHosts[0] {
				t.Fatalf("AllowedHosts = %v, want %v", got.AllowedHosts, tt.want.AllowedHosts)
			}
			if len(got.AllowedFileTypes) != len(tt.want.AllowedFileTypes) || got.AllowedFileTypes[0] != tt.want.AllowedFileTypes[0] {
				t.Fatalf("AllowedFileTypes = %v, want %v", got.AllowedFileTypes, tt.want.AllowedFileTypes)
			}
		})
	}
}

func TestValidateConfig(t *testing.T) {
	valid := AppConfig{
		Server: Server{Port: 9090, MaxRangeSize: 10, SecretKey: "0123456789abcdef0123456789abcdef"},
		File:   File{Path: "./storage", MaxFileSize: 1024, BlockSize: 4096},
		DB:     DB{DB: "shard", Host: "localhost", Username: "user", Password: "pass"},
	}

	tests := []struct {
		name    string
		mutate  func(*AppConfig)
		wantErr bool
	}{
		{
			name:   "success",
			mutate: func(*AppConfig) {},
		},
		{
			name:    "bad port",
			mutate:  func(c *AppConfig) { c.Port = 80 },
			wantErr: true,
		},
		{
			name:    "short secret",
			mutate:  func(c *AppConfig) { c.SecretKey = "short" },
			wantErr: true,
		},
		{
			name:    "empty path",
			mutate:  func(c *AppConfig) { c.Path = "" },
			wantErr: true,
		},
		{
			name:    "missing db credentials",
			mutate:  func(c *AppConfig) { c.Password = "" },
			wantErr: true,
		},
		{
			name:    "tls enabled without files",
			mutate:  func(c *AppConfig) { c.TLS = TLS{Enabled: true} },
			wantErr: true,
		},
		{
			name: "tls enabled with files",
			mutate: func(c *AppConfig) {
				c.TLS = TLS{Enabled: true, CertFile: "/cert.pem", KeyFile: "/key.pem"}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := valid
			tt.mutate(&cfg)
			err := validateConfig(&cfg)
			if tt.wantErr {
				if err == nil {
					t.Fatal("validateConfig succeeded, want error")
				}
				if _, ok := errors.AsType[AppConfigError](err); !ok {
					t.Fatalf("error type = %T, want AppConfigError", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("validateConfig: %v", err)
			}
		})
	}
}

func TestExampleConfigIsValid(t *testing.T) {
	path := filepath.Join("..", "..", "config.json.example")
	cfg, err := ReadConfig(path)
	if err != nil {
		t.Fatalf("ReadConfig(%s): %v", path, err)
	}
	if cfg.Port != 9090 {
		t.Fatalf("Port = %d, want 9090", cfg.Port)
	}
	if cfg.Path == "" || cfg.SecretKey == "" || cfg.DB.DB == "" {
		t.Fatalf("example config has empty required fields: %+v", cfg)
	}
	if len(cfg.AllowedFileTypes) == 0 {
		t.Fatal("AllowedFileTypes is empty")
	}
}

func TestDockerConfigIsValid(t *testing.T) {
	path := filepath.Join("..", "..", "docker", "config.docker.json")
	cfg, err := ReadConfig(path)
	if err != nil {
		t.Fatalf("ReadConfig(%s): %v", path, err)
	}
	if cfg.DB.Host != "postgres:5432" {
		t.Fatalf("DB.Host = %q, want postgres:5432", cfg.DB.Host)
	}
	if cfg.Path == "" || cfg.SecretKey == "" || cfg.DB.DB == "" {
		t.Fatalf("docker config has empty required fields: %+v", cfg)
	}
}
