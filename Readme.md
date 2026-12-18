<div align="center">
 <img src="logo.png" alt="Ark" width="300">

 <h1>Ark ☁️</h1>

 <p>A distributed cloud storage system.<br>
 Your files, your space, your Ark.</p>

 <img src="https://img.shields.io/badge/status-work_in_progress-orange" alt="Status: Work in progress">
 <img src="https://img.shields.io/badge/built%20with-Go-00ADD8?logo=go&logoColor=white" alt="Built with Go">
</div>

---

## About

**Ark** is an open-source distributed file storage system designed to bring files from
different machines together into one unified storage space.

Ark separates storage management from the machines that hold your files:

- **`shard`** is a storage node. It accepts uploaded files, stores raw bytes on local disk
  in a two-level folder hierarchy, keeps file metadata in PostgreSQL, and serves files
  back by UID with SHA-256 integrity verification.
- **`master`** is the coordinator. It accepts client requests, replicates uploads across
  healthy shards, stores file metadata and replica mappings in PostgreSQL, serves downloads
  with replica failover, repairs under-replicated files, and manages the shard registry.

Files are stored as-is and never compressed or re-encoded. Clients sign every protected
request with HMAC-SHA256 using the canonical request format described below.

## Features

### Distributed by design

- Master selects up to `replication.factor` healthy shards, preferring the least loaded
  shard relative to its weight, and fans uploads out concurrently.
- Downloads try enabled replicas, prefer healthy ones, and fail over to another replica
  when a shard is unreachable, returns a server error, or reports a corrupt checksum.
- A background repair loop copies verified replicas to healthy shards when files are
  under-replicated; failed shards are marked unhealthy until the health loop recovers them.
- Multiple master instances can share one PostgreSQL database: HTTP handling is stateless,
  replay protection uses a shared nonce table, and background loops elect a single leader
  through a PostgreSQL advisory lock.

### Integrity and deletion

- Shards compute and store SHA-256 while streaming files to disk, verify blobs before
  serving them, and return `X-Checksum-SHA256`.
- Master stores the original file checksum, verifies it during failover and repair, and
  rejects corrupt replicas.
- `DELETE /file/{id}` removes metadata and blobs on both shard and master; failed metadata
  writes during upload trigger cleanup of already accepted shard blobs.

### Security

- Request signing uses `X-Signature`, `X-Timestamp`, and `X-Nonce` headers.
- Master supports named API keys with roles: `client` keys can upload/download/delete
  files, while `admin` keys can additionally manage shards.
- Replayed nonces are rejected through a PostgreSQL-backed nonce store shared by all
  master instances.
- Shard secret keys are encrypted at rest with AES-256-GCM using `encryption_key`.
- Optional direct TLS (`tls.enabled`, `tls.cert_file`, `tls.key_file`, TLS 1.2+) is
  supported by both services; leave it disabled when terminating TLS in front of them.

### Operations

- Embedded versioned SQL migrations applied at startup (`schema_migrations` table).
- Graceful shutdown on SIGINT/SIGTERM with a 10-second drain timeout.
- Prometheus metrics at `GET /metrics` (HTTP counters/latency, service counters, Go runtime).
- `X-Request-ID` propagation and structured access logs with request ID, route, status,
  and duration.
- Per-IP rate limiting (`rate_limit.max` / `rate_limit.window_seconds`, `/ping` and
  `/metrics` exempt).
- Paginated shard listing (`?limit=1..200&offset=0`).
- Upload spool cleanup (`temp_max_age_seconds`, `temp_cleanup_interval_seconds`) and a
  free-space guard (`min_free_space_mb`, HTTP `507`).

## Architecture

```text
Client (signed requests)
  |
  v
master (Fiber v3, :8080)
  |  /ping, /metrics
  |  /v1/file, /v1/file/{id}   (client or admin key)
  |  /v1/shards, /v1/shards/{id} (admin key)
  |  legacy /file, /shards aliases
  v
service coordinator
  |-- PostgreSQL: shards, files, file_replicas, request_nonces, schema_migrations
  |-- signed HTTP client ---> shard1 (:9090)
  |                      ---> shard2 (:9090)
  |                      ---> ...
  v
shard (Fiber v3)
  |-- local disk: <root>/<folder1>/<folder2>/<uid><ext>
  |-- PostgreSQL: files metadata + SHA-256 checksum
```

- **Shard layout:** exactly two numeric folder levels (`0..65535`), at most `2^16`
  folders per level and `2^16` files per leaf folder (`2^48` total slots). Uploads write
  to a temp file and publish via hard link so partial files are never visible.
- **UIDs:** 16-character Crockford base32 identifiers (80 bits of `crypto/rand` entropy).
- **Master IDs:** master generates its own file UID and stores per-shard replica mappings
  (`file_replicas`), so each shard can use its own internal UID.
- **Auth canonical request:**
  ```text
  METHOD\nREQUEST_TARGET\nX-Timestamp\nX-Nonce\nhex(SHA256(body))
  ```
  `X-Signature = hex(HMAC-SHA256(secret_key, canonical_request))`. Timestamps must be
  within ±5 minutes; nonces are single-use.

## HTTP API

Full API contracts live in [master/typespec/README.md](master/typespec/README.md) and
[shard/typespec/README.md](shard/typespec/README.md); both directories compile to OpenAPI.

### Master

| Method | Path | Auth | Description |
|---|---|---|---|
| `GET` | `/ping` | Public | Health check (`{"status":"ok"}`) |
| `GET` | `/metrics` | Public | Prometheus metrics |
| `POST` | `/v1/file` | Client/Admin | Upload `multipart/form-data` (part `file`) and replicate |
| `GET` | `/v1/file/{id}` | Client/Admin | Download with failover and `X-Checksum-SHA256` |
| `DELETE` | `/v1/file/{id}` | Client/Admin | Delete replicas and metadata |
| `POST` | `/v1/shards` | Admin | Register a shard |
| `GET` | `/v1/shards` | Admin | List shards (`?limit=&offset=`) |
| `GET` | `/v1/shards/{id}` | Admin | Get a shard |
| `PATCH` | `/v1/shards/{id}` | Admin | Update URL/secret/weight/enabled |
| `DELETE` | `/v1/shards/{id}` | Admin | Delete a shard with no replicas |

Legacy unprefixed `/file` and `/shards` aliases remain available for backward
compatibility.

### Shard

| Method | Path | Auth | Description |
|---|---|---|---|
| `GET` | `/ping` | Public | Health check (`{"status":"ok"}`) |
| `POST` | `/file` | Signed | Upload `multipart/form-data` (part `file`) |
| `GET` | `/file/{id}` | Signed | Download with `X-Checksum-SHA256` |
| `DELETE` | `/file/{id}` | Signed | Delete metadata and blob |

### Error responses

Errors are plain text (`text/plain`). Common statuses: `400` invalid request/UID/extension,
`401` missing/invalid signature or replayed nonce, `403` insufficient key role, `404` not
found, `409` duplicate shard/shard in use, `413` payload too large, `429` rate limited,
`500` internal error, `502` upstream shards unavailable, `503` no healthy shards,
`507` insufficient storage.

## Getting Started

### Full cluster with Docker Compose

Requires Docker with Compose v2.

```bash
cd master
docker compose up -d --build
```

This starts:

- `postgres` (`postgres:17-alpine`) with databases `master`, `shard1`, and `shard2`;
- `shard1` and `shard2` built from `../shard`, each with its own database and storage volume;
- `master` on `http://localhost:8080` with both shards statically registered.

The stack uses `master/docker/config.docker.json`; replace all placeholder secrets and
passwords before exposing it. Healthchecks use the `-healthcheck` flag on both binaries.

To run only a standalone shard with PostgreSQL:

```bash
cd shard
docker compose up -d --build
```

The standalone shard listens on `http://localhost:9090` (override with `SHARD_PORT`).

### Running locally

Requirements: Go 1.27.5 and PostgreSQL 17 (or compatible).

```bash
# shard
cd shard
cp config.json.example config.json   # adjust DB credentials/path/port
go run . -config config.json

# master (use master/docker/config.docker.json as a starting point)
cd master
go run . -config config.json
```

Both services apply embedded migrations on startup. Master configuration includes:

- `auth.keys[]` with `name`, `key` (≥32 bytes), and `role` (`client` or `admin`); legacy
  `secret_key` acts as an admin key when `auth.keys` is empty;
- `encryption_key` (≥32 bytes) for encrypting shard secrets at rest;
- `shards[]` for static shard registration (upserted by name at startup);
- `replication.factor`, `rate_limit`, `repair`, temp cleanup/free-space settings, and
  optional `tls` configuration.

## Project Layout

```text
.
├── shard/                 # ark/shard storage node
│   ├── app/               # config, data, security, server, service
│   ├── migrations/        # embedded versioned SQL migrations + runner
│   ├── typespec/          # shard TypeSpec API docs
│   └── Dockerfile, docker-compose.yml
├── master/                # ark/master coordinator
│   ├── app/               # config, crypto, data, diskspace, metrics, security, shardclient, service, server
│   ├── migrations/        # embedded versioned SQL migrations + runner
│   ├── typespec/          # master TypeSpec API docs
│   ├── docker/            # compose configs and Postgres init script
│   └── Dockerfile, docker-compose.yml
├── e2e/                   # end-to-end tests: real master + real shards + PostgreSQL
└── .github/workflows/     # CI pipeline
```

## Testing

```bash
# unit tests (DB integration tests skip unless TEST_DATABASE_URL is set)
cd shard  && go test ./...
cd master && go test ./...
cd e2e    && go test ./...

# full integration + e2e against PostgreSQL
TEST_DATABASE_URL="postgres://user:pass@localhost:5432/ark_test?sslmode=disable" go test ./...

# race detector
go test -race ./...

# TypeSpec -> OpenAPI
cd master/typespec && npm install && npm run compile
cd shard/typespec  && npm install && npm run compile
```

The `e2e/` module (`ark/e2e`, with local `replace` directives for both services) covers
replication, checksum corruption failover, repair, deletion, role enforcement, encrypted
shard secrets, and shared nonce replay protection across two master instances. CI runs
formatting, vet, race tests with PostgreSQL, TypeSpec compilation, and Docker builds.

## Use Cases

- **Personal cloud** — keep files in your own storage environment across machines.
- **Application storage** — store uploads and attachments with replication and failover.
- **Backups and archives** — distribute copies across independent storage nodes.
- **Large file collections** — organize files in bounded numeric folders without huge
  directory listings.
- **Self-hosted infrastructure** — build a storage cluster from hardware you control.

## Project Status

Ark is under active development. The core distributed storage path is implemented and
covered by unit, integration, and end-to-end tests.

| Component | Status |
| :--- | :--- |
| Core storage (shard) | Implemented |
| Distributed coordination (master) | Implemented |
| Replication, failover, repair | Implemented |
| Integrity checksums and deletion | Implemented |
| Authentication roles, TLS, secret encryption | Implemented |
| Metrics, rate limiting, migrations, graceful shutdown | Implemented |
| Docker cluster and CI | Implemented |
| Small-file container optimization | Planned |
| API versioning beyond `/v1` and compatibility shims | Planned |

## Contributing

Ideas, suggestions, and bug reports are welcome. Keep code comments and documentation in
English, use `encoding/json/v2`, `sqlx` with context-aware methods, and update TypeSpec,
docs, and tests when contracts change.

## License

**[MIT License](./License.md)**

Copyright (c) 2026-present, rnmz.
