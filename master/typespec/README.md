# ark/master TypeSpec API Documentation

This directory contains the [TypeSpec](https://typespec.io/) definition of the
`ark/master` HTTP API. TypeSpec is Microsoft's API definition language; compiling these
files produces an OpenAPI document and serves as machine-readable and human-readable API
documentation.

## Files

- `main.tsp` — service metadata, server URL, and the HTTP operations:
  - `GET /ping`
  - `GET /metrics`
  - `POST /v1/file`
  - `GET /v1/file/{id}`
  - `DELETE /v1/file/{id}`
  - `POST /v1/shards`
  - `GET /v1/shards`
  - `GET /v1/shards/{id}`
  - `PATCH /v1/shards/{id}`
  - `DELETE /v1/shards/{id}`

Legacy unprefixed `/file` and `/shards` aliases remain available for backward
compatibility.
- `models.tsp` — request, response, error, header, shard, and UID models with
  documentation.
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
| `GET` | `/metrics` | Public | `200` Prometheus text | HTTP, service, and runtime metrics |
| `POST` | `/v1/file` | Signed headers (client or admin) | `201` `{"id":"<UID>"}` | Upload and replicate a file as `multipart/form-data` (part `file`) |
| `GET` | `/v1/file/{id}` | Signed headers (client or admin) | `200` raw file bytes | Download a file by UID with replica failover and `X-Checksum-SHA256` |
| `DELETE` | `/v1/file/{id}` | Signed headers (client or admin) | `204` | Delete replicas and metadata for a file |
| `POST` | `/v1/shards` | Signed headers (admin) | `201` shard JSON | Register a shard |
| `GET` | `/v1/shards` | Signed headers (admin) | `200` `{"shards":[...],"total":N,"limit":L,"offset":O}` | List registered shards (`?limit=1..200&offset=0`) |
| `GET` | `/v1/shards/{id}` | Signed headers (admin) | `200` shard JSON | Get a shard |
| `PATCH` | `/v1/shards/{id}` | Signed headers (admin) | `200` shard JSON | Update shard URL, secret, weight, or enabled state |
| `DELETE` | `/v1/shards/{id}` | Signed headers (admin) | `204` | Delete a shard that has no replicas |

### Authentication

All endpoints except `GET /ping` and `GET /metrics` require three headers:

- `X-Timestamp` — Unix timestamp in seconds, within ±5 minutes of server time.
- `X-Nonce` — client-generated unique nonce (1–128 printable ASCII characters). Replays
  are rejected through a PostgreSQL-backed nonce store shared by all master instances.
- `X-Signature` — `hex(HMAC-SHA256(secret_key, canonical_request))`.

Keys are configured in `auth.keys` with a `name` and `role` (`client` or `admin`). File
routes accept any valid key; shard management routes require `role: "admin"` and return
`403` for client keys. When `auth.keys` is empty, the legacy `secret_key` acts as an
admin key.

The canonical request string is:

```text
METHOD\nREQUEST_TARGET\nX-Timestamp\nX-Nonce\nhex(SHA256(body))
```

`REQUEST_TARGET` is the request path plus optional query string as sent (for example
`/file`, `/file/<UID>`, or `/shards/<ID>`). The fields are joined with newline characters
(`\n`). For requests without a body the last field is `hex(SHA256(""))`. `GET /ping` is
public and requires no signature.

The master signs its own outbound requests to each shard with the same canonical-request
scheme, using the shard's registered `secret_key`.

Replay protection uses an in-memory nonce cache in the server process; deployments with
multiple master instances need a shared nonce store (for example Redis) for cross-instance
replay protection.

### Error responses

Errors are returned as plain text (`text/plain`), matching Fiber's default error handler:

- `400 Bad Request` — malformed request, missing `file` field, invalid UID, extension, or
  shard parameters.
- `401 Unauthorized` — missing/invalid signature headers, expired timestamp, or replayed
  nonce.
- `403 Forbidden` — valid key with insufficient role (client key on shard management).
- `404 Not Found` — file metadata, replica, or shard is missing.
- `409 Conflict` — shard name already exists, or shard still holds replicas.
- `413 Payload Too Large` — request body exceeds `max_file_size` (`BodyLimit`).
- `429 Too Many Requests` — per-IP `rate_limit.max` within `rate_limit.window_seconds`.
- `500 Internal Server Error` — unexpected database, filesystem, or coordination failure.
- `502 Bad Gateway` — every selected shard failed the upload, or no enabled replica could
  serve the download.
- `503 Service Unavailable` — no enabled healthy shards are available for an upload.
- `507 Insufficient Storage` — the master temp filesystem is below `min_free_space_mb`.

## Coordination and storage notes

- File bytes live on shards; the master stores file metadata (including lowercase hex
  SHA-256 `checksum`) and replica mappings in PostgreSQL (`shards`, `files`,
  `file_replicas`). Shard secret keys are encrypted at rest with AES-256-GCM using
  `encryption_key`. Embedded versioned SQL migrations run at startup and are recorded in
  `schema_migrations`; `request_nonces` backs shared replay protection.
- `POST /file` selects up to `replication.factor` enabled healthy shards, preferring the
  least loaded shard relative to `weight`, and fans the upload out concurrently. The
  upload succeeds if at least one shard accepts the file; failed shards are marked
  unhealthy when they look down. If metadata persistence fails, accepted blobs are deleted
  from the shards to avoid orphans.
- `GET /file/{id}` tries enabled replicas, preferring healthy ones, and falls back to the
  next replica when a shard is unreachable, returns a server error, or reports a checksum
  mismatch. The master streams the file bytes as-is without compression and returns
  `X-Checksum-SHA256`.
- `DELETE /file/{id}` asks each replica shard to delete its blob (tolerating missing
  replicas and logging unreachable shards), then removes master metadata.
- A background health loop pings enabled shards and updates `healthy` / `last_seen`.
  A background repair loop scans under-replicated files and copies a verified replica to
  healthy shards that do not hold the file yet. Background loops are guarded by a
  PostgreSQL advisory lock so multiple master instances elect a single leader.
  `shard_timeout` bounds shard requests, `health_check_interval` controls health checks,
  and `repair.interval_seconds` / `repair.batch` control repair passes.
- Upload spool files live under `temp_dir`; the master checks `min_free_space_mb` before
  accepting uploads and removes stale `ark-master-upload-*` files after
  `temp_max_age_seconds` every `temp_cleanup_interval_seconds`.
- Shards can be declared statically in the master config (`shards[]`) and are upserted by
  name at startup, or registered dynamically through the `/shards` endpoints. Shard secret
  keys are never returned by the API.
- Every response carries `X-Request-ID` (propagated from the request when valid, generated
  otherwise) and requests are logged with request ID, route, status, and duration.
- Optional direct TLS is configured with `tls.enabled`, `tls.cert_file`, and `tls.key_file`
  (TLS 1.2+); leave it disabled when terminating TLS in front of the master.
- `main.go` handles SIGINT/SIGTERM with Fiber graceful shutdown (`ShutdownTimeout` 10s)
  and closes the database/log resources cleanly.

## Updating the documentation

When an endpoint, model, status code, or header changes in Go code, update the
corresponding `.tsp` file, run `npm run compile` to verify, and keep the implementation
and Docker configuration in sync.
