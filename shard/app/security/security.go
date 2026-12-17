package security

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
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

// RequestString builds the canonical request string signed by clients:
//
//	METHOD\nREQUEST_TARGET\nTIMESTAMP\nNONCE\nhex(SHA256(body))
//
// REQUEST_TARGET is the request path plus optional query string as sent by the client.
func RequestString(method, target, timestamp, nonce string, body []byte) string {
	sum := sha256.Sum256(body)
	return strings.Join([]string{
		method,
		target,
		timestamp,
		nonce,
		hex.EncodeToString(sum[:]),
	}, "\n")
}

// SignRequest returns the raw HMAC-SHA256 signature of the canonical request string.
func SignRequest(key []byte, method, target, timestamp, nonce string, body []byte) []byte {
	return Sign(key, []byte(RequestString(method, target, timestamp, nonce, body)))
}
