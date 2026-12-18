import "@typespec/http";
import "./models.tsp";

using Http;

@service(#{ title: "ark/shard API" })
@server("http://localhost:9090", "Local ark/shard file server")
@doc("""
  ark/shard is a file shard server that accepts uploaded files, stores raw bytes on local
  disk, keeps metadata in PostgreSQL, and streams files back by UID.
  
  Files are stored under `<root>/<folder1>/<folder2>/<uid><ext>` with at most 2^16
  folders per level and at most 2^16 files per leaf folder. Files are never compressed
  or re-encoded by the server.
  """)
namespace ArkShard;

/** Health check endpoints. */
@doc("Health check endpoints.")
interface Health {
  /**
   * Public health check. No signature is required.
   * Always returns `{"status":"ok"}`.
   */
  @route("/ping")
  @get
  @summary("Health check")
  @doc("Public health check. No X-Signature header is required. Returns {\"status\":\"ok\"}.")
  ping(): PingResponse;
}

/** File upload and download endpoints. */
@doc("File upload and download endpoints. Both require X-Signature, X-Timestamp, and X-Nonce headers.")
interface Files {
  /**
   * Upload a file as multipart/form-data with the part named "file".
   * Returns the generated 16-character UID.
   */
  @route("/file")
  @post
  @summary("Upload a file")
  @doc("""
    Upload a file as multipart/form-data (part name `file`). The server stores the raw
    bytes without compression, saves metadata (folder, extension, original name, content
    type, size), and returns the generated UID. Requires signed request headers.
    """)
  upload(...SignatureHeaders, @multipartBody body: UploadRequest):
    | UploadResponse
    | BadRequestResponse
    | UnauthorizedResponse
    | PayloadTooLargeResponse
    | InsufficientStorageResponse
    | InternalServerErrorResponse;

  /**
   * Download a file by UID. Looks up metadata in PostgreSQL, resolves the blob from
   * (folder, uid, ext), and streams the raw bytes.
   */
  @route("/file/{id}")
  @get
  @summary("Download a file by UID")
  @doc("""
    Download a file by its 16-character UID. Looks up metadata in PostgreSQL, resolves
    the blob from `(folder, uid, ext)`, and streams it with the stored Content-Type and
    an attachment Content-Disposition. Requires signed request headers (the request
    body is empty, but method, target, timestamp, and nonce are signed).
    """)
  download(...SignatureHeaders, @path id: UID):
    | FileDownloadResponse
    | BadRequestResponse
    | UnauthorizedResponse
    | NotFoundResponse
    | InternalServerErrorResponse;

  /**
   * Delete a file by UID. Removes metadata and the stored blob.
   */
  @route("/file/{id}")
  @delete
  @summary("Delete a file by UID")
  @doc("""
    Delete a file by its 16-character UID. Removes the metadata row and the stored
    blob from disk. Requires signed request headers.
    """)
  remove(...SignatureHeaders, @path id: UID):
    | DeleteFileResponse
    | BadRequestResponse
    | UnauthorizedResponse
    | NotFoundResponse
    | InternalServerErrorResponse;
}
