package main

import (
	"context"
	jsonv2 "encoding/json/v2"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"time"

	"ark/shard/app/config"
	storage "ark/shard/app/data"
	"ark/shard/app/server"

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

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}

	store, err := storage.Open(cfg.Path)
	if err != nil {
		return fmt.Errorf("open storage: %w", err)
	}
	defer store.Close()

	files := storage.NewFiles(store, db)
	app := server.CreateFiberApp(cfg, files)
	addr := fmt.Sprintf(":%d", cfg.Port)
	slog.Info("starting server", "addr", addr, "storage", cfg.Path)
	if err := app.Listen(addr); err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	return nil
}

func runHealthcheck(configPath string) error {
	cfg, err := config.ReadConfig(configPath)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 2 * time.Second}
	return checkHealth(client, fmt.Sprintf("http://127.0.0.1:%d/ping", cfg.Port))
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
