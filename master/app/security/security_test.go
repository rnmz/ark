package security

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"
)

const testKey = "0123456789abcdef0123456789abcdef"

func TestSign(t *testing.T) {
	key := []byte(testKey)
	msg := []byte("payload")

	tests := []struct {
		name string
		key  []byte
		msg  []byte
		want []byte
	}{
		{
			name: "known vector",
			key:  key,
			msg:  msg,
			want: func() []byte {
				m := hmac.New(sha256.New, key)
				m.Write(msg)
				return m.Sum(nil)
			}(),
		},
		{
			name: "different key",
			key:  []byte("another-secret-key-0123456789abcd"),
			msg:  msg,
			want: func() []byte {
				m := hmac.New(sha256.New, []byte("another-secret-key-0123456789abcd"))
				m.Write(msg)
				return m.Sum(nil)
			}(),
		},
		{
			name: "different message",
			key:  key,
			msg:  []byte("other payload"),
			want: func() []byte {
				m := hmac.New(sha256.New, key)
				m.Write([]byte("other payload"))
				return m.Sum(nil)
			}(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Sign(tt.key, tt.msg)
			if !bytes.Equal(got, tt.want) {
				t.Fatalf("Sign() = %x, want %x", got, tt.want)
			}
		})
	}
}

func TestVerify(t *testing.T) {
	key := []byte(testKey)
	msg := []byte("payload")
	validSig := Sign(key, msg)

	tests := []struct {
		name    string
		key     []byte
		msg     []byte
		sig     []byte
		wantOK  bool
		wantErr bool
	}{
		{"success", key, msg, validSig, true, false},
		{"wrong signature", key, msg, []byte("wrong"), false, false},
		{"short key", []byte("short"), msg, validSig, false, true},
		{"nil key", nil, msg, validSig, false, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ok, err := Verify(tt.key, tt.msg, tt.sig)
			if tt.wantErr {
				if err == nil {
					t.Fatal("Verify succeeded, want error")
				}
				if _, isKeyErr := errors.AsType[*KeyError](err); !isKeyErr {
					t.Fatalf("error type = %T, want *KeyError", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Verify: %v", err)
			}
			if ok != tt.wantOK {
				t.Fatalf("Verify() = %v, want %v", ok, tt.wantOK)
			}
		})
	}
}

func sha256Hex(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func TestRequestString(t *testing.T) {
	body := []byte("payload")
	tests := []struct {
		name      string
		method    string
		target    string
		timestamp string
		nonce     string
		body      []byte
		want      string
	}{
		{
			name:      "get empty body",
			method:    "GET",
			target:    "/file/0123456789ABCDEF",
			timestamp: "1700000000",
			nonce:     "n1",
			body:      nil,
			want:      "GET\n/file/0123456789ABCDEF\n1700000000\nn1\n" + sha256Hex(nil),
		},
		{
			name:      "post with body",
			method:    "POST",
			target:    "/file",
			timestamp: "1700000001",
			nonce:     "n2",
			body:      body,
			want:      "POST\n/file\n1700000001\nn2\n" + sha256Hex(body),
		},
		{
			name:      "query included",
			method:    "GET",
			target:    "/file/0123456789ABCDEF?download=1",
			timestamp: "1700000002",
			nonce:     "n3",
			body:      body,
			want:      "GET\n/file/0123456789ABCDEF?download=1\n1700000002\nn3\n" + sha256Hex(body),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := RequestString(tt.method, tt.target, tt.timestamp, tt.nonce, tt.body)
			if got != tt.want {
				t.Fatalf("RequestString() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRequestStringHash(t *testing.T) {
	body := []byte("payload")
	got := RequestStringHash("POST", "/file", "1700000000", "n1", sha256Hex(body))
	want := RequestString("POST", "/file", "1700000000", "n1", body)
	if got != want {
		t.Fatalf("RequestStringHash() = %q, want %q", got, want)
	}
	if EmptyBodySHA256 != sha256Hex(nil) {
		t.Fatalf("EmptyBodySHA256 = %q, want %q", EmptyBodySHA256, sha256Hex(nil))
	}
}

func TestSignRequest(t *testing.T) {
	key := []byte(testKey)
	tests := []struct {
		name      string
		method    string
		target    string
		timestamp string
		nonce     string
		body      []byte
	}{
		{"get", "GET", "/file/0123456789ABCDEF", "1700000000", "n1", nil},
		{"post", "POST", "/file", "1700000001", "n2", []byte("payload")},
		{"different target", "GET", "/file/FFFFFFFFFFFFFFFF", "1700000000", "n1", nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := SignRequest(key, tt.method, tt.target, tt.timestamp, tt.nonce, tt.body)
			want := Sign(key, []byte(RequestString(tt.method, tt.target, tt.timestamp, tt.nonce, tt.body)))
			if !bytes.Equal(got, want) {
				t.Fatalf("SignRequest() = %x, want %x", got, want)
			}
		})
	}
}

func TestSignRequestHash(t *testing.T) {
	key := []byte(testKey)
	body := []byte("payload")
	got := SignRequestHash(key, "POST", "/file", "1700000001", "n2", sha256Hex(body))
	want := SignRequest(key, "POST", "/file", "1700000001", "n2", body)
	if !bytes.Equal(got, want) {
		t.Fatalf("SignRequestHash() = %x, want %x", got, want)
	}
}
