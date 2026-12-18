package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	storage "ark/shard/app/data"

	"github.com/gofiber/fiber/v3"
)

type fakeFileStore struct {
	upload func(ctx context.Context, p storage.UploadParams, r io.Reader) (storage.File, error)
	open   func(ctx context.Context, id storage.UID) (storage.File, *os.File, error)
	remove func(ctx context.Context, id storage.UID) error
}

func (f *fakeFileStore) Upload(ctx context.Context, p storage.UploadParams, r io.Reader) (storage.File, error) {
	return f.upload(ctx, p, r)
}

func (f *fakeFileStore) Open(ctx context.Context, id storage.UID) (storage.File, *os.File, error) {
	return f.open(ctx, id)
}

func (f *fakeFileStore) Delete(ctx context.Context, id storage.UID) error {
	if f.remove != nil {
		return f.remove(ctx, id)
	}
	return errors.New("unexpected Delete")
}

func newHandlerApp(h *Handler) *fiber.App {
	app := fiber.New(fiber.Config{
		JSONEncoder: marshalJSON,
		JSONDecoder: unmarshalJSON,
	})
	app.Get("/ping", h.Ping)
	app.Post("/file", h.Upload)
	app.Get("/file/:id", h.Download)
	app.Delete("/file/:id", h.Delete)
	return app
}

func multipartForm(t *testing.T, field, filename string, content []byte) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile(field, filename)
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	if _, err := fw.Write(content); err != nil {
		t.Fatalf("write form file: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}
	return &buf, mw.FormDataContentType()
}

func doRequest(t *testing.T, app *fiber.App, req *http.Request) (*http.Response, string) {
	t.Helper()
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return resp, string(body)
}

func TestHandler_Ping(t *testing.T) {
	app := newHandlerApp(NewHandler(nil))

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
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
			if tt.wantBody != "" && body != tt.wantBody {
				t.Fatalf("body = %q, want %q", body, tt.wantBody)
			}
		})
	}
}

func TestHandler_Upload(t *testing.T) {
	uid := storage.NewUID()
	t.Run("success", func(t *testing.T) {
		var gotParams storage.UploadParams
		var gotBody []byte
		store := &fakeFileStore{
			upload: func(_ context.Context, p storage.UploadParams, r io.Reader) (storage.File, error) {
				gotParams = p
				var err error
				gotBody, err = io.ReadAll(r)
				if err != nil {
					return storage.File{}, err
				}
				return storage.File{
					ID:          uid,
					Folder:      "0/0",
					Ext:         p.Ext,
					Name:        p.Name,
					ContentType: p.ContentType,
					Size:        int64(len(gotBody)),
				}, nil
			},
		}
		app := newHandlerApp(NewHandler(store))

		buf, contentType := multipartForm(t, "file", "Photo.TXT", []byte("hello"))
		req := httptest.NewRequest(http.MethodPost, "/file", buf)
		req.Header.Set("Content-Type", contentType)

		resp, body := doRequest(t, app, req)
		if resp.StatusCode != fiber.StatusCreated {
			t.Fatalf("status = %d, want %d", resp.StatusCode, fiber.StatusCreated)
		}
		wantBody := `{"id":"` + uid.String() + `"}`
		if body != wantBody {
			t.Fatalf("body = %q, want %q", body, wantBody)
		}
		if gotParams.Name != "Photo.TXT" || gotParams.Ext != ".txt" {
			t.Fatalf("params = %+v, want Name=Photo.TXT Ext=.txt", gotParams)
		}
		if gotParams.ContentType == "" {
			t.Fatal("ContentType is empty")
		}
		if string(gotBody) != "hello" {
			t.Fatalf("uploaded body = %q, want %q", gotBody, "hello")
		}
	})

	t.Run("missing file field", func(t *testing.T) {
		app := newHandlerApp(NewHandler(&fakeFileStore{}))

		req := httptest.NewRequest(http.MethodPost, "/file", strings.NewReader("not multipart"))
		req.Header.Set("Content-Type", "text/plain")

		resp, _ := doRequest(t, app, req)
		if resp.StatusCode != fiber.StatusBadRequest {
			t.Fatalf("status = %d, want %d", resp.StatusCode, fiber.StatusBadRequest)
		}
	})

	t.Run("service error", func(t *testing.T) {
		store := &fakeFileStore{
			upload: func(context.Context, storage.UploadParams, io.Reader) (storage.File, error) {
				return storage.File{}, errors.New("database is down")
			},
		}
		app := newHandlerApp(NewHandler(store))

		buf, contentType := multipartForm(t, "file", "file.txt", []byte("x"))
		req := httptest.NewRequest(http.MethodPost, "/file", buf)
		req.Header.Set("Content-Type", contentType)

		resp, _ := doRequest(t, app, req)
		if resp.StatusCode != fiber.StatusInternalServerError {
			t.Fatalf("status = %d, want %d", resp.StatusCode, fiber.StatusInternalServerError)
		}
	})
}

func TestHandler_Download(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		uid := storage.NewUID()
		content := []byte("file-bytes")
		blobPath := t.TempDir() + "/blob"
		if err := os.WriteFile(blobPath, content, 0o644); err != nil {
			t.Fatalf("write blob: %v", err)
		}
		blob, err := os.Open(blobPath)
		if err != nil {
			t.Fatalf("open blob: %v", err)
		}

		store := &fakeFileStore{
			open: func(_ context.Context, id storage.UID) (storage.File, *os.File, error) {
				if id != uid {
					t.Fatalf("id = %s, want %s", id, uid)
				}
				return storage.File{
					ID:          uid,
					Name:        "greeting.txt",
					ContentType: "text/plain",
					Size:        int64(len(content)),
					Checksum:    "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
				}, blob, nil
			},
		}
		app := newHandlerApp(NewHandler(store))

		req := httptest.NewRequest(http.MethodGet, "/file/"+uid.String(), nil)
		resp, body := doRequest(t, app, req)

		if resp.StatusCode != fiber.StatusOK {
			t.Fatalf("status = %d, want %d", resp.StatusCode, fiber.StatusOK)
		}
		if body != string(content) {
			t.Fatalf("body = %q, want %q", body, content)
		}
		if got := resp.Header.Get("Content-Type"); got != "text/plain" {
			t.Fatalf("Content-Type = %q, want text/plain", got)
		}
		if got := resp.Header.Get("Content-Disposition"); !strings.Contains(got, "greeting.txt") {
			t.Fatalf("Content-Disposition = %q, want filename greeting.txt", got)
		}
		if got := resp.Header.Get(ChecksumHeader); got != "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" {
			t.Fatalf("%s = %q, want checksum", ChecksumHeader, got)
		}
	})

	t.Run("invalid id", func(t *testing.T) {
		app := newHandlerApp(NewHandler(&fakeFileStore{}))

		req := httptest.NewRequest(http.MethodGet, "/file/not-a-valid-id", nil)
		resp, _ := doRequest(t, app, req)
		if resp.StatusCode != fiber.StatusBadRequest {
			t.Fatalf("status = %d, want %d", resp.StatusCode, fiber.StatusBadRequest)
		}
	})

	t.Run("not found", func(t *testing.T) {
		uid := storage.NewUID()
		store := &fakeFileStore{
			open: func(context.Context, storage.UID) (storage.File, *os.File, error) {
				return storage.File{}, nil, storage.ErrNotFound
			},
		}
		app := newHandlerApp(NewHandler(store))

		req := httptest.NewRequest(http.MethodGet, "/file/"+uid.String(), nil)
		resp, _ := doRequest(t, app, req)
		if resp.StatusCode != fiber.StatusNotFound {
			t.Fatalf("status = %d, want %d", resp.StatusCode, fiber.StatusNotFound)
		}
	})
}

func TestHandler_Delete(t *testing.T) {
	uid := storage.NewUID()

	t.Run("success", func(t *testing.T) {
		var gotID storage.UID
		store := &fakeFileStore{
			remove: func(_ context.Context, id storage.UID) error {
				gotID = id
				return nil
			},
		}
		app := newHandlerApp(NewHandler(store))

		req := httptest.NewRequest(http.MethodDelete, "/file/"+uid.String(), nil)
		resp, _ := doRequest(t, app, req)
		if resp.StatusCode != fiber.StatusNoContent {
			t.Fatalf("status = %d, want %d", resp.StatusCode, fiber.StatusNoContent)
		}
		if gotID != uid {
			t.Fatalf("deleted id = %s, want %s", gotID, uid)
		}
	})

	t.Run("invalid id", func(t *testing.T) {
		app := newHandlerApp(NewHandler(&fakeFileStore{}))
		req := httptest.NewRequest(http.MethodDelete, "/file/not-a-valid-id", nil)
		resp, _ := doRequest(t, app, req)
		if resp.StatusCode != fiber.StatusBadRequest {
			t.Fatalf("status = %d, want %d", resp.StatusCode, fiber.StatusBadRequest)
		}
	})

	t.Run("not found", func(t *testing.T) {
		store := &fakeFileStore{
			remove: func(context.Context, storage.UID) error {
				return storage.ErrNotFound
			},
		}
		app := newHandlerApp(NewHandler(store))
		req := httptest.NewRequest(http.MethodDelete, "/file/"+uid.String(), nil)
		resp, _ := doRequest(t, app, req)
		if resp.StatusCode != fiber.StatusNotFound {
			t.Fatalf("status = %d, want %d", resp.StatusCode, fiber.StatusNotFound)
		}
	})

	t.Run("internal error", func(t *testing.T) {
		store := &fakeFileStore{
			remove: func(context.Context, storage.UID) error {
				return errors.New("disk failure")
			},
		}
		app := newHandlerApp(NewHandler(store))
		req := httptest.NewRequest(http.MethodDelete, "/file/"+uid.String(), nil)
		resp, _ := doRequest(t, app, req)
		if resp.StatusCode != fiber.StatusInternalServerError {
			t.Fatalf("status = %d, want %d", resp.StatusCode, fiber.StatusInternalServerError)
		}
	})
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
			if got := cleanFilename(tt.in); got != tt.want {
				t.Fatalf("cleanFilename(%q) = %q, want %q", tt.in, got, tt.want)
			}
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
			if tt.want != "" && got != tt.want {
				t.Fatalf("contentDisposition(%q) = %q, want %q", tt.in, got, tt.want)
			}
			if tt.contains != "" && !strings.Contains(got, tt.contains) {
				t.Fatalf("contentDisposition(%q) = %q, want substring %q", tt.in, got, tt.contains)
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
		{"bad ext", storage.ErrBadExt, fiber.StatusBadRequest},
		{"not found", storage.ErrNotFound, fiber.StatusNotFound},
		{"blob missing", fs.ErrNotExist, fiber.StatusNotFound},
		{"storage full", storage.ErrNoSpace, fiber.StatusInsufficientStorage},
		{"corrupt file", storage.ErrCorrupt, fiber.StatusInternalServerError},
		{"internal", errors.New("boom"), fiber.StatusInternalServerError},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := mapServiceError(tt.err)
			fe, ok := errors.AsType[*fiber.Error](err)
			if !ok {
				t.Fatalf("error type = %T, want *fiber.Error", err)
			}
			if fe.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", fe.Code, tt.wantStatus)
			}
		})
	}
}
