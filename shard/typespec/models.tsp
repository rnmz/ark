import "@typespec/http";

using Http;

namespace ArkShard;

/**
 * A 16-character Crockford base32 file identifier (80 bits of entropy).
 * Generated with crypto/rand and used as the disk filename and database primary key.
 */
@doc("A 16-character Crockford base32 file identifier (80 bits of entropy).")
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

/** Headers required by protected /file endpoints. */
@doc("Authentication headers required by /file endpoints. X-Signature = hex(HMAC-SHA256(secret_key, canonical_request)), where canonical_request is METHOD, REQUEST_TARGET, X-Timestamp, X-Nonce, and hex(SHA256(body)) joined by newline characters.")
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
  /** Newly generated file UID. */
  @doc("Newly generated file UID.")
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

  /** Lowercase hex SHA-256 of the stored file bytes. */
  @doc("Lowercase hex SHA-256 of the stored file bytes. The shard verifies the blob against this checksum before streaming.")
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

/** 400 Bad Request. */
@error
@doc("Bad Request: malformed request, missing required field, or invalid UID, extension, or folder.")
model BadRequestResponse {
  @statusCode statusCode: 400;
  @header contentType: "text/plain";

  @doc("Plain-text error message.")
  @body
  body: string;
}

/** 401 Unauthorized. */
@error
@doc("Unauthorized: missing or invalid X-Signature header.")
model UnauthorizedResponse {
  @statusCode statusCode: 401;
  @header contentType: "text/plain";

  @doc("Plain-text error message.")
  @body
  body: string;
}

/** 404 Not Found. */
@error
@doc("Not Found: file metadata or blob is missing.")
model NotFoundResponse {
  @statusCode statusCode: 404;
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

/** 500 Internal Server Error. */
@error
@doc("Internal Server Error: unexpected database or filesystem failure.")
model InternalServerErrorResponse {
  @statusCode statusCode: 500;
  @header contentType: "text/plain";

  @doc("Plain-text error message.")
  @body
  body: string;
}

/** 507 Insufficient Storage. */
@error
@doc("Insufficient Storage: all 2^48 storage slots are full (ErrNoSpace).")
model InsufficientStorageResponse {
  @statusCode statusCode: 507;
  @header contentType: "text/plain";

  @doc("Plain-text error message.")
  @body
  body: string;
}
