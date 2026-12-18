package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ark/master/app/data"
	"ark/master/app/service"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
)

type fakeService struct {
	upload        func(ctx context.Context, p service.UploadParams, r io.Reader) (data.File, error)
	open          func(ctx context.Context, id data.UID) (service.Download, error)
	deleteFile    func(ctx context.Context, id data.UID) error
	registerShard func(ctx context.Context, p service.RegisterShardParams) (data.Shard, error)
	listShards    func(ctx context.Context, limit, offset int) ([]data.Shard, int64, error)
	getShard      func(ctx context.Context, id string) (data.Shard, error)
	updateShard   func(ctx context.Context, id string, patch data.ShardPatch) (data.Shard, error)
	deleteShard   func(ctx context.Context, id string) error
	useNonce      func(ctx context.Context, nonce string, now time.Time, ttl time.Duration) (bool, error)
}

func (f *fakeService) Upload(ctx context.Context, p service.UploadParams, r io.Reader) (data.File, error) {
	if f.upload != nil {
		return f.upload(ctx, p, r)
	}
	return data.File{}, errors.New("unexpected Upload")
}

func (f *fakeService) Open(ctx context.Context, id data.UID) (service.Download, error) {
	if f.open != nil {
		return f.open(ctx, id)
	}
	return service.Download{}, errors.New("unexpected Open")
}

func (f *fakeService) DeleteFile(ctx context.Context, id data.UID) error {
	if f.deleteFile != nil {
		return f.deleteFile(ctx, id)
	}
	return errors.New("unexpected DeleteFile")
}

func (f *fakeService) RegisterShard(ctx context.Context, p service.RegisterShardParams) (data.Shard, error) {
	if f.registerShard != nil {
		return f.registerShard(ctx, p)
	}
	return data.Shard{}, errors.New("unexpected RegisterShard")
}

func (f *fakeService) ListShards(ctx context.Context, limit, offset int) ([]data.Shard, int64, error) {
	if f.listShards != nil {
		return f.listShards(ctx, limit, offset)
	}
	return nil, 0, errors.New("unexpected ListShards")
}

func (f *fakeService) GetShard(ctx context.Context, id string) (data.Shard, error) {
	if f.getShard != nil {
		return f.getShard(ctx, id)
	}
	return data.Shard{}, errors.New("unexpected GetShard")
}

func (f *fakeService) UpdateShard(ctx context.Context, id string, patch data.ShardPatch) (data.Shard, error) {
	if f.updateShard != nil {
		return f.updateShard(ctx, id, patch)
	}
	return data.Shard{}, errors.New("unexpected UpdateShard")
}

func (f *fakeService) DeleteShard(ctx context.Context, id string) error {
	if f.deleteShard != nil {
		return f.deleteShard(ctx, id)
	}
	return errors.New("unexpected DeleteShard")
}

func (f *fakeService) UseNonce(ctx context.Context, nonce string, now time.Time, ttl time.Duration) (bool, error) {
	if f.useNonce != nil {
		return f.useNonce(ctx, nonce, now, ttl)
	}
	return true, nil
}

func newHandlerApp(h *Handler) *fiber.App {
	app := fiber.New(fiber.Config{
		JSONEncoder: marshalJSON,
		JSONDecoder: unmarshalJSON,
	})
	app.Get("/ping", h.Ping)
	app.Post("/file", h.Upload)
	app.Get("/file/:id", h.Download)
	app.Delete("/file/:id", h.DeleteFile)
	app.Post("/shards", h.CreateShard)
	app.Get("/shards", h.ListShards)
	app.Get("/shards/:id", h.GetShard)
	app.Patch("/shards/:id", h.UpdateShard)
	app.Delete("/shards/:id", h.DeleteShard)
	return app
}

func multipartForm(t *testing.T, field, filename string, content []byte) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile(field, filename)
	require.NoError(t, err)
	_, err = fw.Write(content)
	require.NoError(t, err)
	require.NoError(t, mw.Close())
	return &buf, mw.FormDataContentType()
}

func doRequest(t *testing.T, app *fiber.App, req *http.Request) (*http.Response, string) {
	t.Helper()
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp, string(body)
}

func TestHandler_Ping(t *testing.T) {
	app := newHandlerApp(NewHandler(&fakeService{}))

	tests := []struct {
		name       string
		method     string
		target     string
		wantStatus int
		wantBody   string
	}{
		{"success", http.MethodGet, "/ping", fiber.StatusOK, `{"status":"ok"}`},
		{"wrong method", http.MethodPost, "/ping", fiber.StatusMethodNotAllowed, ""},
		{"unknown path", http.MethodGet, "/ping/extra", fiber.StatusNotFound, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.target, nil)
			resp, body := doRequest(t, app, req)
			require.Equal(t, tt.wantStatus, resp.StatusCode)
			if tt.wantBody != "" {
				require.Equal(t, tt.wantBody, body)
			}
		})
	}
}

func TestHandler_Upload(t *testing.T) {
	uid := data.NewUID()

	t.Run("success", func(t *testing.T) {
		var gotParams service.UploadParams
		var gotBody []byte
		svc := &fakeService{
			upload: func(_ context.Context, p service.UploadParams, r io.Reader) (data.File, error) {
				gotParams = p
				var err error
				gotBody, err = io.ReadAll(r)
				if err != nil {
					return data.File{}, err
				}
				return data.File{
					ID:          uid,
					Name:        p.Name,
					ContentType: p.ContentType,
					Size:        int64(len(gotBody)),
				}, nil
			},
		}
		app := newHandlerApp(NewHandler(svc))

		buf, contentType := multipartForm(t, "file", "Photo.TXT", []byte("hello"))
		req := httptest.NewRequest(http.MethodPost, "/file", buf)
		req.Header.Set("Content-Type", contentType)

		resp, body := doRequest(t, app, req)
		require.Equal(t, fiber.StatusCreated, resp.StatusCode)
		require.Equal(t, `{"id":"`+uid.String()+`"}`, body)
		require.Equal(t, "Photo.TXT", gotParams.Name)
		require.Equal(t, ".txt", gotParams.Ext)
		require.NotEmpty(t, gotParams.ContentType)
		require.Equal(t, "hello", string(gotBody))
	})

	t.Run("missing file field", func(t *testing.T) {
		app := newHandlerApp(NewHandler(&fakeService{}))
		req := httptest.NewRequest(http.MethodPost, "/file", strings.NewReader("not multipart"))
		req.Header.Set("Content-Type", "text/plain")
		resp, _ := doRequest(t, app, req)
		require.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
	})

	t.Run("invalid extension", func(t *testing.T) {
		app := newHandlerApp(NewHandler(&fakeService{}))
		buf, contentType := multipartForm(t, "file", "bad-name.weird-ext", []byte("x"))
		req := httptest.NewRequest(http.MethodPost, "/file", buf)
		req.Header.Set("Content-Type", contentType)
		resp, _ := doRequest(t, app, req)
		require.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
	})

	tests := []struct {
		name       string
		err        error
		wantStatus int
	}{
		{"no shards", service.ErrNoShards, fiber.StatusServiceUnavailable},
		{"upload failed", service.ErrUploadFailed, fiber.StatusBadGateway},
		{"internal", errors.New("database is down"), fiber.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &fakeService{
				upload: func(context.Context, service.UploadParams, io.Reader) (data.File, error) {
					return data.File{}, tt.err
				},
			}
			app := newHandlerApp(NewHandler(svc))
			buf, contentType := multipartForm(t, "file", "file.txt", []byte("x"))
			req := httptest.NewRequest(http.MethodPost, "/file", buf)
			req.Header.Set("Content-Type", contentType)
			resp, _ := doRequest(t, app, req)
			require.Equal(t, tt.wantStatus, resp.StatusCode)
		})
	}
}

func TestHandler_Download(t *testing.T) {
	uid := data.NewUID()

	t.Run("success", func(t *testing.T) {
		content := []byte("file-bytes")
		svc := &fakeService{
			open: func(_ context.Context, id data.UID) (service.Download, error) {
				require.Equal(t, uid, id)
				return service.Download{
					File: data.File{
						ID:          uid,
						Name:        "greeting.txt",
						ContentType: "text/plain",
						Size:        int64(len(content)),
						Checksum:    "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
					},
					Body: io.NopCloser(bytes.NewReader(content)),
				}, nil
			},
		}
		app := newHandlerApp(NewHandler(svc))

		req := httptest.NewRequest(http.MethodGet, "/file/"+uid.String(), nil)
		resp, body := doRequest(t, app, req)
		require.Equal(t, fiber.StatusOK, resp.StatusCode)
		require.Equal(t, string(content), body)
		require.Equal(t, "text/plain", resp.Header.Get("Content-Type"))
		require.Contains(t, resp.Header.Get("Content-Disposition"), "greeting.txt")
		require.Equal(t, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", resp.Header.Get(ChecksumHeader))
	})

	t.Run("invalid id", func(t *testing.T) {
		app := newHandlerApp(NewHandler(&fakeService{}))
		req := httptest.NewRequest(http.MethodGet, "/file/not-a-valid-id", nil)
		resp, _ := doRequest(t, app, req)
		require.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
	})

	tests := []struct {
		name       string
		err        error
		wantStatus int
	}{
		{"not found", data.ErrNotFound, fiber.StatusNotFound},
		{"no replicas", service.ErrNoReplicas, fiber.StatusBadGateway},
		{"download failed", service.ErrDownloadFailed, fiber.StatusBadGateway},
		{"internal", errors.New("boom"), fiber.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &fakeService{
				open: func(context.Context, data.UID) (service.Download, error) {
					return service.Download{}, tt.err
				},
			}
			app := newHandlerApp(NewHandler(svc))
			req := httptest.NewRequest(http.MethodGet, "/file/"+uid.String(), nil)
			resp, _ := doRequest(t, app, req)
			require.Equal(t, tt.wantStatus, resp.StatusCode)
		})
	}
}

func TestHandler_DeleteFile(t *testing.T) {
	uid := data.NewUID()

	t.Run("success", func(t *testing.T) {
		var gotID data.UID
		svc := &fakeService{
			deleteFile: func(_ context.Context, id data.UID) error {
				gotID = id
				return nil
			},
		}
		app := newHandlerApp(NewHandler(svc))
		req := httptest.NewRequest(http.MethodDelete, "/file/"+uid.String(), nil)
		resp, _ := doRequest(t, app, req)
		require.Equal(t, fiber.StatusNoContent, resp.StatusCode)
		require.Equal(t, uid, gotID)
	})

	t.Run("invalid id", func(t *testing.T) {
		app := newHandlerApp(NewHandler(&fakeService{}))
		req := httptest.NewRequest(http.MethodDelete, "/file/bad", nil)
		resp, _ := doRequest(t, app, req)
		require.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
	})

	tests := []struct {
		name       string
		err        error
		wantStatus int
	}{
		{"not found", data.ErrNotFound, fiber.StatusNotFound},
		{"internal", errors.New("boom"), fiber.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &fakeService{
				deleteFile: func(context.Context, data.UID) error {
					return tt.err
				},
			}
			app := newHandlerApp(NewHandler(svc))
			req := httptest.NewRequest(http.MethodDelete, "/file/"+uid.String(), nil)
			resp, _ := doRequest(t, app, req)
			require.Equal(t, tt.wantStatus, resp.StatusCode)
		})
	}
}

func TestHandler_CreateShard(t *testing.T) {
	id := data.NewUID().String()
	shard := data.Shard{
		ID:        id,
		Name:      "shard1",
		URL:       "http://localhost:9090",
		SecretKey: "0123456789abcdef0123456789abcdef",
		Weight:    1,
		Enabled:   true,
		Healthy:   true,
	}

	t.Run("success", func(t *testing.T) {
		var got service.RegisterShardParams
		svc := &fakeService{
			registerShard: func(_ context.Context, p service.RegisterShardParams) (data.Shard, error) {
				got = p
				return shard, nil
			},
		}
		app := newHandlerApp(NewHandler(svc))
		body := `{"name":"shard1","url":"http://localhost:9090","secret_key":"0123456789abcdef0123456789abcdef","weight":2}`
		req := httptest.NewRequest(http.MethodPost, "/shards", strings.NewReader(body))
		resp, respBody := doRequest(t, app, req)
		require.Equal(t, fiber.StatusCreated, resp.StatusCode)
		require.Contains(t, respBody, `"name":"shard1"`)
		require.NotContains(t, respBody, "secret_key")
		require.Equal(t, "shard1", got.Name)
		require.Equal(t, 2, got.Weight)
	})

	t.Run("invalid json", func(t *testing.T) {
		app := newHandlerApp(NewHandler(&fakeService{}))
		req := httptest.NewRequest(http.MethodPost, "/shards", strings.NewReader(`{`))
		resp, _ := doRequest(t, app, req)
		require.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
	})

	tests := []struct {
		name       string
		err        error
		wantStatus int
	}{
		{"invalid params", service.ErrInvalidShard, fiber.StatusBadRequest},
		{"duplicate", data.ErrShardExists, fiber.StatusConflict},
		{"internal", errors.New("db down"), fiber.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &fakeService{
				registerShard: func(context.Context, service.RegisterShardParams) (data.Shard, error) {
					return data.Shard{}, tt.err
				},
			}
			app := newHandlerApp(NewHandler(svc))
			req := httptest.NewRequest(http.MethodPost, "/shards", strings.NewReader(`{}`))
			resp, _ := doRequest(t, app, req)
			require.Equal(t, tt.wantStatus, resp.StatusCode)
		})
	}
}

func TestHandler_ListShards(t *testing.T) {
	shard := data.Shard{ID: data.NewUID().String(), Name: "shard1", SecretKey: "secret-key-that-must-not-leak"}

	t.Run("success", func(t *testing.T) {
		svc := &fakeService{
			listShards: func(_ context.Context, limit, offset int) ([]data.Shard, int64, error) {
				require.Equal(t, service.DefaultShardPageLimit, limit)
				require.Equal(t, 0, offset)
				return []data.Shard{shard}, 1, nil
			},
		}
		app := newHandlerApp(NewHandler(svc))
		req := httptest.NewRequest(http.MethodGet, "/shards", nil)
		resp, body := doRequest(t, app, req)
		require.Equal(t, fiber.StatusOK, resp.StatusCode)
		require.Contains(t, body, `"name":"shard1"`)
		require.Contains(t, body, `"total":1`)
		require.Contains(t, body, `"limit":50`)
		require.Contains(t, body, `"offset":0`)
		require.NotContains(t, body, "secret-key-that-must-not-leak")
	})

	t.Run("custom pagination", func(t *testing.T) {
		svc := &fakeService{
			listShards: func(_ context.Context, limit, offset int) ([]data.Shard, int64, error) {
				require.Equal(t, 10, limit)
				require.Equal(t, 20, offset)
				return []data.Shard{shard}, 35, nil
			},
		}
		app := newHandlerApp(NewHandler(svc))
		req := httptest.NewRequest(http.MethodGet, "/shards?limit=10&offset=20", nil)
		resp, body := doRequest(t, app, req)
		require.Equal(t, fiber.StatusOK, resp.StatusCode)
		require.Contains(t, body, `"total":35`)
		require.Contains(t, body, `"limit":10`)
		require.Contains(t, body, `"offset":20`)
	})

	tests := []struct {
		name   string
		target string
	}{
		{"bad limit", "/shards?limit=abc"},
		{"zero limit", "/shards?limit=0"},
		{"limit too large", "/shards?limit=201"},
		{"negative offset", "/shards?offset=-1"},
		{"bad offset", "/shards?offset=abc"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := newHandlerApp(NewHandler(&fakeService{}))
			req := httptest.NewRequest(http.MethodGet, tt.target, nil)
			resp, _ := doRequest(t, app, req)
			require.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
		})
	}

	t.Run("empty", func(t *testing.T) {
		svc := &fakeService{
			listShards: func(context.Context, int, int) ([]data.Shard, int64, error) {
				return nil, 0, nil
			},
		}
		app := newHandlerApp(NewHandler(svc))
		req := httptest.NewRequest(http.MethodGet, "/shards", nil)
		resp, body := doRequest(t, app, req)
		require.Equal(t, fiber.StatusOK, resp.StatusCode)
		require.Equal(t, `{"shards":[],"total":0,"limit":50,"offset":0}`, body)
	})

	t.Run("error", func(t *testing.T) {
		svc := &fakeService{
			listShards: func(context.Context, int, int) ([]data.Shard, int64, error) {
				return nil, 0, errors.New("db down")
			},
		}
		app := newHandlerApp(NewHandler(svc))
		req := httptest.NewRequest(http.MethodGet, "/shards", nil)
		resp, _ := doRequest(t, app, req)
		require.Equal(t, fiber.StatusInternalServerError, resp.StatusCode)
	})
}

func TestHandler_GetShard(t *testing.T) {
	id := data.NewUID().String()

	t.Run("success", func(t *testing.T) {
		svc := &fakeService{
			getShard: func(_ context.Context, gotID string) (data.Shard, error) {
				require.Equal(t, id, gotID)
				return data.Shard{ID: id, Name: "shard1"}, nil
			},
		}
		app := newHandlerApp(NewHandler(svc))
		req := httptest.NewRequest(http.MethodGet, "/shards/"+id, nil)
		resp, body := doRequest(t, app, req)
		require.Equal(t, fiber.StatusOK, resp.StatusCode)
		require.Contains(t, body, `"id":"`+id+`"`)
	})

	t.Run("invalid id", func(t *testing.T) {
		svc := &fakeService{
			getShard: func(context.Context, string) (data.Shard, error) {
				return data.Shard{}, data.ErrInvalidID
			},
		}
		app := newHandlerApp(NewHandler(svc))
		req := httptest.NewRequest(http.MethodGet, "/shards/bad", nil)
		resp, _ := doRequest(t, app, req)
		require.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
	})

	t.Run("not found", func(t *testing.T) {
		svc := &fakeService{
			getShard: func(context.Context, string) (data.Shard, error) {
				return data.Shard{}, data.ErrNotFound
			},
		}
		app := newHandlerApp(NewHandler(svc))
		req := httptest.NewRequest(http.MethodGet, "/shards/"+id, nil)
		resp, _ := doRequest(t, app, req)
		require.Equal(t, fiber.StatusNotFound, resp.StatusCode)
	})
}

func TestHandler_UpdateShard(t *testing.T) {
	id := data.NewUID().String()

	t.Run("success", func(t *testing.T) {
		var gotPatch data.ShardPatch
		svc := &fakeService{
			updateShard: func(_ context.Context, gotID string, patch data.ShardPatch) (data.Shard, error) {
				require.Equal(t, id, gotID)
				gotPatch = patch
				return data.Shard{ID: id, Name: "shard1", Weight: *patch.Weight}, nil
			},
		}
		app := newHandlerApp(NewHandler(svc))
		req := httptest.NewRequest(http.MethodPatch, "/shards/"+id,
			strings.NewReader(`{"weight":5,"enabled":false,"url":"http://new:9090"}`))
		resp, body := doRequest(t, app, req)
		require.Equal(t, fiber.StatusOK, resp.StatusCode)
		require.Contains(t, body, `"weight":5`)
		require.NotNil(t, gotPatch.Weight)
		require.Equal(t, 5, *gotPatch.Weight)
		require.NotNil(t, gotPatch.Enabled)
		require.False(t, *gotPatch.Enabled)
		require.NotNil(t, gotPatch.URL)
		require.Equal(t, "http://new:9090", *gotPatch.URL)
		require.Nil(t, gotPatch.SecretKey)
	})

	t.Run("invalid json", func(t *testing.T) {
		app := newHandlerApp(NewHandler(&fakeService{}))
		req := httptest.NewRequest(http.MethodPatch, "/shards/"+id, strings.NewReader(`{`))
		resp, _ := doRequest(t, app, req)
		require.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
	})

	tests := []struct {
		name       string
		err        error
		wantStatus int
	}{
		{"invalid id", data.ErrInvalidID, fiber.StatusBadRequest},
		{"invalid patch", service.ErrInvalidShard, fiber.StatusBadRequest},
		{"not found", data.ErrNotFound, fiber.StatusNotFound},
		{"internal", errors.New("boom"), fiber.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &fakeService{
				updateShard: func(context.Context, string, data.ShardPatch) (data.Shard, error) {
					return data.Shard{}, tt.err
				},
			}
			app := newHandlerApp(NewHandler(svc))
			req := httptest.NewRequest(http.MethodPatch, "/shards/"+id, strings.NewReader(`{}`))
			resp, _ := doRequest(t, app, req)
			require.Equal(t, tt.wantStatus, resp.StatusCode)
		})
	}
}

func TestHandler_DeleteShard(t *testing.T) {
	id := data.NewUID().String()

	t.Run("success", func(t *testing.T) {
		svc := &fakeService{
			deleteShard: func(_ context.Context, gotID string) error {
				require.Equal(t, id, gotID)
				return nil
			},
		}
		app := newHandlerApp(NewHandler(svc))
		req := httptest.NewRequest(http.MethodDelete, "/shards/"+id, nil)
		resp, _ := doRequest(t, app, req)
		require.Equal(t, fiber.StatusNoContent, resp.StatusCode)
	})

	tests := []struct {
		name       string
		err        error
		wantStatus int
	}{
		{"invalid id", data.ErrInvalidID, fiber.StatusBadRequest},
		{"in use", data.ErrShardInUse, fiber.StatusConflict},
		{"not found", data.ErrNotFound, fiber.StatusNotFound},
		{"internal", errors.New("boom"), fiber.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &fakeService{
				deleteShard: func(context.Context, string) error {
					return tt.err
				},
			}
			app := newHandlerApp(NewHandler(svc))
			req := httptest.NewRequest(http.MethodDelete, "/shards/"+id, nil)
			resp, _ := doRequest(t, app, req)
			require.Equal(t, tt.wantStatus, resp.StatusCode)
		})
	}
}

func TestCleanFilename(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"unix path", "../../etc/passwd", "passwd"},
		{"windows path", `C:\dir\file.txt`, "file.txt"},
		{"control characters", "bad\x00name\n.txt", "badname.txt"},
		{"empty", "", "file"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, cleanFilename(tt.in))
		})
	}
}

func TestContentDisposition(t *testing.T) {
	tests := []struct {
		name     string
		in       string
		want     string
		contains string
	}{
		{"empty", "", "", ""},
		{"simple", "greeting.txt", "attachment; filename=greeting.txt", "greeting.txt"},
		{"spaces", "my file.txt", `attachment; filename="my file.txt"`, "my file.txt"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := contentDisposition(tt.in)
			if tt.want != "" {
				require.Equal(t, tt.want, got)
			}
			if tt.contains != "" {
				require.Contains(t, got, tt.contains)
			}
		})
	}
}

func TestMapServiceError(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
	}{
		{"bad ext", data.ErrBadExt, fiber.StatusBadRequest},
		{"invalid id", data.ErrInvalidID, fiber.StatusBadRequest},
		{"invalid shard", service.ErrInvalidShard, fiber.StatusBadRequest},
		{"not found", data.ErrNotFound, fiber.StatusNotFound},
		{"shard exists", data.ErrShardExists, fiber.StatusConflict},
		{"shard in use", data.ErrShardInUse, fiber.StatusConflict},
		{"no shards", service.ErrNoShards, fiber.StatusServiceUnavailable},
		{"no replicas", service.ErrNoReplicas, fiber.StatusBadGateway},
		{"upload failed", service.ErrUploadFailed, fiber.StatusBadGateway},
		{"download failed", service.ErrDownloadFailed, fiber.StatusBadGateway},
		{"corrupt", data.ErrCorrupt, fiber.StatusBadGateway},
		{"internal", errors.New("boom"), fiber.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := mapServiceError(tt.err)
			fe, ok := errors.AsType[*fiber.Error](err)
			require.True(t, ok)
			require.Equal(t, tt.wantStatus, fe.Code)
		})
	}
}
