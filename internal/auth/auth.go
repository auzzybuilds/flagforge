// Package auth implements password hashing, random tokens and secret hashing
// using only the Go standard library.
package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const (
	// Iterations is the PBKDF2 work factor for new password hashes.
	Iterations = 210_000
	// KeyLen is the derived key length in bytes.
	KeyLen = 32
	// SaltLen is the random salt length in bytes.
	SaltLen = 16
	scheme  = "pbkdf2-sha256"
)

// ErrMalformedHash is returned when a stored hash cannot be parsed.
var ErrMalformedHash = errors.New("malformed password hash")

// pbkdf2SHA256 derives a key with PBKDF2-HMAC-SHA256 (RFC 8018 section 5.2).
func pbkdf2SHA256(password, salt []byte, iter, keyLen int) []byte {
	prf := hmac.New(sha256.New, password)
	hashLen := prf.Size()
	numBlocks := (keyLen + hashLen - 1) / hashLen
	var buf [4]byte
	dk := make([]byte, 0, numBlocks*hashLen)
	u := make([]byte, hashLen)
	for block := 1; block <= numBlocks; block++ {
		prf.Reset()
		prf.Write(salt)
		binary.BigEndian.PutUint32(buf[:], uint32(block))
		prf.Write(buf[:])
		dk = prf.Sum(dk)
		t := dk[len(dk)-hashLen:]
		copy(u, t)
		for n := 2; n <= iter; n++ {
			prf.Reset()
			prf.Write(u)
			u = prf.Sum(u[:0])
			for i := range u {
				t[i] ^= u[i]
			}
		}
	}
	return dk[:keyLen]
}

// HashPassword returns an encoded hash in the form
// pbkdf2-sha256$<iterations>$<salt-b64>$<hash-b64>.
func HashPassword(password string) (string, error) {
	if len(password) < 10 {
		return "", errors.New("password must be at least 10 characters")
	}
	if len(password) > 1024 {
		return "", errors.New("password is too long")
	}
	salt := make([]byte, SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate salt: %w", err)
	}
	key := pbkdf2SHA256([]byte(password), salt, Iterations, KeyLen)
	enc := base64.RawStdEncoding
	return fmt.Sprintf("%s$%d$%s$%s", scheme, Iterations, enc.EncodeToString(salt), enc.EncodeToString(key)), nil
}

// VerifyPassword checks a password against an encoded hash in constant time.
func VerifyPassword(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != scheme {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < 1 || iter > 2_000_000 {
		return false
	}
	enc := base64.RawStdEncoding
	salt, err := enc.DecodeString(parts[2])
	if err != nil || len(salt) == 0 {
		return false
	}
	want, err := enc.DecodeString(parts[3])
	if err != nil || len(want) == 0 {
		return false
	}
	got := pbkdf2SHA256([]byte(password), salt, iter, len(want))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// RandomToken returns n random bytes encoded as unpadded base64url.
func RandomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("random token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// HashToken returns the SHA-256 hex digest of a session token or API key.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// NewAPIKey creates a new SDK key with the "ff_" prefix and returns the
// plaintext (shown once), its hash and its display prefix.
func NewAPIKey() (plaintext, hash, prefix string, err error) {
	raw, err := RandomToken(32)
	if err != nil {
		return "", "", "", err
	}
	plaintext = "ff_" + raw
	hash = HashToken(plaintext)
	prefix = plaintext[:10]
	return plaintext, hash, prefix, nil
}

// DummyVerify burns roughly the same work as VerifyPassword to reduce timing
// differences for unknown accounts. The result is always false.
func DummyVerify(password string) bool {
	salt := []byte("flagforge-dummy-salt!!")
	if len(salt) != SaltLen {
		salt = make([]byte, SaltLen)
	}
	key := pbkdf2SHA256([]byte(password), salt, Iterations, KeyLen)
	return subtle.ConstantTimeCompare(key, make([]byte, KeyLen)) == 1
}
