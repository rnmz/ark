package server

import (
	"time"

	"ark/master/app/metrics"

	"github.com/gofiber/fiber/v3"
)

// registerRoutes wires HTTP endpoints to handlers. The canonical API is
// mounted under /v1; legacy unprefixed /file and /shards aliases are kept for
// backward compatibility.
func registerRoutes(app *fiber.App, handler *Handler, keys []AuthKey, nonces nonceStore, m *metrics.Metrics) {
	app.Get("/ping", handler.Ping)
	app.Get("/metrics", m.Handler())

	auth := signatureMiddleware(keys, DefaultSignatureWindow, time.Now, nonces)
	adminOnly := requireRole(RoleAdmin)

	registerAPIRoutes(app, handler, auth, adminOnly)
	registerAPIRoutes(app.Group("/v1"), handler, auth, adminOnly)

	app.Use(func(c fiber.Ctx) error {
		return c.SendStatus(fiber.StatusNotFound)
	})
}

func registerAPIRoutes(r fiber.Router, handler *Handler, auth, adminOnly fiber.Handler) {
	r.Post("/file", auth, handler.Upload)
	r.Get("/file/:id", auth, handler.Download)
	r.Delete("/file/:id", auth, handler.DeleteFile)

	r.Post("/shards", auth, adminOnly, handler.CreateShard)
	r.Get("/shards", auth, adminOnly, handler.ListShards)
	r.Get("/shards/:id", auth, adminOnly, handler.GetShard)
	r.Patch("/shards/:id", auth, adminOnly, handler.UpdateShard)
	r.Delete("/shards/:id", auth, adminOnly, handler.DeleteShard)
}
