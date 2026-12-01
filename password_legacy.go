//go:build !go1.24

package main

import (
	"crypto/hmac"
	"crypto/sha256"
)

// Compatibility for local test builds with Go 1.23 (the official build uses
// crypto/pbkdf2 in Go 1.26). RFC 8018 PBKDF2-HMAC-SHA256, one 32-byte block,
// with exactly the original salt and iteration count, preserving auth.json.
func derivePasswordKey(password string, salt []byte) []byte {
	mac := hmac.New(sha256.New, []byte(password))
	mac.Write(salt)
	mac.Write([]byte{0, 0, 0, 1})
	var u [sha256.Size]byte
	mac.Sum(u[:0])
	out := u
	for i := 1; i < 600000; i++ {
		mac.Reset()
		mac.Write(u[:])
		mac.Sum(u[:0])
		for j := range out {
			out[j] ^= u[j]
		}
	}
	return out[:]
}
