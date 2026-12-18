package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const uploadTempPrefix = "ark-master-upload-"

func (s *Service) tempDirPath() string {
	if s.tempDir != "" {
		return s.tempDir
	}
	return os.TempDir()
}

// CleanupTemp removes orphaned upload spool files older than olderThan.
func (s *Service) CleanupTemp(ctx context.Context, olderThan time.Duration) (int, error) {
	dir := s.tempDirPath()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, fmt.Errorf("read temp dir %q: %w", dir, err)
	}
	now := s.now()
	removed := 0
	var errs []error
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), uploadTempPrefix) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			errs = append(errs, fmt.Errorf("stat temp %s: %w", entry.Name(), err))
			continue
		}
		if now.Sub(info.ModTime()) < olderThan {
			continue
		}
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, fmt.Errorf("remove temp %s: %w", entry.Name(), err))
			continue
		}
		removed++
	}
	return removed, errors.Join(errs...)
}

// RunTempCleanupLoop periodically removes stale upload spool files until ctx
// is canceled. It runs on every master instance because temp files are local.
func (s *Service) RunTempCleanupLoop(ctx context.Context, interval, maxAge time.Duration) {
	if interval <= 0 {
		interval = 10 * time.Minute
	}
	if maxAge <= 0 {
		maxAge = time.Hour
	}
	s.cleanupTempLogged(ctx, maxAge)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.cleanupTempLogged(ctx, maxAge)
		}
	}
}

func (s *Service) cleanupTempLogged(ctx context.Context, maxAge time.Duration) {
	removed, err := s.CleanupTemp(ctx, maxAge)
	if err != nil {
		slog.Warn("[Service] temp cleanup completed with errors", "removed", removed, "error", err)
	} else if removed > 0 {
		slog.Info("[Service] temp cleanup removed stale uploads", "removed", removed)
	}
}
