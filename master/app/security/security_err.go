package security

import "fmt"

// KeyError reports an invalid HMAC key.
type KeyError struct {
	Reason string
}

func (e *KeyError) Error() string {
	return fmt.Sprintf("security: %s", e.Reason)
}
