package server

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ark/shard/app/config"
	"ark/shard/app/security"

	"github.com/gofiber/fiber/v3"
)

const testSecret = "0123456789abcdef0123456789abcdef"

var nonceSeq atomic.Uint64

func setSignature(req *http.Request, secret, method, target string, body []byte, ts time.Time, nonce string) {
	tsStr := strconv.FormatInt(ts.Unix(), 10)
	sig := hex.EncodeToString(security.SignRequest([]byte(secret), method, target, tsStr, nonce, body))
	req.Header.Set(SignatureHeader, sig)
	req.Header.Set(TimestampHeader, tsStr)
	req.Header.Set(NonceHeader, nonce)
}

func signCurrentRequest(req *http.Request, secret string, body []byte) {
	nonce := fmt.Sprintf("nonce-%d", nonceSeq.Add(1))
	setSignature(req, secret, req.Method, req.URL.RequestURI(), body, time.Now(), nonce)
}

func TestCreateFiberApp(t *testing.T) {
	cfg := config.AppConfig{Server: config.Server{SecretKey: testSecret}}
	app := CreateFiberApp(cfg, nil)

	tests := []struct {
		name       string
		method     string
		target     string
		body       string
		wantStatus int
		wantBody   string
	}{
		{"ping without signature", http.MethodGet, "/ping", "", fiber.StatusOK, `{"status":"ok"}`},
		{"file without signature", http.MethodPost, "/file", "payload", fiber.StatusUnauthorized, ""},
		{"unknown route", http.MethodGet, "/unknown", "", fiber.StatusNotFound, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.target, strings.NewReader(tt.body))
			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("app.Test: %v", err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("read body: %v", err)
			}
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
			if tt.wantBody != "" && string(body) != tt.wantBody {
				t.Fatalf("body = %q, want %q", body, tt.wantBody)
			}
		})
	}
}

func TestXSignatureMiddleware(t *testing.T) {
	body := []byte("payload")
	now := time.Unix(1_700_000_000, 0)
	window := time.Minute

	tests := []struct {
		name       string
		secret     string
		prepare    func(req *http.Request)
		wantStatus int
	}{
		{
			name:       "missing headers",
			secret:     testSecret,
			prepare:    func(*http.Request) {},
			wantStatus: fiber.StatusUnauthorized,
		},
		{
			name:   "missing timestamp",
			secret: testSecret,
			prepare: func(req *http.Request) {
				req.Header.Set(SignatureHeader, "00")
				req.Header.Set(NonceHeader, "n1")
			},
			wantStatus: fiber.StatusUnauthorized,
		},
		{
			name:   "missing nonce",
			secret: testSecret,
			prepare: func(req *http.Request) {
				req.Header.Set(SignatureHeader, "00")
				req.Header.Set(TimestampHeader, strconv.FormatInt(now.Unix(), 10))
			},
			wantStatus: fiber.StatusUnauthorized,
		},
		{
			name:   "invalid nonce",
			secret: testSecret,
			prepare: func(req *http.Request) {
				setSignature(req, testSecret, http.MethodPost, "/", body, now, "bad nonce")
			},
			wantStatus: fiber.StatusUnauthorized,
		},
		{
			name:   "invalid timestamp",
			secret: testSecret,
			prepare: func(req *http.Request) {
				req.Header.Set(SignatureHeader, "00")
				req.Header.Set(TimestampHeader, "abc")
				req.Header.Set(NonceHeader, "n1")
			},
			wantStatus: fiber.StatusUnauthorized,
		},
		{
			name:   "expired timestamp",
			secret: testSecret,
			prepare: func(req *http.Request) {
				setSignature(req, testSecret, http.MethodPost, "/", body, now.Add(-window-time.Second), "n1")
			},
			wantStatus: fiber.StatusUnauthorized,
		},
		{
			name:   "future timestamp",
			secret: testSecret,
			prepare: func(req *http.Request) {
				setSignature(req, testSecret, http.MethodPost, "/", body, now.Add(window+time.Second), "n1")
			},
			wantStatus: fiber.StatusUnauthorized,
		},
		{
			name:   "invalid hex signature",
			secret: testSecret,
			prepare: func(req *http.Request) {
				setSignature(req, testSecret, http.MethodPost, "/", body, now, "n1")
				req.Header.Set(SignatureHeader, "zz")
			},
			wantStatus: fiber.StatusUnauthorized,
		},
		{
			name:   "wrong signature",
			secret: testSecret,
			prepare: func(req *http.Request) {
				setSignature(req, testSecret, http.MethodPost, "/", body, now, "n1")
				req.Header.Set(SignatureHeader, hex.EncodeToString([]byte("wrong")))
			},
			wantStatus: fiber.StatusUnauthorized,
		},
		{
			name:   "wrong method",
			secret: testSecret,
			prepare: func(req *http.Request) {
				setSignature(req, testSecret, http.MethodGet, "/", body, now, "n1")
			},
			wantStatus: fiber.StatusUnauthorized,
		},
		{
			name:   "wrong target",
			secret: testSecret,
			prepare: func(req *http.Request) {
				setSignature(req, testSecret, http.MethodPost, "/other", body, now, "n1")
			},
			wantStatus: fiber.StatusUnauthorized,
		},
		{
			name:   "wrong body",
			secret: testSecret,
			prepare: func(req *http.Request) {
				setSignature(req, testSecret, http.MethodPost, "/", []byte("other"), now, "n1")
			},
			wantStatus: fiber.StatusUnauthorized,
		},
		{
			name:   "short secret",
			secret: "short",
			prepare: func(req *http.Request) {
				setSignature(req, "short", http.MethodPost, "/", body, now, "n1")
			},
			wantStatus: fiber.StatusInternalServerError,
		},
		{
			name:   "success",
			secret: testSecret,
			prepare: func(req *http.Request) {
				setSignature(req, testSecret, http.MethodPost, "/", body, now, "n1")
			},
			wantStatus: fiber.StatusOK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := fiber.New()
			app.Use(signatureMiddleware(tt.secret, window, func() time.Time { return now }))
			app.Post("/", func(c fiber.Ctx) error {
				return c.SendString("ok")
			})

			req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
			tt.prepare(req)
			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("app.Test: %v", err)
			}
			defer resp.Body.Close()

			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
		})
	}
}

func TestSignatureMiddleware_RejectsReplay(t *testing.T) {
	body := []byte("payload")
	now := time.Unix(1_700_000_000, 0)
	app := fiber.New()
	app.Use(signatureMiddleware(testSecret, time.Minute, func() time.Time { return now }))
	app.Post("/", func(c fiber.Ctx) error {
		return c.SendString("ok")
	})

	first := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	setSignature(first, testSecret, http.MethodPost, "/", body, now, "fixed-nonce")
	resp, err := app.Test(first)
	if err != nil {
		t.Fatalf("app.Test first: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("first status = %d, want %d", resp.StatusCode, fiber.StatusOK)
	}

	replay := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	setSignature(replay, testSecret, http.MethodPost, "/", body, now, "fixed-nonce")
	resp, err = app.Test(replay)
	if err != nil {
		t.Fatalf("app.Test replay: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != fiber.StatusUnauthorized {
		t.Fatalf("replay status = %d, want %d", resp.StatusCode, fiber.StatusUnauthorized)
	}

	fresh := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	setSignature(fresh, testSecret, http.MethodPost, "/", body, now, "fresh-nonce")
	resp, err = app.Test(fresh)
	if err != nil {
		t.Fatalf("app.Test fresh: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("fresh status = %d, want %d", resp.StatusCode, fiber.StatusOK)
	}
}

func TestOptionsMiddleware(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		wantStatus int
		wantBody   string
	}{
		{"options", http.MethodOptions, fiber.StatusNoContent, ""},
		{"get passes through", http.MethodGet, fiber.StatusOK, "next"},
		{"post passes through", http.MethodPost, fiber.StatusOK, "next"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := fiber.New()
			app.Use(optionsMiddleware())
			app.Use(func(c fiber.Ctx) error {
				return c.SendString("next")
			})

			req := httptest.NewRequest(tt.method, "/", nil)
			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("app.Test: %v", err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("read body: %v", err)
			}
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
			if string(body) != tt.wantBody {
				t.Fatalf("body = %q, want %q", body, tt.wantBody)
			}
		})
	}
}

func TestJSONHelpers(t *testing.T) {
	type payload struct {
		Status string `json:"status"`
	}

	t.Run("marshal success", func(t *testing.T) {
		got, err := marshalJSON(payload{Status: "ok"})
		if err != nil {
			t.Fatalf("marshalJSON: %v", err)
		}
		if string(got) != `{"status":"ok"}` {
			t.Fatalf("marshalJSON = %q, want %q", got, `{"status":"ok"}`)
		}
	})

	t.Run("unmarshal success", func(t *testing.T) {
		var got payload
		if err := unmarshalJSON([]byte(`{"status":"ok"}`), &got); err != nil {
			t.Fatalf("unmarshalJSON: %v", err)
		}
		if got.Status != "ok" {
			t.Fatalf("Status = %q, want ok", got.Status)
		}
	})

	t.Run("unmarshal error", func(t *testing.T) {
		var got payload
		if err := unmarshalJSON([]byte(`{`), &got); err == nil {
			t.Fatal("unmarshalJSON succeeded, want error")
		}
	})
}

func TestValidNonce(t *testing.T) {
	tests := []struct {
		name  string
		nonce string
		want  bool
	}{
		{"valid", "nonce-123_ABC", true},
		{"empty", "", false},
		{"contains space", "bad nonce", false},
		{"too long", strings.Repeat("a", maxNonceLength+1), false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := validNonce(tt.nonce); got != tt.want {
				t.Fatalf("validNonce(%q) = %v, want %v", tt.nonce, got, tt.want)
			}
		})
	}
}

func TestNonceCache_Use(t *testing.T) {
	cache := newNonceCache()
	now := time.Unix(1_700_000_000, 0)
	ttl := time.Minute

	if !cache.use("n1", now, ttl) {
		t.Fatal("first use of n1 rejected")
	}
	if cache.use("n1", now.Add(30*time.Second), ttl) {
		t.Fatal("duplicate n1 accepted")
	}
	if !cache.use("n1", now.Add(2*time.Minute), ttl) {
		t.Fatal("expired n1 still rejected")
	}
}
