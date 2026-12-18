package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"ark/master/app/config"
	"ark/master/app/data"
	"ark/master/app/service"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
)

func TestRolesAndVersionedRoutes(t *testing.T) {
	const adminKey = "admin-key-0123456789abcdef01234567"
	const clientKey = "client-key-0123456789abcdef0123456"

	shardID := data.NewUID().String()
	svc := &fakeService{
		upload: func(_ context.Context, p service.UploadParams, r io.Reader) (data.File, error) {
			if _, err := io.ReadAll(r); err != nil {
				return data.File{}, err
			}
			return data.File{ID: data.NewUID(), Name: p.Name, Size: 1}, nil
		},
		listShards: func(context.Context, int, int) ([]data.Shard, int64, error) {
			return nil, 0, nil
		},
		registerShard: func(_ context.Context, p service.RegisterShardParams) (data.Shard, error) {
			return data.Shard{ID: shardID, Name: p.Name, URL: p.URL}, nil
		},
	}
	cfg := config.AppConfig{
		Server: config.Server{SecretKey: "legacy-key-0123456789abcdef01234567"},
		Auth: config.Auth{Keys: []config.APIKey{
			{Name: "admin", Key: adminKey, Role: RoleAdmin},
			{Name: "client", Key: clientKey, Role: RoleClient},
		}},
	}
	app := CreateFiberApp(cfg, svc)

	t.Run("client can upload via v1", func(t *testing.T) {
		body, contentType := multipartForm(t, "file", "note.txt", []byte("x"))
		req := httptest.NewRequest(http.MethodPost, "/v1/file", body)
		req.Header.Set("Content-Type", contentType)
		setSignature(req, clientKey, http.MethodPost, "/v1/file", body.Bytes(), time.Now(), "client-upload")
		resp, _ := doRequest(t, app, req)
		require.Equal(t, fiber.StatusCreated, resp.StatusCode)
	})

	t.Run("client cannot list shards", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v1/shards", nil)
		setSignature(req, clientKey, http.MethodGet, "/v1/shards", nil, time.Now(), "client-list")
		resp, _ := doRequest(t, app, req)
		require.Equal(t, fiber.StatusForbidden, resp.StatusCode)

		legacy := httptest.NewRequest(http.MethodGet, "/shards", nil)
		setSignature(legacy, clientKey, http.MethodGet, "/shards", nil, time.Now(), "client-list-legacy")
		resp, _ = doRequest(t, app, legacy)
		require.Equal(t, fiber.StatusForbidden, resp.StatusCode)
	})

	t.Run("admin can manage shards via v1 and legacy", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v1/shards", nil)
		setSignature(req, adminKey, http.MethodGet, "/v1/shards", nil, time.Now(), "admin-list")
		resp, _ := doRequest(t, app, req)
		require.Equal(t, fiber.StatusOK, resp.StatusCode)

		body := []byte(`{"name":"shard1","url":"http://localhost:9090","secret_key":"0123456789abcdef0123456789abcdef"}`)
		legacy := httptest.NewRequest(http.MethodPost, "/shards", bytes.NewReader(body))
		setSignature(legacy, adminKey, http.MethodPost, "/shards", body, time.Now(), "admin-create")
		resp, _ = doRequest(t, app, legacy)
		require.Equal(t, fiber.StatusCreated, resp.StatusCode)
	})

	t.Run("unknown key is unauthorized", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v1/shards", nil)
		setSignature(req, "wrong-key-0123456789abcdef0123456", http.MethodGet, "/v1/shards", nil, time.Now(), "wrong-key")
		resp, _ := doRequest(t, app, req)
		require.Equal(t, fiber.StatusUnauthorized, resp.StatusCode)
	})
}

func TestNonceReplaySharedStore(t *testing.T) {
	seen := map[string]bool{}
	svc := &fakeService{
		listShards: func(context.Context, int, int) ([]data.Shard, int64, error) {
			return nil, 0, nil
		},
		useNonce: func(_ context.Context, nonce string, _ time.Time, _ time.Duration) (bool, error) {
			if seen[nonce] {
				return false, nil
			}
			seen[nonce] = true
			return true, nil
		},
	}
	app := CreateFiberApp(config.AppConfig{Server: config.Server{SecretKey: testSecret}}, svc)

	first := httptest.NewRequest(http.MethodGet, "/v1/shards", nil)
	setSignature(first, testSecret, http.MethodGet, "/v1/shards", nil, time.Now(), "fixed-nonce")
	resp, _ := doRequest(t, app, first)
	require.Equal(t, fiber.StatusOK, resp.StatusCode)

	replay := httptest.NewRequest(http.MethodGet, "/v1/shards", nil)
	setSignature(replay, testSecret, http.MethodGet, "/v1/shards", nil, time.Now(), "fixed-nonce")
	resp, _ = doRequest(t, app, replay)
	require.Equal(t, fiber.StatusUnauthorized, resp.StatusCode)
}

func TestNonceStoreError(t *testing.T) {
	svc := &fakeService{
		useNonce: func(context.Context, string, time.Time, time.Duration) (bool, error) {
			return false, errors.New("db down")
		},
	}
	app := CreateFiberApp(config.AppConfig{Server: config.Server{SecretKey: testSecret}}, svc)
	req := httptest.NewRequest(http.MethodGet, "/v1/shards", nil)
	setSignature(req, testSecret, http.MethodGet, "/v1/shards", nil, time.Now(), "nonce-err")
	resp, _ := doRequest(t, app, req)
	require.Equal(t, fiber.StatusInternalServerError, resp.StatusCode)
}

func TestRegisterRoutes(t *testing.T) {
	uid := data.NewUID()
	shardID := data.NewUID().String()
	content := []byte("stored-bytes")

	svc := &fakeService{
		upload: func(_ context.Context, p service.UploadParams, r io.Reader) (data.File, error) {
			if _, err := io.ReadAll(r); err != nil {
				return data.File{}, err
			}
			return data.File{
				ID:          uid,
				Name:        p.Name,
				ContentType: p.ContentType,
				Size:        int64(len(content)),
			}, nil
		},
		open: func(context.Context, data.UID) (service.Download, error) {
			return service.Download{
				File: data.File{
					ID:          uid,
					Name:        "note.txt",
					ContentType: "text/plain",
					Size:        int64(len(content)),
				},
				Body: io.NopCloser(bytes.NewReader(content)),
			}, nil
		},
		deleteFile: func(context.Context, data.UID) error {
			return nil
		},
		registerShard: func(_ context.Context, p service.RegisterShardParams) (data.Shard, error) {
			return data.Shard{ID: shardID, Name: p.Name, URL: p.URL, Enabled: true, Healthy: true}, nil
		},
	}

	t.Run("ping is public", func(t *testing.T) {
		app := CreateFiberApp(config.AppConfig{Server: config.Server{SecretKey: testSecret}}, nil)

		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		resp, body := doRequest(t, app, req)
		if resp.StatusCode != fiber.StatusOK {
			t.Fatalf("status = %d, want %d", resp.StatusCode, fiber.StatusOK)
		}
		if body != `{"status":"ok"}` {
			t.Fatalf("body = %q, want %q", body, `{"status":"ok"}`)
		}
	})

	t.Run("upload requires valid signature", func(t *testing.T) {
		app := CreateFiberApp(config.AppConfig{Server: config.Server{SecretKey: testSecret}}, svc)

		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		fw, err := mw.CreateFormFile("file", "note.txt")
		if err != nil {
			t.Fatalf("CreateFormFile: %v", err)
		}
		if _, err := fw.Write([]byte("note")); err != nil {
			t.Fatalf("write form file: %v", err)
		}
		if err := mw.Close(); err != nil {
			t.Fatalf("close multipart writer: %v", err)
		}

		req := httptest.NewRequest(http.MethodPost, "/file", bytes.NewReader(buf.Bytes()))
		req.Header.Set("Content-Type", mw.FormDataContentType())
		resp, _ := doRequest(t, app, req)
		if resp.StatusCode != fiber.StatusUnauthorized {
			t.Fatalf("status = %d, want %d", resp.StatusCode, fiber.StatusUnauthorized)
		}
	})

	t.Run("signed upload and download", func(t *testing.T) {
		app := CreateFiberApp(config.AppConfig{Server: config.Server{SecretKey: testSecret}}, svc)

		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		fw, err := mw.CreateFormFile("file", "note.txt")
		if err != nil {
			t.Fatalf("CreateFormFile: %v", err)
		}
		if _, err := fw.Write([]byte("note")); err != nil {
			t.Fatalf("write form file: %v", err)
		}
		if err := mw.Close(); err != nil {
			t.Fatalf("close multipart writer: %v", err)
		}

		uploadReq := httptest.NewRequest(http.MethodPost, "/file", bytes.NewReader(buf.Bytes()))
		uploadReq.Header.Set("Content-Type", mw.FormDataContentType())
		setSignature(uploadReq, testSecret, http.MethodPost, "/file", buf.Bytes(), time.Now(), "upload-nonce")
		uploadResp, uploadBody := doRequest(t, app, uploadReq)
		if uploadResp.StatusCode != fiber.StatusCreated {
			t.Fatalf("upload status = %d, want %d", uploadResp.StatusCode, fiber.StatusCreated)
		}
		wantUploadBody := `{"id":"` + uid.String() + `"}`
		if uploadBody != wantUploadBody {
			t.Fatalf("upload body = %q, want %q", uploadBody, wantUploadBody)
		}

		downloadReq := httptest.NewRequest(http.MethodGet, "/file/"+uid.String(), nil)
		setSignature(downloadReq, testSecret, http.MethodGet, "/file/"+uid.String(), nil, time.Now(), "download-nonce")
		downloadResp, downloadBody := doRequest(t, app, downloadReq)
		if downloadResp.StatusCode != fiber.StatusOK {
			t.Fatalf("download status = %d, want %d", downloadResp.StatusCode, fiber.StatusOK)
		}
		if downloadBody != string(content) {
			t.Fatalf("download body = %q, want %q", downloadBody, content)
		}

		deleteReq := httptest.NewRequest(http.MethodDelete, "/file/"+uid.String(), nil)
		setSignature(deleteReq, testSecret, http.MethodDelete, "/file/"+uid.String(), nil, time.Now(), "delete-nonce")
		deleteResp, _ := doRequest(t, app, deleteReq)
		if deleteResp.StatusCode != fiber.StatusNoContent {
			t.Fatalf("delete status = %d, want %d", deleteResp.StatusCode, fiber.StatusNoContent)
		}
	})

	t.Run("signed shard creation", func(t *testing.T) {
		app := CreateFiberApp(config.AppConfig{Server: config.Server{SecretKey: testSecret}}, svc)

		body := []byte(`{"name":"shard1","url":"http://localhost:9090","secret_key":"0123456789abcdef0123456789abcdef"}`)
		req := httptest.NewRequest(http.MethodPost, "/shards", bytes.NewReader(body))
		setSignature(req, testSecret, http.MethodPost, "/shards", body, time.Now(), "shard-create-nonce")
		resp, respBody := doRequest(t, app, req)
		if resp.StatusCode != fiber.StatusCreated {
			t.Fatalf("status = %d, want %d, body = %s", resp.StatusCode, fiber.StatusCreated, respBody)
		}
	})

	t.Run("shard routes require signature", func(t *testing.T) {
		app := CreateFiberApp(config.AppConfig{Server: config.Server{SecretKey: testSecret}}, svc)

		req := httptest.NewRequest(http.MethodGet, "/shards", nil)
		resp, _ := doRequest(t, app, req)
		if resp.StatusCode != fiber.StatusUnauthorized {
			t.Fatalf("status = %d, want %d", resp.StatusCode, fiber.StatusUnauthorized)
		}
	})

	t.Run("unknown route returns 404", func(t *testing.T) {
		app := CreateFiberApp(config.AppConfig{Server: config.Server{SecretKey: testSecret}}, nil)

		req := httptest.NewRequest(http.MethodGet, "/missing", nil)
		resp, _ := doRequest(t, app, req)
		if resp.StatusCode != fiber.StatusNotFound {
			t.Fatalf("status = %d, want %d", resp.StatusCode, fiber.StatusNotFound)
		}
	})
}
