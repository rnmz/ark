package metrics

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

func TestMetricsObserveAndRender(t *testing.T) {
	m := New()
	app := fiber.New()
	app.Use(m.Middleware())
	app.Get("/hello", func(c fiber.Ctx) error {
		return c.SendString("ok")
	})
	app.Get("/metrics", m.Handler())

	req := httptest.NewRequest(http.MethodGet, "/hello", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("status = %d, want %d", resp.StatusCode, fiber.StatusOK)
	}

	req = httptest.NewRequest(http.MethodGet, "/metrics", nil)
	resp, err = app.Test(req)
	if err != nil {
		t.Fatalf("app.Test metrics: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read metrics: %v", err)
	}
	text := string(body)
	for _, want := range []string{
		`ark_http_requests_total{method="GET",route="/hello",status="200"} 1`,
		`ark_http_request_duration_seconds_sum{method="GET",route="/hello"}`,
		`ark_http_request_duration_seconds_count{method="GET",route="/hello"} 1`,
		"go_goroutines",
		"go_memstats_alloc_bytes",
		"process_start_time_seconds",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("metrics missing %q:\n%s", want, text)
		}
	}
	if got := resp.Header.Get("Content-Type"); !strings.HasPrefix(got, "text/plain") {
		t.Fatalf("Content-Type = %q, want text/plain", got)
	}
}

func TestMetricsErrorStatus(t *testing.T) {
	m := New()
	app := fiber.New()
	app.Use(m.Middleware())
	app.Get("/fail", func(c fiber.Ctx) error {
		return fiber.NewError(fiber.StatusBadRequest, "bad")
	})
	app.Get("/metrics", m.Handler())

	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/fail", nil))
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	resp.Body.Close()

	resp, err = app.Test(httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if err != nil {
		t.Fatalf("app.Test metrics: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), `ark_http_requests_total{method="GET",route="/fail",status="400"} 1`) {
		t.Fatalf("metrics missing 400 counter:\n%s", body)
	}
}

func TestObserve(t *testing.T) {
	m := New()
	m.Observe("POST", "/file", 201, 150*time.Millisecond)
	m.Observe("POST", "/file", 201, 50*time.Millisecond)
	m.Observe("GET", "/file/:id", 200, 10*time.Millisecond)
	if len(m.requests) != 2 || m.requests[requestKey{"POST", "/file", 201}] != 2 {
		t.Fatalf("unexpected requests map: %+v", m.requests)
	}
	if got := m.durationCount[routeKey{"POST", "/file"}]; got != 2 {
		t.Fatalf("duration count = %d, want 2", got)
	}
}

func TestEscapeLabel(t *testing.T) {
	got := escapeLabel(`a"b\c` + "\n")
	want := `a\"b\\c\n`
	if got != want {
		t.Fatalf("escapeLabel = %q, want %q", got, want)
	}
}

func TestIncAndRender(t *testing.T) {
	m := New()
	m.Inc("ark_uploads_total", map[string]string{"result": "success"})
	m.Inc("ark_uploads_total", map[string]string{"result": "success"})
	m.Inc("ark_repairs_total", nil)

	app := fiber.New()
	app.Get("/metrics", m.Handler())
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	text := string(body)
	for _, want := range []string{
		"# TYPE ark_uploads_total counter",
		`ark_uploads_total{result="success"} 2`,
		"# TYPE ark_repairs_total counter",
		"ark_repairs_total 1",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("metrics missing %q:\n%s", want, text)
		}
	}
}
