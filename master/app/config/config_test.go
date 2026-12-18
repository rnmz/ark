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
  "name": "master",
  "port": 8080,
  "allowed_hosts": ["localhost"],
  "secret_key": "0123456789abcdef0123456789abcdef",
  "encryption_key": "fedcba9876543210fedcba9876543210",
  "shard_timeout": 15,
  "health_check_interval": 20,
  "max_file_size": 1048576,
  "temp_dir": "./tmp",
  "allowed_file_types": [".txt"],
  "db": "master",
  "host": "localhost",
  "username": "user",
  "password": "pass",
  "replication": {"factor": 3},
  "rate_limit": {"max": 100, "window_seconds": 30},
  "repair": {"interval_seconds": 15, "batch": 25},
  "shards": [
    {
      "name": "shard1",
      "url": "http://localhost:9090/",
      "secret_key": "0123456789abcdef0123456789abcdef",
      "weight": 2
    }
  ]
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
                  "secret_key": "0123456789abcdef0123456789abcdef",
                  "max_file_size": 1024,
                  "db": "master",
                  "host": "localhost",
                  "username": "user",
                  "password": "pass"
                }`)
			},
			wantErr: true,
		},
		{
			name: "invalid shard url",
			prepare: func(t *testing.T) string {
				return writeTempConfig(t, `{
                  "port": 8080,
                  "secret_key": "0123456789abcdef0123456789abcdef",
                  "max_file_size": 1024,
                  "db": "master",
                  "host": "localhost",
                  "username": "user",
                  "password": "pass",
                  "shards": [{"name": "s1", "url": "ftp://host", "secret_key": "0123456789abcdef0123456789abcdef"}]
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
			if cfg.Port != 8080 || cfg.Name != "master" {
				t.Fatalf("Port/Name = %d/%q, want 8080/master", cfg.Port, cfg.Name)
			}
			if cfg.ShardTimeout != 15 || cfg.HealthCheckInterval != 20 {
				t.Fatalf("ShardTimeout/HealthCheckInterval = %d/%d, want 15/20", cfg.ShardTimeout, cfg.HealthCheckInterval)
			}
			if cfg.Replication.Factor != 3 {
				t.Fatalf("Replication.Factor = %d, want 3", cfg.Replication.Factor)
			}
			if cfg.RateLimit.Max != 100 || cfg.RateLimit.WindowSeconds != 30 {
				t.Fatalf("RateLimit = %+v, want 100/30", cfg.RateLimit)
			}
			if cfg.Repair.IntervalSeconds != 15 || cfg.Repair.Batch != 25 {
				t.Fatalf("Repair = %+v, want 15/25", cfg.Repair)
			}
			if len(cfg.Shards) != 1 || cfg.Shards[0].Name != "shard1" || cfg.Shards[0].Weight != 2 {
				t.Fatalf("Shards = %+v", cfg.Shards)
			}
			if cfg.Shards[0].Enabled == nil || !*cfg.Shards[0].Enabled {
				t.Fatalf("Shards[0].Enabled = %v, want true", cfg.Shards[0].Enabled)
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
					AllowedHosts:        []string{"localhost", "127.0.0.1"},
					ShardTimeout:        defaultShardTimeoutSeconds,
					HealthCheckInterval: defaultHealthCheckIntervalSeconds,
				},
				File:        File{AllowedFileTypes: []string{"*"}},
				Replication: Replication{Factor: defaultReplicationFactor},
				RateLimit:   RateLimit{Max: defaultRateLimitMax, WindowSeconds: defaultRateLimitWindowSeconds},
				Repair:      Repair{IntervalSeconds: defaultRepairIntervalSeconds, Batch: defaultRepairBatch},
			},
		},
		{
			name: "valid values preserved",
			in: AppConfig{
				App:         App{Mode: "RELEASE", LogLevel: "WARN", LogDir: "/var/log"},
				Server:      Server{AllowedHosts: []string{"example.com"}, ShardTimeout: 5, HealthCheckInterval: 7},
				File:        File{AllowedFileTypes: []string{".png"}},
				Replication: Replication{Factor: 4},
				RateLimit:   RateLimit{Max: 10, WindowSeconds: 5},
				Repair:      Repair{IntervalSeconds: 7, Batch: 3},
				Shards:      []ShardConfig{{Name: "s1", Weight: 3}},
			},
			want: AppConfig{
				App:         App{Mode: "release", LogLevel: "warn", LogDir: "/var/log"},
				Server:      Server{AllowedHosts: []string{"example.com"}, ShardTimeout: 5, HealthCheckInterval: 7},
				File:        File{AllowedFileTypes: []string{".png"}},
				Replication: Replication{Factor: 4},
				RateLimit:   RateLimit{Max: 10, WindowSeconds: 5},
				Repair:      Repair{IntervalSeconds: 7, Batch: 3},
				Shards:      []ShardConfig{{Name: "s1", Weight: 3}},
			},
		},
		{
			name: "invalid mode and log level",
			in:   AppConfig{App: App{Mode: "test", LogLevel: "trace"}},
			want: AppConfig{
				App: App{Mode: "debug", LogLevel: "info", LogDir: "./logs"},
				Server: Server{
					AllowedHosts:        []string{"localhost", "127.0.0.1"},
					ShardTimeout:        defaultShardTimeoutSeconds,
					HealthCheckInterval: defaultHealthCheckIntervalSeconds,
				},
				File:        File{AllowedFileTypes: []string{"*"}},
				Replication: Replication{Factor: defaultReplicationFactor},
				RateLimit:   RateLimit{Max: defaultRateLimitMax, WindowSeconds: defaultRateLimitWindowSeconds},
				Repair:      Repair{IntervalSeconds: defaultRepairIntervalSeconds, Batch: defaultRepairBatch},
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
			if got.ShardTimeout != tt.want.ShardTimeout || got.HealthCheckInterval != tt.want.HealthCheckInterval {
				t.Fatalf("Server = %+v, want %+v", got.Server, tt.want.Server)
			}
			if got.Replication.Factor != tt.want.Replication.Factor {
				t.Fatalf("Replication.Factor = %d, want %d", got.Replication.Factor, tt.want.Replication.Factor)
			}
			if got.RateLimit != tt.want.RateLimit {
				t.Fatalf("RateLimit = %+v, want %+v", got.RateLimit, tt.want.RateLimit)
			}
			if got.Repair != tt.want.Repair {
				t.Fatalf("Repair = %+v, want %+v", got.Repair, tt.want.Repair)
			}
			if len(got.Shards) != len(tt.want.Shards) {
				t.Fatalf("Shards = %+v, want %+v", got.Shards, tt.want.Shards)
			}
			for i := range got.Shards {
				if got.Shards[i].Weight != tt.want.Shards[i].Weight {
					t.Fatalf("Shards[%d].Weight = %d, want %d", i, got.Shards[i].Weight, tt.want.Shards[i].Weight)
				}
				if got.Shards[i].Enabled == nil {
					t.Fatalf("Shards[%d].Enabled is nil", i)
				}
			}
		})
	}
}

func TestValidateConfig(t *testing.T) {
	valid := AppConfig{
		Server: Server{Port: 8080, SecretKey: "0123456789abcdef0123456789abcdef", EncryptionKey: "fedcba9876543210fedcba9876543210"},
		File:   File{MaxFileSize: 1024},
		DB:     DB{DB: "master", Host: "localhost", Username: "user", Password: "pass"},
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
			name:    "bad max file size",
			mutate:  func(c *AppConfig) { c.MaxFileSize = 0 },
			wantErr: true,
		},
		{
			name:    "missing db credentials",
			mutate:  func(c *AppConfig) { c.Password = "" },
			wantErr: true,
		},
		{
			name:    "negative rate limit",
			mutate:  func(c *AppConfig) { c.RateLimit.Max = -1 },
			wantErr: true,
		},
		{
			name:    "negative repair batch",
			mutate:  func(c *AppConfig) { c.Repair.Batch = -1 },
			wantErr: true,
		},
		{
			name: "invalid shard entry",
			mutate: func(c *AppConfig) {
				c.Shards = []ShardConfig{{Name: "s1", URL: "http://localhost:9090", SecretKey: "short"}}
			},
			wantErr: true,
		},
		{
			name: "valid shard entry",
			mutate: func(c *AppConfig) {
				c.Shards = []ShardConfig{{
					Name:      "s1",
					URL:       "http://localhost:9090",
					SecretKey: "0123456789abcdef0123456789abcdef",
				}}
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

func TestValidateConfig_AuthAndTLS(t *testing.T) {
	valid := AppConfig{
		Server: Server{Port: 8080, SecretKey: "0123456789abcdef0123456789abcdef", EncryptionKey: "fedcba9876543210fedcba9876543210"},
		File:   File{MaxFileSize: 1024},
		DB:     DB{DB: "master", Host: "localhost", Username: "user", Password: "pass"},
	}
	const key = "0123456789abcdef0123456789abcdef"

	tests := []struct {
		name    string
		mutate  func(*AppConfig)
		wantErr bool
	}{
		{
			name: "auth keys without legacy secret",
			mutate: func(c *AppConfig) {
				c.SecretKey = ""
				c.Auth.Keys = []APIKey{
					{Name: "admin", Key: key, Role: "admin"},
					{Name: "client", Key: "fedcba9876543210fedcba9876543210", Role: "client"},
				}
			},
		},
		{
			name: "duplicate key name",
			mutate: func(c *AppConfig) {
				c.Auth.Keys = []APIKey{
					{Name: "dup", Key: key, Role: "admin"},
					{Name: "dup", Key: key, Role: "client"},
				}
			},
			wantErr: true,
		},
		{
			name: "short auth key",
			mutate: func(c *AppConfig) {
				c.Auth.Keys = []APIKey{{Name: "client", Key: "short", Role: "client"}}
			},
			wantErr: true,
		},
		{
			name: "invalid role",
			mutate: func(c *AppConfig) {
				c.Auth.Keys = []APIKey{{Name: "client", Key: key, Role: "superuser"}}
			},
			wantErr: true,
		},
		{
			name: "empty key name",
			mutate: func(c *AppConfig) {
				c.Auth.Keys = []APIKey{{Name: " ", Key: key, Role: "client"}}
			},
			wantErr: true,
		},
		{
			name:    "missing encryption key",
			mutate:  func(c *AppConfig) { c.EncryptionKey = "" },
			wantErr: true,
		},
		{
			name: "tls enabled without files",
			mutate: func(c *AppConfig) {
				c.TLS = TLS{Enabled: true}
			},
			wantErr: true,
		},
		{
			name: "tls enabled with files",
			mutate: func(c *AppConfig) {
				c.TLS = TLS{Enabled: true, CertFile: "/cert.pem", KeyFile: "/key.pem"}
			},
		},
		{
			name:    "negative min free space",
			mutate:  func(c *AppConfig) { c.MinFreeSpaceMB = -1 },
			wantErr: true,
		},
		{
			name:    "negative temp cleanup interval",
			mutate:  func(c *AppConfig) { c.TempCleanupIntervalSeconds = -1 },
			wantErr: true,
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
				return
			}
			if err != nil {
				t.Fatalf("validateConfig: %v", err)
			}
		})
	}
}

func TestInitLogger(t *testing.T) {
	dir := t.TempDir()
	file, err := InitLogger("debug", dir)
	if err != nil {
		t.Fatalf("InitLogger: %v", err)
	}
	defer file.Close()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("log files = %d, want 1", len(entries))
	}
}

func TestInitLogger_InvalidDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(dir, []byte("x"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if _, err := InitLogger("info", dir); err == nil {
		t.Fatal("InitLogger succeeded, want error")
	}
}

func TestDockerConfigIsValid(t *testing.T) {
	path := filepath.Join("..", "..", "docker", "config.docker.json")
	cfg, err := ReadConfig(path)
	if err != nil {
		t.Fatalf("ReadConfig(%s): %v", path, err)
	}
	if cfg.Port != 8080 {
		t.Fatalf("Port = %d, want 8080", cfg.Port)
	}
	if cfg.DB.Host != "postgres:5432" {
		t.Fatalf("DB.Host = %q, want postgres:5432", cfg.DB.Host)
	}
	if cfg.SecretKey == "" || cfg.DB.DB == "" || cfg.MaxFileSize <= 0 {
		t.Fatalf("docker config has empty required fields: %+v", cfg)
	}
	if cfg.Replication.Factor <= 0 {
		t.Fatalf("Replication.Factor = %d, want positive", cfg.Replication.Factor)
	}
	if cfg.RateLimit.Max <= 0 || cfg.RateLimit.WindowSeconds <= 0 {
		t.Fatalf("RateLimit = %+v, want positive values", cfg.RateLimit)
	}
	if cfg.Repair.IntervalSeconds <= 0 || cfg.Repair.Batch <= 0 {
		t.Fatalf("Repair = %+v, want positive values", cfg.Repair)
	}
	if cfg.EncryptionKey == "" {
		t.Fatal("EncryptionKey is empty")
	}
	if len(cfg.Auth.Keys) < 2 {
		t.Fatalf("Auth.Keys = %d, want admin and client keys", len(cfg.Auth.Keys))
	}
	if len(cfg.Shards) != 2 {
		t.Fatalf("Shards = %d, want 2", len(cfg.Shards))
	}
}
