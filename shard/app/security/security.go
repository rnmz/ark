package security

import (
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
)

// MinKeyLength is the minimum HMAC key length accepted by Verify.
const MinKeyLength = 32

func Verify(key, msg, sig []byte) (bool, error) {
	if len(key) < MinKeyLength {
		return false, &KeyError{Reason: fmt.Sprintf("key must be at least %d bytes", MinKeyLength)}
	}
	return hmac.Equal(Sign(key, msg), sig), nil
}

func Sign(key, msg []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write(msg)
	return m.Sum(nil)
}
