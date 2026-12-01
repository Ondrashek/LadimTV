//go:build go1.24

package main

import (
	"crypto/pbkdf2"
	"crypto/sha256"
)

// Keep the original password derivation for existing DSM installations.
func derivePasswordKey(password string, salt []byte) []byte {
	key, err := pbkdf2.Key(sha256.New, password, salt, 600000, 32)
	if err != nil {
		panic(err)
	}
	return key
}
