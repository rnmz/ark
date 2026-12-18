package crypto

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const testKey = "0123456789abcdef0123456789abcdef"

func TestCipherRoundTrip(t *testing.T) {
	c, err := NewCipher(testKey)
	require.NoError(t, err)

	encrypted, err := c.Encrypt("shard-secret-value")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(encrypted, Prefix))
	require.NotContains(t, encrypted, "shard-secret-value")

	decrypted, err := c.Decrypt(encrypted)
	require.NoError(t, err)
	require.Equal(t, "shard-secret-value", decrypted)
}

func TestCipherRandomNonce(t *testing.T) {
	c, err := NewCipher(testKey)
	require.NoError(t, err)
	a, err := c.Encrypt("same")
	require.NoError(t, err)
	b, err := c.Encrypt("same")
	require.NoError(t, err)
	require.NotEqual(t, a, b)
}

func TestCipherLegacyPlaintext(t *testing.T) {
	c, err := NewCipher(testKey)
	require.NoError(t, err)
	got, err := c.Decrypt("plaintext-secret")
	require.NoError(t, err)
	require.Equal(t, "plaintext-secret", got)
}

func TestNewCipher_ShortKey(t *testing.T) {
	_, err := NewCipher("short")
	require.Error(t, err)
}

func TestCipher_DecryptErrors(t *testing.T) {
	c, err := NewCipher(testKey)
	require.NoError(t, err)
	_, err = c.Decrypt(Prefix + "!!!")
	require.Error(t, err)
	_, err = c.Decrypt(Prefix + "AAAA")
	require.Error(t, err)

	other, err := NewCipher("fedcba9876543210fedcba9876543210")
	require.NoError(t, err)
	enc, err := other.Encrypt("secret")
	require.NoError(t, err)
	_, err = c.Decrypt(enc)
	require.Error(t, err)
}
