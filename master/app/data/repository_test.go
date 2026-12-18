package data

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"ark/master/app/crypto"
	"ark/master/migrations"

	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestIsUniqueViolation(t *testing.T) {
	require.True(t, isUniqueViolation(&pq.Error{Code: "23505"}))
	require.False(t, isUniqueViolation(&pq.Error{Code: "23503"}))
	require.False(t, isUniqueViolation(errors.New("plain error")))
}

func withSearchPath(dsn, schema string) (string, error) {
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		u, err := url.Parse(dsn)
		if err != nil {
			return "", err
		}
		q := u.Query()
		q.Set("search_path", schema)
		u.RawQuery = q.Encode()
		return u.String(), nil
	}
	return dsn + " search_path=" + schema, nil
}

func openTestRepo(t *testing.T, opts ...RepositoryOption) *Repository {
	t.Helper()
	baseDSN := os.Getenv("TEST_DATABASE_URL")
	if baseDSN == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}

	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("rand: %v", err)
	}
	schemaName := fmt.Sprintf("test_master_%x", b)

	admin, err := sqlx.Open("postgres", baseDSN)
	require.NoError(t, err)
	ctx := context.Background()
	_, err = admin.ExecContext(ctx, "CREATE SCHEMA "+schemaName)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = admin.ExecContext(context.Background(), "DROP SCHEMA "+schemaName+" CASCADE")
		_ = admin.Close()
	})

	dsn, err := withSearchPath(baseDSN, schemaName)
	require.NoError(t, err)
	db, err := sqlx.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	repo := NewRepository(db, opts...)
	require.NoError(t, migrations.Run(ctx, db))
	return repo
}

func TestRepository_SecretEncryption(t *testing.T) {
	cipher, err := crypto.NewCipher("0123456789abcdef0123456789abcdef")
	require.NoError(t, err)
	repo := openTestRepo(t, WithSecretCipher(cipher))
	ctx := context.Background()

	const plaintext = "shard-secret-plaintext-value"
	id := NewUID().String()
	created, err := repo.CreateShard(ctx, Shard{
		ID: id, Name: "encrypted", URL: "http://localhost:9090",
		SecretKey: plaintext, Weight: 1, Enabled: true, Healthy: true,
	})
	require.NoError(t, err)
	require.Equal(t, plaintext, created.SecretKey)

	var stored string
	require.NoError(t, repo.db.GetContext(ctx, &stored, `SELECT secret_key FROM shards WHERE id = $1`, id))
	require.True(t, strings.HasPrefix(stored, crypto.Prefix))
	require.NotContains(t, stored, plaintext)

	got, err := repo.GetShard(ctx, id)
	require.NoError(t, err)
	require.Equal(t, plaintext, got.SecretKey)

	newSecret := "updated-secret-plaintext-value"
	updated, err := repo.UpdateShard(ctx, id, ShardPatch{SecretKey: &newSecret})
	require.NoError(t, err)
	require.Equal(t, newSecret, updated.SecretKey)
	require.NoError(t, repo.db.GetContext(ctx, &stored, `SELECT secret_key FROM shards WHERE id = $1`, id))
	require.True(t, strings.HasPrefix(stored, crypto.Prefix))

	upserted, err := repo.UpsertShardByName(ctx, Shard{
		ID: NewUID().String(), Name: "encrypted", URL: "http://new:9090",
		SecretKey: "upsert-secret-plaintext-value", Weight: 1, Enabled: true, Healthy: true,
	})
	require.NoError(t, err)
	require.Equal(t, "upsert-secret-plaintext-value", upserted.SecretKey)
	require.NoError(t, repo.db.GetContext(ctx, &stored, `SELECT secret_key FROM shards WHERE id = $1`, id))
	require.True(t, strings.HasPrefix(stored, crypto.Prefix))
}

func TestRepository_NoncesAndLeader(t *testing.T) {
	repo := openTestRepo(t)
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)

	ok, err := repo.UseNonce(ctx, "nonce-1", now, time.Minute)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = repo.UseNonce(ctx, "nonce-1", now.Add(30*time.Second), time.Minute)
	require.NoError(t, err)
	require.False(t, ok)
	ok, err = repo.UseNonce(ctx, "nonce-1", now.Add(2*time.Minute), time.Minute)
	require.NoError(t, err)
	require.True(t, ok)

	require.NoError(t, repo.DeleteExpiredNonces(ctx, now.Add(3*time.Minute)))
	var remaining int
	require.NoError(t, repo.db.GetContext(ctx, &remaining, `SELECT count(*) FROM request_nonces`))
	require.Equal(t, 0, remaining)

	lock, acquired, err := repo.TryAcquireLeader(ctx, 12345)
	require.NoError(t, err)
	require.True(t, acquired)
	require.NotNil(t, lock)

	_, acquired2, err := repo.TryAcquireLeader(ctx, 12345)
	require.NoError(t, err)
	require.False(t, acquired2, "second connection must not acquire the held lock")

	require.NoError(t, lock.Release(ctx))
	lock2, acquired3, err := repo.TryAcquireLeader(ctx, 12345)
	require.NoError(t, err)
	require.True(t, acquired3)
	require.NoError(t, lock2.Release(ctx))
}

func TestRepository_Shards(t *testing.T) {
	repo := openTestRepo(t)
	ctx := context.Background()

	id := NewUID().String()
	shard, err := repo.CreateShard(ctx, Shard{
		ID:        id,
		Name:      "shard1",
		URL:       "http://localhost:9090",
		SecretKey: "0123456789abcdef0123456789abcdef",
		Weight:    1,
		Enabled:   true,
		Healthy:   true,
	})
	require.NoError(t, err)
	require.Equal(t, id, shard.ID)
	require.Equal(t, "shard1", shard.Name)
	require.True(t, shard.Healthy)

	_, err = repo.CreateShard(ctx, Shard{
		ID:        NewUID().String(),
		Name:      "shard1",
		URL:       "http://localhost:9091",
		SecretKey: "0123456789abcdef0123456789abcdef",
		Weight:    1,
		Enabled:   true,
	})
	require.ErrorIs(t, err, ErrShardExists)

	list, err := repo.ListShards(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)

	page, total, err := repo.ListShardsPage(ctx, 10, 0)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, page, 1)

	seen := time.Now().Truncate(time.Second)
	require.NoError(t, repo.SetShardHealth(ctx, id, false, seen))
	got, err := repo.GetShard(ctx, id)
	require.NoError(t, err)
	require.False(t, got.Healthy)
	require.Nil(t, got.LastSeen)

	require.NoError(t, repo.SetShardHealth(ctx, id, true, seen))
	got, err = repo.GetShard(ctx, id)
	require.NoError(t, err)
	require.True(t, got.Healthy)
	require.NotNil(t, got.LastSeen)

	newURL := "http://new-host:9090"
	newWeight := 3
	newEnabled := false
	updated, err := repo.UpdateShard(ctx, id, ShardPatch{
		URL:     &newURL,
		Weight:  &newWeight,
		Enabled: &newEnabled,
	})
	require.NoError(t, err)
	require.Equal(t, newURL, updated.URL)
	require.Equal(t, newWeight, updated.Weight)
	require.False(t, updated.Enabled)

	upserted, err := repo.UpsertShardByName(ctx, Shard{
		ID:        NewUID().String(),
		Name:      "shard1",
		URL:       "http://upserted:9090",
		SecretKey: "fedcba9876543210fedcba9876543210",
		Weight:    2,
		Enabled:   true,
	})
	require.NoError(t, err)
	require.Equal(t, id, upserted.ID)
	require.Equal(t, "http://upserted:9090", upserted.URL)
	require.True(t, upserted.Healthy)

	inserted, err := repo.UpsertShardByName(ctx, Shard{
		ID:        NewUID().String(),
		Name:      "shard2",
		URL:       "http://localhost:9091",
		SecretKey: "0123456789abcdef0123456789abcdef",
		Weight:    1,
		Enabled:   true,
		Healthy:   true,
	})
	require.NoError(t, err)
	require.Equal(t, "shard2", inserted.Name)

	require.NoError(t, repo.DeleteShard(ctx, inserted.ID))
	_, err = repo.GetShard(ctx, inserted.ID)
	require.ErrorIs(t, err, ErrNotFound)
	require.ErrorIs(t, repo.DeleteShard(ctx, inserted.ID), ErrNotFound)
}

func TestRepository_FilesAndReplicas(t *testing.T) {
	repo := openTestRepo(t)
	ctx := context.Background()

	shard1, err := repo.CreateShard(ctx, Shard{
		ID: NewUID().String(), Name: "shard1", URL: "http://s1:9090",
		SecretKey: "0123456789abcdef0123456789abcdef", Weight: 1, Enabled: true, Healthy: true,
	})
	require.NoError(t, err)
	shard2, err := repo.CreateShard(ctx, Shard{
		ID: NewUID().String(), Name: "shard2", URL: "http://s2:9090",
		SecretKey: "0123456789abcdef0123456789abcdef", Weight: 1, Enabled: true, Healthy: true,
	})
	require.NoError(t, err)

	fileID := NewUID()
	checksum := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	replicas := []Replica{
		{FileID: fileID, ShardID: shard1.ID, ShardFileID: NewUID()},
		{FileID: fileID, ShardID: shard2.ID, ShardFileID: NewUID()},
	}
	file, err := repo.CreateFile(ctx, File{
		ID:          fileID,
		Name:        "note.txt",
		ContentType: "text/plain",
		Size:        5,
		Checksum:    checksum,
	}, replicas)
	require.NoError(t, err)
	require.False(t, file.CreatedAt.IsZero())

	got, err := repo.GetFile(ctx, fileID)
	require.NoError(t, err)
	require.Equal(t, file.Name, got.Name)
	require.Equal(t, file.Size, got.Size)
	require.Equal(t, checksum, got.Checksum)

	reps, err := repo.GetFileReplicas(ctx, fileID)
	require.NoError(t, err)
	require.Len(t, reps, 2)
	require.Equal(t, "shard1", reps[0].ShardName)
	require.Equal(t, "shard2", reps[1].ShardName)
	require.True(t, reps[0].ShardEnabled)
	require.True(t, reps[0].ShardHealthy)

	require.NoError(t, repo.DeleteFile(ctx, fileID))
	_, err = repo.GetFile(ctx, fileID)
	require.ErrorIs(t, err, ErrNotFound)
	require.ErrorIs(t, repo.DeleteFile(ctx, fileID), ErrNotFound)

	fileID2 := NewUID()
	_, err = repo.CreateFile(ctx, File{
		ID:          fileID2,
		Name:        "repair.txt",
		ContentType: "text/plain",
		Size:        3,
		Checksum:    checksum,
	}, []Replica{{FileID: fileID2, ShardID: shard1.ID, ShardFileID: NewUID()}})
	require.NoError(t, err)

	needRepair, err := repo.ListFilesForRepair(ctx, 2, 10)
	require.NoError(t, err)
	require.Len(t, needRepair, 1)
	require.Equal(t, fileID2, needRepair[0].ID)

	added, err := repo.AddReplica(ctx, Replica{FileID: fileID2, ShardID: shard2.ID, ShardFileID: NewUID()})
	require.NoError(t, err)
	require.True(t, added)
	added, err = repo.AddReplica(ctx, Replica{FileID: fileID2, ShardID: shard2.ID, ShardFileID: NewUID()})
	require.NoError(t, err)
	require.False(t, added)
	_, err = repo.AddReplica(ctx, Replica{FileID: "bad", ShardID: shard2.ID, ShardFileID: NewUID()})
	require.ErrorIs(t, err, ErrInvalidID)

	needRepair, err = repo.ListFilesForRepair(ctx, 2, 10)
	require.NoError(t, err)
	require.Empty(t, needRepair)

	_, err = repo.CreateFile(ctx, File{ID: fileID2, Name: "dup", ContentType: "text/plain", Size: 1}, replicas)
	require.ErrorIs(t, err, ErrDuplicateID)

	_, err = repo.CreateFile(ctx, File{ID: "bad"}, replicas)
	require.ErrorIs(t, err, ErrInvalidID)
	_, err = repo.CreateFile(ctx, File{ID: NewUID()}, nil)
	require.Error(t, err)

	_, err = repo.GetFile(ctx, NewUID())
	require.ErrorIs(t, err, ErrNotFound)
	_, err = repo.GetFile(ctx, "bad")
	require.ErrorIs(t, err, ErrInvalidID)

	require.ErrorIs(t, repo.DeleteShard(ctx, shard1.ID), ErrShardInUse)
	require.ErrorIs(t, repo.SetShardHealth(ctx, "bad", true, time.Now()), ErrNotFound)
}
