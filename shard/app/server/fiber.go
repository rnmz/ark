package server

import (
	"encoding/hex"
	jsonv2 "encoding/json/v2"
	"log/slog"

	"ark/shard/app/config"
	"ark/shard/app/security"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/cors"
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
			AllowHeaders: []string{"Origin", "Content-Length", "Content-Type", "X-Signature", "Accept-Encoding", "X-Requested-With", "Authorization", "Cache-Control"},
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

// xSignatureMiddleware verifies X-Signature: hex(HMAC-SHA256(secret, body)).
func xSignatureMiddleware(secret string) fiber.Handler {
	key := []byte(secret)
	return func(ctx fiber.Ctx) error {
		signature := ctx.Get("X-Signature")
		if signature == "" {
			slog.Info("[Fiber] Missing signature")
			return fiber.NewError(fiber.StatusUnauthorized, "Missing signature")
		}

		sig, err := hex.DecodeString(signature)
		if err != nil {
			slog.Info("[Fiber] Invalid signature encoding")
			return fiber.NewError(fiber.StatusUnauthorized, "Invalid signature")
		}

		ok, err := security.Verify(key, ctx.Body(), sig)
		if err != nil {
			slog.Error("[Fiber] Signature verification failed", "error", err)
			return fiber.NewError(fiber.StatusInternalServerError, "Signature verification failed")
		}
		if !ok {
			slog.Info("[Fiber] Invalid signature")
			return fiber.NewError(fiber.StatusUnauthorized, "Invalid signature")
		}

		return ctx.Next()
	}
}

func optionsMiddleware() fiber.Handler {
	return func(ctx fiber.Ctx) error {
		if ctx.Method() == "OPTIONS" {
			return ctx.SendStatus(fiber.StatusNoContent)
		}
		return ctx.Next()
	}
}
