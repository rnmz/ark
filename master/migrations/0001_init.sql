CREATE TABLE IF NOT EXISTS shards (
    id         text        PRIMARY KEY CHECK (id ~ '^[0-9A-HJKMNP-TV-Z]{16}$'),
    name       text        NOT NULL UNIQUE,
    url        text        NOT NULL,
    secret_key text        NOT NULL,
    weight     integer     NOT NULL DEFAULT 1 CHECK (weight > 0),
    enabled    boolean     NOT NULL DEFAULT true,
    healthy    boolean     NOT NULL DEFAULT true,
    last_seen  timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS files (
    id           text        PRIMARY KEY CHECK (id ~ '^[0-9A-HJKMNP-TV-Z]{16}$'),
    name         text        NOT NULL,
    content_type text        NOT NULL,
    size         bigint      NOT NULL CHECK (size >= 0),
    checksum     text        NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now()
);

-- Upgrade databases created before checksum support was added.
ALTER TABLE files
    ADD COLUMN IF NOT EXISTS checksum text NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS file_replicas (
    file_id       text        NOT NULL REFERENCES files(id) ON DELETE CASCADE,
    shard_id      text        NOT NULL REFERENCES shards(id) ON DELETE CASCADE,
    shard_file_id text        NOT NULL CHECK (shard_file_id ~ '^[0-9A-HJKMNP-TV-Z]{16}$'),
    created_at    timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (file_id, shard_id)
);

CREATE INDEX IF NOT EXISTS file_replicas_shard_idx ON file_replicas (shard_id);
