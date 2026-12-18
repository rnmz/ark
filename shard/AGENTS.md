# AGENTS.md

This file describes how agents and contributors should work in `ark/shard`.

## Project summary

`ark/shard` is a small Go 1.27 HTTP file server (a shard). It accepts uploaded files,
stores the raw bytes on local disk, stores metadata in PostgreSQL, and serves files
back by their short UID.

The service exposes four HTTP endpoints:

- `GET /ping` — health check, returns `{"status":"ok"}`.
- `POST /file` — upload a file as `multipart/form-data` (field `file`), returns the new
  file UID as JSON.
- `GET /file/:id` — download a file by its UID, with `X-Checksum-SHA256`.
- `DELETE /file/:id` — delete a file by its UID.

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

Validate TypeSpec API documentation (Node.js/npm required):

```bash
cd typespec
npm install
npm run compile
```

Run the full stack with Docker Compose (requires Docker):

```bash
docker compose up --build
```

The shard listens on `http://localhost:9090` (override host port with `SHARD_PORT`).

## Repository layout

- `main.go` — process wiring: config, logger, PostgreSQL (`sqlx`), disk store, Fiber app.
- `app/config/` — config loading/validation and file logger setup.
- `app/data/` — storage layer:
  - `uid.go` — 16-character Crockford base32 UID (80 bits).
  - `storage.go` — filesystem store with a two-level folder hierarchy.
  - `metadata.go` — PostgreSQL metadata access via `sqlx` with contexts.
  - `file.go` — `Files` facade used by the HTTP layer.
- `app/security/` — HMAC-SHA256 signing/verification.
- `app/server/` — Fiber v3 HTTP layer (app setup, middleware, routes, handlers).
- `app/service/` — server info helpers.
- `migrations/` — embedded SQL schema migrations plus the startup runner (`schema_migrations`).
- `typespec/` — TypeSpec API documentation and OpenAPI emitter config.
- `Dockerfile` — multi-stage static build + distroless non-root runtime image.
- `docker-compose.yml` — local stack: shard + PostgreSQL with healthchecks and volumes.
- `docker/config.docker.json` — container config (PostgreSQL host `postgres:5432`).
- `.dockerignore` — build-context exclusions.
- `ARCH.md` — architecture and design details.
- `HISTORY.md` — chronological log of all project changes and update workflow.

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
   - Layout is `<root>/<folder1>/<folder2>/<uid><ext>`; folder nesting depth is exactly 2.
   - Folder names are canonical decimal strings `0..65535` (`MaxFolders = 2^16`).
   - The root holds at most `2^16` top-level folders (`folder1`); each `folder1` holds at
     most `2^16` subfolders (`folder2`) and no files directly.
   - Each leaf `folder2` holds at most `2^16` (`MaxFilesPerFolder`) files and cannot
     contain subfolders.
   - Folders are filled sequentially: leaf folders of the first top folder, then new
     subfolders, then new top folders. If all `2^48` file slots are full, `Save` returns
     `ErrNoSpace` (HTTP `507`).
   - Disk file name is `<uid><ext>`; the original client filename is stored only in the
     database and never used in disk paths.
   - UIDs are 16 Crockford base32 characters (80 bits of `crypto/rand` entropy), so the
     birthday-paradox collision probability is negligible for shard-scale storage.
   - Metadata stores where the file lives (`folder` as `"folder1/folder2"`), its `ext`,
     `size`, original `name`, `content_type`, and lowercase hex SHA-256 `checksum`.
   - Blobs are hashed while streaming to disk; `Files.Open` verifies the blob checksum
     before serving and returns `ErrCorrupt` on mismatch.
   - Writes go to a temporary file in the store root, then are published with a hard link
     so a partial file is never visible. If the DB insert fails, the blob is deleted.
   - Collision handling is two-level: `fs.ErrExist` retries a new UID in the folder, and a
     PostgreSQL unique violation (`23505`) returns `ErrDuplicateID`, causing `Store.save`
     to unlink the published blob and retry with a new UID without re-reading the stream.
6. **Tests:** every source file has tests. Each method/endpoint should have at least three
   cases: two error cases (expected errors) and one success case. Add table-driven tests
   in the same style as the existing ones.
7. **API shape:** keep the four endpoints exactly as described above. Do not change the
   `GET /ping` response body.
8. **Auth:** `/file` routes (including `DELETE`) require `X-Signature`, `X-Timestamp`, and `X-Nonce`.
   `X-Signature = hex(HMAC-SHA256(secret_key, canonical_request))`, where
   `canonical_request` is `METHOD`, `REQUEST_TARGET`, `X-Timestamp`, `X-Nonce`, and
   `hex(SHA256(body))` joined by newline characters. Timestamps must be within ±5 minutes;
   replayed nonces are rejected by an in-memory cache. `/ping` is public.
9. **Do not break the data layer contract** (`Files.Upload`, `Files.Open`, `Files.Stat`,
   `Files.Delete`, `Store.Save/Open/Delete/CleanTmp`).
10. **Maintain history:** append every change to `HISTORY.md` (in English) with the date,
    what changed, why, and any migration/compatibility notes. Update `AGENTS.md` and
    `ARCH.md` whenever contracts, layout, or conventions change.
11. **Keep TypeSpec in sync:** when an endpoint, status code, header, or model changes,
    update `typespec/*.tsp` and run `npm run compile` inside `typespec/`.

## Error mapping

- Invalid UID, extension, folder, or malformed request → `400 Bad Request`.
- Missing metadata or missing blob → `404 Not Found`.
- Missing/invalid signature headers, expired timestamp, or replayed nonce → `401 Unauthorized`.
- Storage capacity exhausted → `507 Insufficient Storage`.
- Unexpected database/filesystem failures → `500 Internal Server Error`.

## Before finishing a change

- `gofmt -w .`
- `go build ./...`
- `go vet ./...`
- `go test ./...`
- `cd typespec && npm run compile` when the HTTP API or models change.
- `docker compose up --build` when Docker changes are made (if Docker is available).
- Update `ARCH.md` / `AGENTS.md` when behavior or contracts change.
- Append an entry to `HISTORY.md` describing the change.
