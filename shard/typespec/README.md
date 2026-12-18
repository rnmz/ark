# ark/shard TypeSpec API Documentation

This directory contains the [TypeSpec](https://typespec.io/) definition of the
`ark/shard` HTTP API. TypeSpec is Microsoft's API definition language; compiling these
files produces an OpenAPI document and serves as machine-readable and human-readable API
documentation.

## Files

- `main.tsp` — service metadata, server URL, and the HTTP operations:
  - `GET /ping`
  - `POST /file`
  - `GET /file/{id}`
  - `DELETE /file/{id}`
- `models.tsp` — request, response, error, header, and UID models with documentation.
- `tspconfig.yaml` — configures the `@typespec/openapi3` emitter.
- `package.json` — TypeSpec compiler/emitter dependencies and scripts.

## Compile

Requirements: Node.js and npm.

```bash
cd typespec
npm install
npm run compile
```

The generated OpenAPI file is written to `tsp-output/openapi.yaml` (ignored by git).
Run `npm run format` to format the TypeSpec sources.

## API summary

| Method | Path | Auth | Success | Description |
|---|---|---|---|---|
| `GET` | `/ping` | Public | `200` `{"status":"ok"}` | Health check |
| `POST` | `/file` | Signed headers | `201` `{"id":"<UID>"}` | Upload a file as `multipart/form-data` (part `file`) |
| `GET` | `/file/{id}` | Signed headers | `200` raw file bytes | Download a file by 16-character UID (with `X-Checksum-SHA256`) |
| `DELETE` | `/file/{id}` | Signed headers | `204` | Delete a file by UID |

### Authentication

`/file` routes require three headers:

- `X-Timestamp` — Unix timestamp in seconds, within ±5 minutes of server time.
- `X-Nonce` — client-generated unique nonce (1–128 printable ASCII characters). Replays
  are rejected.
- `X-Signature` — `hex(HMAC-SHA256(secret_key, canonical_request))`.

The canonical request string is:

```text
METHOD\nREQUEST_TARGET\nX-Timestamp\nX-Nonce\nhex(SHA256(body))
```

`REQUEST_TARGET` is the request path plus optional query string as sent (for example
`/file` or `/file/<UID>`). The fields are joined with newline characters (`\n`). For
`GET /file/{id}` the body is empty, but method, target, timestamp, and nonce are still
signed. `GET /ping` is public and requires no signature.

Replay protection uses an in-memory nonce cache in the server process; deployments with
multiple server instances need a shared nonce store (for example Redis) for cross-instance
replay protection.

### Error responses

Errors are returned as plain text (`text/plain`), matching Fiber's default error handler:

- `400 Bad Request` — malformed request, missing `file` field, invalid UID, extension, or
  folder.
- `401 Unauthorized` — missing/invalid signature headers, expired timestamp, or replayed
  nonce.
- `404 Not Found` — metadata or blob is missing (`GET /file/{id}`, `DELETE /file/{id}`).
- `413 Payload Too Large` — request body exceeds `max_file_size` (`BodyLimit`).
- `500 Internal Server Error` — unexpected database or filesystem failure.
- `507 Insufficient Storage` — all `2^48` storage slots are full.

## Storage and behavior notes

- File bytes are stored under `<root>/<folder1>/<folder2>/<uid><ext>`.
- Folder nesting depth is exactly 2. The root holds at most `2^16` top-level folders, each
  top-level folder holds at most `2^16` subfolders, and each leaf subfolder holds at most
  `2^16` files. Total capacity is `2^48` files.
- UIDs are 16 Crockford base32 characters (80 bits of `crypto/rand` entropy).
- Files are already compressed by clients; the server never compresses or re-encodes
  them.
- Metadata (`folder`, `ext`, original `name`, `content_type`, `size`, `created_at`) is
  stored in PostgreSQL via `sqlx`.

## Updating the documentation

When an endpoint, model, status code, or header changes in Go code, update the
corresponding `.tsp` file, run `npm run compile` to verify, and record the change in the
project's `HISTORY.md`. Keep `AGENTS.md` and `ARCH.md` in sync.
