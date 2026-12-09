package main

import (
	"crypto/rand"
	"encoding/hex"
)

func newNonce() string {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		panic("cryptographic marker nonce unavailable: " + err.Error())
	}
	return hex.EncodeToString(raw)
}
