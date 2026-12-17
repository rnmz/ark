# AGENTS.md

This file describes how agents and contributors should work in `ark/shard`.

## Project summary

`ark/shard` is a small Go 1.27 HTTP file server (a shard). It accepts uploaded files,
stores the raw bytes on local disk, stores metadata in PostgreSQL, and serves files
back by their short UID.

The service exposes exactly three HTTP endpoints:

- `GET /ping` — health check, returns `{"status":"ok"}`.
- `POST /file` — upload a file as `multipart/form-data` (field `file`), returns the new
  file UID as JSON.
- `GET /file/:id` — download a file by its UID.

See [ARCH.md](ARCH.md) for the full architecture and API contract.

## Commands

Run from the repository root (`shard/`):

```bash
go build ./...
go vet ./...
go test ./...
```

PostgreSQL-backed data tests are skipped unless `TEST_DATABASE_URL` is set:

```bash
TEST_DATABASE_URL="postgres://user:pass@localhost:5432/shard?sslmode=disable" go test ./app/data/...
```

## Repository layout

- `main.go` — process wiring: config, logger, PostgreSQL (`sqlx`), disk store, Fiber app.
- `app/config/` — config loading/validation and file logger setup.
- `app/data/` — storage layer:
  - `uid.go` — 12-character Crockford base32 UID.
  - `storage.go` — filesystem store with folder sharding (`0`, `1`, ...).
  - `metadata.go` — PostgreSQL metadata access via `sqlx` with contexts.
  - `file.go` — `Files` facade used by the HTTP layer.
- `app/security/` — HMAC-SHA256 signing/verification.
- `app/server/` — Fiber v3 HTTP layer (app setup, middleware, routes, handlers).
- `app/service/` — server info helpers.
- `migrations/` — SQL schema files.
- `ARCH.md` — architecture and design details.

## Conventions and hard requirements

1. **English only.** All code comments, identifiers, tests, documentation, and commit-facing
   text must be in English.
2. **JSON:** use the Go 1.27 standard library `encoding/json/v2`. Do not add or use
   `sonic`, `encoding/json` v1, or another JSON library in application code.
3. **Database:** use `github.com/jmoiron/sqlx` with context-aware methods
   (`GetContext`, `SelectContext`, `ExecContext`, etc.). Do not bypass `sqlx` with raw
   `database/sql` queries in application code.
4. **No compression.** Uploaded files are already compressed. Never gzip/deflate file
   bodies or enable compression middleware for file responses.
5. **Storage layout invariants:**
   - Folders are numeric strings: `0`, `1`, `2`, ...
   - A folder holds at most `2^16` (`MaxFilesPerFolder`) files. When it is full, a new
     folder is created.
   - Disk file name is `<uid><ext>`; the original client filename is stored only in the
     database and never used in disk paths.
   - Metadata stores where the file lives (`folder`), its `ext`, `size`, original `name`,
     and `content_type`.
   - Writes go to a temporary file in the store root, then are published with a hard link
     so a partial file is never visible. If the DB insert fails, the blob is deleted.
6. **Tests:** every source file has tests. Each method/endpoint should have at least three
   cases: two error cases (expected errors) and one success case. Add table-driven tests
   in the same style as the existing ones.
7. **API shape:** keep the three endpoints exactly as described above. Do not change the
   `GET /ping` response body.
8. **Auth:** `X-Signature` is `hex(HMAC-SHA256(secret_key, request_body))` and is required
   for `/file` routes. `/ping` is public.
9. **Do not break the data layer contract** (`Files.Upload`, `Files.Open`, `Files.Stat`,
   `Files.Delete`, `Store.Save/Open/Delete/CleanTmp`).

## Error mapping

- Invalid UID, extension, folder, or malformed request → `400 Bad Request`.
- Missing metadata or missing blob → `404 Not Found`.
- Unexpected database/filesystem failures → `500 Internal Server Error`.
- Missing/invalid `X-Signature` → `401 Unauthorized`.

## Before finishing a change

- `gofmt -w .`
- `go build ./...`
- `go vet ./...`
- `go test ./...`
- Update `ARCH.md` / `AGENTS.md` when behavior or contracts change.
