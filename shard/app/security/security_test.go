package security

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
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
