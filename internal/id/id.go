// Package id makes the random identifiers and secrets used across Outcast.
package id

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"strings"
)

var enc = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// New returns a 128-bit random identifier, 26 lowercase characters long.
func New() string { return random(16) }

// Secret returns a 256-bit random secret. Store only its Hash.
func Secret() string { return random(32) }

func random(n int) string {
	b := make([]byte, n)
	rand.Read(b) // never fails: crypto/rand aborts the program instead
	return enc.EncodeToString(b)
}

// Hash returns the form of a secret that is safe to store. Secrets carry at
// least 80 bits of entropy, so a plain fast hash is enough.
func Hash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// Valid reports whether s has the shape New produces.
func Valid(s string) bool {
	return len(s) == 26 && strings.Trim(s, "abcdefghijklmnopqrstuvwxyz234567") == ""
}
