package data

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"ark/master/app/crypto"

	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
)

// Repository provides PostgreSQL access for shards, files, and replicas.
type Repository struct {
	db     *sqlx.DB
	cipher *crypto.Cipher
}

// RepositoryOption configures Repository.
type RepositoryOption func(*Repository)

// WithSecretCipher enables AES-GCM encryption of shard secret keys at rest.
func WithSecretCipher(cipher *crypto.Cipher) RepositoryOption {
	return func(r *Repository) {
		r.cipher = cipher
	}
}

func NewRepository(db *sqlx.DB, opts ...RepositoryOption) *Repository {
	r := &Repository{db: db}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

func (r *Repository) encryptSecret(secret string) (string, error) {
	if r.cipher == nil {
		return secret, nil
	}
	return r.cipher.Encrypt(secret)
}

func (r *Repository) decryptShard(shard Shard) (Shard, error) {
	if r.cipher == nil {
		return shard, nil
	}
	secret, err := r.cipher.Decrypt(shard.SecretKey)
	if err != nil {
		return Shard{}, fmt.Errorf("decrypt shard %s secret: %w", shard.ID, err)
	}
	shard.SecretKey = secret
	return shard, nil
}

const shardColumns = `s.id, s.name, s.url, s.secret_key, s.weight, s.enabled, s.healthy,
	s.last_seen, s.created_at, s.updated_at,
	(SELECT count(*) FROM file_replicas r WHERE r.shard_id = s.id) AS replica_count`

type shardRow struct {
	ID           string       `db:"id"`
	Name         string       `db:"name"`
	URL          string       `db:"url"`
	SecretKey    string       `db:"secret_key"`
	Weight       int          `db:"weight"`
	Enabled      bool         `db:"enabled"`
	Healthy      bool         `db:"healthy"`
	LastSeen     sql.NullTime `db:"last_seen"`
	CreatedAt    time.Time    `db:"created_at"`
	UpdatedAt    time.Time    `db:"updated_at"`
	ReplicaCount int64        `db:"replica_count"`
}

func (row shardRow) shard() Shard {
	var lastSeen *time.Time
	if row.LastSeen.Valid {
		t := row.LastSeen.Time
		lastSeen = &t
	}
	return Shard{
		ID:           row.ID,
		Name:         row.Name,
		URL:          row.URL,
		SecretKey:    row.SecretKey,
		Weight:       row.Weight,
		Enabled:      row.Enabled,
		Healthy:      row.Healthy,
		LastSeen:     lastSeen,
		CreatedAt:    row.CreatedAt,
		UpdatedAt:    row.UpdatedAt,
		ReplicaCount: row.ReplicaCount,
	}
}

// CreateShard inserts a new shard.
func (r *Repository) CreateShard(ctx context.Context, s Shard) (Shard, error) {
	encrypted, err := r.encryptSecret(s.SecretKey)
	if err != nil {
		return Shard{}, fmt.Errorf("encrypt shard %s secret: %w", s.ID, err)
	}
	const q = `
		INSERT INTO shards (id, name, url, secret_key, weight, enabled, healthy)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`
	if _, err := r.db.ExecContext(ctx, q,
		s.ID, s.Name, s.URL, encrypted, s.Weight, s.Enabled, s.Healthy); err != nil {
		if isUniqueViolation(err) {
			return Shard{}, fmt.Errorf("%w: %s", ErrShardExists, s.Name)
		}
		return Shard{}, fmt.Errorf("insert shard %s: %w", s.ID, err)
	}
	return r.GetShard(ctx, s.ID)
}

// UpsertShardByName updates an existing shard matched by name or inserts it.
// The shard ID and health state are preserved across updates.
func (r *Repository) UpsertShardByName(ctx context.Context, s Shard) (Shard, error) {
	encrypted, err := r.encryptSecret(s.SecretKey)
	if err != nil {
		return Shard{}, fmt.Errorf("encrypt shard %q secret: %w", s.Name, err)
	}
	const update = `
		UPDATE shards
		SET url = $2, secret_key = $3, weight = $4, enabled = $5, updated_at = now()
		WHERE name = $1
		RETURNING id`
	var id string
	err = r.db.GetContext(ctx, &id, update, s.Name, s.URL, encrypted, s.Weight, s.Enabled)
	if err == nil {
		return r.GetShard(ctx, id)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Shard{}, fmt.Errorf("update shard %q: %w", s.Name, err)
	}

	const insert = `
		INSERT INTO shards (id, name, url, secret_key, weight, enabled, healthy)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id`
	err = r.db.GetContext(ctx, &id, insert,
		s.ID, s.Name, s.URL, encrypted, s.Weight, s.Enabled, s.Healthy)
	if err != nil {
		if isUniqueViolation(err) {
			if retryErr := r.db.GetContext(ctx, &id, update,
				s.Name, s.URL, encrypted, s.Weight, s.Enabled); retryErr == nil {
				return r.GetShard(ctx, id)
			}
		}
		return Shard{}, fmt.Errorf("insert shard %q: %w", s.Name, err)
	}
	return r.GetShard(ctx, id)
}

// ListShards returns all registered shards ordered by name.
func (r *Repository) ListShards(ctx context.Context) ([]Shard, error) {
	const q = `SELECT ` + shardColumns + ` FROM shards s ORDER BY s.name`
	var rows []shardRow
	if err := r.db.SelectContext(ctx, &rows, q); err != nil {
		return nil, fmt.Errorf("list shards: %w", err)
	}
	return r.rowsToShards(rows)
}

// ListShardsPage returns a page of shards ordered by name plus the total count.
func (r *Repository) ListShardsPage(ctx context.Context, limit, offset int) ([]Shard, int64, error) {
	var total int64
	if err := r.db.GetContext(ctx, &total, `SELECT count(*) FROM shards`); err != nil {
		return nil, 0, fmt.Errorf("count shards: %w", err)
	}
	const q = `SELECT ` + shardColumns + ` FROM shards s ORDER BY s.name LIMIT $1 OFFSET $2`
	var rows []shardRow
	if err := r.db.SelectContext(ctx, &rows, q, limit, offset); err != nil {
		return nil, 0, fmt.Errorf("list shards page: %w", err)
	}
	shards, err := r.rowsToShards(rows)
	if err != nil {
		return nil, 0, err
	}
	return shards, total, nil
}

func (r *Repository) rowsToShards(rows []shardRow) ([]Shard, error) {
	shards := make([]Shard, len(rows))
	for i, row := range rows {
		shard, err := r.decryptShard(row.shard())
		if err != nil {
			return nil, err
		}
		shards[i] = shard
	}
	return shards, nil
}

// GetShard returns a shard by ID.
func (r *Repository) GetShard(ctx context.Context, id string) (Shard, error) {
	const q = `SELECT ` + shardColumns + ` FROM shards s WHERE s.id = $1`
	var row shardRow
	if err := r.db.GetContext(ctx, &row, q, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Shard{}, fmt.Errorf("%w: shard %s", ErrNotFound, id)
		}
		return Shard{}, fmt.Errorf("get shard %s: %w", id, err)
	}
	return r.decryptShard(row.shard())
}

// UpdateShard applies patch to an existing shard and returns the updated row.
func (r *Repository) UpdateShard(ctx context.Context, id string, patch ShardPatch) (Shard, error) {
	current, err := r.GetShard(ctx, id)
	if err != nil {
		return Shard{}, err
	}
	if patch.URL != nil {
		current.URL = *patch.URL
	}
	if patch.SecretKey != nil {
		current.SecretKey = *patch.SecretKey
	}
	if patch.Weight != nil {
		current.Weight = *patch.Weight
	}
	if patch.Enabled != nil {
		current.Enabled = *patch.Enabled
	}

	const q = `
		UPDATE shards
		SET url = $2, secret_key = $3, weight = $4, enabled = $5, updated_at = now()
		WHERE id = $1`
	encrypted, err := r.encryptSecret(current.SecretKey)
	if err != nil {
		return Shard{}, fmt.Errorf("encrypt shard %s secret: %w", id, err)
	}
	res, err := r.db.ExecContext(ctx, q,
		id, current.URL, encrypted, current.Weight, current.Enabled)
	if err != nil {
		return Shard{}, fmt.Errorf("update shard %s: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return Shard{}, fmt.Errorf("update shard %s: %w", id, err)
	}
	if affected == 0 {
		return Shard{}, fmt.Errorf("%w: shard %s", ErrNotFound, id)
	}
	return r.GetShard(ctx, id)
}

// DeleteShard removes a shard that has no replicas.
func (r *Repository) DeleteShard(ctx context.Context, id string) error {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin delete shard %s: %w", id, err)
	}
	defer func() { _ = tx.Rollback() }()

	var inUse bool
	if err := tx.GetContext(ctx, &inUse,
		`SELECT EXISTS(SELECT 1 FROM file_replicas WHERE shard_id = $1)`, id); err != nil {
		return fmt.Errorf("check shard %s usage: %w", id, err)
	}
	if inUse {
		return fmt.Errorf("%w: shard %s", ErrShardInUse, id)
	}

	res, err := tx.ExecContext(ctx, `DELETE FROM shards WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete shard %s: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete shard %s: %w", id, err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: shard %s", ErrNotFound, id)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit delete shard %s: %w", id, err)
	}
	return nil
}

// SetShardHealth records the result of a health check. last_seen is updated
// only for successful checks.
func (r *Repository) SetShardHealth(ctx context.Context, id string, healthy bool, seen time.Time) error {
	const q = `
		UPDATE shards
		SET healthy = $2,
		    last_seen = CASE WHEN $2 THEN $3 ELSE last_seen END,
		    updated_at = now()
		WHERE id = $1`
	res, err := r.db.ExecContext(ctx, q, id, healthy, seen)
	if err != nil {
		return fmt.Errorf("set shard %s health: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("set shard %s health: %w", id, err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: shard %s", ErrNotFound, id)
	}
	return nil
}

// CreateFile stores a file and its replicas atomically and fills CreatedAt.
func (r *Repository) CreateFile(ctx context.Context, file File, replicas []Replica) (File, error) {
	if !file.ID.Valid() {
		return File{}, ErrInvalidID
	}
	if len(replicas) == 0 {
		return File{}, errors.New("file requires at least one replica")
	}

	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return File{}, fmt.Errorf("begin create file %s: %w", file.ID, err)
	}
	defer func() { _ = tx.Rollback() }()

	const insertFile = `
		INSERT INTO files (id, name, content_type, size, checksum)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING created_at`
	if err := tx.GetContext(ctx, &file.CreatedAt, insertFile,
		file.ID.String(), file.Name, file.ContentType, file.Size, file.Checksum); err != nil {
		if isUniqueViolation(err) {
			return File{}, fmt.Errorf("%w: file %s", ErrDuplicateID, file.ID)
		}
		return File{}, fmt.Errorf("insert file %s: %w", file.ID, err)
	}

	const insertReplica = `
		INSERT INTO file_replicas (file_id, shard_id, shard_file_id)
		VALUES ($1, $2, $3)`
	for _, rep := range replicas {
		if !rep.ShardFileID.Valid() {
			return File{}, fmt.Errorf("%w: replica shard file id %q", ErrInvalidID, rep.ShardFileID)
		}
		if _, err := tx.ExecContext(ctx, insertReplica,
			file.ID.String(), rep.ShardID, rep.ShardFileID.String()); err != nil {
			return File{}, fmt.Errorf("insert replica %s on shard %s: %w", file.ID, rep.ShardID, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return File{}, fmt.Errorf("commit create file %s: %w", file.ID, err)
	}
	return file, nil
}

type fileRow struct {
	ID          string    `db:"id"`
	Name        string    `db:"name"`
	ContentType string    `db:"content_type"`
	Size        int64     `db:"size"`
	Checksum    string    `db:"checksum"`
	CreatedAt   time.Time `db:"created_at"`
}

func (row fileRow) file() (File, error) {
	id, err := ParseUID(row.ID)
	if err != nil {
		return File{}, fmt.Errorf("parse file row id %q: %w", row.ID, err)
	}
	return File{
		ID:          id,
		Name:        row.Name,
		ContentType: row.ContentType,
		Size:        row.Size,
		Checksum:    row.Checksum,
		CreatedAt:   row.CreatedAt,
	}, nil
}

// GetFile returns file metadata by master ID.
func (r *Repository) GetFile(ctx context.Context, id UID) (File, error) {
	if !id.Valid() {
		return File{}, ErrInvalidID
	}
	const q = `SELECT id, name, content_type, size, checksum, created_at FROM files WHERE id = $1`
	var row fileRow
	if err := r.db.GetContext(ctx, &row, q, id.String()); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return File{}, fmt.Errorf("%w: file %s", ErrNotFound, id)
		}
		return File{}, fmt.Errorf("get file %s: %w", id, err)
	}
	return row.file()
}

// DeleteFile removes file metadata; replica rows cascade.
func (r *Repository) DeleteFile(ctx context.Context, id UID) error {
	if !id.Valid() {
		return ErrInvalidID
	}
	res, err := r.db.ExecContext(ctx, `DELETE FROM files WHERE id = $1`, id.String())
	if err != nil {
		return fmt.Errorf("delete file %s: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete file %s: %w", id, err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: file %s", ErrNotFound, id)
	}
	return nil
}

// ListFilesForRepair returns files whose healthy enabled replica count is
// below minHealthy, oldest first.
func (r *Repository) ListFilesForRepair(ctx context.Context, minHealthy, limit int) ([]File, error) {
	const q = `
		SELECT f.id, f.name, f.content_type, f.size, f.checksum, f.created_at
		FROM files f
		LEFT JOIN file_replicas r ON r.file_id = f.id
		LEFT JOIN shards s ON s.id = r.shard_id
		GROUP BY f.id
		HAVING count(*) FILTER (WHERE s.enabled AND s.healthy) < $1
		ORDER BY f.created_at
		LIMIT $2`
	var rows []fileRow
	if err := r.db.SelectContext(ctx, &rows, q, minHealthy, limit); err != nil {
		return nil, fmt.Errorf("list files for repair: %w", err)
	}
	files := make([]File, len(rows))
	for i, row := range rows {
		file, err := row.file()
		if err != nil {
			return nil, err
		}
		files[i] = file
	}
	return files, nil
}

// AddReplica inserts a replica mapping, reporting false when it already exists.
func (r *Repository) AddReplica(ctx context.Context, rep Replica) (bool, error) {
	if !rep.FileID.Valid() || !rep.ShardFileID.Valid() {
		return false, ErrInvalidID
	}
	const q = `
		INSERT INTO file_replicas (file_id, shard_id, shard_file_id)
		VALUES ($1, $2, $3)
		ON CONFLICT (file_id, shard_id) DO NOTHING`
	res, err := r.db.ExecContext(ctx, q, rep.FileID.String(), rep.ShardID, rep.ShardFileID.String())
	if err != nil {
		return false, fmt.Errorf("add replica %s on shard %s: %w", rep.FileID, rep.ShardID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("add replica %s on shard %s: %w", rep.FileID, rep.ShardID, err)
	}
	return affected > 0, nil
}

type replicaRow struct {
	FileID         string `db:"file_id"`
	ShardID        string `db:"shard_id"`
	ShardFileID    string `db:"shard_file_id"`
	ShardName      string `db:"shard_name"`
	ShardURL       string `db:"shard_url"`
	ShardSecretKey string `db:"shard_secret_key"`
	ShardWeight    int    `db:"shard_weight"`
	ShardEnabled   bool   `db:"shard_enabled"`
	ShardHealthy   bool   `db:"shard_healthy"`
}

func (row replicaRow) replica() (ReplicaWithShard, error) {
	fileID, err := ParseUID(row.FileID)
	if err != nil {
		return ReplicaWithShard{}, fmt.Errorf("parse replica file id %q: %w", row.FileID, err)
	}
	shardFileID, err := ParseUID(row.ShardFileID)
	if err != nil {
		return ReplicaWithShard{}, fmt.Errorf("parse replica shard file id %q: %w", row.ShardFileID, err)
	}
	return ReplicaWithShard{
		FileID:         fileID,
		ShardID:        row.ShardID,
		ShardFileID:    shardFileID,
		ShardName:      row.ShardName,
		ShardURL:       row.ShardURL,
		ShardSecretKey: row.ShardSecretKey,
		ShardWeight:    row.ShardWeight,
		ShardEnabled:   row.ShardEnabled,
		ShardHealthy:   row.ShardHealthy,
	}, nil
}

// GetFileReplicas returns all replicas of a file joined with shard details.
func (r *Repository) GetFileReplicas(ctx context.Context, id UID) ([]ReplicaWithShard, error) {
	if !id.Valid() {
		return nil, ErrInvalidID
	}
	const q = `
		SELECT r.file_id, r.shard_id, r.shard_file_id,
		       s.name AS shard_name, s.url AS shard_url, s.secret_key AS shard_secret_key,
		       s.weight AS shard_weight, s.enabled AS shard_enabled, s.healthy AS shard_healthy
		FROM file_replicas r
		JOIN shards s ON s.id = r.shard_id
		WHERE r.file_id = $1
		ORDER BY s.name`
	var rows []replicaRow
	if err := r.db.SelectContext(ctx, &rows, q, id.String()); err != nil {
		return nil, fmt.Errorf("list replicas for %s: %w", id, err)
	}
	replicas := make([]ReplicaWithShard, len(rows))
	for i, row := range rows {
		rep, err := row.replica()
		if err != nil {
			return nil, err
		}
		if r.cipher != nil {
			secret, err := r.cipher.Decrypt(rep.ShardSecretKey)
			if err != nil {
				return nil, fmt.Errorf("decrypt replica shard %s secret: %w", rep.ShardID, err)
			}
			rep.ShardSecretKey = secret
		}
		replicas[i] = rep
	}
	return replicas, nil
}

// UseNonce atomically records a request nonce. It reports false when the
// nonce is already present and unexpired, rejecting replays across instances.
func (r *Repository) UseNonce(ctx context.Context, nonce string, now time.Time, ttl time.Duration) (bool, error) {
	const q = `
		INSERT INTO request_nonces (nonce, expires_at)
		VALUES ($1, $2)
		ON CONFLICT (nonce) DO UPDATE SET expires_at = EXCLUDED.expires_at
		WHERE request_nonces.expires_at <= $3
		RETURNING nonce`
	var stored string
	if err := r.db.GetContext(ctx, &stored, q, nonce, now.Add(ttl), now); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("use nonce: %w", err)
	}
	return true, nil
}

// DeleteExpiredNonces removes expired replay-protection entries.
func (r *Repository) DeleteExpiredNonces(ctx context.Context, now time.Time) error {
	if _, err := r.db.ExecContext(ctx, `DELETE FROM request_nonces WHERE expires_at <= $1`, now); err != nil {
		return fmt.Errorf("delete expired nonces: %w", err)
	}
	return nil
}

// LeaderLock is a held PostgreSQL advisory lock used for leader election.
type LeaderLock interface {
	Release(ctx context.Context) error
}

type advisoryLock struct {
	conn *sqlx.Conn
	key  int64
}

func (l *advisoryLock) Release(ctx context.Context) error {
	var unlocked bool
	err := l.conn.GetContext(ctx, &unlocked, `SELECT pg_advisory_unlock($1)`, l.key)
	closeErr := l.conn.Close()
	if err != nil {
		return fmt.Errorf("release leader lock: %w", err)
	}
	if closeErr != nil {
		return fmt.Errorf("close leader lock connection: %w", closeErr)
	}
	return nil
}

// TryAcquireLeader tries to acquire a session-level PostgreSQL advisory lock.
// The lock is held until Release is called or the connection closes.
func (r *Repository) TryAcquireLeader(ctx context.Context, key int64) (LeaderLock, bool, error) {
	conn, err := r.db.Connx(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("open leader connection: %w", err)
	}
	var acquired bool
	if err := conn.GetContext(ctx, &acquired, `SELECT pg_try_advisory_lock($1)`, key); err != nil {
		_ = conn.Close()
		return nil, false, fmt.Errorf("try leader lock: %w", err)
	}
	if !acquired {
		_ = conn.Close()
		return nil, false, nil
	}
	return &advisoryLock{conn: conn, key: key}, true, nil
}

// isUniqueViolation reports whether err is a PostgreSQL unique_violation (23505).
func isUniqueViolation(err error) bool {
	var pqErr *pq.Error
	return errors.As(err, &pqErr) && pqErr.Code == "23505"
}
