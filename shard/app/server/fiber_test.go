package server

import (
	"bytes"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ark/shard/app/config"
	"ark/shard/app/security"

	"github.com/gofiber/fiber/v3"
)

const testSecret = "0123456789abcdef0123456789abcdef"

func signHeader(secret string, body []byte) string {
	return hex.EncodeToString(security.Sign([]byte(secret), body))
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

	tests := []struct {
		name       string
		secret     string
		body       []byte
		signature  string
		wantStatus int
	}{
		{"missing signature", testSecret, body, "", fiber.StatusUnauthorized},
		{"invalid hex", testSecret, body, "zz", fiber.StatusUnauthorized},
		{"wrong signature", testSecret, body, hex.EncodeToString([]byte("wrong")), fiber.StatusUnauthorized},
		{"short secret", "short", body, signHeader("short", body), fiber.StatusInternalServerError},
		{"success", testSecret, body, signHeader(testSecret, body), fiber.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := fiber.New()
			app.Use(xSignatureMiddleware(tt.secret))
			app.Post("/", func(c fiber.Ctx) error {
				return c.SendString("ok")
			})

			req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(tt.body))
			if tt.signature != "" {
				req.Header.Set("X-Signature", tt.signature)
			}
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
