package server

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"os"
	"path"
	"strings"

	storage "ark/shard/app/data"

	"github.com/gofiber/fiber/v3"
)

// ChecksumHeader carries the lowercase hex SHA-256 of the stored file bytes.
const ChecksumHeader = "X-Checksum-SHA256"

// FileStore is the data-layer contract required by HTTP handlers.
type FileStore interface {
	Upload(ctx context.Context, p storage.UploadParams, r io.Reader) (storage.File, error)
	Open(ctx context.Context, id storage.UID) (storage.File, *os.File, error)
	Delete(ctx context.Context, id storage.UID) error
}

// Handler serves the public HTTP API.
type Handler struct {
	files FileStore
}

func NewHandler(files FileStore) *Handler {
	return &Handler{files: files}
}

type pingResponse struct {
	Status string `json:"status"`
}

// Ping handles GET /ping.
func (h *Handler) Ping(c fiber.Ctx) error {
	return c.JSON(pingResponse{Status: "ok"})
}

type uploadResponse struct {
	ID string `json:"id"`
}

// Upload handles POST /file.
func (h *Handler) Upload(c fiber.Ctx) error {
	fh, err := c.FormFile("file")
	if err != nil {
		return fiber.NewError(fiber.StatusBadRequest, "missing file field")
	}

	src, err := fh.Open()
	if err != nil {
		slog.Error("[Fiber] open uploaded file", "error", err)
		return fiber.NewError(fiber.StatusInternalServerError, "cannot read uploaded file")
	}
	defer src.Close()

	name := cleanFilename(fh.Filename)
	ext := strings.ToLower(path.Ext(name))
	contentType := fh.Header.Get("Content-Type")
	if contentType == "" {
		contentType = mime.TypeByExtension(ext)
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	file, err := h.files.Upload(c.Context(), storage.UploadParams{
		Name:        name,
		ContentType: contentType,
		Ext:         ext,
	}, src)
	if err != nil {
		return mapServiceError(err)
	}

	c.Status(fiber.StatusCreated)
	return c.JSON(uploadResponse{ID: file.ID.String()})
}

// Download handles GET /file/:id.
func (h *Handler) Download(c fiber.Ctx) error {
	id, err := storage.ParseUID(c.Params("id"))
	if err != nil {
		return fiber.NewError(fiber.StatusBadRequest, "invalid file id")
	}

	meta, blob, err := h.files.Open(c.Context(), id)
	if err != nil {
		return mapServiceError(err)
	}

	contentType := meta.ContentType
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	c.Set(fiber.HeaderContentType, contentType)
	if disposition := contentDisposition(meta.Name); disposition != "" {
		c.Set(fiber.HeaderContentDisposition, disposition)
	}
	if meta.Checksum != "" {
		c.Set(ChecksumHeader, meta.Checksum)
	}

	c.Status(fiber.StatusOK)
	return c.SendStream(blob, int(meta.Size))
}

// Delete handles DELETE /file/:id.
func (h *Handler) Delete(c fiber.Ctx) error {
	id, err := storage.ParseUID(c.Params("id"))
	if err != nil {
		return fiber.NewError(fiber.StatusBadRequest, "invalid file id")
	}
	if err := h.files.Delete(c.Context(), id); err != nil {
		return mapServiceError(err)
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// cleanFilename strips path components and control characters from a client filename.
func cleanFilename(raw string) string {
	raw = strings.ReplaceAll(raw, "\\", "/")
	name := path.Base(raw)
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	if name == "" || name == "." || name == "/" {
		return "file"
	}
	return name
}

func contentDisposition(name string) string {
	if name == "" {
		return ""
	}
	return mime.FormatMediaType("attachment", map[string]string{"filename": name})
}

func mapServiceError(err error) error {
	switch {
	case errors.Is(err, storage.ErrInvalidID),
		errors.Is(err, storage.ErrBadExt),
		errors.Is(err, storage.ErrBadFolder):
		return fiber.NewError(fiber.StatusBadRequest, err.Error())
	case errors.Is(err, storage.ErrNotFound), errors.Is(err, fs.ErrNotExist):
		return fiber.NewError(fiber.StatusNotFound, "file not found")
	case errors.Is(err, storage.ErrNoSpace):
		return fiber.NewError(fiber.StatusInsufficientStorage, "storage is full")
	case errors.Is(err, storage.ErrCorrupt):
		slog.Error("[Fiber] stored file failed integrity check", "error", err)
		return fiber.NewError(fiber.StatusInternalServerError, "file is corrupt")
	default:
		slog.Error("[Fiber] file operation failed", "error", err)
		return fiber.NewError(fiber.StatusInternalServerError, "internal server error")
	}
}
