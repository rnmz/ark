CREATE TABLE IF NOT EXISTS request_nonces (
    nonce      text        PRIMARY KEY,
    expires_at timestamptz NOT NULL
);

CREATE INDEX IF NOT EXISTS request_nonces_expires_idx ON request_nonces (expires_at);
