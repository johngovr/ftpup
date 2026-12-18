package web

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
)

// NewToken returns a fresh, unpredictable API token for one agent run.
func NewToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate panel token: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}
