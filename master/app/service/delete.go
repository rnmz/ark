package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"ark/master/app/data"
	"ark/master/app/shardclient"
)

// DeleteFile removes a file's blobs from all replicas and then deletes its
// master metadata. Missing replicas are treated as already deleted; failures
// on unreachable shards are logged and the shard is marked unhealthy.
func (s *Service) DeleteFile(ctx context.Context, id data.UID) error {
	if !id.Valid() {
		return data.ErrInvalidID
	}
	if _, err := s.repo.GetFile(ctx, id); err != nil {
		return err
	}
	replicas, err := s.repo.GetFileReplicas(ctx, id)
	if err != nil {
		return fmt.Errorf("list replicas: %w", err)
	}
	for _, rep := range replicas {
		err := s.client.Delete(ctx, shardclient.Target{
			URL:       rep.ShardURL,
			SecretKey: rep.ShardSecretKey,
		}, rep.ShardFileID)
		if err == nil || errors.Is(err, shardclient.ErrNotFound) {
			continue
		}
		slog.Warn("[Service] delete replica failed",
			"shard", rep.ShardName, "file", id, "error", err)
		if shardDown(err) {
			s.markUnhealthy(ctx, rep.ShardID, rep.ShardName)
		}
	}
	if err := s.repo.DeleteFile(ctx, id); err != nil {
		s.count("ark_deletes_total", map[string]string{"result": "failed"})
		return fmt.Errorf("delete file metadata: %w", err)
	}
	s.count("ark_deletes_total", map[string]string{"result": "success"})
	return nil
}
