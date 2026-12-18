package service

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"ark/master/app/config"
	"ark/master/app/data"
	"ark/master/app/security"
)

const maxShardNameLength = 128

// RegisterShardParams describes a new shard registration.
type RegisterShardParams struct {
	Name      string
	URL       string
	SecretKey string
	Weight    int
	Enabled   *bool
}

// RegisterShard validates and stores a new shard.
func (s *Service) RegisterShard(ctx context.Context, p RegisterShardParams) (data.Shard, error) {
	name, rawURL, secret, weight, enabled, err := normalizeShardParams(p)
	if err != nil {
		return data.Shard{}, err
	}
	return s.repo.CreateShard(ctx, data.Shard{
		ID:        data.NewUID().String(),
		Name:      name,
		URL:       rawURL,
		SecretKey: secret,
		Weight:    weight,
		Enabled:   enabled,
		Healthy:   true,
	})
}

// SyncShard upserts a shard declared in the master config file, preserving the
// existing shard ID and health state when the name already exists.
func (s *Service) SyncShard(ctx context.Context, sc config.ShardConfig) (data.Shard, error) {
	enabled := true
	if sc.Enabled != nil {
		enabled = *sc.Enabled
	}
	name, rawURL, secret, weight, enabled, err := normalizeShardParams(RegisterShardParams{
		Name:      sc.Name,
		URL:       sc.URL,
		SecretKey: sc.SecretKey,
		Weight:    sc.Weight,
		Enabled:   &enabled,
	})
	if err != nil {
		return data.Shard{}, err
	}
	return s.repo.UpsertShardByName(ctx, data.Shard{
		ID:        data.NewUID().String(),
		Name:      name,
		URL:       rawURL,
		SecretKey: secret,
		Weight:    weight,
		Enabled:   enabled,
		Healthy:   true,
	})
}

// ListShards returns one page of registered shards and the total count.
func (s *Service) ListShards(ctx context.Context, limit, offset int) ([]data.Shard, int64, error) {
	if limit <= 0 {
		limit = DefaultShardPageLimit
	}
	if limit > MaxShardPageLimit {
		limit = MaxShardPageLimit
	}
	if offset < 0 {
		offset = 0
	}
	return s.repo.ListShardsPage(ctx, limit, offset)
}

// GetShard returns a shard by ID.
func (s *Service) GetShard(ctx context.Context, id string) (data.Shard, error) {
	if _, err := data.ParseUID(id); err != nil {
		return data.Shard{}, err
	}
	return s.repo.GetShard(ctx, id)
}

// UpdateShard validates patch fields and updates the shard.
func (s *Service) UpdateShard(ctx context.Context, id string, patch data.ShardPatch) (data.Shard, error) {
	if _, err := data.ParseUID(id); err != nil {
		return data.Shard{}, err
	}
	if patch.URL != nil {
		normalized, err := normalizeShardURL(*patch.URL)
		if err != nil {
			return data.Shard{}, fmt.Errorf("%w: %v", ErrInvalidShard, err)
		}
		patch.URL = &normalized
	}
	if patch.SecretKey != nil && len(*patch.SecretKey) < security.MinKeyLength {
		return data.Shard{}, fmt.Errorf("%w: secret_key must be at least %d bytes", ErrInvalidShard, security.MinKeyLength)
	}
	if patch.Weight != nil && *patch.Weight <= 0 {
		return data.Shard{}, fmt.Errorf("%w: weight must be greater than 0", ErrInvalidShard)
	}
	return s.repo.UpdateShard(ctx, id, patch)
}

// DeleteShard removes a shard that has no replicas.
func (s *Service) DeleteShard(ctx context.Context, id string) error {
	if _, err := data.ParseUID(id); err != nil {
		return err
	}
	return s.repo.DeleteShard(ctx, id)
}

func normalizeShardParams(p RegisterShardParams) (name, rawURL, secret string, weight int, enabled bool, err error) {
	name = strings.TrimSpace(p.Name)
	if name == "" {
		return "", "", "", 0, false, fmt.Errorf("%w: name is empty", ErrInvalidShard)
	}
	if len(name) > maxShardNameLength {
		return "", "", "", 0, false, fmt.Errorf("%w: name is too long", ErrInvalidShard)
	}
	rawURL, err = normalizeShardURL(p.URL)
	if err != nil {
		return "", "", "", 0, false, fmt.Errorf("%w: %v", ErrInvalidShard, err)
	}
	if len(p.SecretKey) < security.MinKeyLength {
		return "", "", "", 0, false, fmt.Errorf("%w: secret_key must be at least %d bytes", ErrInvalidShard, security.MinKeyLength)
	}
	weight = p.Weight
	if weight == 0 {
		weight = 1
	}
	if weight < 0 {
		return "", "", "", 0, false, fmt.Errorf("%w: weight must be greater than 0", ErrInvalidShard)
	}
	enabled = true
	if p.Enabled != nil {
		enabled = *p.Enabled
	}
	return name, rawURL, p.SecretKey, weight, enabled, nil
}

func normalizeShardURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("invalid url %q", raw)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("url must not contain query or fragment: %q", raw)
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u.String(), nil
}
