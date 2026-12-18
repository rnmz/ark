package e2e

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	jsonv2 "encoding/json/v2"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ark/master/app/config"
	mastercrypto "ark/master/app/crypto"
	masterdata "ark/master/app/data"
	mastersecurity "ark/master/app/security"
	masterserver "ark/master/app/server"
	masterservice "ark/master/app/service"
	"ark/master/app/shardclient"
	mastermigrations "ark/master/migrations"
	shardconfig "ark/shard/app/config"
	sharddata "ark/shard/app/data"
	shardserver "ark/shard/app/server"
	shardmigrations "ark/shard/migrations"

	"github.com/gofiber/fiber/v3"
	"github.com/jmoiron/sqlx"
	_ "github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

const (
	adminSecret  = "master-admin-secret-0123456789abcdef"
	clientSecret = "master-client-secret-0123456789abcde"
	shardSecret  = "shard-secret-0123456789abcdef01234"
)

type shardNode struct {
	url   string
	app   *fiber.App
	store *sharddata.Store
	db    *sqlx.DB
	dir   string
	id    string
}

type masterNode struct {
	url string
	app *fiber.App
	svc *masterservice.Service
	db  *sqlx.DB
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

func openSchema(t *testing.T, baseDSN, prefix string) *sqlx.DB {
	t.Helper()
	var b [8]byte
	_, err := rand.Read(b[:])
	require.NoError(t, err)
	schema := fmt.Sprintf("%s_%x", prefix, b)

	admin, err := sqlx.Open("postgres", baseDSN)
	require.NoError(t, err)
	ctx := context.Background()
	_, err = admin.ExecContext(ctx, "CREATE SCHEMA "+schema)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = admin.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		_ = admin.Close()
	})

	dsn, err := withSearchPath(baseDSN, schema)
	require.NoError(t, err)
	db, err := sqlx.Open("postgres", dsn)
	require.NoError(t, err)
	require.NoError(t, db.PingContext(ctx))
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func startApp(t *testing.T, app *fiber.App) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	errCh := make(chan error, 1)
	go func() {
		errCh <- app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true})
	}()
	t.Cleanup(func() {
		_ = app.ShutdownWithTimeout(2 * time.Second)
		select {
		case <-errCh:
		case <-time.After(2 * time.Second):
		}
	})
	baseURL := "http://" + ln.Addr().String()
	client := &http.Client{Timeout: time.Second}
	for range 100 {
		resp, err := client.Get(baseURL + "/ping")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return baseURL
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("server at %s did not become ready", baseURL)
	return ""
}

func startShard(t *testing.T, baseDSN, name string) *shardNode {
	t.Helper()
	db := openSchema(t, baseDSN, "e2e_shard_"+name)
	ctx := context.Background()
	require.NoError(t, shardmigrations.Run(ctx, db))

	dir := t.TempDir()
	store, err := sharddata.Open(dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })

	files := sharddata.NewFiles(store, db)
	cfg := shardconfig.AppConfig{
		Server: shardconfig.Server{SecretKey: shardSecret},
		File:   shardconfig.File{MaxFileSize: 1 << 20},
	}
	app := shardserver.CreateFiberApp(cfg, files)
	baseURL := startApp(t, app)
	return &shardNode{url: baseURL, app: app, store: store, db: db, dir: dir}
}

func startMasterWithDB(t *testing.T, db *sqlx.DB) *masterNode {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, mastermigrations.Run(ctx, db))

	cipher, err := mastercrypto.NewCipher("e2e-master-encryption-key-0123456789")
	require.NoError(t, err)
	repo := masterdata.NewRepository(db, masterdata.WithSecretCipher(cipher))
	client := shardclient.New(2 * time.Second)
	svc := masterservice.New(repo, client, masterservice.Options{
		ReplicationFactor: 2,
		RepairBatch:       10,
		TempDir:           t.TempDir(),
	})
	cfg := config.AppConfig{
		Server: config.Server{EncryptionKey: "e2e-master-encryption-key-0123456789"},
		File:   config.File{MaxFileSize: 1 << 20},
		Auth: config.Auth{Keys: []config.APIKey{
			{Name: "admin", Key: adminSecret, Role: "admin"},
			{Name: "client", Key: clientSecret, Role: "client"},
		}},
	}
	app := masterserver.CreateFiberApp(cfg, svc)
	baseURL := startApp(t, app)
	return &masterNode{url: baseURL, app: app, svc: svc, db: db}
}

func startMaster(t *testing.T, baseDSN string) *masterNode {
	t.Helper()
	db := openSchema(t, baseDSN, "e2e_master")
	return startMasterWithDB(t, db)
}

func signHeaders(method, target string, body []byte, secret string) http.Header {
	ts := fmt.Sprintf("%d", time.Now().Unix())
	var nb [8]byte
	_, _ = rand.Read(nb[:])
	nonce := hex.EncodeToString(nb[:])
	return signHeadersWith(method, target, body, secret, ts, nonce)
}

func signHeadersWith(method, target string, body []byte, secret, ts, nonce string) http.Header {
	sig := hex.EncodeToString(mastersecurity.SignRequest([]byte(secret), method, target, ts, nonce, body))
	h := make(http.Header)
	h.Set("X-Signature", sig)
	h.Set("X-Timestamp", ts)
	h.Set("X-Nonce", nonce)
	return h
}

func doSigned(t *testing.T, method, rawURL string, body []byte, contentType, secret string) (int, http.Header, []byte) {
	t.Helper()
	ts := fmt.Sprintf("%d", time.Now().Unix())
	var nb [8]byte
	_, _ = rand.Read(nb[:])
	return doSignedWith(t, method, rawURL, body, contentType, secret, ts, hex.EncodeToString(nb[:]))
}

func doSignedWith(t *testing.T, method, rawURL string, body []byte, contentType, secret, ts, nonce string) (int, http.Header, []byte) {
	t.Helper()
	u, err := url.Parse(rawURL)
	require.NoError(t, err)
	req, err := http.NewRequest(method, rawURL, bytes.NewReader(body))
	require.NoError(t, err)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, vals := range signHeadersWith(method, u.RequestURI(), body, secret, ts, nonce) {
		for _, v := range vals {
			req.Header.Set(k, v)
		}
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, resp.Header, respBody
}

func multipartFile(t *testing.T, filename string, content []byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", filename)
	require.NoError(t, err)
	_, err = fw.Write(content)
	require.NoError(t, err)
	require.NoError(t, mw.Close())
	return buf.Bytes(), mw.FormDataContentType()
}

func registerShard(t *testing.T, masterURL, name, shardURL string) string {
	t.Helper()
	payload, err := jsonv2.Marshal(map[string]any{
		"name":       name,
		"url":        shardURL,
		"secret_key": shardSecret,
		"weight":     1,
	})
	require.NoError(t, err)
	status, _, body := doSigned(t, http.MethodPost, masterURL+"/v1/shards", payload, "application/json", adminSecret)
	require.Equal(t, http.StatusCreated, status, string(body))
	var out struct {
		ID string `json:"id"`
	}
	require.NoError(t, jsonv2.Unmarshal(body, &out))
	require.Len(t, out.ID, 16)
	return out.ID
}

func uploadViaMaster(t *testing.T, masterURL, filename string, content []byte) string {
	t.Helper()
	body, contentType := multipartFile(t, filename, content)
	status, _, respBody := doSigned(t, http.MethodPost, masterURL+"/v1/file", body, contentType, clientSecret)
	require.Equal(t, http.StatusCreated, status, string(respBody))
	var out struct {
		ID string `json:"id"`
	}
	require.NoError(t, jsonv2.Unmarshal(respBody, &out))
	require.Len(t, out.ID, 16)
	return out.ID
}

func countRows(t *testing.T, db *sqlx.DB, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, db.GetContext(context.Background(), &n, query, args...))
	return n
}

func TestSharedNonceAcrossMasterInstances(t *testing.T) {
	baseDSN := os.Getenv("TEST_DATABASE_URL")
	if baseDSN == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	db := openSchema(t, baseDSN, "e2e_master_ha")
	master1 := startMasterWithDB(t, db)
	master2 := startMasterWithDB(t, db)

	ts := fmt.Sprintf("%d", time.Now().Unix())
	nonce := "ha-replay-nonce"
	status, _, body := doSignedWith(t, http.MethodGet, master1.url+"/v1/shards", nil, "", adminSecret, ts, nonce)
	require.Equal(t, http.StatusOK, status, string(body))

	// The same nonce replayed against another master instance must be rejected.
	status, _, _ = doSignedWith(t, http.MethodGet, master2.url+"/v1/shards", nil, "", adminSecret, ts, nonce)
	require.Equal(t, http.StatusUnauthorized, status)

	freshStatus, _, body := doSignedWith(t, http.MethodGet, master2.url+"/v1/shards", nil, "", adminSecret, ts, "ha-fresh-nonce")
	require.Equal(t, http.StatusOK, freshStatus, string(body))
}

func TestMasterShardEndToEnd(t *testing.T) {
	baseDSN := os.Getenv("TEST_DATABASE_URL")
	if baseDSN == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}

	ctx := context.Background()
	shard1 := startShard(t, baseDSN, "one")
	shard2 := startShard(t, baseDSN, "two")
	master := startMaster(t, baseDSN)

	shard1ID := registerShard(t, master.url, "shard1", shard1.url)
	shard2ID := registerShard(t, master.url, "shard2", shard2.url)
	shard1.id = shard1ID
	shard2.id = shard2ID

	// Shard secrets are encrypted at rest.
	var storedSecret string
	require.NoError(t, master.db.GetContext(ctx, &storedSecret,
		`SELECT secret_key FROM shards WHERE id = $1`, shard1ID))
	require.True(t, strings.HasPrefix(storedSecret, mastercrypto.Prefix))
	require.NotContains(t, storedSecret, shardSecret)

	// Client keys cannot manage shards.
	shardPayload, err := jsonv2.Marshal(map[string]any{
		"name": "forbidden", "url": shard1.url, "secret_key": shardSecret,
	})
	require.NoError(t, err)
	status, _, _ := doSigned(t, http.MethodPost, master.url+"/v1/shards", shardPayload, "application/json", clientSecret)
	require.Equal(t, http.StatusForbidden, status)

	content := []byte("hello distributed ark")
	sum := sha256.Sum256(content)
	wantChecksum := hex.EncodeToString(sum[:])

	fileID := uploadViaMaster(t, master.url, "note.txt", content)

	// Both shards must hold a replica and expose matching checksums.
	require.Equal(t, 2, countRows(t, master.db, `SELECT count(*) FROM file_replicas WHERE file_id = $1`, fileID))
	for _, node := range []*shardNode{shard1, shard2} {
		require.Equal(t, 1, countRows(t, node.db, `SELECT count(*) FROM files`))
		var shardFileID string
		require.NoError(t, master.db.GetContext(ctx, &shardFileID,
			`SELECT shard_file_id FROM file_replicas WHERE file_id = $1 AND shard_id = $2`, fileID, node.id))
		status, headers, body := doSigned(t, http.MethodGet, node.url+"/file/"+shardFileID, nil, "", shardSecret)
		require.Equal(t, http.StatusOK, status, string(body))
		require.Equal(t, content, body)
		require.Equal(t, wantChecksum, headers.Get("X-Checksum-SHA256"))
	}

	// Simulate a lost replica on shard2 and verify background repair restores it.
	var shard2FileID string
	require.NoError(t, master.db.GetContext(ctx, &shard2FileID,
		`SELECT shard_file_id FROM file_replicas WHERE file_id = $1 AND shard_id = $2`, fileID, shard2ID))
	status, _, body := doSigned(t, http.MethodDelete, shard2.url+"/file/"+shard2FileID, nil, "", shardSecret)
	require.Equal(t, http.StatusNoContent, status, string(body))
	_, err = master.db.ExecContext(ctx,
		`DELETE FROM file_replicas WHERE file_id = $1 AND shard_id = $2`, fileID, shard2ID)
	require.NoError(t, err)
	require.Equal(t, 1, countRows(t, master.db, `SELECT count(*) FROM file_replicas WHERE file_id = $1`, fileID))

	repaired, err := master.svc.RepairOnce(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, repaired)
	require.Equal(t, 2, countRows(t, master.db, `SELECT count(*) FROM file_replicas WHERE file_id = $1`, fileID))
	require.Equal(t, 1, countRows(t, shard2.db, `SELECT count(*) FROM files`))

	// Corrupt shard1's blob on disk: shard1 must reject it and master must fail over to shard2.
	var shard1FileID, folder, ext string
	require.NoError(t, master.db.GetContext(ctx, &shard1FileID,
		`SELECT shard_file_id FROM file_replicas WHERE file_id = $1 AND shard_id = $2`, fileID, shard1ID))
	require.NoError(t, shard1.db.GetContext(ctx, &folder,
		`SELECT folder FROM files WHERE id = $1`, shard1FileID))
	require.NoError(t, shard1.db.GetContext(ctx, &ext,
		`SELECT ext FROM files WHERE id = $1`, shard1FileID))
	blobPath := filepath.Join(shard1.dir, filepath.FromSlash(folder), shard1FileID+ext)
	require.NoError(t, os.WriteFile(blobPath, bytes.Repeat([]byte("x"), len(content)), 0o644))

	status, headers, body := doSigned(t, http.MethodGet, master.url+"/v1/file/"+fileID, nil, "", clientSecret)
	require.Equal(t, http.StatusOK, status, string(body))
	require.Equal(t, content, body)
	require.Equal(t, wantChecksum, headers.Get("X-Checksum-SHA256"))

	// Master marks the corrupt shard unhealthy and continues serving from shard2.
	require.Equal(t, 0, countRows(t, master.db,
		`SELECT count(*) FROM shards WHERE id = $1 AND healthy = true`, shard1ID))
	status, _, body = doSigned(t, http.MethodGet, shard1.url+"/file/"+shard1FileID, nil, "", shardSecret)
	require.Equal(t, http.StatusInternalServerError, status, string(body))

	// Delete through master: metadata and blobs on both shards disappear.
	status, _, body = doSigned(t, http.MethodDelete, master.url+"/v1/file/"+fileID, nil, "", clientSecret)
	require.Equal(t, http.StatusNoContent, status, string(body))
	status, _, _ = doSigned(t, http.MethodGet, master.url+"/v1/file/"+fileID, nil, "", clientSecret)
	require.Equal(t, http.StatusNotFound, status)
	require.Equal(t, 0, countRows(t, master.db, `SELECT count(*) FROM files`))
	require.Equal(t, 0, countRows(t, master.db, `SELECT count(*) FROM file_replicas`))
	require.Equal(t, 0, countRows(t, shard1.db, `SELECT count(*) FROM files`))
	require.Equal(t, 0, countRows(t, shard2.db, `SELECT count(*) FROM files`))
}
