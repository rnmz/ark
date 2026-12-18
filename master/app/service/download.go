package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"log/slog"
	"sort"
	"time"

	"ark/master/app/data"
	"ark/master/app/shardclient"
)

// Download is an open file stream with its master metadata.
type Download struct {
	File data.File
	Body io.ReadCloser
}

// Open resolves a file's replicas and streams it from the first shard that
// answers successfully. Unreachable shards are marked unhealthy and skipped on
// later requests until the health loop recovers them.
func (s *Service) Open(ctx context.Context, id data.UID) (Download, error) {
	if !id.Valid() {
		return Download{}, data.ErrInvalidID
	}
	file, err := s.repo.GetFile(ctx, id)
	if err != nil {
		return Download{}, err
	}
	replicas, err := s.repo.GetFileReplicas(ctx, id)
	if err != nil {
		return Download{}, fmt.Errorf("list replicas: %w", err)
	}
	candidates := orderDownloadReplicas(replicas)
	if len(candidates) == 0 {
		s.count("ark_downloads_total", map[string]string{"result": "no_replicas"})
		return Download{}, ErrNoReplicas
	}

	var lastErr error
	attempts := 0
	for _, rep := range candidates {
		attempts++
		resp, err := s.client.Download(ctx, shardclient.Target{
			URL:       rep.ShardURL,
			SecretKey: rep.ShardSecretKey,
		}, rep.ShardFileID)
		if err != nil {
			lastErr = err
			slog.Warn("[Service] replica download failed",
				"shard", rep.ShardName, "file", id, "error", err)
			if shardDown(err) {
				s.markUnhealthy(ctx, rep.ShardID, rep.ShardName)
			}
			continue
		}
		if resp.Checksum != "" && file.Checksum != "" && resp.Checksum != file.Checksum {
			_ = resp.Body.Close()
			lastErr = fmt.Errorf("%w: shard %s reported checksum %s, want %s",
				data.ErrCorrupt, rep.ShardName, resp.Checksum, file.Checksum)
			slog.Warn("[Service] replica checksum mismatch",
				"shard", rep.ShardName, "file", id, "error", lastErr)
			s.markUnhealthy(ctx, rep.ShardID, rep.ShardName)
			continue
		}
		body := resp.Body
		if file.Checksum != "" {
			body = newChecksumReader(resp.Body, file.Checksum)
		}
		result := "success"
		if attempts > 1 {
			result = "failover"
		}
		s.count("ark_downloads_total", map[string]string{"result": result})
		return Download{File: file, Body: body}, nil
	}
	s.count("ark_downloads_total", map[string]string{"result": "failed"})
	return Download{}, fmt.Errorf("%w: %v", ErrDownloadFailed, lastErr)
}

type checksumReader struct {
	reader   io.ReadCloser
	hash     hash.Hash
	expected string
	checked  bool
}

func newChecksumReader(reader io.ReadCloser, expected string) io.ReadCloser {
	return &checksumReader{reader: reader, hash: sha256.New(), expected: expected}
}

func (c *checksumReader) Read(p []byte) (int, error) {
	n, err := c.reader.Read(p)
	if n > 0 {
		_, _ = c.hash.Write(p[:n])
	}
	if err == io.EOF && !c.checked {
		c.checked = true
		if actual := hex.EncodeToString(c.hash.Sum(nil)); actual != c.expected {
			return n, fmt.Errorf("%w: stream checksum %s, want %s", data.ErrCorrupt, actual, c.expected)
		}
	}
	return n, err
}

func (c *checksumReader) Close() error {
	return c.reader.Close()
}

func (s *Service) markUnhealthy(ctx context.Context, shardID, shardName string) {
	markCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := s.repo.SetShardHealth(markCtx, shardID, false, s.now()); err != nil {
		slog.Error("[Service] mark shard unhealthy failed", "shard", shardName, "error", err)
	}
}

func orderDownloadReplicas(replicas []data.ReplicaWithShard) []data.ReplicaWithShard {
	out := make([]data.ReplicaWithShard, 0, len(replicas))
	for _, rep := range replicas {
		if rep.ShardEnabled {
			out = append(out, rep)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].ShardHealthy != out[j].ShardHealthy {
			return out[i].ShardHealthy
		}
		if out[i].ShardWeight != out[j].ShardWeight {
			return out[i].ShardWeight > out[j].ShardWeight
		}
		return out[i].ShardName < out[j].ShardName
	})
	return out
}

// shardDown reports whether err indicates the shard itself is unreachable or
// failing, as opposed to the file simply being absent.
func shardDown(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if errors.Is(err, shardclient.ErrNotFound) || errors.Is(err, data.ErrInvalidID) {
		return false
	}
	if errors.Is(err, shardclient.ErrUnavailable) {
		return true
	}
	var statusErr *shardclient.StatusError
	if errors.As(err, &statusErr) {
		return statusErr.StatusCode >= 500
	}
	return false
}
