package server

import (
	"bytes"
	"context"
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

	"ark/master/app/config"
	"ark/master/app/data"
	"ark/master/app/security"
	"ark/master/app/service"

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
		{"metrics is public", http.MethodGet, "/metrics", "", fiber.StatusOK, ""},
		{"file without signature", http.MethodPost, "/file", "payload", fiber.StatusUnauthorized, ""},
		{"delete file without signature", http.MethodDelete, "/file/0123456789ABCDEF", "", fiber.StatusUnauthorized, ""},
		{"shards without signature", http.MethodGet, "/shards", "", fiber.StatusUnauthorized, ""},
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
			keys := []AuthKey{{Name: "test", Role: RoleAdmin, Secret: tt.secret}}
			app.Use(signatureMiddleware(keys, window, func() time.Time { return now }, newMemoryNonceStore()))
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
	keys := []AuthKey{{Name: "test", Role: RoleAdmin, Secret: testSecret}}
	app.Use(signatureMiddleware(keys, time.Minute, func() time.Time { return now }, newMemoryNonceStore()))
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

func TestRequestIDMiddleware(t *testing.T) {
	app := CreateFiberApp(config.AppConfig{Server: config.Server{SecretKey: testSecret}}, nil)

	req := httptest.NewRequest(http.MethodGet, "/ping", nil)
	req.Header.Set(RequestIDHeader, "trace-123")
	resp, _ := doRequest(t, app, req)
	if got := resp.Header.Get(RequestIDHeader); got != "trace-123" {
		t.Fatalf("%s = %q, want trace-123", RequestIDHeader, got)
	}

	req = httptest.NewRequest(http.MethodGet, "/ping", nil)
	resp, _ = doRequest(t, app, req)
	if got := resp.Header.Get(RequestIDHeader); len(got) != 32 {
		t.Fatalf("generated %s = %q, want 32 hex chars", RequestIDHeader, got)
	}
}

func TestMetricsEndpoint(t *testing.T) {
	app := CreateFiberApp(config.AppConfig{Server: config.Server{SecretKey: testSecret}}, nil)

	req := httptest.NewRequest(http.MethodGet, "/ping", nil)
	_, _ = doRequest(t, app, req)

	req = httptest.NewRequest(http.MethodGet, "/metrics", nil)
	resp, body := doRequest(t, app, req)
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("status = %d, want %d", resp.StatusCode, fiber.StatusOK)
	}
	for _, want := range []string{
		`ark_http_requests_total{method="GET",route="/ping",status="200"} 1`,
		"ark_http_request_duration_seconds_sum",
		"go_goroutines",
		"process_start_time_seconds",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics body missing %q:\n%s", want, body)
		}
	}
}

func TestRateLimiter(t *testing.T) {
	cfg := config.AppConfig{
		Server:    config.Server{SecretKey: testSecret},
		RateLimit: config.RateLimit{Max: 2, WindowSeconds: 60},
	}
	app := CreateFiberApp(cfg, &fakeService{
		registerShard: func(context.Context, service.RegisterShardParams) (data.Shard, error) {
			return data.Shard{ID: data.NewUID().String()}, nil
		},
	})

	doSigned := func(nonce string) int {
		body := []byte(`{"name":"s","url":"http://localhost:9090","secret_key":"0123456789abcdef0123456789abcdef"}`)
		req := httptest.NewRequest(http.MethodPost, "/shards", bytes.NewReader(body))
		setSignature(req, testSecret, http.MethodPost, "/shards", body, time.Now(), nonce)
		resp, _ := doRequest(t, app, req)
		return resp.StatusCode
	}

	if status := doSigned("n1"); status != fiber.StatusCreated {
		t.Fatalf("first status = %d, want %d", status, fiber.StatusCreated)
	}
	if status := doSigned("n2"); status != fiber.StatusCreated {
		t.Fatalf("second status = %d, want %d", status, fiber.StatusCreated)
	}
	if status := doSigned("n3"); status != fiber.StatusTooManyRequests {
		t.Fatalf("third status = %d, want %d", status, fiber.StatusTooManyRequests)
	}

	// /ping is excluded from rate limiting.
	for i := range 3 {
		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		resp, _ := doRequest(t, app, req)
		if resp.StatusCode != fiber.StatusOK {
			t.Fatalf("ping %d status = %d, want %d", i, resp.StatusCode, fiber.StatusOK)
		}
	}
}

func TestValidRequestID(t *testing.T) {
	tests := []struct {
		name string
		id   string
		want bool
	}{
		{"valid", "trace-123_ABC", true},
		{"empty", "", false},
		{"contains space", "bad id", false},
		{"too long", strings.Repeat("a", maxRequestIDLength+1), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := validRequestID(tt.id); got != tt.want {
				t.Fatalf("validRequestID(%q) = %v, want %v", tt.id, got, tt.want)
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
