-- Initial schema for ark/shard file metadata.
CREATE TABLE IF NOT EXISTS files (
    id           text        PRIMARY KEY CHECK (id ~ '^[0-9A-HJKMNP-TV-Z]{16}$'),
    folder       text        NOT NULL CHECK (folder ~ '^[0-9]{1,5}/[0-9]{1,5}$'),
    ext          text        NOT NULL CHECK (ext ~ '^(\.[a-z0-9]{1,8})?$'),
    name         text        NOT NULL,
    content_type text        NOT NULL,
    size         bigint      NOT NULL CHECK (size >= 0),
    created_at   timestamptz NOT NULL DEFAULT now()
);
