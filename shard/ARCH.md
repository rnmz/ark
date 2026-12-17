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
  v
storage.Files facade (app/data/file.go)
  |-----------------------------|
  v                             v
storage.Store (disk)        metadata (PostgreSQL via sqlx)
  - folders 0, 1, 2, ...      - files table
  - files <uid><ext>          - id, folder, ext, name,
  - max 2^16 files/folder       content_type, size, created_at
```

Entry point: `main.go` loads config, initializes logging, opens PostgreSQL with `sqlx`,
opens the disk store, wires `storage.Files` into the Fiber app, and starts listening.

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
- The file is saved under a newly generated 12-character Crockford base32 UID with the
  extension appended, e.g. folder `0` / file `7K3M9QX2ABCF.txt`.
- If metadata insertion fails, the stored blob is rolled back (deleted).

Success response: `201 Created`

```json
{"id":"7K3M9QX2ABCF"}
```

Errors:

- `400 Bad Request` — missing `file` field or invalid extension/parameters.
- `401 Unauthorized` — missing/invalid `X-Signature`.
- `500 Internal Server Error` — unexpected storage/database failure.

### `GET /file/:id`

Looks up metadata by UID, resolves the blob from `(folder, id, ext)`, and streams it back.

- Invalid UID format → `400 Bad Request`.
- Metadata not found or blob missing → `404 Not Found`.
- Success → `200 OK` with the stored bytes, `Content-Type` from metadata, and
  `Content-Disposition: attachment; filename="<original name>"`.
- No compression is applied; files arrive already compressed.

### Authentication

`/file` routes require the `X-Signature` header:

```text
X-Signature: hex(HMAC-SHA256(secret_key, request_body))
```

The signature is computed over the exact raw request body (for `GET` this is the empty
body). `security.Verify` requires a key of at least 32 bytes, matching config validation.

### Error mapping

| Condition | Status |
|---|---|
| Invalid UID / extension / folder / request | `400` |
| Metadata or blob not found | `404` |
| Missing or invalid signature | `401` |
| Unexpected internal failure | `500` |

## Data layer (`app/data`)

### UID

`UID` is a 12-character string from the Crockford base32 alphabet
`0123456789ABCDEFGHJKMNPQRSTVWXYZ`. It is generated with `crypto/rand`, used as the disk
filename, stored as the database primary key, and returned to clients.

### Disk store (`Store`)

Root directory layout:

```text
<root>/
  0/
    <uid>.txt
    <uid>.png
  1/
    <uid>
  .tmp-<uid>        # temporary upload files
```

- `Open(dir, opts...)` creates the root if needed, scans numeric folders (`0`, `1`, ...),
  counts entries in each, and sorts them by index.
- `Save(ext, reader)`:
  1. validates extension;
  2. streams the reader into a temp file in the root (`.tmp-<uid>`), syncing and closing it;
  3. reserves a slot in the first folder with `count < maxFiles` (default
     `MaxFilesPerFolder = 2^16`), creating the next numeric folder if all are full;
  4. hard-links the temp file to `<folder>/<uid><ext>`, retrying on UID collision;
  5. removes the temp file;
  6. returns `Stored{ID, Folder, Size}`.
- If linking fails, the reserved slot is released. `Delete` removes the blob and releases
  its slot.
- `Open(folder, id, ext)` and `Delete(folder, id, ext)` validate UID, folder (digits only),
  and extension, and use `os.Root` so paths cannot escape the store root.
- `CleanTmp(olderThan)` removes orphaned `.tmp-*` files older than the threshold.
- Folder counters are guarded by a mutex; concurrent uploads are safe within one process.

### Metadata (`metadata`)

PostgreSQL access uses `sqlx` with context-aware calls (`GetContext`).

Schema (`migrations/0001_create_files.sql`):

```sql
CREATE TABLE files (
    id           text        PRIMARY KEY CHECK (id ~ '^[0-9A-HJKMNP-TV-Z]{12}$'),
    folder       text        NOT NULL CHECK (folder ~ '^[0-9]+$'),
    ext          text        NOT NULL CHECK (ext ~ '^(\.[a-z0-9]{1,8})?$'),
    name         text        NOT NULL,
    content_type text        NOT NULL,
    size         bigint      NOT NULL CHECK (size >= 0),
    created_at   timestamptz NOT NULL DEFAULT now()
);
```

- `insert` writes `id, folder, ext, name, content_type, size` and returns `created_at`.
- `get` selects by `id`; missing row maps to `ErrNotFound`.
- `delete` removes and returns the row so the caller can delete the blob.
- Row IDs are re-validated with `ParseUID` when scanned.

### Files facade

`storage.Files` combines the disk store and metadata:

- `Upload(ctx, params, reader)` → `Store.Save`, then `metadata.insert`; on insert error
  rolls back the blob.
- `Stat(ctx, id)` → metadata lookup.
- `Open(ctx, id)` → metadata lookup, then `Store.Open` using stored folder/ext.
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

## Configuration (`app/config`)

`AppConfig` embeds `App`, `Server`, `File`, and `DB` structs loaded from JSON using
`encoding/json/v2`. Defaults are applied before validation.

Validation requires:

- `port` in `1025..65535`;
- `max_range_size > 0`, `block_size > 0`, `max_file_size > 0`;
- `secret_key` at least 32 bytes;
- non-empty storage `path`;
- non-empty DB name, host, username, and password.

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
