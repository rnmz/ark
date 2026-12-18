package data

import "time"

// Shard is a registered storage node. SecretKey is used to sign requests sent
// to the shard and is never serialized in API responses.
type Shard struct {
	ID           string     `db:"id" json:"id"`
	Name         string     `db:"name" json:"name"`
	URL          string     `db:"url" json:"url"`
	SecretKey    string     `db:"secret_key" json:"-"`
	Weight       int        `db:"weight" json:"weight"`
	Enabled      bool       `db:"enabled" json:"enabled"`
	Healthy      bool       `db:"healthy" json:"healthy"`
	LastSeen     *time.Time `db:"last_seen" json:"last_seen,omitempty"`
	CreatedAt    time.Time  `db:"created_at" json:"created_at"`
	UpdatedAt    time.Time  `db:"updated_at" json:"updated_at"`
	ReplicaCount int64      `db:"replica_count" json:"replica_count"`
}

// ShardPatch holds optional shard fields to update.
type ShardPatch struct {
	URL       *string
	SecretKey *string
	Weight    *int
	Enabled   *bool
}

// File is a logical file stored on the master. Its bytes live on one or more
// shards as recorded by Replica rows.
type File struct {
	ID          UID       `db:"id" json:"id"`
	Name        string    `db:"name" json:"name"`
	ContentType string    `db:"content_type" json:"content_type"`
	Size        int64     `db:"size" json:"size"`
	Checksum    string    `db:"checksum" json:"checksum"`
	CreatedAt   time.Time `db:"created_at" json:"created_at"`
}

// Replica maps a master file to the ID assigned by a particular shard.
type Replica struct {
	FileID      UID       `db:"file_id" json:"file_id"`
	ShardID     string    `db:"shard_id" json:"shard_id"`
	ShardFileID UID       `db:"shard_file_id" json:"shard_file_id"`
	CreatedAt   time.Time `db:"created_at" json:"created_at"`
}

// ReplicaWithShard joins a replica with the shard that holds it.
type ReplicaWithShard struct {
	FileID         UID
	ShardID        string
	ShardFileID    UID
	ShardName      string
	ShardURL       string
	ShardSecretKey string
	ShardWeight    int
	ShardEnabled   bool
	ShardHealthy   bool
}
