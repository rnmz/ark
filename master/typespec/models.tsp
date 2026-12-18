import "@typespec/http";

using Http;

namespace ArkMaster;

/**
 * A 16-character Crockford base32 identifier (80 bits of entropy). Used for master
 * file IDs and master shard IDs; shard-assigned file IDs use the same format.
 */
@doc("A 16-character Crockford base32 identifier (80 bits of entropy).")
@minLength(16)
@maxLength(16)
@pattern("^[0-9A-HJKMNP-TV-Z]{16}$")
scalar UID extends string;

/** Response body of the public health check. */
@doc("Response body of the public health check.")
model PingResponse {
  /** Always "ok". */
  @doc("Always \"ok\".")
  status: "ok";
}

/** Prometheus metrics response. */
@doc("Prometheus text exposition metrics.")
model MetricsResponse {
  @statusCode statusCode: 200;
  @header contentType: "text/plain; version=0.0.4; charset=utf-8";
  @body body: string;
}

/** Headers required by protected endpoints. */
@doc("Authentication headers required by all endpoints except GET /ping. X-Signature = hex(HMAC-SHA256(secret_key, canonical_request)), where canonical_request is METHOD, REQUEST_TARGET, X-Timestamp, X-Nonce, and hex(SHA256(body)) joined by newline characters.")
model SignatureHeaders {
  /**
   * Hex-encoded HMAC-SHA256 of the canonical request string:
   * METHOD, REQUEST_TARGET (path and optional query), X-Timestamp, X-Nonce,
   * and hex(SHA256(body)) joined by newline characters.
   */
  @doc("Hex-encoded HMAC-SHA256 of the canonical request string: METHOD, REQUEST_TARGET (path and optional query), X-Timestamp, X-Nonce, and hex(SHA256(body)) joined by newline characters.")
  @header("X-Signature")
  signature: string;

  /** Unix timestamp in seconds; must be within 5 minutes of server time. */
  @doc("Unix timestamp in seconds. Must be within 5 minutes of server time.")
  @header("X-Timestamp")
  timestamp: int64;

  /** Client-generated unique nonce (1-128 printable ASCII characters). */
  @doc("Client-generated unique nonce (1-128 printable ASCII characters). Replayed nonces are rejected within the validity window.")
  @header("X-Nonce")
  nonce: string;
}

/** Multipart form payload for POST /file. */
@doc("Multipart form payload for POST /file.")
model UploadRequest {
  /**
   * The file to store. The part must be named "file".
   * Bytes are stored as-is; files are already compressed and are never re-encoded.
   */
  @doc("The file to store. The multipart part must be named \"file\". Bytes are stored as-is and never compressed or re-encoded.")
  file: HttpPart<File>;
}

/** Successful response body of POST /file. */
@doc("Successful response body of POST /file.")
model UploadResult {
  /** Master-generated file UID. */
  @doc("Master-generated file UID.")
  id: UID;
}

/** Successful upload response. */
@doc("Successful upload response.")
model UploadResponse {
  @statusCode statusCode: 201;
  @header contentType: "application/json";
  @body body: UploadResult;
}

/** Successful download response. */
@doc("Successful download response. The file is streamed as-is without compression.")
model FileDownloadResponse {
  @statusCode statusCode: 200;

  /** MIME type from metadata, falling back to application/octet-stream. */
  @doc("MIME type from metadata, falling back to application/octet-stream.")
  @header
  contentType: string;

  /** Attachment disposition with the original client filename. */
  @doc("Attachment disposition with the original client filename.")
  @header("Content-Disposition")
  contentDisposition: string;

  /** Lowercase hex SHA-256 of the file bytes. */
  @doc("Lowercase hex SHA-256 of the file bytes. The master verifies this checksum before and while streaming from a replica.")
  @header("X-Checksum-SHA256")
  checksum?: string;

  /** Raw file bytes. */
  @doc("Raw file bytes.")
  @body
  body: bytes;
}

/** Successful file deletion response. */
@doc("Successful file deletion response.")
model DeleteFileResponse {
  @statusCode statusCode: 204;
}

/** Registered storage shard. The shard secret key is never returned. */
@doc("Registered storage shard. The shard secret key is never returned in API responses.")
model Shard {
  /** Master-generated shard ID. */
  @doc("Master-generated shard ID.")
  id: UID;

  /** Unique shard name. */
  @doc("Unique shard name.")
  name: string;

  /** Base URL of the shard HTTP API. */
  @doc("Base URL of the shard HTTP API.")
  url: string;

  /** Relative storage weight used when selecting shards. */
  @doc("Relative storage weight used when selecting shards. Higher values receive proportionally more uploads.")
  weight: int32;

  /** Whether the shard may receive uploads and serve downloads. */
  @doc("Whether the shard may receive uploads and serve downloads.")
  enabled: boolean;

  /** Last known health state from the background ping loop. */
  @doc("Last known health state from the background ping loop.")
  healthy: boolean;

  /** Last successful health check time, if the shard has been checked. */
  @doc("Last successful health check time, if the shard has been checked.")
  last_seen?: utcDateTime;

  /** Registration time. */
  @doc("Registration time.")
  created_at: utcDateTime;

  /** Last update time. */
  @doc("Last update time.")
  updated_at: utcDateTime;

  /** Number of file replicas stored on this shard. */
  @doc("Number of file replicas stored on this shard.")
  replica_count: int64;
}

/** Request body for POST /shards. */
@doc("Request body for POST /shards.")
model CreateShardRequest {
  /** Unique shard name. */
  @doc("Unique shard name.")
  name: string;

  /** Base URL of the shard HTTP API (http or https, no query or fragment). */
  @doc("Base URL of the shard HTTP API (http or https, no query or fragment).")
  url: string;

  /** Shared secret used to sign requests to the shard (at least 32 bytes). */
  @doc("Shared secret used to sign requests to the shard (at least 32 bytes).")
  secret_key: string;

  /** Relative storage weight; defaults to 1 when omitted or 0. */
  @doc("Relative storage weight. Defaults to 1 when omitted or 0.")
  weight?: int32;

  /** Whether the shard is enabled; defaults to true when omitted. */
  @doc("Whether the shard is enabled. Defaults to true when omitted.")
  enabled?: boolean;
}

/** Request body for PATCH /shards/{id}. Omitted fields are unchanged. */
@doc("Request body for PATCH /shards/{id}. Omitted fields are unchanged.")
model UpdateShardRequest {
  /** Base URL of the shard HTTP API. */
  @doc("Base URL of the shard HTTP API.")
  url?: string;

  /** Shared secret used to sign requests to the shard (at least 32 bytes). */
  @doc("Shared secret used to sign requests to the shard (at least 32 bytes).")
  secret_key?: string;

  /** Relative storage weight (greater than 0). */
  @doc("Relative storage weight (greater than 0).")
  weight?: int32;

  /** Whether the shard is enabled. */
  @doc("Whether the shard is enabled.")
  enabled?: boolean;
}

/** Pagination query parameters for GET /shards. */
@doc("Pagination query parameters for GET /shards.")
model ShardListQuery {
  /** Page size, 1-200. Defaults to 50. */
  @doc("Page size, 1-200. Defaults to 50.")
  @query
  limit?: int32;

  /** Number of shards to skip. Defaults to 0. */
  @doc("Number of shards to skip. Defaults to 0.")
  @query
  offset?: int32;
}

/** List of registered shards with pagination metadata. */
@doc("List of registered shards with pagination metadata.")
model ShardList {
  shards: Shard[];

  /** Total number of registered shards. */
  @doc("Total number of registered shards.")
  total: int64;

  /** Applied page size. */
  @doc("Applied page size.")
  limit: int32;

  /** Applied offset. */
  @doc("Applied offset.")
  offset: int32;
}

/** Successful shard response. */
@doc("Successful shard response.")
model ShardResponse {
  @statusCode statusCode: 200;
  @header contentType: "application/json";
  @body shard: Shard;
}

/** Successful shard creation response. */
@doc("Successful shard creation response.")
model ShardCreatedResponse {
  @statusCode statusCode: 201;
  @header contentType: "application/json";
  @body shard: Shard;
}

/** Successful shard list response. */
@doc("Successful shard list response.")
model ShardListResponse {
  @statusCode statusCode: 200;
  @header contentType: "application/json";
  @body body: ShardList;
}

/** Successful shard deletion response. */
@doc("Successful shard deletion response.")
model DeleteShardResponse {
  @statusCode statusCode: 204;
}

/** 400 Bad Request. */
@error
@doc("Bad Request: malformed request, missing required field, or invalid UID, extension, or shard parameters.")
model BadRequestResponse {
  @statusCode statusCode: 400;
  @header contentType: "text/plain";

  @doc("Plain-text error message.")
  @body
  body: string;
}

/** 401 Unauthorized. */
@error
@doc("Unauthorized: missing or invalid signature headers, expired timestamp, or replayed nonce.")
model UnauthorizedResponse {
  @statusCode statusCode: 401;
  @header contentType: "text/plain";

  @doc("Plain-text error message.")
  @body
  body: string;
}

/** 404 Not Found. */
@error
@doc("Not Found: file metadata, replica, or shard is missing.")
model NotFoundResponse {
  @statusCode statusCode: 404;
  @header contentType: "text/plain";

  @doc("Plain-text error message.")
  @body
  body: string;
}

/** 403 Forbidden. */
@error
@doc("Forbidden: the signing key is valid but its role does not allow this operation (shard management requires an admin key).")
model ForbiddenResponse {
  @statusCode statusCode: 403;
  @header contentType: "text/plain";

  @doc("Plain-text error message.")
  @body
  body: string;
}

/** 409 Conflict. */
@error
@doc("Conflict: a shard with this name already exists, or the shard still has replicas.")
model ConflictResponse {
  @statusCode statusCode: 409;
  @header contentType: "text/plain";

  @doc("Plain-text error message.")
  @body
  body: string;
}

/** 413 Payload Too Large. */
@error
@doc("Payload Too Large: request body exceeds max_file_size (Fiber BodyLimit).")
model PayloadTooLargeResponse {
  @statusCode statusCode: 413;
  @header contentType: "text/plain";

  @doc("Plain-text error message.")
  @body
  body: string;
}

/** 429 Too Many Requests. */
@error
@doc("Too Many Requests: per-IP rate limit exceeded.")
model TooManyRequestsResponse {
  @statusCode statusCode: 429;
  @header contentType: "text/plain";

  @doc("Plain-text error message.")
  @body
  body: string;
}

/** 500 Internal Server Error. */
@error
@doc("Internal Server Error: unexpected database, filesystem, or coordination failure.")
model InternalServerErrorResponse {
  @statusCode statusCode: 500;
  @header contentType: "text/plain";

  @doc("Plain-text error message.")
  @body
  body: string;
}

/** 502 Bad Gateway. */
@error
@doc("Bad Gateway: every selected shard failed the upload, or no enabled replica could serve the download.")
model BadGatewayResponse {
  @statusCode statusCode: 502;
  @header contentType: "text/plain";

  @doc("Plain-text error message.")
  @body
  body: string;
}

/** 503 Service Unavailable. */
@error
@doc("Service Unavailable: no enabled healthy shards are available for an upload.")
model ServiceUnavailableResponse {
  @statusCode statusCode: 503;
  @header contentType: "text/plain";

  @doc("Plain-text error message.")
  @body
  body: string;
}

/** 507 Insufficient Storage. */
@error
@doc("Insufficient Storage: the master temp filesystem is below the configured min_free_space_mb reserve.")
model InsufficientStorageResponse {
  @statusCode statusCode: 507;
  @header contentType: "text/plain";

  @doc("Plain-text error message.")
  @body
  body: string;
}
