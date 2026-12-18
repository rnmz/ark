package server

import "github.com/gofiber/fiber/v3"

// registerRoutes wires HTTP endpoints to handlers.
func registerRoutes(app *fiber.App, handler *Handler, secret string) {
	app.Get("/ping", handler.Ping)

	auth := xSignatureMiddleware(secret)
	app.Post("/file", auth, handler.Upload)
	app.Get("/file/:id", auth, handler.Download)
	app.Delete("/file/:id", auth, handler.Delete)

	app.Use(func(c fiber.Ctx) error {
		return c.SendStatus(fiber.StatusNotFound)
	})
}
