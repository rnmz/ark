package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"time"

	"ark/master/app/data"
	"ark/master/app/shardclient"
)

// UploadParams describes a file upload.
type UploadParams struct {
	Name        string
	ContentType string
	Ext         string
}

// Upload spools the upload into a multipart body, sends it to up to
// replicationFactor healthy shards, and records metadata for every replica
// that accepted the file.
func (s *Service) Upload(ctx context.Context, p UploadParams, r io.Reader) (data.File, error) {
	if !data.ValidExt(p.Ext) {
		return data.File{}, fmt.Errorf("%w: %q", data.ErrBadExt, p.Ext)
	}
	if p.Name == "" {
		p.Name = "file"
	}
	if p.ContentType == "" {
		p.ContentType = "application/octet-stream"
	}
	if s.minFreeBytes > 0 {
		avail, err := s.freeSpace(s.tempDirPath())
		if err != nil {
			slog.Warn("[Service] check temp free space failed", "error", err)
		} else if avail < s.minFreeBytes {
			s.count("ark_uploads_total", map[string]string{"result": "no_space"})
			return data.File{}, ErrNoSpace
		}
	}

	body, err := buildMultipart(s.tempDir, p.Name, p.ContentType, r)
	if err != nil {
		return data.File{}, fmt.Errorf("build multipart body: %w", err)
	}
	defer body.Close()

	shards, err := s.repo.ListShards(ctx)
	if err != nil {
		return data.File{}, fmt.Errorf("list shards: %w", err)
	}
	candidates := selectUploadShards(shards, s.replicationFactor)
	if len(candidates) == 0 {
		s.count("ark_uploads_total", map[string]string{"result": "no_shards"})
		return data.File{}, ErrNoShards
	}

	type uploadResult struct {
		shard data.Shard
		id    data.UID
		err   error
	}
	results := make(chan uploadResult, len(candidates))
	for _, shard := range candidates {
		go func(shard data.Shard) {
			id, err := s.client.Upload(ctx, targetOf(shard), shardclient.UploadRequest{
				Body:                 io.NewSectionReader(body.file, 0, body.size),
				Size:                 body.size,
				BodySHA256:           body.sha256,
				MultipartContentType: body.contentType,
			})
			results <- uploadResult{shard: shard, id: id, err: err}
		}(shard)
	}

	replicas := make([]data.Replica, 0, len(candidates))
	accepted := make([]uploadedReplica, 0, len(candidates))
	var lastErr error
	for range candidates {
		res := <-results
		if res.err != nil {
			lastErr = res.err
			slog.Warn("[Service] upload to shard failed", "shard", res.shard.Name, "error", res.err)
			if shardDown(res.err) {
				s.markUnhealthy(ctx, res.shard.ID, res.shard.Name)
			}
			continue
		}
		replicas = append(replicas, data.Replica{
			ShardID:     res.shard.ID,
			ShardFileID: res.id,
		})
		accepted = append(accepted, uploadedReplica{shard: res.shard, shardFileID: res.id})
	}
	if len(replicas) == 0 {
		s.count("ark_uploads_total", map[string]string{"result": "failed"})
		return data.File{}, fmt.Errorf("%w: %v", ErrUploadFailed, lastErr)
	}

	file := data.File{
		ID:          data.NewUID(),
		Name:        p.Name,
		ContentType: p.ContentType,
		Size:        body.fileSize,
		Checksum:    body.fileSHA256,
	}
	for i := range replicas {
		replicas[i].FileID = file.ID
	}
	saved, err := s.repo.CreateFile(ctx, file, replicas)
	if err != nil {
		s.cleanupReplicas(ctx, accepted)
		s.count("ark_uploads_total", map[string]string{"result": "metadata_failed"})
		return data.File{}, fmt.Errorf("save file metadata: %w", err)
	}
	result := "success"
	if len(replicas) < len(candidates) {
		result = "partial"
	}
	s.count("ark_uploads_total", map[string]string{"result": result})
	return saved, nil
}

type uploadedReplica struct {
	shard       data.Shard
	shardFileID data.UID
}

// cleanupReplicas removes blobs accepted by shards when master metadata could
// not be persisted, preventing orphaned replicas.
func (s *Service) cleanupReplicas(ctx context.Context, replicas []uploadedReplica) {
	cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	for _, rep := range replicas {
		if err := s.client.Delete(cleanCtx, targetOf(rep.shard), rep.shardFileID); err != nil &&
			!errors.Is(err, shardclient.ErrNotFound) {
			slog.Warn("[Service] cleanup uploaded replica failed",
				"shard", rep.shard.Name, "file", rep.shardFileID, "error", err)
		}
	}
}

// selectUploadShards picks up to factor enabled, healthy shards, preferring
// the least loaded shard relative to its weight.
func selectUploadShards(shards []data.Shard, factor int) []data.Shard {
	candidates := make([]data.Shard, 0, len(shards))
	for _, shard := range shards {
		if shard.Enabled && shard.Healthy && shard.Weight > 0 {
			candidates = append(candidates, shard)
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		loadI := float64(candidates[i].ReplicaCount) / float64(candidates[i].Weight)
		loadJ := float64(candidates[j].ReplicaCount) / float64(candidates[j].Weight)
		if loadI != loadJ {
			return loadI < loadJ
		}
		return candidates[i].Name < candidates[j].Name
	})
	if factor <= 0 {
		factor = 1
	}
	if len(candidates) > factor {
		candidates = candidates[:factor]
	}
	return candidates
}
