package main

import (
	"context"
	"crypto/tls"
	jsonv2 "encoding/json/v2"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	"ark/master/app/config"
	"ark/master/app/crypto"
	"ark/master/app/data"
	"ark/master/app/metrics"
	"ark/master/app/server"
	"ark/master/app/service"
	"ark/master/app/shardclient"
	"ark/master/migrations"

	"github.com/gofiber/fiber/v3"
	"github.com/jmoiron/sqlx"
	_ "github.com/lib/pq"
)

func main() {
	configPath := flag.String("config", "config.json", "path to config file")
	healthcheck := flag.Bool("healthcheck", false, "check GET /ping on the local server and exit")
	flag.Parse()

	if *healthcheck {
		if err := runHealthcheck(*configPath); err != nil {
			fmt.Fprintln(os.Stderr, "healthcheck failed:", err)
			os.Exit(1)
		}
		return
	}

	if err := run(*configPath); err != nil {
		slog.Error("server exited with error", "error", err)
		os.Exit(1)
	}
}

func run(configPath string) error {
	cfg, err := config.ReadConfig(configPath)
	if err != nil {
		return err
	}

	logFile, err := config.InitLogger(cfg.LogLevel, cfg.LogDir)
	if err != nil {
		return err
	}
	defer logFile.Close()

	db, err := sqlx.Open("postgres", postgresDSN(cfg.DB))
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}
	if err := migrations.Run(ctx, db); err != nil {
		return fmt.Errorf("run migrations: %w", err)
	}

	cipher, err := crypto.NewCipher(cfg.EncryptionKey)
	if err != nil {
		return fmt.Errorf("init secret cipher: %w", err)
	}
	repo := data.NewRepository(db, data.WithSecretCipher(cipher))

	m := metrics.New()
	client := shardclient.New(time.Duration(cfg.ShardTimeout) * time.Second)
	svc := service.New(repo, client, service.Options{
		ReplicationFactor: cfg.Replication.Factor,
		RepairBatch:       cfg.Repair.Batch,
		TempDir:           cfg.TempDir,
		MinFreeBytes:      uint64(cfg.MinFreeSpaceMB) << 20,
		Metrics:           m,
	})

	for _, shardCfg := range cfg.Shards {
		if _, err := svc.SyncShard(ctx, shardCfg); err != nil {
			return fmt.Errorf("sync shard %q: %w", shardCfg.Name, err)
		}
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go svc.RunLeaderLoops(
		sigCtx,
		time.Duration(cfg.HealthCheckInterval)*time.Second,
		time.Duration(cfg.Repair.IntervalSeconds)*time.Second,
		10*time.Second,
	)
	go svc.RunTempCleanupLoop(
		sigCtx,
		time.Duration(cfg.TempCleanupIntervalSeconds)*time.Second,
		time.Duration(cfg.TempMaxAgeSeconds)*time.Second,
	)

	app := server.CreateFiberApp(cfg, svc, m)
	addr := fmt.Sprintf(":%d", cfg.Port)
	slog.Info("starting master",
		"addr", addr,
		"replication_factor", cfg.Replication.Factor,
		"repair_interval", cfg.Repair.IntervalSeconds,
		"tls", cfg.TLS.Enabled)

	listenCfg := fiber.ListenConfig{
		GracefulContext: sigCtx,
		ShutdownTimeout: 10 * time.Second,
	}
	tlsCfg, err := loadTLSConfig(cfg.TLS)
	if err != nil {
		return err
	}
	listenCfg.TLSConfig = tlsCfg
	if err := app.Listen(addr, listenCfg); err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	return nil
}

func loadTLSConfig(cfg config.TLS) (*tls.Config, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	cert, err := tls.LoadX509KeyPair(cfg.CertFile, cfg.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("load tls keypair: %w", err)
	}
	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	}, nil
}

func runHealthcheck(configPath string) error {
	cfg, err := config.ReadConfig(configPath)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 2 * time.Second}
	scheme := "http"
	if cfg.TLS.Enabled {
		scheme = "https"
		client.Transport = &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // local loopback healthcheck
		}
	}
	return checkHealth(client, fmt.Sprintf("%s://127.0.0.1:%d/ping", scheme, cfg.Port))
}

func checkHealth(client *http.Client, url string) error {
	resp, err := client.Get(url)
	if err != nil {
		return fmt.Errorf("healthcheck request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck status: %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1024))
	if err != nil {
		return fmt.Errorf("read healthcheck response: %w", err)
	}
	var ping struct {
		Status string `json:"status"`
	}
	if err := jsonv2.Unmarshal(body, &ping); err != nil {
		return fmt.Errorf("decode healthcheck response: %w", err)
	}
	if ping.Status != "ok" {
		return fmt.Errorf("healthcheck status field = %q, want ok", ping.Status)
	}
	return nil
}

func postgresDSN(cfg config.DB) string {
	u := &url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(cfg.Username, cfg.Password),
		Host:   cfg.Host,
		Path:   "/" + cfg.DB,
	}
	q := u.Query()
	q.Set("sslmode", "disable")
	u.RawQuery = q.Encode()
	return u.String()
}
