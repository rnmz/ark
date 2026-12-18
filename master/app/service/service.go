package service

import (
	"context"
	"errors"
	"time"

	"ark/master/app/data"
	"ark/master/app/diskspace"
	"ark/master/app/metrics"
	"ark/master/app/shardclient"
)

var (
	// ErrInvalidShard is returned when shard registration or update parameters are invalid.
	ErrInvalidShard = errors.New("invalid shard")
	// ErrNoShards is returned when no enabled healthy shards are available.
	ErrNoShards = errors.New("no healthy shards available")
	// ErrUploadFailed is returned when uploading to every selected shard failed.
	ErrUploadFailed = errors.New("upload failed on all shards")
	// ErrNoReplicas is returned when a file has no enabled replicas.
	ErrNoReplicas = errors.New("file has no available replicas")
	// ErrDownloadFailed is returned when downloading from every replica failed.
	ErrDownloadFailed = errors.New("download failed on all replicas")
	// ErrNoSpace is returned when the master temp filesystem is below the configured reserve.
	ErrNoSpace = errors.New("insufficient temp storage")
)

// Repository is the persistence contract required by Service.
type Repository interface {
	CreateShard(ctx context.Context, s data.Shard) (data.Shard, error)
	UpsertShardByName(ctx context.Context, s data.Shard) (data.Shard, error)
	ListShards(ctx context.Context) ([]data.Shard, error)
	ListShardsPage(ctx context.Context, limit, offset int) ([]data.Shard, int64, error)
	GetShard(ctx context.Context, id string) (data.Shard, error)
	UpdateShard(ctx context.Context, id string, patch data.ShardPatch) (data.Shard, error)
	DeleteShard(ctx context.Context, id string) error
	SetShardHealth(ctx context.Context, id string, healthy bool, seen time.Time) error
	CreateFile(ctx context.Context, file data.File, replicas []data.Replica) (data.File, error)
	GetFile(ctx context.Context, id data.UID) (data.File, error)
	DeleteFile(ctx context.Context, id data.UID) error
	GetFileReplicas(ctx context.Context, id data.UID) ([]data.ReplicaWithShard, error)
	ListFilesForRepair(ctx context.Context, minHealthy, limit int) ([]data.File, error)
	AddReplica(ctx context.Context, rep data.Replica) (bool, error)
	UseNonce(ctx context.Context, nonce string, now time.Time, ttl time.Duration) (bool, error)
	DeleteExpiredNonces(ctx context.Context, now time.Time) error
	TryAcquireLeader(ctx context.Context, key int64) (data.LeaderLock, bool, error)
}

// ShardClient is the shard HTTP client contract required by Service.
type ShardClient interface {
	Ping(ctx context.Context, target shardclient.Target) error
	Upload(ctx context.Context, target shardclient.Target, in shardclient.UploadRequest) (data.UID, error)
	Download(ctx context.Context, target shardclient.Target, id data.UID) (*shardclient.DownloadResponse, error)
	Delete(ctx context.Context, target shardclient.Target, id data.UID) error
}

const (
	// DefaultShardPageLimit is the default page size for GET /shards.
	DefaultShardPageLimit = 50
	// MaxShardPageLimit is the largest accepted page size for GET /shards.
	MaxShardPageLimit  = 200
	defaultRepairBatch = 100
)

// Service coordinates shard selection, replication, failover, and health checks.
type Service struct {
	repo              Repository
	client            ShardClient
	replicationFactor int
	repairBatch       int
	tempDir           string
	minFreeBytes      uint64
	freeSpace         func(string) (uint64, error)
	metrics           *metrics.Metrics
	now               func() time.Time
}

type Options struct {
	ReplicationFactor int
	RepairBatch       int
	TempDir           string
	MinFreeBytes      uint64
	FreeSpace         func(dir string) (uint64, error)
	Metrics           *metrics.Metrics
	Now               func() time.Time
}

func New(repo Repository, client ShardClient, opts Options) *Service {
	factor := opts.ReplicationFactor
	if factor <= 0 {
		factor = 2
	}
	batch := opts.RepairBatch
	if batch <= 0 {
		batch = defaultRepairBatch
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	freeSpace := opts.FreeSpace
	if freeSpace == nil {
		freeSpace = diskspace.Available
	}
	return &Service{
		repo:              repo,
		client:            client,
		replicationFactor: factor,
		repairBatch:       batch,
		tempDir:           opts.TempDir,
		minFreeBytes:      opts.MinFreeBytes,
		freeSpace:         freeSpace,
		metrics:           opts.Metrics,
		now:               now,
	}
}

func targetOf(s data.Shard) shardclient.Target {
	return shardclient.Target{URL: s.URL, SecretKey: s.SecretKey}
}

// UseNonce records a request nonce in the shared store and reports whether it
// was previously unused.
func (s *Service) UseNonce(ctx context.Context, nonce string, now time.Time, ttl time.Duration) (bool, error) {
	return s.repo.UseNonce(ctx, nonce, now, ttl)
}

func (s *Service) count(metric string, labels map[string]string) {
	if s.metrics != nil {
		s.metrics.Inc(metric, labels)
	}
}
