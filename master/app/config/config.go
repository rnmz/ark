package config

import (
	jsonv2 "encoding/json/v2"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"slices"
	"strings"
)

const (
	defaultShardTimeoutSeconds        = 30
	defaultHealthCheckIntervalSeconds = 30
	defaultReplicationFactor          = 2
	defaultRateLimitMax               = 600
	defaultRateLimitWindowSeconds     = 60
	defaultRepairIntervalSeconds      = 60
	defaultRepairBatch                = 100
	defaultTempMaxAgeSeconds          = 3600
	defaultTempCleanupIntervalSeconds = 600
	defaultMinFreeSpaceMB             = 128
	minSecretKeyLength                = 32
)

type AppConfig struct {
	App
	Server
	File
	DB

	Auth        Auth          `json:"auth,omitempty"`
	TLS         TLS           `json:"tls,omitempty"`
	Replication Replication   `json:"replication,omitempty"`
	Shards      []ShardConfig `json:"shards,omitempty"`
	RateLimit   RateLimit     `json:"rate_limit,omitempty"`
	Repair      Repair        `json:"repair,omitempty"`
}

type App struct {
	Mode     string `json:"mode,omitempty"`
	LogLevel string `json:"log_level,omitempty"`
	LogDir   string `json:"log_dir,omitempty"`
	Name     string `json:"name"`
}

type Server struct {
	Port                int      `json:"port"`
	AllowedHosts        []string `json:"allowed_hosts,omitempty"`
	SecretKey           string   `json:"secret_key,omitempty"`
	EncryptionKey       string   `json:"encryption_key,omitempty"`
	ShardTimeout        int      `json:"shard_timeout,omitempty"`
	HealthCheckInterval int      `json:"health_check_interval,omitempty"`
}

type File struct {
	MaxFileSize                int      `json:"max_file_size"`
	TempDir                    string   `json:"temp_dir,omitempty"`
	TempMaxAgeSeconds          int      `json:"temp_max_age_seconds,omitempty"`
	TempCleanupIntervalSeconds int      `json:"temp_cleanup_interval_seconds,omitempty"`
	MinFreeSpaceMB             int64    `json:"min_free_space_mb,omitempty"`
	AllowedFileTypes           []string `json:"allowed_file_types,omitempty"`
}

type DB struct {
	DB       string   `json:"db"`
	Host     string   `json:"host"`
	Username string   `json:"username"`
	Password string   `json:"password"`
	DBModes  []string `json:"db_modes,omitempty"`
}

// Auth configures named API keys with roles. Keys with role "admin" can manage
// shards and perform file operations; keys with role "client" can only perform
// file operations. When Keys is empty, the legacy Server.SecretKey is used as
// an admin key.
type Auth struct {
	Keys []APIKey `json:"keys,omitempty"`
}

type APIKey struct {
	Name string `json:"name"`
	Key  string `json:"key"`
	Role string `json:"role"`
}

// TLS configures direct HTTPS termination. Leave disabled when TLS terminates
// in front of the master.
type TLS struct {
	Enabled  bool   `json:"enabled,omitempty"`
	CertFile string `json:"cert_file,omitempty"`
	KeyFile  string `json:"key_file,omitempty"`
}

type Replication struct {
	Factor int `json:"factor,omitempty"`
}

// RateLimit configures the per-IP HTTP rate limiter.
type RateLimit struct {
	Max           int `json:"max,omitempty"`
	WindowSeconds int `json:"window_seconds,omitempty"`
}

// Repair configures the background replication repair loop.
type Repair struct {
	IntervalSeconds int `json:"interval_seconds,omitempty"`
	Batch           int `json:"batch,omitempty"`
}

// ShardConfig describes a shard declared in the master configuration file.
// Enabled defaults to true when omitted.
type ShardConfig struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	SecretKey string `json:"secret_key"`
	Weight    int    `json:"weight,omitempty"`
	Enabled   *bool  `json:"enabled,omitempty"`
}

func ReadConfig(path string) (AppConfig, error) {
	var config AppConfig
	data, errFile := os.ReadFile(path)
	if errFile != nil {
		return AppConfig{}, errFile
	}

	if errJSON := jsonv2.Unmarshal(data, &config); errJSON != nil {
		return AppConfig{}, errJSON
	}
	if errValidate := validateConfig(&config); errValidate != nil {
		return AppConfig{}, errValidate
	}
	return config, nil
}

func applyDefaults(config *AppConfig) {
	config.Mode = strings.ToLower(config.Mode)
	config.LogLevel = strings.ToLower(config.LogLevel)

	if !slices.Contains([]string{"release", "debug"}, config.Mode) {
		slog.Debug("[Config] Mode is not set or invalid, using default")
		config.Mode = "debug"
	}
	if !slices.Contains([]string{"debug", "info", "warn", "error"}, config.LogLevel) {
		slog.Debug("[Config] LogLevel is not set or invalid, using default")
		config.LogLevel = "info"
	}
	if config.LogDir == "" {
		slog.Debug("[Config] LogDir is not set, using default")
		config.LogDir = "./logs"
	}
	if len(config.AllowedHosts) == 0 {
		slog.Debug("[Config] AllowedHosts is empty, defaulting to localhost")
		config.AllowedHosts = []string{"localhost", "127.0.0.1"}
	}
	if len(config.AllowedFileTypes) == 0 {
		slog.Debug("[Config] AllowedFileTypes is empty, defaulting to *")
		config.AllowedFileTypes = []string{"*"}
	}
	if config.ShardTimeout <= 0 {
		config.ShardTimeout = defaultShardTimeoutSeconds
	}
	if config.HealthCheckInterval <= 0 {
		config.HealthCheckInterval = defaultHealthCheckIntervalSeconds
	}
	if config.TempMaxAgeSeconds == 0 {
		config.TempMaxAgeSeconds = defaultTempMaxAgeSeconds
	}
	if config.TempCleanupIntervalSeconds == 0 {
		config.TempCleanupIntervalSeconds = defaultTempCleanupIntervalSeconds
	}
	if config.MinFreeSpaceMB == 0 {
		config.MinFreeSpaceMB = defaultMinFreeSpaceMB
	}
	if config.Replication.Factor == 0 {
		config.Replication.Factor = defaultReplicationFactor
	}
	if config.RateLimit.Max == 0 {
		config.RateLimit.Max = defaultRateLimitMax
	}
	if config.RateLimit.WindowSeconds == 0 {
		config.RateLimit.WindowSeconds = defaultRateLimitWindowSeconds
	}
	if config.Repair.IntervalSeconds == 0 {
		config.Repair.IntervalSeconds = defaultRepairIntervalSeconds
	}
	if config.Repair.Batch == 0 {
		config.Repair.Batch = defaultRepairBatch
	}
	for i := range config.Shards {
		if config.Shards[i].Weight == 0 {
			config.Shards[i].Weight = 1
		}
		if config.Shards[i].Enabled == nil {
			enabled := true
			config.Shards[i].Enabled = &enabled
		}
	}
}

func validateConfig(config *AppConfig) error {
	applyDefaults(config)

	if config.Port <= 1024 || config.Port > 65535 {
		return AppConfigError{Reason: fmt.Sprintf("Port must be between 1025 and 65535: %d", config.Port)}
	}
	if err := validateAuth(config); err != nil {
		return AppConfigError{Reason: err.Error()}
	}
	if len(config.EncryptionKey) < minSecretKeyLength {
		return AppConfigError{Reason: fmt.Sprintf("EncryptionKey must be at least %d bytes: %d", minSecretKeyLength, len(config.EncryptionKey))}
	}
	if config.TLS.Enabled && (config.TLS.CertFile == "" || config.TLS.KeyFile == "") {
		return AppConfigError{Reason: "[TLS] cert_file and key_file are required when tls.enabled is true"}
	}
	if config.MaxFileSize <= 0 {
		return AppConfigError{Reason: fmt.Sprintf("[Config] MaxFileSize must be greater than 0: %d", config.MaxFileSize)}
	}
	if config.TempMaxAgeSeconds <= 0 || config.TempCleanupIntervalSeconds <= 0 || config.MinFreeSpaceMB < 0 {
		return AppConfigError{Reason: fmt.Sprintf("[File] invalid temp settings: max_age=%d cleanup_interval=%d min_free_mb=%d",
			config.TempMaxAgeSeconds, config.TempCleanupIntervalSeconds, config.MinFreeSpaceMB)}
	}
	if config.DB.DB == "" || config.Host == "" || config.Username == "" || config.Password == "" {
		return AppConfigError{Reason: "[DB] invalid config: missing credentials"}
	}
	if config.Replication.Factor <= 0 {
		return AppConfigError{Reason: fmt.Sprintf("[Replication] Factor must be greater than 0: %d", config.Replication.Factor)}
	}
	if config.RateLimit.Max <= 0 || config.RateLimit.WindowSeconds <= 0 {
		return AppConfigError{Reason: fmt.Sprintf("[RateLimit] max and window_seconds must be greater than 0: %d/%d",
			config.RateLimit.Max, config.RateLimit.WindowSeconds)}
	}
	if config.Repair.IntervalSeconds <= 0 || config.Repair.Batch <= 0 {
		return AppConfigError{Reason: fmt.Sprintf("[Repair] interval_seconds and batch must be greater than 0: %d/%d",
			config.Repair.IntervalSeconds, config.Repair.Batch)}
	}
	for i, shard := range config.Shards {
		if err := validateShardConfig(shard); err != nil {
			return AppConfigError{Reason: fmt.Sprintf("[Shards][%d] %s", i, err)}
		}
	}

	return nil
}

func validateAuth(config *AppConfig) error {
	if len(config.Auth.Keys) == 0 {
		if len(config.SecretKey) < minSecretKeyLength {
			return fmt.Errorf("secret_key must be at least %d bytes or auth.keys must be configured: %d",
				minSecretKeyLength, len(config.SecretKey))
		}
		return nil
	}
	if config.SecretKey != "" && len(config.SecretKey) < minSecretKeyLength {
		return fmt.Errorf("secret_key must be at least %d bytes: %d", minSecretKeyLength, len(config.SecretKey))
	}
	seen := make(map[string]bool, len(config.Auth.Keys))
	for i, key := range config.Auth.Keys {
		name := strings.TrimSpace(key.Name)
		if name == "" {
			return fmt.Errorf("[Auth][%d] name is empty", i)
		}
		if seen[name] {
			return fmt.Errorf("[Auth][%d] duplicate key name %q", i, name)
		}
		seen[name] = true
		if len(key.Key) < minSecretKeyLength {
			return fmt.Errorf("[Auth][%d] key must be at least %d bytes: %d", i, minSecretKeyLength, len(key.Key))
		}
		if key.Role != "admin" && key.Role != "client" {
			return fmt.Errorf("[Auth][%d] role must be admin or client: %q", i, key.Role)
		}
	}
	return nil
}

func validateShardConfig(shard ShardConfig) error {
	if strings.TrimSpace(shard.Name) == "" {
		return fmt.Errorf("name is empty")
	}
	u, err := url.Parse(shard.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("invalid url %q", shard.URL)
	}
	if len(shard.SecretKey) < minSecretKeyLength {
		return fmt.Errorf("secret_key must be at least %d bytes: %d", minSecretKeyLength, len(shard.SecretKey))
	}
	if shard.Weight <= 0 {
		return fmt.Errorf("weight must be greater than 0: %d", shard.Weight)
	}
	return nil
}
