package server

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"ark/shard/app/config"
	storage "ark/shard/app/data"

	"github.com/gofiber/fiber/v3"
)

func TestRegisterRoutes(t *testing.T) {
	uid := storage.NewUID()
	content := []byte("stored-bytes")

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
		app := CreateFiberApp(config.AppConfig{Server: config.Server{SecretKey: testSecret}}, nil)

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
		blobPath := t.TempDir() + "/blob"
		if err := os.WriteFile(blobPath, content, 0o644); err != nil {
			t.Fatalf("write blob: %v", err)
		}

		store := &fakeFileStore{
			upload: func(_ context.Context, p storage.UploadParams, r io.Reader) (storage.File, error) {
				if _, err := io.ReadAll(r); err != nil {
					return storage.File{}, err
				}
				return storage.File{
					ID:          uid,
					Folder:      "0/0",
					Ext:         p.Ext,
					Name:        p.Name,
					ContentType: p.ContentType,
					Size:        4,
				}, nil
			},
			open: func(context.Context, storage.UID) (storage.File, *os.File, error) {
				blob, err := os.Open(blobPath)
				if err != nil {
					return storage.File{}, nil, err
				}
				return storage.File{
					ID:          uid,
					Name:        "note.txt",
					ContentType: "text/plain",
					Size:        int64(len(content)),
				}, blob, nil
			},
			remove: func(_ context.Context, id storage.UID) error {
				if id != uid {
					t.Fatalf("delete id = %s, want %s", id, uid)
				}
				return nil
			},
		}
		app := CreateFiberApp(config.AppConfig{Server: config.Server{SecretKey: testSecret}}, store)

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

	t.Run("unknown route returns 404", func(t *testing.T) {
		app := CreateFiberApp(config.AppConfig{Server: config.Server{SecretKey: testSecret}}, nil)

		req := httptest.NewRequest(http.MethodGet, "/missing", nil)
		resp, _ := doRequest(t, app, req)
		if resp.StatusCode != fiber.StatusNotFound {
			t.Fatalf("status = %d, want %d", resp.StatusCode, fiber.StatusNotFound)
		}
	})
}
