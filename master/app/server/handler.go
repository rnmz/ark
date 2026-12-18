package server

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"path"
	"strconv"
	"strings"
	"time"

	jsonv2 "encoding/json/v2"

	"ark/master/app/data"
	"ark/master/app/service"

	"github.com/gofiber/fiber/v3"
)

// ChecksumHeader carries the lowercase hex SHA-256 of the stored file bytes.
const ChecksumHeader = "X-Checksum-SHA256"

// Service is the coordination contract required by HTTP handlers.
type Service interface {
	Upload(ctx context.Context, p service.UploadParams, r io.Reader) (data.File, error)
	Open(ctx context.Context, id data.UID) (service.Download, error)
	DeleteFile(ctx context.Context, id data.UID) error
	RegisterShard(ctx context.Context, p service.RegisterShardParams) (data.Shard, error)
	ListShards(ctx context.Context, limit, offset int) ([]data.Shard, int64, error)
	GetShard(ctx context.Context, id string) (data.Shard, error)
	UpdateShard(ctx context.Context, id string, patch data.ShardPatch) (data.Shard, error)
	DeleteShard(ctx context.Context, id string) error
	UseNonce(ctx context.Context, nonce string, now time.Time, ttl time.Duration) (bool, error)
}

// Handler serves the master HTTP API.
type Handler struct {
	svc Service
}

func NewHandler(svc Service) *Handler {
	return &Handler{svc: svc}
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
	if !data.ValidExt(ext) {
		return fiber.NewError(fiber.StatusBadRequest, "invalid file extension")
	}
	contentType := fh.Header.Get("Content-Type")
	if contentType == "" {
		contentType = mime.TypeByExtension(ext)
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	file, err := h.svc.Upload(c.Context(), service.UploadParams{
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
	id, err := data.ParseUID(c.Params("id"))
	if err != nil {
		return fiber.NewError(fiber.StatusBadRequest, "invalid file id")
	}

	dl, err := h.svc.Open(c.Context(), id)
	if err != nil {
		return mapServiceError(err)
	}

	contentType := dl.File.ContentType
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	c.Set(fiber.HeaderContentType, contentType)
	if disposition := contentDisposition(dl.File.Name); disposition != "" {
		c.Set(fiber.HeaderContentDisposition, disposition)
	}
	if dl.File.Checksum != "" {
		c.Set(ChecksumHeader, dl.File.Checksum)
	}

	c.Status(fiber.StatusOK)
	if err := c.SendStream(dl.Body, int(dl.File.Size)); err != nil {
		_ = dl.Body.Close()
		return err
	}
	return nil
}

// DeleteFile handles DELETE /file/:id.
func (h *Handler) DeleteFile(c fiber.Ctx) error {
	id, err := data.ParseUID(c.Params("id"))
	if err != nil {
		return fiber.NewError(fiber.StatusBadRequest, "invalid file id")
	}
	if err := h.svc.DeleteFile(c.Context(), id); err != nil {
		return mapServiceError(err)
	}
	return c.SendStatus(fiber.StatusNoContent)
}

type createShardRequest struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	SecretKey string `json:"secret_key"`
	Weight    int    `json:"weight"`
	Enabled   *bool  `json:"enabled"`
}

// CreateShard handles POST /shards.
func (h *Handler) CreateShard(c fiber.Ctx) error {
	var req createShardRequest
	if err := jsonv2.Unmarshal(c.Body(), &req); err != nil {
		return fiber.NewError(fiber.StatusBadRequest, "invalid request body")
	}
	shard, err := h.svc.RegisterShard(c.Context(), service.RegisterShardParams{
		Name:      req.Name,
		URL:       req.URL,
		SecretKey: req.SecretKey,
		Weight:    req.Weight,
		Enabled:   req.Enabled,
	})
	if err != nil {
		return mapServiceError(err)
	}
	return c.Status(fiber.StatusCreated).JSON(shard)
}

type shardsResponse struct {
	Shards []data.Shard `json:"shards"`
	Total  int64        `json:"total"`
	Limit  int          `json:"limit"`
	Offset int          `json:"offset"`
}

// ListShards handles GET /shards with limit/offset pagination.
func (h *Handler) ListShards(c fiber.Ctx) error {
	limit := service.DefaultShardPageLimit
	offset := 0
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 || n > service.MaxShardPageLimit {
			return fiber.NewError(fiber.StatusBadRequest, "invalid limit")
		}
		limit = n
	}
	if raw := c.Query("offset"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			return fiber.NewError(fiber.StatusBadRequest, "invalid offset")
		}
		offset = n
	}
	shards, total, err := h.svc.ListShards(c.Context(), limit, offset)
	if err != nil {
		return mapServiceError(err)
	}
	if shards == nil {
		shards = []data.Shard{}
	}
	return c.JSON(shardsResponse{Shards: shards, Total: total, Limit: limit, Offset: offset})
}

// GetShard handles GET /shards/:id.
func (h *Handler) GetShard(c fiber.Ctx) error {
	shard, err := h.svc.GetShard(c.Context(), c.Params("id"))
	if err != nil {
		return mapServiceError(err)
	}
	return c.JSON(shard)
}

type updateShardRequest struct {
	URL       *string `json:"url"`
	SecretKey *string `json:"secret_key"`
	Weight    *int    `json:"weight"`
	Enabled   *bool   `json:"enabled"`
}

// UpdateShard handles PATCH /shards/:id.
func (h *Handler) UpdateShard(c fiber.Ctx) error {
	var req updateShardRequest
	if err := jsonv2.Unmarshal(c.Body(), &req); err != nil {
		return fiber.NewError(fiber.StatusBadRequest, "invalid request body")
	}
	shard, err := h.svc.UpdateShard(c.Context(), c.Params("id"), data.ShardPatch{
		URL:       req.URL,
		SecretKey: req.SecretKey,
		Weight:    req.Weight,
		Enabled:   req.Enabled,
	})
	if err != nil {
		return mapServiceError(err)
	}
	return c.JSON(shard)
}

// DeleteShard handles DELETE /shards/:id.
func (h *Handler) DeleteShard(c fiber.Ctx) error {
	if err := h.svc.DeleteShard(c.Context(), c.Params("id")); err != nil {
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
	case errors.Is(err, data.ErrInvalidID),
		errors.Is(err, data.ErrBadExt),
		errors.Is(err, service.ErrInvalidShard):
		return fiber.NewError(fiber.StatusBadRequest, err.Error())
	case errors.Is(err, data.ErrNotFound):
		return fiber.NewError(fiber.StatusNotFound, "not found")
	case errors.Is(err, data.ErrShardExists):
		return fiber.NewError(fiber.StatusConflict, "shard already exists")
	case errors.Is(err, data.ErrShardInUse):
		return fiber.NewError(fiber.StatusConflict, "shard has replicas")
	case errors.Is(err, service.ErrNoShards):
		return fiber.NewError(fiber.StatusServiceUnavailable, "no healthy shards available")
	case errors.Is(err, service.ErrNoReplicas),
		errors.Is(err, service.ErrUploadFailed),
		errors.Is(err, service.ErrDownloadFailed),
		errors.Is(err, data.ErrCorrupt):
		return fiber.NewError(fiber.StatusBadGateway, "upstream shards unavailable")
	case errors.Is(err, service.ErrNoSpace):
		return fiber.NewError(fiber.StatusInsufficientStorage, "insufficient temp storage")
	default:
		slog.Error("[Fiber] request failed", "error", err)
		return fiber.NewError(fiber.StatusInternalServerError, "internal server error")
	}
}
