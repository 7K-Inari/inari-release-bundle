package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
)

func newNonce() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("cryptographic marker nonce unavailable: %w", err)
	}
	return hex.EncodeToString(raw), nil
}
