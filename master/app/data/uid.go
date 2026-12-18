package data

import (
	"crypto/rand"
	"errors"
)

const (
	// uidLen gives 80 bits of entropy (32^16).
	uidLen   = 16
	alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
)

// UID is a 16-character Crockford base32 identifier used for both master file
// IDs and shard IDs.
type UID string

var validUIDChar = func() [256]bool {
	var t [256]bool
	for i := range len(alphabet) {
		t[alphabet[i]] = true
	}
	return t
}()

func NewUID() UID {
	var raw [uidLen]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic("data: crypto/rand failed: " + err.Error())
	}
	var out [uidLen]byte
	for i, b := range raw {
		out[i] = alphabet[b&31]
	}
	return UID(out[:])
}

func ParseUID(s string) (UID, error) {
	id := UID(s)
	if !id.Valid() {
		return "", ErrInvalidID
	}
	return id, nil
}

func (id UID) Valid() bool {
	if len(id) != uidLen {
		return false
	}
	for i := range uidLen {
		if !validUIDChar[id[i]] {
			return false
		}
	}
	return true
}

func (id UID) String() string { return string(id) }

// ValidExt reports whether ext is a valid shard extension: empty or a dot
// followed by 1..8 lowercase alphanumeric characters.
func ValidExt(ext string) bool {
	if ext == "" {
		return true
	}
	if len(ext) < 2 || len(ext) > 9 || ext[0] != '.' {
		return false
	}
	for i := 1; i < len(ext); i++ {
		c := ext[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

var (
	// ErrInvalidID is returned for malformed file or shard IDs.
	ErrInvalidID = errors.New("invalid id")
	// ErrBadExt is returned for an invalid file extension.
	ErrBadExt = errors.New("invalid file extension")
	// ErrNotFound is returned when a row does not exist.
	ErrNotFound = errors.New("not found")
	// ErrShardExists is returned when a shard name is already registered.
	ErrShardExists = errors.New("shard already exists")
	// ErrShardInUse is returned when deleting a shard that still has replicas.
	ErrShardInUse = errors.New("shard has replicas")
	// ErrDuplicateID is returned when a file ID collides in PostgreSQL.
	ErrDuplicateID = errors.New("duplicate id")
	// ErrCorrupt is returned when stored or streamed bytes fail a checksum check.
	ErrCorrupt = errors.New("file is corrupt")
)
