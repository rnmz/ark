package server

import (
	"encoding/hex"
	jsonv2 "encoding/json/v2"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"ark/shard/app/config"
	"ark/shard/app/security"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/cors"
)

const (
	// SignatureHeader carries hex(HMAC-SHA256(secret_key, canonical_request)).
	SignatureHeader = "X-Signature"
	// TimestampHeader carries the request Unix timestamp in seconds.
	TimestampHeader = "X-Timestamp"
	// NonceHeader carries a client-generated unique nonce.
	NonceHeader = "X-Nonce"

	// DefaultSignatureWindow is the maximum allowed clock skew for X-Timestamp.
	DefaultSignatureWindow = 5 * time.Minute
	maxNonceLength         = 128
)

// CreateFiberApp builds the Fiber application with middleware and routes.
func CreateFiberApp(cfg config.AppConfig, files FileStore) *fiber.App {
	fiberCfg := fiber.Config{
		JSONEncoder: marshalJSON,
		JSONDecoder: unmarshalJSON,
	}
	if cfg.MaxFileSize > 0 {
		fiberCfg.BodyLimit = cfg.MaxFileSize
	}
	app := fiber.New(fiberCfg)

	app.Use(cors.New(
		cors.Config{
			AllowOrigins: []string{"*"},
			AllowMethods: []string{"GET", "POST", "DELETE", "OPTIONS"},
			AllowHeaders: []string{
				"Origin", "Content-Length", "Content-Type",
				SignatureHeader, TimestampHeader, NonceHeader,
				"Accept-Encoding", "X-Requested-With", "Authorization", "Cache-Control",
			},
			ExposeHeaders: []string{ChecksumHeader},
		}),
	)
	app.Use(optionsMiddleware())

	registerRoutes(app, NewHandler(files), cfg.SecretKey)
	return app
}

func marshalJSON(v any) ([]byte, error) {
	return jsonv2.Marshal(v)
}

func unmarshalJSON(data []byte, v any) error {
	return jsonv2.Unmarshal(data, v)
}

// --- Middleware ---

// xSignatureMiddleware verifies signed requests using the default window and clock.
func xSignatureMiddleware(secret string) fiber.Handler {
	return signatureMiddleware(secret, DefaultSignatureWindow, time.Now)
}

// signatureMiddleware verifies:
//
//	X-Signature = hex(HMAC-SHA256(secret, RequestString(method, target, timestamp, nonce, body)))
//
// It also enforces the timestamp window and rejects replayed nonces.
func signatureMiddleware(secret string, window time.Duration, now func() time.Time) fiber.Handler {
	if window <= 0 {
		window = DefaultSignatureWindow
	}
	key := []byte(secret)
	nonces := newNonceCache()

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
		ok, err := security.Verify(key, []byte(canonical), sig)
		if err != nil {
			slog.Error("[Fiber] Signature verification failed", "error", err)
			return fiber.NewError(fiber.StatusInternalServerError, "Signature verification failed")
		}
		if !ok {
			slog.Info("[Fiber] Invalid signature")
			return fiber.NewError(fiber.StatusUnauthorized, "Invalid signature")
		}

		if !nonces.use(nonce, current, 2*window) {
			slog.Info("[Fiber] Replayed request nonce")
			return fiber.NewError(fiber.StatusUnauthorized, "Replayed request")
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

func optionsMiddleware() fiber.Handler {
	return func(ctx fiber.Ctx) error {
		if ctx.Method() == "OPTIONS" {
			return ctx.SendStatus(fiber.StatusNoContent)
		}
		return ctx.Next()
	}
}
