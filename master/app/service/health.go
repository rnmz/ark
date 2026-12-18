package service

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"ark/master/app/data"
)

const healthCheckConcurrency = 16

// HealthResult is the outcome of pinging one shard.
type HealthResult struct {
	ShardID string
	Healthy bool
	Err     error
}

// CheckShards pings all enabled shards, persists their health state, and
// cleans up expired replay-protection nonces.
func (s *Service) CheckShards(ctx context.Context) []HealthResult {
	if err := s.repo.DeleteExpiredNonces(ctx, s.now()); err != nil {
		slog.Warn("[Service] cleanup expired nonces failed", "error", err)
	}
	shards, err := s.repo.ListShards(ctx)
	if err != nil {
		slog.Error("[Service] list shards for health check", "error", err)
		return nil
	}

	results := make([]HealthResult, len(shards))
	var wg sync.WaitGroup
	sem := make(chan struct{}, healthCheckConcurrency)

	for i, shard := range shards {
		if !shard.Enabled {
			results[i] = HealthResult{ShardID: shard.ID, Healthy: false}
			continue
		}
		wg.Add(1)
		go func(i int, shard data.Shard) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results[i] = HealthResult{ShardID: shard.ID, Err: ctx.Err()}
				return
			}

			pingErr := s.client.Ping(ctx, targetOf(shard))
			healthy := pingErr == nil
			if pingErr != nil {
				s.count("ark_shard_health_checks_total", map[string]string{"result": "unhealthy"})
				slog.Warn("[Service] shard health check failed",
					"shard", shard.Name, "error", pingErr)
			} else {
				s.count("ark_shard_health_checks_total", map[string]string{"result": "healthy"})
			}
			if err := s.repo.SetShardHealth(ctx, shard.ID, healthy, s.now()); err != nil {
				slog.Error("[Service] update shard health",
					"shard", shard.Name, "error", err)
			}
			results[i] = HealthResult{ShardID: shard.ID, Healthy: healthy, Err: pingErr}
		}(i, shard)
	}
	wg.Wait()
	return results
}

// RunHealthLoop runs CheckShards immediately and then at every interval until
// ctx is canceled.
func (s *Service) RunHealthLoop(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	s.CheckShards(ctx)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.CheckShards(ctx)
		}
	}
}
