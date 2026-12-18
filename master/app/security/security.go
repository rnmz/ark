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

// EmptyBodySHA256 is hex(SHA256("")) used for requests without a body.
const EmptyBodySHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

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
	return RequestStringHash(method, target, timestamp, nonce, hex.EncodeToString(sum[:]))
}

// RequestStringHash builds the canonical request string from a precomputed
// lowercase hex SHA-256 digest of the request body.
func RequestStringHash(method, target, timestamp, nonce, bodySHA256 string) string {
	return strings.Join([]string{
		method,
		target,
		timestamp,
		nonce,
		bodySHA256,
	}, "\n")
}

// SignRequest returns the raw HMAC-SHA256 signature of the canonical request string.
func SignRequest(key []byte, method, target, timestamp, nonce string, body []byte) []byte {
	return Sign(key, []byte(RequestString(method, target, timestamp, nonce, body)))
}

// SignRequestHash returns the raw HMAC-SHA256 signature for a request whose body
// digest is already known as lowercase hex SHA-256.
func SignRequestHash(key []byte, method, target, timestamp, nonce, bodySHA256 string) []byte {
	return Sign(key, []byte(RequestStringHash(method, target, timestamp, nonce, bodySHA256)))
}
