package storage

import (
	"crypto/rand"
	"errors"
)

const (
	uidLen   = 12
	alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
)

var (
	ErrInvalidID = errors.New("invalid id")
	ErrBadExt    = errors.New("invalid file extension")
	ErrBadFolder = errors.New("invalid storage folder")
	ErrCollision = errors.New("too many uid collisions")
)

var validUIDChar = func() [256]bool {
	var t [256]bool
	for i := range len(alphabet) {
		t[alphabet[i]] = true
	}
	return t
}()

// UID is a short file identifier (12 Crockford base32 characters).
// It is also used as the file name on disk.
type UID string

func NewUID() UID {
	var raw [uidLen]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic("storage: crypto/rand failed: " + err.Error())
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
