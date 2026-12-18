package auth

import (
	"encoding/hex"
	"strings"
	"testing"
)

func TestPBKDF2KnownVectors(t *testing.T) {
	// Test vectors for PBKDF2-HMAC-SHA256 (password "password", salt "salt", 32 bytes).
	cases := []struct {
		iter int
		want string
	}{
		{1, "120fb6cffcf8b32c43e7225256c4f837a86548c92ccc35480805987cb70be17b"},
		{2, "ae4d0c95af6b46d32d0adff928f06dd02a303f8ef3c251dfd6e2d85a95474c43"},
		{4096, "c5e478d59288c841aa530db6845c4c8d962893a001ce4e11a4963873aa98134a"},
	}
	for _, tc := range cases {
		got := hex.EncodeToString(pbkdf2SHA256([]byte("password"), []byte("salt"), tc.iter, 32))
		if got != tc.want {
			t.Errorf("iter=%d: got %s, want %s", tc.iter, got, tc.want)
		}
	}
}

func TestHashAndVerifyPassword(t *testing.T) {
	hash, err := HashPassword("correct-horse-battery")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !strings.HasPrefix(hash, "pbkdf2-sha256$210000$") {
		t.Fatalf("unexpected hash format: %q", hash)
	}
	if len(strings.Split(hash, "$")) != 4 {
		t.Fatalf("hash should have 4 parts: %q", hash)
	}
	if !VerifyPassword("correct-horse-battery", hash) {
		t.Fatal("correct password did not verify")
	}
	if VerifyPassword("wrong-password-123", hash) {
		t.Fatal("wrong password verified")
	}
	other, err := HashPassword("correct-horse-battery")
	if err != nil {
		t.Fatal(err)
	}
	if other == hash {
		t.Fatal("two hashes of the same password should use different salts")
	}
	if !VerifyPassword("correct-horse-battery", other) {
		t.Fatal("second hash did not verify")
	}
}

func TestHashPasswordValidation(t *testing.T) {
	if _, err := HashPassword("short"); err == nil {
		t.Fatal("short password accepted")
	}
	if _, err := HashPassword(strings.Repeat("x", 1025)); err == nil {
		t.Fatal("oversized password accepted")
	}
	if _, err := HashPassword(strings.Repeat("x", 10)); err != nil {
		t.Fatalf("10-char password rejected: %v", err)
	}
}

func TestVerifyMalformedHashes(t *testing.T) {
	cases := []string{
		"",
		"plain",
		"pbkdf2-sha256$1$salt$hash$extra",
		"bcrypt$10$abc$def",
		"pbkdf2-sha256$notanint$c2FsdA$aGFzaA",
		"pbkdf2-sha256$0$c2FsdA$aGFzaA",
		"pbkdf2-sha256$99999999$c2FsdA$aGFzaA",
		"pbkdf2-sha256$1000$!!!$aGFzaA",
		"pbkdf2-sha256$1000$c2FsdA$!!!",
		"pbkdf2-sha256$1000$$aGFzaA",
	}
	for _, h := range cases {
		if VerifyPassword("password-12345", h) {
			t.Errorf("VerifyPassword accepted malformed hash %q", h)
		}
	}
}

func TestHashToken(t *testing.T) {
	got := HashToken("abc")
	want := "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	if got != want {
		t.Fatalf("HashToken(abc) = %s, want %s", got, want)
	}
	if got == HashToken("abd") {
		t.Fatal("hash collision for different inputs")
	}
}

func TestRandomToken(t *testing.T) {
	a, err := RandomToken(32)
	if err != nil {
		t.Fatal(err)
	}
	b, err := RandomToken(32)
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatal("RandomToken returned duplicate values")
	}
	if len(a) != 43 {
		t.Fatalf("len = %d, want 43 (unpadded base64url of 32 bytes)", len(a))
	}
	if strings.ContainsAny(a, "+/=") {
		t.Fatalf("token is not base64url: %q", a)
	}
}

func TestNewAPIKey(t *testing.T) {
	plain, hash, prefix, err := NewAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(plain, "ff_") {
		t.Fatalf("key %q does not start with ff_", plain)
	}
	if hash != HashToken(plain) {
		t.Fatal("hash does not match HashToken(plaintext)")
	}
	if prefix != plain[:10] {
		t.Fatalf("prefix = %q, want %q", prefix, plain[:10])
	}
	plain2, hash2, _, _ := NewAPIKey()
	if plain2 == plain || hash2 == hash {
		t.Fatal("NewAPIKey returned duplicate key")
	}
}

func TestDummyVerify(t *testing.T) {
	if DummyVerify("anything-123") {
		t.Fatal("DummyVerify returned true")
	}
}
