package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	jsonv2 "encoding/json/v2"
	"errors"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"ark/master/app/config"
	"ark/master/app/metrics"
	"ark/master/app/security"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/cors"
	"github.com/gofiber/fiber/v3/middleware/limiter"
)

const (
	// SignatureHeader carries hex(HMAC-SHA256(secret_key, canonical_request)).
	SignatureHeader = "X-Signature"
	// TimestampHeader carries the request Unix timestamp in seconds.
	TimestampHeader = "X-Timestamp"
	// NonceHeader carries a client-generated unique nonce.
	NonceHeader = "X-Nonce"
	// RequestIDHeader carries the per-request tracing ID.
	RequestIDHeader = "X-Request-ID"

	// RoleAdmin can manage shards and perform file operations.
	RoleAdmin = "admin"
	// RoleClient can only perform file operations.
	RoleClient = "client"

	authRoleLocal = "auth_role"
	authKeyLocal  = "auth_key"

	// DefaultSignatureWindow is the maximum allowed clock skew for X-Timestamp.
	DefaultSignatureWindow = 5 * time.Minute
	maxNonceLength         = 128
	maxRequestIDLength     = 128
)

// AuthKey is a named signing key with a role.
type AuthKey struct {
	Name   string
	Role   string
	Secret string
}

func authKeysFromConfig(cfg config.AppConfig) []AuthKey {
	if len(cfg.Auth.Keys) > 0 {
		keys := make([]AuthKey, 0, len(cfg.Auth.Keys))
		for _, key := range cfg.Auth.Keys {
			keys = append(keys, AuthKey{Name: key.Name, Role: key.Role, Secret: key.Key})
		}
		return keys
	}
	if cfg.SecretKey != "" {
		return []AuthKey{{Name: "legacy", Role: RoleAdmin, Secret: cfg.SecretKey}}
	}
	return nil
}

type nonceStore interface {
	UseNonce(ctx context.Context, nonce string, now time.Time, ttl time.Duration) (bool, error)
}

type serviceNonceStore struct {
	svc Service
}

func (s serviceNonceStore) UseNonce(ctx context.Context, nonce string, now time.Time, ttl time.Duration) (bool, error) {
	if s.svc == nil {
		return true, nil
	}
	return s.svc.UseNonce(ctx, nonce, now, ttl)
}

// CreateFiberApp builds the Fiber application with middleware and routes.
func CreateFiberApp(cfg config.AppConfig, svc Service, metricSets ...*metrics.Metrics) *fiber.App {
	fiberCfg := fiber.Config{
		JSONEncoder: marshalJSON,
		JSONDecoder: unmarshalJSON,
	}
	if cfg.MaxFileSize > 0 {
		fiberCfg.BodyLimit = cfg.MaxFileSize
	}
	app := fiber.New(fiberCfg)

	m := metrics.New()
	if len(metricSets) > 0 && metricSets[0] != nil {
		m = metricSets[0]
	}
	app.Use(requestIDMiddleware())
	app.Use(m.Middleware())
	app.Use(cors.New(
		cors.Config{
			AllowOrigins: []string{"*"},
			AllowMethods: []string{"GET", "POST", "PATCH", "DELETE", "OPTIONS"},
			AllowHeaders: []string{
				"Origin", "Content-Length", "Content-Type",
				SignatureHeader, TimestampHeader, NonceHeader, RequestIDHeader,
				"Accept-Encoding", "X-Requested-With", "Authorization", "Cache-Control",
			},
			ExposeHeaders: []string{ChecksumHeader, RequestIDHeader},
		}),
	)
	app.Use(optionsMiddleware())

	if cfg.RateLimit.Max > 0 && cfg.RateLimit.WindowSeconds > 0 {
		app.Use(limiter.New(limiter.Config{
			Max:        cfg.RateLimit.Max,
			Expiration: time.Duration(cfg.RateLimit.WindowSeconds) * time.Second,
			Next: func(c fiber.Ctx) bool {
				return c.Path() == "/ping" || c.Path() == "/metrics"
			},
		}))
	}

	registerRoutes(app, NewHandler(svc), authKeysFromConfig(cfg), serviceNonceStore{svc: svc}, m)
	return app
}

func marshalJSON(v any) ([]byte, error) {
	return jsonv2.Marshal(v)
}

func unmarshalJSON(data []byte, v any) error {
	return jsonv2.Unmarshal(data, v)
}

// --- Middleware ---

// requestIDMiddleware propagates or generates X-Request-ID and emits one
// structured access log line per request for tracing.
func requestIDMiddleware() fiber.Handler {
	return func(c fiber.Ctx) error {
		id := c.Get(RequestIDHeader)
		if !validRequestID(id) {
			id = newRequestID()
		}
		c.Set(RequestIDHeader, id)

		start := time.Now()
		err := c.Next()
		status := c.Response().StatusCode()
		if err != nil {
			status = fiber.StatusInternalServerError
			if fiberErr, ok := errors.AsType[*fiber.Error](err); ok {
				status = fiberErr.Code
			}
		}
		route := c.Path()
		if r := c.Route(); r != nil && r.Path != "" {
			route = r.Path
		}
		slog.Info("[Fiber] request",
			"request_id", id,
			"method", c.Method(),
			"path", route,
			"status", status,
			"duration_ms", time.Since(start).Milliseconds())
		return err
	}
}

func newRequestID() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 10)
	}
	return hex.EncodeToString(buf[:])
}

func validRequestID(id string) bool {
	if len(id) == 0 || len(id) > maxRequestIDLength {
		return false
	}
	for i := range len(id) {
		if id[i] < 0x21 || id[i] > 0x7e {
			return false
		}
	}
	return true
}

// xSignatureMiddleware verifies signed requests using the default window and clock.
func xSignatureMiddleware(keys []AuthKey, nonces nonceStore) fiber.Handler {
	return signatureMiddleware(keys, DefaultSignatureWindow, time.Now, nonces)
}

// signatureMiddleware verifies:
//
//	X-Signature = hex(HMAC-SHA256(secret, RequestString(method, target, timestamp, nonce, body)))
//
// It checks every configured key, enforces the timestamp window, rejects
// replayed nonces through the shared store, and records the matched key role.
func signatureMiddleware(keys []AuthKey, window time.Duration, now func() time.Time, nonces nonceStore) fiber.Handler {
	if window <= 0 {
		window = DefaultSignatureWindow
	}

	return func(ctx fiber.Ctx) error {
		signature := ctx.Get(SignatureHeader)
		timestamp := ctx.Get(TimestampHeader)
		nonce := ctx.Get(NonceHeader)
		if signature == "" || timestamp == "" || nonce == "" {
			slog.Info("[Fiber] Missing signature headers")
			return fiber.NewError(fiber.StatusUnauthorized, "Missing signature headers")
		}
		if !validNonce(nonce) {
			slog.Info("[Fiber] Invalid nonce")
			return fiber.NewError(fiber.StatusUnauthorized, "Invalid nonce")
		}

		ts, err := strconv.ParseInt(timestamp, 10, 64)
		if err != nil {
			slog.Info("[Fiber] Invalid timestamp")
			return fiber.NewError(fiber.StatusUnauthorized, "Invalid timestamp")
		}
		current := now()
		tsTime := time.Unix(ts, 0)
		if tsTime.Before(current.Add(-window)) || tsTime.After(current.Add(window)) {
			slog.Info("[Fiber] Timestamp outside allowed window")
			return fiber.NewError(fiber.StatusUnauthorized, "Timestamp outside allowed window")
		}

		sig, err := hex.DecodeString(signature)
		if err != nil {
			slog.Info("[Fiber] Invalid signature encoding")
			return fiber.NewError(fiber.StatusUnauthorized, "Invalid signature")
		}

		canonical := security.RequestString(ctx.Method(), ctx.OriginalURL(), timestamp, nonce, ctx.Body())
		var matched *AuthKey
		for i := range keys {
			ok, err := security.Verify([]byte(keys[i].Secret), []byte(canonical), sig)
			if err != nil {
				slog.Error("[Fiber] Signature verification failed", "error", err)
				return fiber.NewError(fiber.StatusInternalServerError, "Signature verification failed")
			}
			if ok {
				matched = &keys[i]
				break
			}
		}
		if matched == nil {
			slog.Info("[Fiber] Invalid signature")
			return fiber.NewError(fiber.StatusUnauthorized, "Invalid signature")
		}

		if nonces != nil {
			used, err := nonces.UseNonce(ctx.Context(), nonce, current, 2*window)
			if err != nil {
				slog.Error("[Fiber] Nonce store failed", "error", err)
				return fiber.NewError(fiber.StatusInternalServerError, "Nonce store failed")
			}
			if !used {
				slog.Info("[Fiber] Replayed request nonce")
				return fiber.NewError(fiber.StatusUnauthorized, "Replayed request")
			}
		}

		ctx.Locals(authRoleLocal, matched.Role)
		ctx.Locals(authKeyLocal, matched.Name)
		return ctx.Next()
	}
}

func requireRole(role string) fiber.Handler {
	return func(ctx fiber.Ctx) error {
		if ctx.Locals(authRoleLocal) != role {
			return fiber.NewError(fiber.StatusForbidden, "forbidden")
		}
		return ctx.Next()
	}
}

func validNonce(nonce string) bool {
	if len(nonce) == 0 || len(nonce) > maxNonceLength {
		return false
	}
	for i := range len(nonce) {
		if nonce[i] < 0x21 || nonce[i] > 0x7e {
			return false
		}
	}
	return true
}

type nonceCache struct {
	mu          sync.Mutex
	entries     map[string]time.Time
	lastCleanup time.Time
}

func newNonceCache() *nonceCache {
	return &nonceCache{entries: make(map[string]time.Time)}
}

// use records nonce and reports whether it was unused. Entries expire after ttl.
func (c *nonceCache) use(nonce string, now time.Time, ttl time.Duration) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.lastCleanup.IsZero() || now.Sub(c.lastCleanup) >= ttl {
		for key, expiry := range c.entries {
			if !expiry.After(now) {
				delete(c.entries, key)
			}
		}
		c.lastCleanup = now
	}
	if expiry, ok := c.entries[nonce]; ok && expiry.After(now) {
		return false
	}
	c.entries[nonce] = now.Add(ttl)
	return true
}

// memoryNonceStore is an in-memory nonce store used by middleware unit tests.
type memoryNonceStore struct {
	cache *nonceCache
}

func newMemoryNonceStore() *memoryNonceStore {
	return &memoryNonceStore{cache: newNonceCache()}
}

func (s *memoryNonceStore) UseNonce(_ context.Context, nonce string, now time.Time, ttl time.Duration) (bool, error) {
	return s.cache.use(nonce, now, ttl), nil
}

func optionsMiddleware() fiber.Handler {
	return func(ctx fiber.Ctx) error {
		if ctx.Method() == "OPTIONS" {
			return ctx.SendStatus(fiber.StatusNoContent)
		}
		return ctx.Next()
	}
}
