package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"ark/master/app/data"
	"ark/master/app/shardclient"
)

// RepairOnce scans a batch of under-replicated files and copies them to
// healthy shards that do not hold a replica yet.
func (s *Service) RepairOnce(ctx context.Context) (int, error) {
	files, err := s.repo.ListFilesForRepair(ctx, s.replicationFactor, s.repairBatch)
	if err != nil {
		return 0, fmt.Errorf("list files for repair: %w", err)
	}
	repaired := 0
	var errs []error
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return repaired, err
		}
		n, err := s.repairFile(ctx, file)
		if err != nil {
			slog.Warn("[Service] file repair failed", "file", file.ID, "error", err)
			s.count("ark_repairs_total", map[string]string{"result": "failed"})
			errs = append(errs, fmt.Errorf("repair %s: %w", file.ID, err))
			continue
		}
		repaired += n
	}
	return repaired, errors.Join(errs...)
}

func (s *Service) repairFile(ctx context.Context, file data.File) (int, error) {
	replicas, err := s.repo.GetFileReplicas(ctx, file.ID)
	if err != nil {
		return 0, fmt.Errorf("list replicas: %w", err)
	}
	existing := make(map[string]bool, len(replicas))
	healthySources := make([]data.ReplicaWithShard, 0, len(replicas))
	for _, rep := range replicas {
		existing[rep.ShardID] = true
		if rep.ShardEnabled && rep.ShardHealthy {
			healthySources = append(healthySources, rep)
		}
	}
	if len(healthySources) >= s.replicationFactor {
		return 0, nil
	}
	if len(healthySources) == 0 {
		return 0, nil
	}

	shards, err := s.repo.ListShards(ctx)
	if err != nil {
		return 0, fmt.Errorf("list shards: %w", err)
	}
	targets := make([]data.Shard, 0, len(shards))
	for _, shard := range shards {
		if shard.Enabled && shard.Healthy && !existing[shard.ID] {
			targets = append(targets, shard)
		}
	}
	need := s.replicationFactor - len(healthySources)
	if need > len(targets) {
		need = len(targets)
	}
	if need == 0 {
		return 0, nil
	}

	body, err := s.fetchForRepair(ctx, file, healthySources)
	if err != nil {
		return 0, err
	}
	defer body.Close()

	repaired := 0
	for i := range need {
		target := targets[i]
		id, err := s.client.Upload(ctx, targetOf(target), shardclient.UploadRequest{
			Body:                 io.NewSectionReader(body.file, 0, body.size),
			Size:                 body.size,
			BodySHA256:           body.sha256,
			MultipartContentType: body.contentType,
		})
		if err != nil {
			slog.Warn("[Service] repair upload failed",
				"file", file.ID, "shard", target.Name, "error", err)
			if shardDown(err) {
				s.markUnhealthy(ctx, target.ID, target.Name)
			}
			continue
		}
		added, err := s.repo.AddReplica(ctx, data.Replica{
			FileID:      file.ID,
			ShardID:     target.ID,
			ShardFileID: id,
		})
		if err != nil {
			slog.Warn("[Service] save repaired replica failed",
				"file", file.ID, "shard", target.Name, "error", err)
			if delErr := s.client.Delete(ctx, targetOf(target), id); delErr != nil &&
				!errors.Is(delErr, shardclient.ErrNotFound) {
				slog.Warn("[Service] cleanup repaired replica failed",
					"shard", target.Name, "file", id, "error", delErr)
			}
			continue
		}
		if !added {
			_ = s.client.Delete(ctx, targetOf(target), id)
			continue
		}
		repaired++
		s.count("ark_repairs_total", map[string]string{"result": "success"})
		slog.Info("[Service] repaired replica",
			"file", file.ID, "shard", target.Name, "replica", id)
	}
	return repaired, nil
}

// fetchForRepair downloads a verified copy of file from one of the healthy
// source replicas and spools it into a multipart body ready for re-upload.
func (s *Service) fetchForRepair(ctx context.Context, file data.File, sources []data.ReplicaWithShard) (*multipartBody, error) {
	var lastErr error
	for _, src := range sources {
		resp, err := s.client.Download(ctx, shardclient.Target{
			URL:       src.ShardURL,
			SecretKey: src.ShardSecretKey,
		}, src.ShardFileID)
		if err != nil {
			lastErr = err
			slog.Warn("[Service] repair source download failed",
				"file", file.ID, "shard", src.ShardName, "error", err)
			if shardDown(err) {
				s.markUnhealthy(ctx, src.ShardID, src.ShardName)
			}
			continue
		}
		if resp.Checksum != "" && file.Checksum != "" && resp.Checksum != file.Checksum {
			_ = resp.Body.Close()
			lastErr = fmt.Errorf("%w: shard %s reported checksum %s, want %s",
				data.ErrCorrupt, src.ShardName, resp.Checksum, file.Checksum)
			s.markUnhealthy(ctx, src.ShardID, src.ShardName)
			continue
		}
		body, err := buildMultipart(s.tempDir, file.Name, file.ContentType, resp.Body)
		closeErr := resp.Body.Close()
		if err != nil {
			lastErr = err
			continue
		}
		if closeErr != nil {
			_ = body.Close()
			lastErr = closeErr
			continue
		}
		if file.Checksum != "" && body.fileSHA256 != file.Checksum {
			_ = body.Close()
			lastErr = fmt.Errorf("%w: stream checksum %s, want %s",
				data.ErrCorrupt, body.fileSHA256, file.Checksum)
			s.markUnhealthy(ctx, src.ShardID, src.ShardName)
			continue
		}
		return body, nil
	}
	if lastErr == nil {
		lastErr = errors.New("no healthy source replica")
	}
	return nil, lastErr
}

// RunRepairLoop runs RepairOnce at every interval until ctx is canceled.
func (s *Service) RunRepairLoop(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 60 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			repaired, err := s.RepairOnce(ctx)
			if err != nil {
				slog.Warn("[Service] repair pass completed with errors",
					"repaired", repaired, "error", err)
			} else if repaired > 0 {
				slog.Info("[Service] repair pass completed", "repaired", repaired)
			}
		}
	}
}
