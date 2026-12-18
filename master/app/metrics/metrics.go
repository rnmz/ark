// Package metrics provides lightweight Prometheus-compatible HTTP metrics
// without external dependencies.
package metrics

import (
	"errors"
	"fmt"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
)

type requestKey struct {
	method string
	route  string
	status int
}

type routeKey struct {
	method string
	route  string
}

type counterKey struct {
	name   string
	labels string
}

// Metrics collects HTTP request counters, service counters, and latency
// summaries and renders them in Prometheus text exposition format.
type Metrics struct {
	mu            sync.Mutex
	requests      map[requestKey]uint64
	durationSum   map[routeKey]float64
	durationCount map[routeKey]uint64
	counters      map[counterKey]uint64
	start         time.Time
}

func New() *Metrics {
	return &Metrics{
		requests:      make(map[requestKey]uint64),
		durationSum:   make(map[routeKey]float64),
		durationCount: make(map[routeKey]uint64),
		counters:      make(map[counterKey]uint64),
		start:         time.Now(),
	}
}

// Inc increments a named service-level counter with optional labels.
func (m *Metrics) Inc(name string, labels map[string]string) {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(k)
		b.WriteString("=\"")
		b.WriteString(escapeLabel(labels[k]))
		b.WriteByte('"')
	}
	m.mu.Lock()
	m.counters[counterKey{name: name, labels: b.String()}]++
	m.mu.Unlock()
}

// Middleware records request counts and duration per method, route, and status.
func (m *Metrics) Middleware() fiber.Handler {
	return func(c fiber.Ctx) error {
		start := time.Now()
		err := c.Next()
		status := c.Response().StatusCode()
		if err != nil {
			status = fiber.StatusInternalServerError
			if fiberErr, ok := errors.AsType[*fiber.Error](err); ok {
				status = fiberErr.Code
			}
		}
		route := "unknown"
		if r := c.Route(); r != nil && r.Path != "" {
			route = r.Path
		}
		m.Observe(c.Method(), route, status, time.Since(start))
		return err
	}
}

// Observe records a single completed request.
func (m *Metrics) Observe(method, route string, status int, duration time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.requests[requestKey{method: method, route: route, status: status}]++
	rk := routeKey{method: method, route: route}
	m.durationSum[rk] += duration.Seconds()
	m.durationCount[rk]++
}

// Handler serves GET /metrics in Prometheus text exposition format.
func (m *Metrics) Handler() fiber.Handler {
	return func(c fiber.Ctx) error {
		var b strings.Builder

		m.mu.Lock()
		reqKeys := make([]requestKey, 0, len(m.requests))
		for k := range m.requests {
			reqKeys = append(reqKeys, k)
		}
		sort.Slice(reqKeys, func(i, j int) bool {
			a, b := reqKeys[i], reqKeys[j]
			if a.method != b.method {
				return a.method < b.method
			}
			if a.route != b.route {
				return a.route < b.route
			}
			return a.status < b.status
		})
		routeKeys := make([]routeKey, 0, len(m.durationCount))
		for k := range m.durationCount {
			routeKeys = append(routeKeys, k)
		}
		sort.Slice(routeKeys, func(i, j int) bool {
			a, b := routeKeys[i], routeKeys[j]
			if a.method != b.method {
				return a.method < b.method
			}
			return a.route < b.route
		})

		b.WriteString("# HELP ark_http_requests_total Total HTTP requests handled by the master.\n")
		b.WriteString("# TYPE ark_http_requests_total counter\n")
		for _, k := range reqKeys {
			fmt.Fprintf(&b, "ark_http_requests_total{method=%q,route=%q,status=\"%d\"} %d\n",
				escapeLabel(k.method), escapeLabel(k.route), k.status, m.requests[k])
		}
		b.WriteString("# HELP ark_http_request_duration_seconds_sum Total request duration in seconds.\n")
		b.WriteString("# TYPE ark_http_request_duration_seconds_sum counter\n")
		for _, k := range routeKeys {
			fmt.Fprintf(&b, "ark_http_request_duration_seconds_sum{method=%q,route=%q} %g\n",
				escapeLabel(k.method), escapeLabel(k.route), m.durationSum[k])
		}
		b.WriteString("# HELP ark_http_request_duration_seconds_count Number of observed requests.\n")
		b.WriteString("# TYPE ark_http_request_duration_seconds_count counter\n")
		for _, k := range routeKeys {
			fmt.Fprintf(&b, "ark_http_request_duration_seconds_count{method=%q,route=%q} %d\n",
				escapeLabel(k.method), escapeLabel(k.route), m.durationCount[k])
		}

		counterKeys := make([]counterKey, 0, len(m.counters))
		for k := range m.counters {
			counterKeys = append(counterKeys, k)
		}
		sort.Slice(counterKeys, func(i, j int) bool {
			if counterKeys[i].name != counterKeys[j].name {
				return counterKeys[i].name < counterKeys[j].name
			}
			return counterKeys[i].labels < counterKeys[j].labels
		})
		lastName := ""
		for _, k := range counterKeys {
			if k.name != lastName {
				fmt.Fprintf(&b, "# HELP %s Service-level counter.\n# TYPE %s counter\n", k.name, k.name)
				lastName = k.name
			}
			if k.labels == "" {
				fmt.Fprintf(&b, "%s %d\n", k.name, m.counters[k])
			} else {
				fmt.Fprintf(&b, "%s{%s} %d\n", k.name, k.labels, m.counters[k])
			}
		}
		m.mu.Unlock()

		var mem runtime.MemStats
		runtime.ReadMemStats(&mem)
		fmt.Fprintf(&b, "# HELP go_goroutines Number of goroutines that currently exist.\n# TYPE go_goroutines gauge\ngo_goroutines %d\n", runtime.NumGoroutine())
		fmt.Fprintf(&b, "# HELP go_memstats_alloc_bytes Bytes of allocated heap objects.\n# TYPE go_memstats_alloc_bytes gauge\ngo_memstats_alloc_bytes %d\n", mem.Alloc)
		fmt.Fprintf(&b, "# HELP process_start_time_seconds Start time of the process since unix epoch in seconds.\n# TYPE process_start_time_seconds gauge\nprocess_start_time_seconds %d\n", m.start.Unix())

		c.Set(fiber.HeaderContentType, "text/plain; version=0.0.4; charset=utf-8")
		return c.SendString(b.String())
	}
}

func escapeLabel(s string) string {
	return strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "\n", "\\n").Replace(s)
}
