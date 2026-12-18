package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ark/master/app/config"
	"ark/master/app/data"
	"ark/master/app/shardclient"

	"github.com/stretchr/testify/require"
)

type fakeRepo struct {
	createShard     func(ctx context.Context, s data.Shard) (data.Shard, error)
	upsertShard     func(ctx context.Context, s data.Shard) (data.Shard, error)
	listShards      func(ctx context.Context) ([]data.Shard, error)
	listShardsPage  func(ctx context.Context, limit, offset int) ([]data.Shard, int64, error)
	getShard        func(ctx context.Context, id string) (data.Shard, error)
	updateShard     func(ctx context.Context, id string, patch data.ShardPatch) (data.Shard, error)
	deleteShard     func(ctx context.Context, id string) error
	setShardHealth  func(ctx context.Context, id string, healthy bool, seen time.Time) error
	createFile      func(ctx context.Context, file data.File, replicas []data.Replica) (data.File, error)
	getFile         func(ctx context.Context, id data.UID) (data.File, error)
	deleteFile      func(ctx context.Context, id data.UID) error
	getFileReplicas func(ctx context.Context, id data.UID) ([]data.ReplicaWithShard, error)
	listForRepair   func(ctx context.Context, minHealthy, limit int) ([]data.File, error)
	addReplica      func(ctx context.Context, rep data.Replica) (bool, error)
	useNonce        func(ctx context.Context, nonce string, now time.Time, ttl time.Duration) (bool, error)
	deleteNonces    func(ctx context.Context, now time.Time) error
	tryLeader       func(ctx context.Context, key int64) (data.LeaderLock, bool, error)
}

func (f *fakeRepo) CreateShard(ctx context.Context, s data.Shard) (data.Shard, error) {
	if f.createShard != nil {
		return f.createShard(ctx, s)
	}
	return data.Shard{}, errors.New("unexpected CreateShard")
}

func (f *fakeRepo) UpsertShardByName(ctx context.Context, s data.Shard) (data.Shard, error) {
	if f.upsertShard != nil {
		return f.upsertShard(ctx, s)
	}
	return data.Shard{}, errors.New("unexpected UpsertShardByName")
}

func (f *fakeRepo) ListShards(ctx context.Context) ([]data.Shard, error) {
	if f.listShards != nil {
		return f.listShards(ctx)
	}
	return nil, nil
}

func (f *fakeRepo) ListShardsPage(ctx context.Context, limit, offset int) ([]data.Shard, int64, error) {
	if f.listShardsPage != nil {
		return f.listShardsPage(ctx, limit, offset)
	}
	return nil, 0, nil
}

func (f *fakeRepo) GetShard(ctx context.Context, id string) (data.Shard, error) {
	if f.getShard != nil {
		return f.getShard(ctx, id)
	}
	return data.Shard{}, errors.New("unexpected GetShard")
}

func (f *fakeRepo) UpdateShard(ctx context.Context, id string, patch data.ShardPatch) (data.Shard, error) {
	if f.updateShard != nil {
		return f.updateShard(ctx, id, patch)
	}
	return data.Shard{}, errors.New("unexpected UpdateShard")
}

func (f *fakeRepo) DeleteShard(ctx context.Context, id string) error {
	if f.deleteShard != nil {
		return f.deleteShard(ctx, id)
	}
	return errors.New("unexpected DeleteShard")
}

func (f *fakeRepo) SetShardHealth(ctx context.Context, id string, healthy bool, seen time.Time) error {
	if f.setShardHealth != nil {
		return f.setShardHealth(ctx, id, healthy, seen)
	}
	return nil
}

func (f *fakeRepo) CreateFile(ctx context.Context, file data.File, replicas []data.Replica) (data.File, error) {
	if f.createFile != nil {
		return f.createFile(ctx, file, replicas)
	}
	return file, nil
}

func (f *fakeRepo) GetFile(ctx context.Context, id data.UID) (data.File, error) {
	if f.getFile != nil {
		return f.getFile(ctx, id)
	}
	return data.File{}, errors.New("unexpected GetFile")
}

func (f *fakeRepo) DeleteFile(ctx context.Context, id data.UID) error {
	if f.deleteFile != nil {
		return f.deleteFile(ctx, id)
	}
	return errors.New("unexpected DeleteFile")
}

func (f *fakeRepo) GetFileReplicas(ctx context.Context, id data.UID) ([]data.ReplicaWithShard, error) {
	if f.getFileReplicas != nil {
		return f.getFileReplicas(ctx, id)
	}
	return nil, nil
}

func (f *fakeRepo) ListFilesForRepair(ctx context.Context, minHealthy, limit int) ([]data.File, error) {
	if f.listForRepair != nil {
		return f.listForRepair(ctx, minHealthy, limit)
	}
	return nil, nil
}

func (f *fakeRepo) AddReplica(ctx context.Context, rep data.Replica) (bool, error) {
	if f.addReplica != nil {
		return f.addReplica(ctx, rep)
	}
	return false, errors.New("unexpected AddReplica")
}

func (f *fakeRepo) UseNonce(ctx context.Context, nonce string, now time.Time, ttl time.Duration) (bool, error) {
	if f.useNonce != nil {
		return f.useNonce(ctx, nonce, now, ttl)
	}
	return true, nil
}

func (f *fakeRepo) DeleteExpiredNonces(ctx context.Context, now time.Time) error {
	if f.deleteNonces != nil {
		return f.deleteNonces(ctx, now)
	}
	return nil
}

func (f *fakeRepo) TryAcquireLeader(ctx context.Context, key int64) (data.LeaderLock, bool, error) {
	if f.tryLeader != nil {
		return f.tryLeader(ctx, key)
	}
	return nil, false, nil
}

type fakeClient struct {
	ping     func(ctx context.Context, target shardclient.Target) error
	upload   func(ctx context.Context, target shardclient.Target, in shardclient.UploadRequest) (data.UID, error)
	download func(ctx context.Context, target shardclient.Target, id data.UID) (*shardclient.DownloadResponse, error)
	remove   func(ctx context.Context, target shardclient.Target, id data.UID) error
}

func (f *fakeClient) Ping(ctx context.Context, target shardclient.Target) error {
	if f.ping != nil {
		return f.ping(ctx, target)
	}
	return nil
}

func (f *fakeClient) Upload(ctx context.Context, target shardclient.Target, in shardclient.UploadRequest) (data.UID, error) {
	if f.upload != nil {
		return f.upload(ctx, target, in)
	}
	return "", errors.New("unexpected Upload")
}

func (f *fakeClient) Download(ctx context.Context, target shardclient.Target, id data.UID) (*shardclient.DownloadResponse, error) {
	if f.download != nil {
		return f.download(ctx, target, id)
	}
	return nil, errors.New("unexpected Download")
}

func (f *fakeClient) Delete(ctx context.Context, target shardclient.Target, id data.UID) error {
	if f.remove != nil {
		return f.remove(ctx, target, id)
	}
	return errors.New("unexpected Delete")
}

func testShard(name string) data.Shard {
	return data.Shard{
		ID:        data.NewUID().String(),
		Name:      name,
		URL:       "http://" + name + ":9090",
		SecretKey: "0123456789abcdef0123456789abcdef",
		Weight:    1,
		Enabled:   true,
		Healthy:   true,
	}
}

type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }

func readUploadRequest(in shardclient.UploadRequest) ([]byte, error) {
	body, err := io.ReadAll(in.Body)
	if err != nil {
		return nil, err
	}
	if in.Size != int64(len(body)) {
		return nil, fmt.Errorf("size = %d, want %d", len(body), in.Size)
	}
	sum := sha256.Sum256(body)
	if in.BodySHA256 != hex.EncodeToString(sum[:]) {
		return nil, errors.New("body sha256 mismatch")
	}
	return body, nil
}

func parseMultipartFile(t *testing.T, body []byte, contentType string) (string, string, []byte) {
	t.Helper()
	mediaType, params, err := mime.ParseMediaType(contentType)
	require.NoError(t, err)
	require.Equal(t, "multipart/form-data", mediaType)
	mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	form, err := mr.ReadForm(1 << 20)
	require.NoError(t, err)
	files := form.File["file"]
	require.Len(t, files, 1)
	part, err := files[0].Open()
	require.NoError(t, err)
	defer part.Close()
	content, err := io.ReadAll(part)
	require.NoError(t, err)
	return files[0].Filename, files[0].Header.Get("Content-Type"), content
}

func TestService_Upload(t *testing.T) {
	t.Run("success replicates to factor shards", func(t *testing.T) {
		s1, s2, s3 := testShard("shard1"), testShard("shard2"), testShard("shard3")
		unhealthy := testShard("shard4")
		unhealthy.Healthy = false
		disabled := testShard("shard5")
		disabled.Enabled = false

		shardIDs := map[string]data.UID{
			s1.URL: data.NewUID(),
			s2.URL: data.NewUID(),
			s3.URL: data.NewUID(),
		}
		var mu sync.Mutex
		var targets []string
		var uploadedBodies [][]byte
		var savedFile data.File
		var savedReplicas []data.Replica

		repo := &fakeRepo{
			listShards: func(context.Context) ([]data.Shard, error) {
				return []data.Shard{s1, s2, s3, unhealthy, disabled}, nil
			},
			createFile: func(_ context.Context, file data.File, replicas []data.Replica) (data.File, error) {
				savedFile = file
				savedReplicas = replicas
				return file, nil
			},
		}
		client := &fakeClient{
			upload: func(_ context.Context, target shardclient.Target, in shardclient.UploadRequest) (data.UID, error) {
				body, err := readUploadRequest(in)
				if err != nil {
					return "", err
				}
				mu.Lock()
				targets = append(targets, target.URL)
				uploadedBodies = append(uploadedBodies, body)
				mu.Unlock()
				return shardIDs[target.URL], nil
			},
		}
		svc := New(repo, client, Options{ReplicationFactor: 2, TempDir: t.TempDir()})

		file, err := svc.Upload(t.Context(), UploadParams{
			Name:        "note.txt",
			ContentType: "text/plain",
			Ext:         ".txt",
		}, strings.NewReader("hello ark"))
		require.NoError(t, err)
		require.True(t, file.ID.Valid())
		require.Equal(t, "note.txt", file.Name)
		require.Equal(t, "text/plain", file.ContentType)
		require.Equal(t, int64(len("hello ark")), file.Size)
		require.Len(t, targets, 2)
		require.ElementsMatch(t, []string{s1.URL, s2.URL}, targets)
		require.Len(t, uploadedBodies, 2)
		for i := range uploadedBodies {
			require.NotNil(t, uploadedBodies[i])
		}

		require.Equal(t, file.ID, savedFile.ID)
		require.Equal(t, int64(len("hello ark")), savedFile.Size)
		sum := sha256.Sum256([]byte("hello ark"))
		require.Equal(t, hex.EncodeToString(sum[:]), savedFile.Checksum)
		require.Len(t, savedReplicas, 2)
		seenShards := map[string]bool{}
		for _, rep := range savedReplicas {
			require.Equal(t, file.ID, rep.FileID)
			require.True(t, rep.ShardFileID.Valid())
			seenShards[rep.ShardID] = true
		}
		require.True(t, seenShards[s1.ID])
		require.True(t, seenShards[s2.ID])
	})

	t.Run("body is valid multipart", func(t *testing.T) {
		s1 := testShard("shard1")
		var captured shardclient.UploadRequest
		var capturedBody []byte
		repo := &fakeRepo{
			listShards: func(context.Context) ([]data.Shard, error) {
				return []data.Shard{s1}, nil
			},
		}
		client := &fakeClient{
			upload: func(_ context.Context, _ shardclient.Target, in shardclient.UploadRequest) (data.UID, error) {
				body, err := readUploadRequest(in)
				if err != nil {
					return "", err
				}
				captured = in
				capturedBody = body
				return data.NewUID(), nil
			},
		}
		svc := New(repo, client, Options{ReplicationFactor: 2, TempDir: t.TempDir()})

		_, err := svc.Upload(t.Context(), UploadParams{
			Name:        `my "file".txt`,
			ContentType: "text/plain",
			Ext:         ".txt",
		}, strings.NewReader("payload"))
		require.NoError(t, err)

		filename, partContentType, content := parseMultipartFile(t, capturedBody, captured.MultipartContentType)
		require.Equal(t, `my "file".txt`, filename)
		require.Equal(t, "text/plain", partContentType)
		require.Equal(t, []byte("payload"), content)
	})

	t.Run("partial failure succeeds", func(t *testing.T) {
		s1, s2 := testShard("shard1"), testShard("shard2")
		shard2ID := data.NewUID()
		repo := &fakeRepo{
			listShards: func(context.Context) ([]data.Shard, error) {
				return []data.Shard{s1, s2}, nil
			},
		}
		client := &fakeClient{
			upload: func(_ context.Context, target shardclient.Target, in shardclient.UploadRequest) (data.UID, error) {
				if _, err := readUploadRequest(in); err != nil {
					return "", err
				}
				if target.URL == s1.URL {
					return "", errors.New("shard1 is down")
				}
				return shard2ID, nil
			},
		}
		svc := New(repo, client, Options{ReplicationFactor: 2, TempDir: t.TempDir()})

		file, err := svc.Upload(t.Context(), UploadParams{Name: "a.txt", Ext: ".txt"}, strings.NewReader("x"))
		require.NoError(t, err)
		require.True(t, file.ID.Valid())
	})

	t.Run("all shards fail", func(t *testing.T) {
		s1, s2 := testShard("shard1"), testShard("shard2")
		repo := &fakeRepo{
			listShards: func(context.Context) ([]data.Shard, error) {
				return []data.Shard{s1, s2}, nil
			},
		}
		client := &fakeClient{
			upload: func(_ context.Context, _ shardclient.Target, in shardclient.UploadRequest) (data.UID, error) {
				if _, err := readUploadRequest(in); err != nil {
					return "", err
				}
				return "", errors.New("boom")
			},
		}
		svc := New(repo, client, Options{ReplicationFactor: 2, TempDir: t.TempDir()})

		_, err := svc.Upload(t.Context(), UploadParams{Ext: ".txt"}, strings.NewReader("x"))
		require.ErrorIs(t, err, ErrUploadFailed)
	})

	t.Run("no healthy shards", func(t *testing.T) {
		unhealthy := testShard("shard1")
		unhealthy.Healthy = false
		disabled := testShard("shard2")
		disabled.Enabled = false
		repo := &fakeRepo{
			listShards: func(context.Context) ([]data.Shard, error) {
				return []data.Shard{unhealthy, disabled}, nil
			},
		}
		svc := New(repo, &fakeClient{}, Options{TempDir: t.TempDir()})

		_, err := svc.Upload(t.Context(), UploadParams{Ext: ".txt"}, strings.NewReader("x"))
		require.ErrorIs(t, err, ErrNoShards)
	})

	t.Run("invalid extension", func(t *testing.T) {
		svc := New(&fakeRepo{}, &fakeClient{}, Options{TempDir: t.TempDir()})
		_, err := svc.Upload(t.Context(), UploadParams{Ext: "bad"}, strings.NewReader("x"))
		require.ErrorIs(t, err, data.ErrBadExt)
	})

	t.Run("read error", func(t *testing.T) {
		svc := New(&fakeRepo{}, &fakeClient{}, Options{TempDir: t.TempDir()})
		_, err := svc.Upload(t.Context(), UploadParams{Ext: ".txt"}, errReader{err: errors.New("read failed")})
		require.Error(t, err)
	})

	t.Run("list shards error", func(t *testing.T) {
		repo := &fakeRepo{
			listShards: func(context.Context) ([]data.Shard, error) {
				return nil, errors.New("db down")
			},
		}
		svc := New(repo, &fakeClient{}, Options{TempDir: t.TempDir()})
		_, err := svc.Upload(t.Context(), UploadParams{Ext: ".txt"}, strings.NewReader("x"))
		require.ErrorContains(t, err, "db down")
	})

	t.Run("metadata error", func(t *testing.T) {
		s1 := testShard("shard1")
		repo := &fakeRepo{
			listShards: func(context.Context) ([]data.Shard, error) {
				return []data.Shard{s1}, nil
			},
			createFile: func(context.Context, data.File, []data.Replica) (data.File, error) {
				return data.File{}, errors.New("insert failed")
			},
		}
		client := &fakeClient{
			upload: func(_ context.Context, _ shardclient.Target, in shardclient.UploadRequest) (data.UID, error) {
				if _, err := readUploadRequest(in); err != nil {
					return "", err
				}
				return data.NewUID(), nil
			},
		}
		svc := New(repo, client, Options{TempDir: t.TempDir()})
		_, err := svc.Upload(t.Context(), UploadParams{Ext: ".txt"}, strings.NewReader("x"))
		require.ErrorContains(t, err, "insert failed")
	})
}

func TestSelectUploadShards(t *testing.T) {
	a := testShard("a")
	a.ReplicaCount = 10
	a.Weight = 1
	b := testShard("b")
	b.ReplicaCount = 1
	b.Weight = 1
	c := testShard("c")
	c.ReplicaCount = 5
	c.Weight = 10
	unhealthy := testShard("d")
	unhealthy.Healthy = false

	got := selectUploadShards([]data.Shard{a, b, c, unhealthy}, 2)
	require.Len(t, got, 2)
	require.Equal(t, "c", got[0].Name)
	require.Equal(t, "b", got[1].Name)

	got = selectUploadShards([]data.Shard{a, b, c}, 10)
	require.Len(t, got, 3)

	require.Empty(t, selectUploadShards([]data.Shard{unhealthy}, 2))
}

func TestService_Open(t *testing.T) {
	fileID := data.NewUID()
	file := data.File{ID: fileID, Name: "note.txt", ContentType: "text/plain", Size: 4}
	shardFileID := data.NewUID()

	replicaFor := func(shard data.Shard, id data.UID) data.ReplicaWithShard {
		return data.ReplicaWithShard{
			FileID:         fileID,
			ShardID:        shard.ID,
			ShardFileID:    id,
			ShardName:      shard.Name,
			ShardURL:       shard.URL,
			ShardSecretKey: shard.SecretKey,
			ShardWeight:    shard.Weight,
			ShardEnabled:   shard.Enabled,
			ShardHealthy:   shard.Healthy,
		}
	}

	t.Run("success", func(t *testing.T) {
		s1 := testShard("shard1")
		repo := &fakeRepo{
			getFile: func(context.Context, data.UID) (data.File, error) {
				return file, nil
			},
			getFileReplicas: func(context.Context, data.UID) ([]data.ReplicaWithShard, error) {
				return []data.ReplicaWithShard{replicaFor(s1, shardFileID)}, nil
			},
		}
		var gotTarget shardclient.Target
		var gotID data.UID
		client := &fakeClient{
			download: func(_ context.Context, target shardclient.Target, id data.UID) (*shardclient.DownloadResponse, error) {
				gotTarget = target
				gotID = id
				return &shardclient.DownloadResponse{Body: io.NopCloser(strings.NewReader("data"))}, nil
			},
		}
		svc := New(repo, client, Options{})

		dl, err := svc.Open(t.Context(), fileID)
		require.NoError(t, err)
		defer dl.Body.Close()
		require.Equal(t, file, dl.File)
		body, err := io.ReadAll(dl.Body)
		require.NoError(t, err)
		require.Equal(t, "data", string(body))
		require.Equal(t, s1.URL, gotTarget.URL)
		require.Equal(t, s1.SecretKey, gotTarget.SecretKey)
		require.Equal(t, shardFileID, gotID)
	})

	t.Run("failover marks unreachable shard unhealthy", func(t *testing.T) {
		s1, s2 := testShard("shard1"), testShard("shard2")
		s1File, s2File := data.NewUID(), data.NewUID()
		var marked []string
		repo := &fakeRepo{
			getFile: func(context.Context, data.UID) (data.File, error) {
				return file, nil
			},
			getFileReplicas: func(context.Context, data.UID) ([]data.ReplicaWithShard, error) {
				return []data.ReplicaWithShard{
					replicaFor(s1, s1File),
					replicaFor(s2, s2File),
				}, nil
			},
			setShardHealth: func(_ context.Context, id string, healthy bool, _ time.Time) error {
				require.False(t, healthy)
				marked = append(marked, id)
				return nil
			},
		}
		client := &fakeClient{
			download: func(_ context.Context, target shardclient.Target, _ data.UID) (*shardclient.DownloadResponse, error) {
				if target.URL == s1.URL {
					return nil, shardclient.ErrUnavailable
				}
				return &shardclient.DownloadResponse{Body: io.NopCloser(strings.NewReader("from-shard2"))}, nil
			},
		}
		svc := New(repo, client, Options{})

		dl, err := svc.Open(t.Context(), fileID)
		require.NoError(t, err)
		defer dl.Body.Close()
		body, err := io.ReadAll(dl.Body)
		require.NoError(t, err)
		require.Equal(t, "from-shard2", string(body))
		require.Equal(t, []string{s1.ID}, marked)
	})

	t.Run("prefers healthy enabled replicas", func(t *testing.T) {
		disabled := testShard("shard1")
		disabled.Enabled = false
		unhealthy := testShard("shard2")
		unhealthy.Healthy = false
		healthy := testShard("shard3")
		var calls []string
		repo := &fakeRepo{
			getFile: func(context.Context, data.UID) (data.File, error) {
				return file, nil
			},
			getFileReplicas: func(context.Context, data.UID) ([]data.ReplicaWithShard, error) {
				return []data.ReplicaWithShard{
					replicaFor(disabled, data.NewUID()),
					replicaFor(unhealthy, data.NewUID()),
					replicaFor(healthy, data.NewUID()),
				}, nil
			},
		}
		client := &fakeClient{
			download: func(_ context.Context, target shardclient.Target, _ data.UID) (*shardclient.DownloadResponse, error) {
				calls = append(calls, target.URL)
				return &shardclient.DownloadResponse{Body: io.NopCloser(strings.NewReader("ok"))}, nil
			},
		}
		svc := New(repo, client, Options{})

		dl, err := svc.Open(t.Context(), fileID)
		require.NoError(t, err)
		_ = dl.Body.Close()
		require.Equal(t, []string{healthy.URL}, calls)
	})

	t.Run("not found", func(t *testing.T) {
		repo := &fakeRepo{
			getFile: func(context.Context, data.UID) (data.File, error) {
				return data.File{}, data.ErrNotFound
			},
		}
		svc := New(repo, &fakeClient{}, Options{})
		_, err := svc.Open(t.Context(), fileID)
		require.ErrorIs(t, err, data.ErrNotFound)
	})

	t.Run("no replicas", func(t *testing.T) {
		repo := &fakeRepo{
			getFile: func(context.Context, data.UID) (data.File, error) {
				return file, nil
			},
			getFileReplicas: func(context.Context, data.UID) ([]data.ReplicaWithShard, error) {
				return nil, nil
			},
		}
		svc := New(repo, &fakeClient{}, Options{})
		_, err := svc.Open(t.Context(), fileID)
		require.ErrorIs(t, err, ErrNoReplicas)
	})

	t.Run("all replicas fail", func(t *testing.T) {
		s1, s2 := testShard("shard1"), testShard("shard2")
		var marked []string
		repo := &fakeRepo{
			getFile: func(context.Context, data.UID) (data.File, error) {
				return file, nil
			},
			getFileReplicas: func(context.Context, data.UID) ([]data.ReplicaWithShard, error) {
				return []data.ReplicaWithShard{
					replicaFor(s1, data.NewUID()),
					replicaFor(s2, data.NewUID()),
				}, nil
			},
			setShardHealth: func(_ context.Context, id string, _ bool, _ time.Time) error {
				marked = append(marked, id)
				return nil
			},
		}
		client := &fakeClient{
			download: func(_ context.Context, target shardclient.Target, _ data.UID) (*shardclient.DownloadResponse, error) {
				if target.URL == s1.URL {
					return nil, shardclient.ErrNotFound
				}
				return nil, shardclient.ErrUnavailable
			},
		}
		svc := New(repo, client, Options{})
		_, err := svc.Open(t.Context(), fileID)
		require.ErrorIs(t, err, ErrDownloadFailed)
		require.Equal(t, []string{s2.ID}, marked)
	})

	t.Run("invalid id", func(t *testing.T) {
		svc := New(&fakeRepo{}, &fakeClient{}, Options{})
		_, err := svc.Open(t.Context(), data.UID("bad"))
		require.ErrorIs(t, err, data.ErrInvalidID)
	})
}

func TestService_RegisterShard(t *testing.T) {
	const secret = "0123456789abcdef0123456789abcdef"

	tests := []struct {
		name    string
		params  RegisterShardParams
		wantErr bool
	}{
		{
			name:   "success defaults",
			params: RegisterShardParams{Name: " shard1 ", URL: "http://localhost:9090/", SecretKey: secret},
		},
		{
			name:   "success explicit",
			params: RegisterShardParams{Name: "shard1", URL: "https://shard.example", SecretKey: secret, Weight: 3, Enabled: new(bool)},
		},
		{
			name:    "empty name",
			params:  RegisterShardParams{Name: "  ", URL: "http://localhost:9090", SecretKey: secret},
			wantErr: true,
		},
		{
			name:    "long name",
			params:  RegisterShardParams{Name: strings.Repeat("a", maxShardNameLength+1), URL: "http://localhost:9090", SecretKey: secret},
			wantErr: true,
		},
		{
			name:    "bad url",
			params:  RegisterShardParams{Name: "s1", URL: "ftp://localhost", SecretKey: secret},
			wantErr: true,
		},
		{
			name:    "url with query",
			params:  RegisterShardParams{Name: "s1", URL: "http://localhost:9090?x=1", SecretKey: secret},
			wantErr: true,
		},
		{
			name:    "short secret",
			params:  RegisterShardParams{Name: "s1", URL: "http://localhost:9090", SecretKey: "short"},
			wantErr: true,
		},
		{
			name:    "negative weight",
			params:  RegisterShardParams{Name: "s1", URL: "http://localhost:9090", SecretKey: secret, Weight: -1},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var created data.Shard
			repo := &fakeRepo{
				createShard: func(_ context.Context, s data.Shard) (data.Shard, error) {
					created = s
					return s, nil
				},
			}
			svc := New(repo, &fakeClient{}, Options{})
			got, err := svc.RegisterShard(t.Context(), tt.params)
			if tt.wantErr {
				require.ErrorIs(t, err, ErrInvalidShard)
				return
			}
			require.NoError(t, err)
			require.True(t, data.UID(got.ID).Valid())
			require.Equal(t, "shard1", created.Name)
			require.True(t, created.Healthy)
			if tt.params.Weight == 0 {
				require.Equal(t, 1, created.Weight)
			}
			if tt.params.Enabled == nil {
				require.True(t, created.Enabled)
			} else {
				require.False(t, created.Enabled)
			}
			if tt.params.Name == " shard1 " {
				require.Equal(t, "http://localhost:9090", created.URL)
			}
		})
	}

	t.Run("duplicate", func(t *testing.T) {
		repo := &fakeRepo{
			createShard: func(context.Context, data.Shard) (data.Shard, error) {
				return data.Shard{}, data.ErrShardExists
			},
		}
		svc := New(repo, &fakeClient{}, Options{})
		_, err := svc.RegisterShard(t.Context(), RegisterShardParams{
			Name: "s1", URL: "http://localhost:9090", SecretKey: secret,
		})
		require.ErrorIs(t, err, data.ErrShardExists)
	})
}

func TestService_SyncShard(t *testing.T) {
	var upserted data.Shard
	repo := &fakeRepo{
		upsertShard: func(_ context.Context, s data.Shard) (data.Shard, error) {
			upserted = s
			return s, nil
		},
	}
	svc := New(repo, &fakeClient{}, Options{})
	_, err := svc.SyncShard(t.Context(), config.ShardConfig{
		Name:      "shard1",
		URL:       "http://localhost:9090/",
		SecretKey: "0123456789abcdef0123456789abcdef",
	})
	require.NoError(t, err)
	require.True(t, data.UID(upserted.ID).Valid())
	require.Equal(t, "http://localhost:9090", upserted.URL)
	require.Equal(t, 1, upserted.Weight)
	require.True(t, upserted.Enabled)

	_, err = svc.SyncShard(t.Context(), config.ShardConfig{Name: "bad"})
	require.ErrorIs(t, err, ErrInvalidShard)
}

func TestService_ShardQueries(t *testing.T) {
	id := data.NewUID().String()
	shard := testShard("shard1")
	shard.ID = id

	repo := &fakeRepo{
		listShardsPage: func(_ context.Context, limit, offset int) ([]data.Shard, int64, error) {
			require.Equal(t, 10, limit)
			require.Equal(t, 5, offset)
			return []data.Shard{shard}, 42, nil
		},
		getShard: func(_ context.Context, gotID string) (data.Shard, error) {
			require.Equal(t, id, gotID)
			return shard, nil
		},
		updateShard: func(_ context.Context, gotID string, patch data.ShardPatch) (data.Shard, error) {
			require.Equal(t, id, gotID)
			shard.URL = *patch.URL
			return shard, nil
		},
		deleteShard: func(_ context.Context, gotID string) error {
			require.Equal(t, id, gotID)
			return nil
		},
	}
	svc := New(repo, &fakeClient{}, Options{})

	shards, total, err := svc.ListShards(t.Context(), 10, 5)
	require.NoError(t, err)
	require.Equal(t, int64(42), total)
	require.Len(t, shards, 1)

	// Defaults and clamping are applied defensively.
	repo.listShardsPage = func(_ context.Context, limit, offset int) ([]data.Shard, int64, error) {
		require.Equal(t, DefaultShardPageLimit, limit)
		require.Equal(t, 0, offset)
		return nil, 0, nil
	}
	_, _, err = svc.ListShards(t.Context(), 0, -1)
	require.NoError(t, err)

	repo.listShardsPage = func(_ context.Context, limit, offset int) ([]data.Shard, int64, error) {
		require.Equal(t, MaxShardPageLimit, limit)
		return nil, 0, nil
	}
	_, _, err = svc.ListShards(t.Context(), 10_000, 0)
	require.NoError(t, err)

	got, err := svc.GetShard(t.Context(), id)
	require.NoError(t, err)
	require.Equal(t, id, got.ID)

	_, err = svc.GetShard(t.Context(), "bad")
	require.ErrorIs(t, err, data.ErrInvalidID)

	_, err = svc.UpdateShard(t.Context(), "bad", data.ShardPatch{})
	require.ErrorIs(t, err, data.ErrInvalidID)

	badURL := "ftp://bad"
	_, err = svc.UpdateShard(t.Context(), id, data.ShardPatch{URL: &badURL})
	require.ErrorIs(t, err, ErrInvalidShard)

	shortSecret := "short"
	_, err = svc.UpdateShard(t.Context(), id, data.ShardPatch{SecretKey: &shortSecret})
	require.ErrorIs(t, err, ErrInvalidShard)

	badWeight := 0
	_, err = svc.UpdateShard(t.Context(), id, data.ShardPatch{Weight: &badWeight})
	require.ErrorIs(t, err, ErrInvalidShard)

	newURL := "http://new-host:9090/"
	updated, err := svc.UpdateShard(t.Context(), id, data.ShardPatch{URL: &newURL})
	require.NoError(t, err)
	require.Equal(t, "http://new-host:9090", updated.URL)

	require.NoError(t, svc.DeleteShard(t.Context(), id))
	require.ErrorIs(t, svc.DeleteShard(t.Context(), "bad"), data.ErrInvalidID)
}

func TestService_CheckShards(t *testing.T) {
	s1, s2 := testShard("shard1"), testShard("shard2")
	s3 := testShard("shard3")
	s3.Enabled = false

	type healthUpdate struct {
		id      string
		healthy bool
	}
	var mu sync.Mutex
	var updates []healthUpdate
	repo := &fakeRepo{
		listShards: func(context.Context) ([]data.Shard, error) {
			return []data.Shard{s1, s2, s3}, nil
		},
		setShardHealth: func(_ context.Context, id string, healthy bool, _ time.Time) error {
			mu.Lock()
			updates = append(updates, healthUpdate{id: id, healthy: healthy})
			mu.Unlock()
			return nil
		},
	}
	client := &fakeClient{
		ping: func(_ context.Context, target shardclient.Target) error {
			if target.URL == s2.URL {
				return errors.New("down")
			}
			return nil
		},
	}
	svc := New(repo, client, Options{Now: func() time.Time { return time.Unix(100, 0) }})

	results := svc.CheckShards(t.Context())
	require.Len(t, results, 3)
	require.True(t, results[0].Healthy)
	require.False(t, results[1].Healthy)
	require.Error(t, results[1].Err)
	require.False(t, results[2].Healthy)
	require.Len(t, updates, 2)
	require.ElementsMatch(t, []healthUpdate{
		{id: s1.ID, healthy: true},
		{id: s2.ID, healthy: false},
	}, updates)
}

func TestService_CheckShardsListError(t *testing.T) {
	repo := &fakeRepo{
		listShards: func(context.Context) ([]data.Shard, error) {
			return nil, errors.New("db down")
		},
	}
	svc := New(repo, &fakeClient{}, Options{})
	require.Nil(t, svc.CheckShards(t.Context()))
}

func TestService_RunHealthLoopStops(t *testing.T) {
	svc := New(&fakeRepo{}, &fakeClient{}, Options{})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	done := make(chan struct{})
	go func() {
		svc.RunHealthLoop(ctx, time.Millisecond)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("RunHealthLoop did not stop after context cancellation")
	}
}

func replicaWithShard(fileID data.UID, shard data.Shard, id data.UID) data.ReplicaWithShard {
	return data.ReplicaWithShard{
		FileID:         fileID,
		ShardID:        shard.ID,
		ShardFileID:    id,
		ShardName:      shard.Name,
		ShardURL:       shard.URL,
		ShardSecretKey: shard.SecretKey,
		ShardWeight:    shard.Weight,
		ShardEnabled:   shard.Enabled,
		ShardHealthy:   shard.Healthy,
	}
}

func TestService_UploadCleansUpOnMetadataError(t *testing.T) {
	s1, s2 := testShard("shard1"), testShard("shard2")
	id1, id2 := data.NewUID(), data.NewUID()
	var mu sync.Mutex
	deleted := map[string]data.UID{}

	repo := &fakeRepo{
		listShards: func(context.Context) ([]data.Shard, error) {
			return []data.Shard{s1, s2}, nil
		},
		createFile: func(context.Context, data.File, []data.Replica) (data.File, error) {
			return data.File{}, errors.New("insert failed")
		},
	}
	client := &fakeClient{
		upload: func(_ context.Context, target shardclient.Target, in shardclient.UploadRequest) (data.UID, error) {
			if _, err := readUploadRequest(in); err != nil {
				return "", err
			}
			if target.URL == s1.URL {
				return id1, nil
			}
			return id2, nil
		},
		remove: func(_ context.Context, target shardclient.Target, id data.UID) error {
			mu.Lock()
			deleted[target.URL] = id
			mu.Unlock()
			return nil
		},
	}
	svc := New(repo, client, Options{ReplicationFactor: 2, TempDir: t.TempDir()})

	_, err := svc.Upload(t.Context(), UploadParams{Name: "a.txt", Ext: ".txt"}, strings.NewReader("x"))
	require.ErrorContains(t, err, "insert failed")
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, id1, deleted[s1.URL])
	require.Equal(t, id2, deleted[s2.URL])
}

func TestService_DeleteFile(t *testing.T) {
	fileID := data.NewUID()
	s1, s2 := testShard("shard1"), testShard("shard2")
	s1File, s2File := data.NewUID(), data.NewUID()

	t.Run("success", func(t *testing.T) {
		var deletedTargets []string
		var deletedMeta data.UID
		repo := &fakeRepo{
			getFile: func(context.Context, data.UID) (data.File, error) {
				return data.File{ID: fileID, Name: "a.txt"}, nil
			},
			getFileReplicas: func(context.Context, data.UID) ([]data.ReplicaWithShard, error) {
				return []data.ReplicaWithShard{
					replicaWithShard(fileID, s1, s1File),
					replicaWithShard(fileID, s2, s2File),
				}, nil
			},
			deleteFile: func(_ context.Context, id data.UID) error {
				deletedMeta = id
				return nil
			},
		}
		client := &fakeClient{
			remove: func(_ context.Context, target shardclient.Target, id data.UID) error {
				deletedTargets = append(deletedTargets, target.URL)
				if target.URL == s1.URL {
					return shardclient.ErrNotFound
				}
				return nil
			},
		}
		svc := New(repo, client, Options{})

		require.NoError(t, svc.DeleteFile(t.Context(), fileID))
		require.ElementsMatch(t, []string{s1.URL, s2.URL}, deletedTargets)
		require.Equal(t, fileID, deletedMeta)
	})

	t.Run("not found", func(t *testing.T) {
		repo := &fakeRepo{
			getFile: func(context.Context, data.UID) (data.File, error) {
				return data.File{}, data.ErrNotFound
			},
		}
		svc := New(repo, &fakeClient{}, Options{})
		require.ErrorIs(t, svc.DeleteFile(t.Context(), fileID), data.ErrNotFound)
	})

	t.Run("metadata delete error", func(t *testing.T) {
		repo := &fakeRepo{
			getFile: func(context.Context, data.UID) (data.File, error) {
				return data.File{ID: fileID}, nil
			},
			getFileReplicas: func(context.Context, data.UID) ([]data.ReplicaWithShard, error) {
				return nil, nil
			},
			deleteFile: func(context.Context, data.UID) error {
				return errors.New("delete failed")
			},
		}
		svc := New(repo, &fakeClient{}, Options{})
		require.ErrorContains(t, svc.DeleteFile(t.Context(), fileID), "delete failed")
	})

	t.Run("invalid id", func(t *testing.T) {
		svc := New(&fakeRepo{}, &fakeClient{}, Options{})
		require.ErrorIs(t, svc.DeleteFile(t.Context(), data.UID("bad")), data.ErrInvalidID)
	})
}

func TestService_OpenChecksumMismatch(t *testing.T) {
	fileID := data.NewUID()
	sum := sha256.Sum256([]byte("good"))
	file := data.File{
		ID:          fileID,
		Name:        "note.txt",
		ContentType: "text/plain",
		Size:        4,
		Checksum:    hex.EncodeToString(sum[:]),
	}
	s1, s2 := testShard("shard1"), testShard("shard2")
	var marked []string
	repo := &fakeRepo{
		getFile: func(context.Context, data.UID) (data.File, error) {
			return file, nil
		},
		getFileReplicas: func(context.Context, data.UID) ([]data.ReplicaWithShard, error) {
			return []data.ReplicaWithShard{
				replicaWithShard(fileID, s1, data.NewUID()),
				replicaWithShard(fileID, s2, data.NewUID()),
			}, nil
		},
		setShardHealth: func(_ context.Context, id string, healthy bool, _ time.Time) error {
			require.False(t, healthy)
			marked = append(marked, id)
			return nil
		},
	}
	client := &fakeClient{
		download: func(_ context.Context, target shardclient.Target, _ data.UID) (*shardclient.DownloadResponse, error) {
			if target.URL == s1.URL {
				return &shardclient.DownloadResponse{
					Checksum: "bad-checksum",
					Body:     io.NopCloser(strings.NewReader("evil")),
				}, nil
			}
			return &shardclient.DownloadResponse{
				Checksum: file.Checksum,
				Body:     io.NopCloser(strings.NewReader("good")),
			}, nil
		},
	}
	svc := New(repo, client, Options{})

	dl, err := svc.Open(t.Context(), fileID)
	require.NoError(t, err)
	defer dl.Body.Close()
	body, err := io.ReadAll(dl.Body)
	require.NoError(t, err)
	require.Equal(t, "good", string(body))
	require.Equal(t, []string{s1.ID}, marked)
}

func TestService_RepairOnce(t *testing.T) {
	fileID := data.NewUID()
	sum := sha256.Sum256([]byte("repair-me"))
	file := data.File{
		ID:          fileID,
		Name:        "note.txt",
		ContentType: "text/plain",
		Size:        9,
		Checksum:    hex.EncodeToString(sum[:]),
	}
	s1, s2 := testShard("shard1"), testShard("shard2")
	srcID := data.NewUID()
	newID := data.NewUID()

	t.Run("repairs under-replicated file", func(t *testing.T) {
		var added []data.Replica
		var uploadedTarget, uploadedContentType string
		var uploadedBody []byte
		repo := &fakeRepo{
			listForRepair: func(_ context.Context, minHealthy, limit int) ([]data.File, error) {
				require.Equal(t, 2, minHealthy)
				require.Equal(t, defaultRepairBatch, limit)
				return []data.File{file}, nil
			},
			getFileReplicas: func(context.Context, data.UID) ([]data.ReplicaWithShard, error) {
				return []data.ReplicaWithShard{replicaWithShard(fileID, s1, srcID)}, nil
			},
			listShards: func(context.Context) ([]data.Shard, error) {
				return []data.Shard{s1, s2}, nil
			},
			addReplica: func(_ context.Context, rep data.Replica) (bool, error) {
				added = append(added, rep)
				return true, nil
			},
		}
		client := &fakeClient{
			download: func(_ context.Context, target shardclient.Target, id data.UID) (*shardclient.DownloadResponse, error) {
				require.Equal(t, s1.URL, target.URL)
				require.Equal(t, srcID, id)
				return &shardclient.DownloadResponse{
					Checksum: file.Checksum,
					Body:     io.NopCloser(strings.NewReader("repair-me")),
				}, nil
			},
			upload: func(_ context.Context, target shardclient.Target, in shardclient.UploadRequest) (data.UID, error) {
				uploadedTarget = target.URL
				uploadedContentType = in.MultipartContentType
				body, err := readUploadRequest(in)
				if err != nil {
					return "", err
				}
				uploadedBody = body
				return newID, nil
			},
		}
		svc := New(repo, client, Options{ReplicationFactor: 2, TempDir: t.TempDir()})

		repaired, err := svc.RepairOnce(t.Context())
		require.NoError(t, err)
		require.Equal(t, 1, repaired)
		require.Equal(t, s2.URL, uploadedTarget)
		filename, partType, content := parseMultipartFile(t, uploadedBody, uploadedContentType)
		require.Equal(t, "note.txt", filename)
		require.Equal(t, "text/plain", partType)
		require.Equal(t, "repair-me", string(content))
		require.Len(t, added, 1)
		require.Equal(t, fileID, added[0].FileID)
		require.Equal(t, s2.ID, added[0].ShardID)
		require.Equal(t, newID, added[0].ShardFileID)
	})

	t.Run("rejects corrupt source", func(t *testing.T) {
		var uploadCalled bool
		var marked []string
		repo := &fakeRepo{
			listForRepair: func(context.Context, int, int) ([]data.File, error) {
				return []data.File{file}, nil
			},
			getFileReplicas: func(context.Context, data.UID) ([]data.ReplicaWithShard, error) {
				return []data.ReplicaWithShard{replicaWithShard(fileID, s1, srcID)}, nil
			},
			listShards: func(context.Context) ([]data.Shard, error) {
				return []data.Shard{s1, s2}, nil
			},
			setShardHealth: func(_ context.Context, id string, _ bool, _ time.Time) error {
				marked = append(marked, id)
				return nil
			},
		}
		client := &fakeClient{
			download: func(context.Context, shardclient.Target, data.UID) (*shardclient.DownloadResponse, error) {
				// Header claims the expected checksum but the bytes differ.
				return &shardclient.DownloadResponse{
					Checksum: file.Checksum,
					Body:     io.NopCloser(strings.NewReader("corrupt!!")),
				}, nil
			},
			upload: func(context.Context, shardclient.Target, shardclient.UploadRequest) (data.UID, error) {
				uploadCalled = true
				return data.NewUID(), nil
			},
		}
		svc := New(repo, client, Options{ReplicationFactor: 2, TempDir: t.TempDir()})

		repaired, err := svc.RepairOnce(t.Context())
		require.ErrorIs(t, err, data.ErrCorrupt)
		require.Equal(t, 0, repaired)
		require.False(t, uploadCalled)
		require.Equal(t, []string{s1.ID}, marked)
	})

	t.Run("already replicated", func(t *testing.T) {
		repo := &fakeRepo{
			listForRepair: func(context.Context, int, int) ([]data.File, error) {
				return []data.File{file}, nil
			},
			getFileReplicas: func(context.Context, data.UID) ([]data.ReplicaWithShard, error) {
				return []data.ReplicaWithShard{
					replicaWithShard(fileID, s1, srcID),
					replicaWithShard(fileID, s2, data.NewUID()),
				}, nil
			},
		}
		svc := New(repo, &fakeClient{}, Options{ReplicationFactor: 2, TempDir: t.TempDir()})
		repaired, err := svc.RepairOnce(t.Context())
		require.NoError(t, err)
		require.Equal(t, 0, repaired)
	})

	t.Run("no healthy source", func(t *testing.T) {
		unhealthy := s1
		unhealthy.Healthy = false
		repo := &fakeRepo{
			listForRepair: func(context.Context, int, int) ([]data.File, error) {
				return []data.File{file}, nil
			},
			getFileReplicas: func(context.Context, data.UID) ([]data.ReplicaWithShard, error) {
				return []data.ReplicaWithShard{replicaWithShard(fileID, unhealthy, srcID)}, nil
			},
		}
		svc := New(repo, &fakeClient{}, Options{ReplicationFactor: 2, TempDir: t.TempDir()})
		repaired, err := svc.RepairOnce(t.Context())
		require.NoError(t, err)
		require.Equal(t, 0, repaired)
	})
}

func TestService_RunRepairLoopStops(t *testing.T) {
	svc := New(&fakeRepo{}, &fakeClient{}, Options{})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	done := make(chan struct{})
	go func() {
		svc.RunRepairLoop(ctx, time.Millisecond)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("RunRepairLoop did not stop after context cancellation")
	}
}

func TestService_UploadNoSpace(t *testing.T) {
	svc := New(&fakeRepo{}, &fakeClient{}, Options{
		TempDir:      t.TempDir(),
		MinFreeBytes: 100,
		FreeSpace: func(string) (uint64, error) {
			return 50, nil
		},
	})
	_, err := svc.Upload(t.Context(), UploadParams{Ext: ".txt"}, strings.NewReader("x"))
	require.ErrorIs(t, err, ErrNoSpace)
}

func TestService_CleanupTemp(t *testing.T) {
	dir := t.TempDir()
	oldFile := filepath.Join(dir, uploadTempPrefix+"old")
	newFile := filepath.Join(dir, uploadTempPrefix+"new")
	otherFile := filepath.Join(dir, "other-file")
	for _, path := range []string{oldFile, newFile, otherFile} {
		require.NoError(t, os.WriteFile(path, []byte("x"), 0o644))
	}
	oldTime := time.Now().Add(-2 * time.Hour)
	require.NoError(t, os.Chtimes(oldFile, oldTime, oldTime))
	require.NoError(t, os.Chtimes(otherFile, oldTime, oldTime))

	svc := New(&fakeRepo{}, &fakeClient{}, Options{TempDir: dir})
	removed, err := svc.CleanupTemp(t.Context(), time.Hour)
	require.NoError(t, err)
	require.Equal(t, 1, removed)
	_, err = os.Stat(oldFile)
	require.ErrorIs(t, err, os.ErrNotExist)
	_, err = os.Stat(newFile)
	require.NoError(t, err)
	_, err = os.Stat(otherFile)
	require.NoError(t, err)
}

func TestService_CleanupTemp_InvalidDir(t *testing.T) {
	svc := New(&fakeRepo{}, &fakeClient{}, Options{TempDir: filepath.Join(t.TempDir(), "missing")})
	_, err := svc.CleanupTemp(t.Context(), time.Hour)
	require.Error(t, err)
}

func TestService_RunTempCleanupLoopStops(t *testing.T) {
	svc := New(&fakeRepo{}, &fakeClient{}, Options{TempDir: t.TempDir()})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	done := make(chan struct{})
	go func() {
		svc.RunTempCleanupLoop(ctx, time.Millisecond, time.Millisecond)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("RunTempCleanupLoop did not stop after context cancellation")
	}
}

type fakeLeaderLock struct {
	released chan struct{}
}

func (l *fakeLeaderLock) Release(context.Context) error {
	close(l.released)
	return nil
}

func TestService_RunLeaderLoops(t *testing.T) {
	lock := &fakeLeaderLock{released: make(chan struct{})}
	ctx, cancel := context.WithCancel(t.Context())
	repo := &fakeRepo{
		tryLeader: func(_ context.Context, key int64) (data.LeaderLock, bool, error) {
			require.Equal(t, BackgroundLeaderLockKey, key)
			return lock, true, nil
		},
	}
	svc := New(repo, &fakeClient{}, Options{})
	done := make(chan struct{})
	go func() {
		svc.RunLeaderLoops(ctx, time.Millisecond, time.Millisecond, time.Millisecond)
		close(done)
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RunLeaderLoops did not stop")
	}
	select {
	case <-lock.released:
	default:
		t.Fatal("leader lock was not released")
	}
}

func TestService_RunLeaderLoops_NonLeaderStops(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	repo := &fakeRepo{
		tryLeader: func(context.Context, int64) (data.LeaderLock, bool, error) {
			return nil, false, nil
		},
	}
	svc := New(repo, &fakeClient{}, Options{})
	done := make(chan struct{})
	go func() {
		svc.RunLeaderLoops(ctx, time.Millisecond, time.Millisecond, 10*time.Millisecond)
		close(done)
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("non-leader RunLeaderLoops did not stop")
	}
}

func TestBuildMultipart(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		dir := t.TempDir()
		body, err := buildMultipart(dir, "note.txt", "text/plain", strings.NewReader("hello"))
		require.NoError(t, err)

		raw, err := os.ReadFile(body.file.Name())
		require.NoError(t, err)
		require.Equal(t, body.size, int64(len(raw)))
		require.Equal(t, int64(5), body.fileSize)
		sum := sha256.Sum256(raw)
		require.Equal(t, hex.EncodeToString(sum[:]), body.sha256)
		rawSum := sha256.Sum256([]byte("hello"))
		require.Equal(t, hex.EncodeToString(rawSum[:]), body.fileSHA256)

		filename, partContentType, content := parseMultipartFile(t, raw, body.contentType)
		require.Equal(t, "note.txt", filename)
		require.Equal(t, "text/plain", partContentType)
		require.Equal(t, "hello", string(content))

		path := body.file.Name()
		require.NoError(t, body.Close())
		_, err = os.Stat(path)
		require.ErrorIs(t, err, os.ErrNotExist)
	})

	t.Run("read error", func(t *testing.T) {
		_, err := buildMultipart(t.TempDir(), "note.txt", "text/plain", errReader{err: errors.New("read failed")})
		require.Error(t, err)
	})

	t.Run("invalid temp dir", func(t *testing.T) {
		_, err := buildMultipart(strings.Repeat("x", 5000), "note.txt", "text/plain", strings.NewReader("x"))
		require.Error(t, err)
	})
}
