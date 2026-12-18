package shardclient

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"ark/master/app/data"
	"ark/master/app/security"
)

const testSecret = "0123456789abcdef0123456789abcdef"

func verifySignedRequest(r *http.Request, body []byte, secret string) error {
	sig := r.Header.Get("X-Signature")
	ts := r.Header.Get("X-Timestamp")
	nonce := r.Header.Get("X-Nonce")
	if sig == "" || ts == "" || nonce == "" {
		return errors.New("missing signature headers")
	}
	if _, err := strconv.ParseInt(ts, 10, 64); err != nil {
		return fmt.Errorf("invalid timestamp: %w", err)
	}
	sum := sha256.Sum256(body)
	bodyHash := hex.EncodeToString(sum[:])
	want := hex.EncodeToString(security.SignRequestHash(
		[]byte(secret), r.Method, r.URL.RequestURI(), ts, nonce, bodyHash))
	if sig != want {
		return errors.New("signature mismatch")
	}
	return nil
}

func newUploadRequest(t *testing.T, filename string, content []byte) UploadRequest {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	if _, err := fw.Write(content); err != nil {
		t.Fatalf("write part: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return UploadRequest{
		Body:                 bytes.NewReader(buf.Bytes()),
		Size:                 int64(buf.Len()),
		BodySHA256:           hex.EncodeToString(sum[:]),
		MultipartContentType: mw.FormDataContentType(),
	}
}

func TestClient_Ping(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
		url     string
		wantErr bool
	}{
		{
			name: "success",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/ping" {
					http.NotFound(w, r)
					return
				}
				_, _ = w.Write([]byte(`{"status":"ok"}`))
			},
		},
		{
			name: "unexpected status",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusServiceUnavailable)
			},
			wantErr: true,
		},
		{
			name: "invalid json",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{`))
			},
			wantErr: true,
		},
		{
			name: "wrong status field",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"status":"degraded"}`))
			},
			wantErr: true,
		},
		{
			name:    "invalid url",
			handler: func(http.ResponseWriter, *http.Request) {},
			url:     "ftp://example",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			url := tt.url
			if url == "" {
				srv := httptest.NewServer(tt.handler)
				defer srv.Close()
				url = srv.URL
			}
			err := New(time.Second).Ping(t.Context(), Target{URL: url, SecretKey: testSecret})
			if tt.wantErr {
				if err == nil {
					t.Fatal("Ping succeeded, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("Ping: %v", err)
			}
		})
	}
}

func TestClient_PingUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close()

	err := New(time.Second).Ping(t.Context(), Target{URL: url, SecretKey: testSecret})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Ping err = %v, want ErrUnavailable", err)
	}
}

func TestClient_Upload(t *testing.T) {
	shardID := data.NewUID()

	t.Run("success", func(t *testing.T) {
		var gotFilename, gotContentType string
		var gotBody []byte

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/file" {
				http.NotFound(w, r)
				return
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if err := verifySignedRequest(r, body, testSecret); err != nil {
				http.Error(w, err.Error(), http.StatusUnauthorized)
				return
			}
			mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || mediaType != "multipart/form-data" {
				http.Error(w, "bad content type", http.StatusBadRequest)
				return
			}
			mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])
			form, err := mr.ReadForm(1 << 20)
			if err != nil {
				http.Error(w, "bad multipart", http.StatusBadRequest)
				return
			}
			files := form.File["file"]
			if len(files) != 1 {
				http.Error(w, "missing file part", http.StatusBadRequest)
				return
			}
			gotFilename = files[0].Filename
			gotContentType = files[0].Header.Get("Content-Type")
			f, err := files[0].Open()
			if err != nil {
				http.Error(w, "open part", http.StatusInternalServerError)
				return
			}
			defer f.Close()
			gotBody, _ = io.ReadAll(f)

			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"` + shardID.String() + `"}`))
		}))
		defer srv.Close()

		client := New(time.Second)
		id, err := client.Upload(t.Context(), Target{URL: srv.URL, SecretKey: testSecret},
			newUploadRequest(t, "note.txt", []byte("hello shard")))
		if err != nil {
			t.Fatalf("Upload: %v", err)
		}
		if id != shardID {
			t.Fatalf("id = %q, want %q", id, shardID)
		}
		if gotFilename != "note.txt" {
			t.Fatalf("filename = %q, want note.txt", gotFilename)
		}
		if gotContentType != "application/octet-stream" {
			t.Fatalf("part content type = %q, want application/octet-stream", gotContentType)
		}
		if string(gotBody) != "hello shard" {
			t.Fatalf("body = %q, want hello shard", gotBody)
		}
	})

	t.Run("bad status", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "storage is full", http.StatusInsufficientStorage)
		}))
		defer srv.Close()

		_, err := New(time.Second).Upload(t.Context(), Target{URL: srv.URL, SecretKey: testSecret},
			newUploadRequest(t, "note.txt", []byte("x")))
		var statusErr *StatusError
		if !errors.As(err, &statusErr) || statusErr.StatusCode != http.StatusInsufficientStorage {
			t.Fatalf("Upload err = %v, want StatusError 507", err)
		}
	})

	t.Run("invalid json response", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{`))
		}))
		defer srv.Close()

		_, err := New(time.Second).Upload(t.Context(), Target{URL: srv.URL, SecretKey: testSecret},
			newUploadRequest(t, "note.txt", []byte("x")))
		if err == nil {
			t.Fatal("Upload succeeded, want error")
		}
	})

	t.Run("invalid id response", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"bad"}`))
		}))
		defer srv.Close()

		_, err := New(time.Second).Upload(t.Context(), Target{URL: srv.URL, SecretKey: testSecret},
			newUploadRequest(t, "note.txt", []byte("x")))
		if !errors.Is(err, data.ErrInvalidID) {
			t.Fatalf("Upload err = %v, want ErrInvalidID", err)
		}
	})

	t.Run("unavailable", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		url := srv.URL
		srv.Close()

		_, err := New(time.Second).Upload(t.Context(), Target{URL: url, SecretKey: testSecret},
			newUploadRequest(t, "note.txt", []byte("x")))
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("Upload err = %v, want ErrUnavailable", err)
		}
	})
}

func TestClient_Download(t *testing.T) {
	fileID := data.NewUID()

	t.Run("success", func(t *testing.T) {
		content := []byte("file-bytes")
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/file/"+fileID.String() {
				http.NotFound(w, r)
				return
			}
			body, _ := io.ReadAll(r.Body)
			if err := verifySignedRequest(r, body, testSecret); err != nil {
				http.Error(w, err.Error(), http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("X-Checksum-SHA256", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
			_, _ = w.Write(content)
		}))
		defer srv.Close()

		resp, err := New(time.Second).Download(t.Context(), Target{URL: srv.URL, SecretKey: testSecret}, fileID)
		if err != nil {
			t.Fatalf("Download: %v", err)
		}
		defer resp.Body.Close()
		got, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		if string(got) != string(content) {
			t.Fatalf("body = %q, want %q", got, content)
		}
		if resp.ContentType != "text/plain" {
			t.Fatalf("ContentType = %q, want text/plain", resp.ContentType)
		}
		if resp.Checksum != "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" {
			t.Fatalf("Checksum = %q, want stored checksum", resp.Checksum)
		}
	})

	t.Run("not found", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "file not found", http.StatusNotFound)
		}))
		defer srv.Close()

		_, err := New(time.Second).Download(t.Context(), Target{URL: srv.URL, SecretKey: testSecret}, fileID)
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("Download err = %v, want ErrNotFound", err)
		}
	})

	t.Run("server error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		}))
		defer srv.Close()

		_, err := New(time.Second).Download(t.Context(), Target{URL: srv.URL, SecretKey: testSecret}, fileID)
		var statusErr *StatusError
		if !errors.As(err, &statusErr) || statusErr.StatusCode != http.StatusInternalServerError {
			t.Fatalf("Download err = %v, want StatusError 500", err)
		}
	})

	t.Run("invalid id", func(t *testing.T) {
		_, err := New(time.Second).Download(t.Context(), Target{URL: "http://localhost", SecretKey: testSecret}, data.UID("bad"))
		if !errors.Is(err, data.ErrInvalidID) {
			t.Fatalf("Download err = %v, want ErrInvalidID", err)
		}
	})

	t.Run("unavailable", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		url := srv.URL
		srv.Close()

		_, err := New(time.Second).Download(t.Context(), Target{URL: url, SecretKey: testSecret}, fileID)
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("Download err = %v, want ErrUnavailable", err)
		}
	})
}

func TestClient_Delete(t *testing.T) {
	fileID := data.NewUID()

	t.Run("success", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodDelete || r.URL.Path != "/file/"+fileID.String() {
				http.NotFound(w, r)
				return
			}
			body, _ := io.ReadAll(r.Body)
			if err := verifySignedRequest(r, body, testSecret); err != nil {
				http.Error(w, err.Error(), http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}))
		defer srv.Close()

		err := New(time.Second).Delete(t.Context(), Target{URL: srv.URL, SecretKey: testSecret}, fileID)
		if err != nil {
			t.Fatalf("Delete: %v", err)
		}
	})

	t.Run("not found", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "file not found", http.StatusNotFound)
		}))
		defer srv.Close()

		err := New(time.Second).Delete(t.Context(), Target{URL: srv.URL, SecretKey: testSecret}, fileID)
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("Delete err = %v, want ErrNotFound", err)
		}
	})

	t.Run("server error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		}))
		defer srv.Close()

		err := New(time.Second).Delete(t.Context(), Target{URL: srv.URL, SecretKey: testSecret}, fileID)
		var statusErr *StatusError
		if !errors.As(err, &statusErr) || statusErr.StatusCode != http.StatusInternalServerError {
			t.Fatalf("Delete err = %v, want StatusError 500", err)
		}
	})

	t.Run("invalid id", func(t *testing.T) {
		err := New(time.Second).Delete(t.Context(), Target{URL: "http://localhost", SecretKey: testSecret}, data.UID("bad"))
		if !errors.Is(err, data.ErrInvalidID) {
			t.Fatalf("Delete err = %v, want ErrInvalidID", err)
		}
	})

	t.Run("unavailable", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		url := srv.URL
		srv.Close()

		err := New(time.Second).Delete(t.Context(), Target{URL: url, SecretKey: testSecret}, fileID)
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("Delete err = %v, want ErrUnavailable", err)
		}
	})
}

func TestEndpoint(t *testing.T) {
	tests := []struct {
		name    string
		base    string
		path    string
		want    string
		wantErr bool
	}{
		{"simple", "http://localhost:9090", "/file", "http://localhost:9090/file", false},
		{"trailing slash", "http://localhost:9090/", "/file", "http://localhost:9090/file", false},
		{"prefix path", "http://localhost:9090/prefix/", "/ping", "http://localhost:9090/prefix/ping", false},
		{"query stripped", "http://localhost:9090?x=1", "/file", "http://localhost:9090/file", false},
		{"missing scheme", "localhost:9090", "/file", "", true},
		{"bad scheme", "ftp://localhost", "/file", "", true},
		{"empty host", "http:///file", "/file", "", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := endpoint(tt.base, tt.path)
			if tt.wantErr {
				if err == nil {
					t.Fatal("endpoint succeeded, want error")
				}
				if !errors.Is(err, ErrUnavailable) {
					t.Fatalf("endpoint err = %v, want ErrUnavailable", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("endpoint: %v", err)
			}
			if got != tt.want {
				t.Fatalf("endpoint = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRandomNonce(t *testing.T) {
	a, b := randomNonce(), randomNonce()
	if len(a) != 32 || len(b) != 32 {
		t.Fatalf("nonce lengths = %d/%d, want 32", len(a), len(b))
	}
	if a == b {
		t.Fatal("two nonces are equal")
	}
}

func TestNew_DefaultTimeout(t *testing.T) {
	client := New(0)
	if client.timeout <= 0 {
		t.Fatalf("timeout = %v, want positive", client.timeout)
	}
	if client.HTTP == nil {
		t.Fatal("HTTP client is nil")
	}
}
