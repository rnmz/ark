# Architecture

`ark/shard` is a Go 1.27 HTTP file shard: it accepts files, stores their bytes on disk,
stores metadata in PostgreSQL, and serves files by UID.

## High-level diagram

```text
Client
  |
  v
Fiber v3 HTTP app (app/server)
  |  GET /ping          -> Handler.Ping
  |  POST /file         -> xSignatureMiddleware -> Handler.Upload
  |  GET /file/:id      -> xSignatureMiddleware -> Handler.Download
  |  DELETE /file/:id   -> xSignatureMiddleware -> Handler.Delete
  v
storage.Files facade (app/data/file.go)
  |-----------------------------|
  v                             v
storage.Store (disk)        metadata (PostgreSQL via sqlx)
  - <top>/<sub>/<uid><ext>    - files table
  - max 2^16 folders/level    - id, folder, ext, name,
  - max 2^16 files/leaf         content_type, size, checksum, created_at
```

Entry point: `main.go` loads config, initializes logging, opens PostgreSQL with `sqlx`,
applies embedded migrations, opens the disk store, wires `storage.Files` into the Fiber
app, and serves until SIGINT/SIGTERM triggers a graceful shutdown.

## HTTP API

### `GET /ping`

Public health check. No signature required.

Response: `200 OK`, `Content-Type: application/json`, body:

```json
{"status":"ok"}
```

### `POST /file`

Uploads a file as `multipart/form-data` with the file part named `file`.

- Original filename is cleaned (path components and control characters removed) and stored
  as metadata; it is never used on disk.
- Extension is lowercased and validated (empty or `.` + 1..8 lowercase alphanumeric
  characters). Invalid extensions return `400`.
- Content type comes from the multipart part, falling back to `mime.TypeByExtension`, then
  `application/octet-stream`.
- The file is saved under a newly generated 16-character Crockford base32 UID with the
  extension appended, e.g. folder `0/0` / file `7K3M9QX2ABCFGHJ2.txt`.
- If metadata insertion fails, the stored blob is rolled back (deleted).

Success response: `201 Created`

```json
{"id":"7K3M9QX2ABCFGHJ2"}
```

Errors:

- `400 Bad Request` — missing `file` field or invalid extension/parameters.
- `401 Unauthorized` — missing/invalid signature headers, expired timestamp, or replayed nonce.
- `507 Insufficient Storage` — all folder slots are full (`ErrNoSpace`).
- `500 Internal Server Error` — unexpected storage/database failure.

### `GET /file/:id`

Looks up metadata by UID, resolves the blob from `(folder, id, ext)`, and streams it back.

- Invalid UID format → `400 Bad Request`.
- Metadata not found or blob missing → `404 Not Found`.
- Success → `200 OK` with the stored bytes, `Content-Type` from metadata,
  `Content-Disposition: attachment; filename="<original name>"`, and
  `X-Checksum-SHA256` with the stored lowercase hex SHA-256.
- The blob is verified against its metadata checksum before streaming; corruption returns
  `500` and never serves altered bytes.
- No compression is applied; files arrive already compressed.

### `DELETE /file/:id`

Deletes metadata and the stored blob by UID. Requires signed request headers.

- Invalid UID → `400 Bad Request`.
- Missing metadata → `404 Not Found`.
- Success → `204 No Content`.

### Authentication

`/file` routes require three headers:

```text
X-Timestamp: <unix seconds>
X-Nonce:     <client-generated unique nonce, 1-128 printable ASCII chars>
X-Signature: hex(HMAC-SHA256(secret_key, canonical_request))
```

`canonical_request` is five fields joined by newline characters (`\n`):

```text
METHOD
REQUEST_TARGET
X-Timestamp
X-Nonce
hex(SHA256(body))
```

`REQUEST_TARGET` is the request path plus optional query string as sent (for example
`/file` or `/file/<uid>`). For `GET /file/{id}` the body is empty, but method, target,
timestamp, and nonce are still signed, so signatures cannot be reused for another path.

Validation order in `signatureMiddleware` (`app/server/fiber.go`):

1. all three headers must be present; nonce must be 1–128 printable ASCII characters;
2. `X-Timestamp` must parse as Unix seconds and be within ±`DefaultSignatureWindow`
   (5 minutes) of server time;
3. signature must be valid hex and match HMAC-SHA256 over the canonical request;
4. the nonce must be unused; accepted nonces are kept in an in-memory cache for
   `2 * window` and replays are rejected with `401`.

`security.Verify` requires a key of at least 32 bytes, matching config validation.
The nonce cache is per server process; multi-instance deployments need a shared nonce
store (for example Redis) for cross-instance replay protection. TLS is still required in
production to protect the secret and file contents in transit.

### Error mapping

| Condition | Status |
|---|---|
| Invalid UID / extension / folder / request | `400` |
| Metadata or blob not found | `404` |
| Missing/invalid signature headers, expired timestamp, or replay | `401` |
| Storage capacity exhausted | `507` |
| Unexpected internal failure | `500` |

## Data layer (`app/data`)

### UID

`UID` is a 16-character string from the Crockford base32 alphabet
`0123456789ABCDEFGHJKMNPQRSTVWXYZ`. It is generated with `crypto/rand`, used as the disk
filename, stored as the database primary key, and returned to clients.

Each character carries 5 bits, so a UID has 80 bits of entropy (`32^16 ≈ 1.2e24`
values). The birthday-paradox collision probability for `N` stored files is
approximately `N^2 / (2 * 2^80)`:

- `N = 10^6` → `~4e-13`;
- `N = 10^9` → `~4e-7`;
- `N = 10^10` → `~4e-5`.

Collision handling is defense-in-depth even at those probabilities:

1. If the target filename already exists in the folder, `os.Root.Link` returns
   `fs.ErrExist` and the store retries with a new UID.
2. If the same UID already exists in a different folder, PostgreSQL rejects the insert
   with SQLSTATE `23505` (`unique_violation`). `metadata.insert` maps it to
   `ErrDuplicateID`; `Store.save` unlinks the just-published blob and retries a new UID
   from the same temp file (the upload stream is not re-read).

### Disk store (`Store`)

Root directory layout (two-level hierarchy):

```text
<root>/
  0/                      # folder1: top-level folder, only subfolders
    0/                    # folder2: leaf folder, only files
      <uid>.txt
      <uid>.png
      ...                 # max 2^16 files
    1/
      ...
    ...                   # max 2^16 subfolders per folder1
  1/
    ...
  ...                     # max 2^16 folder1 directories in root
  .tmp-<uid>              # temporary upload files
```

Limits and capacity:

- `MaxFolders = 2^16` — maximum top-level folders in the root and maximum subfolders in
  each top-level folder (names `0..65535`).
- `MaxFilesPerFolder = 2^16` — maximum files in each leaf folder.
- Total capacity is `2^16 × 2^16 × 2^16 = 2^48` files.
- `folder1` never stores files directly; `folder2` never stores subfolders.

Behavior:

- `Open(dir, opts...)` creates the root if needed, scans the two-level numeric folder tree,
  counts entries in each leaf folder, and sorts folders by index.
- `Save(ext, reader)`:
  1. validates extension;
  2. streams the reader into a temp file in the root (`.tmp-<uid>`), syncing and closing it;
  3. reserves a slot in the first leaf folder with `count < maxFiles`, creating the next
     subfolder when the current `folder1` has free subfolder capacity, or creating the
     next `folder1/0` when the top level is full; if no capacity remains it returns
     `ErrNoSpace`;
  4. hard-links the temp file to `<folder1>/<folder2>/<uid><ext>`, retrying on filesystem
     UID collisions;
  5. when used by `Files.Upload`, calls the metadata insert callback before removing the
     temp file; on `ErrDuplicateID` it unlinks the blob and retries a new UID;
  6. removes the temp file and returns `Stored{ID, Folder, Size}` where `Folder` is
     `"folder1/folder2"`.
- If linking fails, the reserved slot is released. `Delete` removes the blob and releases
  its slot.
- `Open(folder, id, ext)` and `Delete(folder, id, ext)` validate UID, folder (exactly two
  canonical numeric segments `0..65535`), and extension, and use `os.Root` so paths cannot
  escape the store root.
- `WithMaxFilesPerFolder(n)` and `WithMaxFolders(n)` allow overriding limits in tests.
- `CleanTmp(olderThan)` removes orphaned `.tmp-*` files older than the threshold.
- Folder counters are guarded by a mutex; concurrent uploads are safe within one process.

### Metadata (`metadata`)

PostgreSQL access uses `sqlx` with context-aware calls (`GetContext`).

Schema (`migrations/0001_create_files.sql`):

```sql
CREATE TABLE files (
    id           text        PRIMARY KEY CHECK (id ~ '^[0-9A-HJKMNP-TV-Z]{16}$'),
    folder       text        NOT NULL CHECK (folder ~ '^[0-9]{1,5}/[0-9]{1,5}$'),
    ext          text        NOT NULL CHECK (ext ~ '^(\.[a-z0-9]{1,8})?$'),
    name         text        NOT NULL,
    content_type text        NOT NULL,
    size         bigint      NOT NULL CHECK (size >= 0),
    checksum     text        NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now()
);
```

- `insert` writes `id, folder, ext, name, content_type, size, checksum` and returns `created_at`.
- `get` selects by `id`; missing row maps to `ErrNotFound`.
- `delete` removes and returns the row so the caller can delete the blob.
- Row IDs are re-validated with `ParseUID` when scanned.
- Schema migrations live in `migrations/` as embedded SQL files and are applied at startup
  by `migrations.Run`, which records applied versions in `schema_migrations`.

### Files facade

`storage.Files` combines the disk store and metadata:

- `Upload(ctx, params, reader)` → `Store.save` with a metadata insert callback; on
  insert error the store removes the published blob, and on a duplicate-ID error it
  retries with a fresh UID from the already-written temp file.
- `Stat(ctx, id)` → metadata lookup.
- `Open(ctx, id)` → metadata lookup, then `Store.Open` using stored `folder` (`top/sub`)
  and `ext`.
- `Delete(ctx, id)` → metadata delete, then blob delete (missing blob is tolerated).

## HTTP layer (`app/server`)

- `CreateFiberApp(cfg, files)` builds a Fiber v3 app:
  - JSON encoder/decoder are wrappers over `encoding/json/v2`;
  - body limit is `cfg.MaxFileSize` when positive (otherwise Fiber's default);
  - CORS middleware, then `optionsMiddleware`;
  - routes registered via `registerRoutes`.
- `xSignatureMiddleware` is applied per-route to `/file` endpoints, leaving `/ping` public.
- `Handler` depends on the narrow `FileStore` interface (`Upload`, `Open`), implemented by
  `*storage.Files`, which keeps handlers easy to test without a database.
- `Download` streams the file with `SendStream`; fasthttp closes the `*os.File` after the
  stream is consumed.

## Docker (`Dockerfile`, `docker-compose.yml`)

- **Build stage:** `golang:1.27-alpine`, downloads modules from `go.mod`/`go.sum`, then
  builds a static binary with `CGO_ENABLED=0`, `-trimpath`, `-buildvcs=false`, and
  `-ldflags="-s -w -buildid="`.
- **Runtime stage:** `gcr.io/distroless/static-debian12:nonroot`, working directory
  `/app`, binary at `/app/shard`, writable `/app/storage` and `/app/logs` directories owned
  by UID/GID `65532`, no shell and no package manager.
- **Entrypoint:** `/app/shard -config /app/config.json`; default port `9090`.
- **Healthcheck:** `/app/shard -healthcheck -config /app/config.json` reads the config,
  requests `GET http://127.0.0.1:<port>/ping`, and verifies `200 {"status":"ok"}`.
- **Compose stack:** `postgres:17-alpine` (internal network only, `pg_isready` healthcheck,
  `postgres-data` volume; the shard applies embedded migrations at startup) and `shard`
  (depends on healthy PostgreSQL, host port `${SHARD_PORT:-9090}`, `read_only` root
  filesystem, `tmpfs` `/tmp`, `cap_drop: ALL`, `no-new-privileges`, `init: true`, JSON log
  rotation).
- **Volumes:** `shard-storage` → `/app/storage`, `shard-logs` → `/app/logs`, and
  `docker/config.docker.json` mounted read-only at `/app/config.json`.
- **Production notes:** change `secret_key` and PostgreSQL credentials in both
  `docker/config.docker.json` and `docker-compose.yml`, terminate TLS in front of the
  container, and back up the storage and PostgreSQL volumes. Migrations are applied
  automatically by the shard process and tracked in `schema_migrations`.

## TypeSpec API documentation (`typespec/`)

- `typespec/main.tsp` — service metadata, local server URL, and operations for
  `GET /ping`, `POST /file`, `GET /file/{id}`, and `DELETE /file/{id}`.
- `typespec/models.tsp` — `UID`, request/response models, signed-header model
  (`X-Signature`, `X-Timestamp`, `X-Nonce`),
  multipart upload payload, binary download response, and plain-text error responses.
- `typespec/tspconfig.yaml` — emits OpenAPI 3 via `@typespec/openapi3` to
  `typespec/tsp-output/openapi.yaml`.
- `typespec/README.md` — compile instructions and a human-readable API summary.
- Dependencies are declared in `typespec/package.json`; `node_modules/` and `tsp-output/`
  are ignored by `typespec/.gitignore`.
- Compile/validate with `cd typespec && npm install && npm run compile`.

## Configuration (`app/config`)

`AppConfig` embeds `App`, `Server`, `File`, and `DB` structs loaded from JSON using
`encoding/json/v2`. Defaults are applied before validation.

Validation requires:

- `port` in `1025..65535`;
- `max_range_size > 0`, `block_size > 0`, `max_file_size > 0`;
- `secret_key` at least 32 bytes;
- non-empty storage `path`;
- non-empty DB name, host, username, and password;
- `tls.cert_file` and `tls.key_file` when `tls.enabled` is true (TLS 1.2+).

Defaults: mode `debug`, log level `info`, log dir `./logs`, allowed hosts
`localhost`/`127.0.0.1`, allowed file types `*`.

`InitLogger` creates the log directory and a timestamped `app_<date>_<pid>.log` file, then
installs a `slog` text handler as the default logger.

## Testing

- Every package has tests; table-driven tests include error cases and success cases
  (at least two errors + one success per method/endpoint).
- `app/data/storage_test.go` covers disk store behavior without a database.
- `app/data/file_test.go` covers metadata/files integration and is skipped unless
  `TEST_DATABASE_URL` is set. It creates a temporary schema per test run.
- `app/server/*_test.go` use an in-memory `fakeFileStore` and Fiber's `app.Test`, so HTTP
  behavior is tested without PostgreSQL or real network sockets.
- `app/config`, `app/security`, `app/service`, and `main` have focused unit tests.
