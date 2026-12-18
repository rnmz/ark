# Change History

This file records every change made to `ark/shard`, why it was made, and how updates are
applied. All entries and project documentation are in English.

## How updates are made

1. Read `AGENTS.md` and `ARCH.md` first; keep them in sync with the code.
2. Keep all code comments and documentation in English.
3. Use `encoding/json/v2` for JSON and `sqlx` with context-aware methods for PostgreSQL.
4. Add table-driven tests for every method/endpoint with at least three cases: two error
   cases and one success case.
5. Run:
   - `gofmt -w .`
   - `go build ./...`
   - `go vet ./...`
   - `go test ./...`
   - `TEST_DATABASE_URL=... go test ./app/data/...` when PostgreSQL is available.
6. Append a dated entry to this file for every change (what changed, why, and any
   migration/compatibility notes).

## 2026-12-17

### Checksums, deletion, migrations, graceful shutdown

- Added SHA-256 checksums for stored files:
  - `Store` hashes bytes while streaming to the temp file and returns `Stored.Checksum`.
  - `files` table has a `checksum` column (migration `0002_add_checksum.sql`).
  - `Files.Open` verifies the blob against metadata before serving and returns
    `ErrCorrupt` on mismatch (HTTP `500`).
  - `GET /file/:id` returns `X-Checksum-SHA256`.
- Added `DELETE /file/:id` (signed) returning `204 No Content`, backed by the existing
  `Files.Delete` metadata + blob deletion path.
- Added embedded versioned migrations (`migrations/run.go`) applied automatically at
  startup and tracked in `schema_migrations`; the Docker Compose initdb mount was removed
  because the service now migrates itself.
- `main.go` now handles SIGINT/SIGTERM with Fiber `GracefulContext` and a 10-second
  shutdown timeout, so defers (DB/store/log closes) run on container stop.
- Added optional direct TLS (`tls.enabled`, `tls.cert_file`, `tls.key_file`, TLS 1.2+)
  for both the listener and the local `-healthcheck` request.
- Updated TypeSpec, `ARCH.md`, `AGENTS.md`, and tests.

### Data layer redesign

- Reworked `app/data` around a simple two-part model:
  - `Store` stores raw file bytes on disk in numeric folders `0`, `1`, `2`, ...
  - `metadata` stores file metadata in PostgreSQL.
  - `Files` is the facade combining both.
- Folder sharding: each folder holds at most `MaxFilesPerFolder = 2^16` files. Uploads go
  to the first folder with free capacity; when all folders are full, the next numeric
  folder is created. Existing folders and counts are loaded on `Store.Open`.
- Disk file names are `<uid><ext>`; the original client filename is stored only in the
  database and never participates in disk paths.
- Metadata now stores `folder` (where the file lives), `ext`, original `name`,
  `content_type`, `size`, and `created_at`.
- Uploads write to a `.tmp-<uid>` file in the store root, then publish via hard link for
  atomic visibility. If metadata insertion fails, the blob is removed and the folder slot
  is released.
- Added `migrations/0001_create_files.sql` with the `files` table schema.
- Added folder rollover, reopen, slot reuse, validation, concurrency, symlink-escape,
  temp-cleanup, and rollback tests.

### HTTP server and API

- Implemented the three public endpoints:
  - `GET /ping` → public health check returning exactly `{"status":"ok"}`.
  - `POST /file` → multipart upload (field `file`), returns `201` with `{"id":"<uid>"}`.
  - `GET /file/:id` → streams the stored file by UID with metadata-based headers.
- `Handler` depends on the narrow `FileStore` interface (`Upload`, `Open`) implemented by
  `*storage.Files`, keeping HTTP tests independent of PostgreSQL.
- Added `X-Signature` authentication for `/file` routes:
  `hex(HMAC-SHA256(secret_key, request_body))`. `/ping` remains public.
- Aligned `security.Verify` minimum key length (32 bytes) with config validation.
- Wired `main.go`: config → logger → PostgreSQL via `sqlx` → disk store → Fiber app.
- Switched JSON encoding/decoding to standard library `encoding/json/v2` and removed
  `sonic` from `go.mod`.
- Files are never compressed or re-encoded; uploads are already compressed.

### Two-level folder hierarchy

- Replaced the flat `<root>/<folder>/<uid><ext>` layout with a strict two-level hierarchy:
  `<root>/<folder1>/<folder2>/<uid><ext>`.
- Limits: root holds at most `2^16` top-level folders; each `folder1` holds at most `2^16`
  subfolders (no files directly); each leaf `folder2` holds at most `2^16` files (no
  subfolders). Total capacity is `2^48` files.
- Folder names are canonical decimal strings `0..65535` on both levels. Folders are filled
  sequentially: leaf folders of the first `folder1`, then new subfolders, then new
  top-level folders.
- `Stored.Folder` and the database `folder` column now store `"folder1/folder2"`.
  `Store.Open`/`Store.Delete` validate exactly two numeric segments in range.
- Added `ErrNoSpace`; HTTP maps it to `507 Insufficient Storage`.
- Added `WithMaxFolders(n)` test option and tests for subfolder rollover, top-folder
  rollover, reopen, capacity exhaustion, and invalid folder depth.
- Updated the schema CHECK constraint to `folder ~ '^[0-9]{1,5}/[0-9]{1,5}$'` and updated
  all data/server tests and documentation.
- **Compatibility note:** existing flat-layout storage directories and old metadata rows
  are not supported; start with a fresh store/database for this early project.

### Birthday-paradox hardening

- Analyzed the original 12-character base32 UID (60 bits): at one billion stored files the
  birthday collision probability is roughly 43%, so entropy was increased.
- UID length is now 16 Crockford base32 characters = 80 bits (`32^16` values). Birthday
  collision probability is `~N^2 / (2 * 2^80)` — about `4e-7` at one billion files.
- Added end-to-end collision handling:
  - filesystem collision (`fs.ErrExist`) retries a new UID;
  - PostgreSQL unique violation (`23505`) maps to `ErrDuplicateID`, and `Store.save`
    unlinks the published blob and retries a new UID from the same temp file without
    re-reading the upload stream.
- Updated the database schema CHECK constraint to 16 characters
  (`^[0-9A-HJKMNP-TV-Z]{16}$`).
- **Compatibility note:** existing IDs and rows with 12-character IDs are not compatible
  with the new schema; regenerate/recreate the `files` table for this early project.

### Docker container and compose stack

- Added a multi-stage `Dockerfile`: `golang:1.27-alpine` builder producing a static
  stripped binary, and `gcr.io/distroless/static-debian12:nonroot` runtime with no shell,
  non-root UID/GID `65532`, read-only-friendly layout, and `/app/storage` + `/app/logs`.
- Added `-healthcheck` flag to the binary: reads the config, calls `GET /ping` on
  `127.0.0.1:<port>`, and validates `200 {"status":"ok"}`. Used by Docker/Compose
  healthchecks; covered by `TestCheckHealth`.
- Added `docker-compose.yml` with `postgres:17-alpine` (healthcheck, persistent volume,
  initial migration mounted in `/docker-entrypoint-initdb.d`) and `shard` (depends on
  healthy DB, `read_only`, `tmpfs /tmp`, `cap_drop: ALL`, `no-new-privileges`, `init: true`,
  log rotation, volumes for storage/logs).
- Added `docker/config.docker.json`, `.dockerignore`, and Docker instructions in
  `AGENTS.md`/`ARCH.md`.
- Note: Docker is not installed in the development environment, so the image build was not
  executed locally; Go build/vet/tests pass.

### Stronger request signing

- Replaced body-only HMAC signing with canonical request signing:
  `METHOD\nREQUEST_TARGET\nX-Timestamp\nX-Nonce\nhex(SHA256(body))`.
- Added required headers `X-Timestamp` (Unix seconds, ±5 minute window) and `X-Nonce`
  (1–128 printable ASCII characters, unique per request). Replayed nonces are rejected
  with `401` using a mutex-protected in-memory nonce cache with expiry cleanup.
- Signature now covers HTTP method, path/query, timestamp, nonce, and body hash; `GET
  /file/{id}` signatures are no longer reusable for other IDs.
- Added `security.RequestString` and `security.SignRequest` helpers; updated CORS allowed
  headers and TypeSpec/API documentation (`X-Signature`, `X-Timestamp`, `X-Nonce`).
- Added tests for canonical string, method/path/body binding, timestamp window, invalid
  nonce, replay rejection, nonce cache expiry, and updated router tests.
- Limitation documented: nonce cache is in-memory per process, so multi-instance
  deployments need a shared store; TLS remains required in production.

### TypeSpec API documentation

- Added `typespec/` with TypeSpec 1.19 sources documenting the HTTP API:
  `main.tsp` (service, server, `GET /ping`, `POST /file`, `GET /file/{id}`), `models.tsp`
  (UID pattern, multipart upload, download response, `X-Signature`, plain-text error
  responses), `tspconfig.yaml` (OpenAPI 3 emitter), `package.json`, and `README.md`.
- Verified compilation with `npx tsp compile .` and formatting with `tsp format`.
- Added `typespec/` layout and validation instructions to `AGENTS.md` and `ARCH.md`.

### Database access

- Switched all metadata queries to `github.com/jmoiron/sqlx` with context-aware methods
  (`GetContext`) and `db` struct tags.
- Added unique-violation detection via `*pq.Error` code `23505`.
- Updated data integration tests to use `sqlx` and `github.com/lib/pq`.

### Configuration

- `ReadConfig` now uses `encoding/json/v2`.
- `config.json.example` was invalid: `allowed_file_types` was a string instead of an
  array, required fields were empty, and `max_file_size` was too small for Fiber's body
  limit. The example now validates and includes safe placeholder values.
- Added `TestExampleConfigIsValid` so the example stays loadable.
- `max_file_size` is wired to Fiber `BodyLimit`.

### Documentation and tests

- Added `AGENTS.md` (project rules, commands, layout, conventions) and `ARCH.md`
  (architecture, API contract, storage design, birthday math, testing).
- Added tests for every package and source file, including table-driven error/success
  cases for handlers, middleware, router, config, logger, security, service, UID,
  metadata helpers, main DSN builder, and store publish retries.
- Verified with `go build ./...`, `go vet ./...`, `go test ./...`, and
  `go test -race ./...`.
- PostgreSQL integration tests in `app/data/file_test.go` are skipped unless
  `TEST_DATABASE_URL` is set.
