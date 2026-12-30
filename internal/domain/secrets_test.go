package domain

import (
	"bytes"
	"testing"
)

var testKey = []byte("demo-only-32-byte-key-change-me!")

func TestSealOpenRoundTrip(t *testing.T) {
	const want = "LIC-ABCD-1234-EFGH"
	sealed, err := SealSecret(testKey, want)
	if err != nil {
		t.Fatalf("SealSecret: %v", err)
	}
	if bytes.Contains(sealed, []byte(want)) {
		t.Fatal("ciphertext still contains the plaintext secret")
	}
	got, err := OpenSecret(testKey, sealed)
	if err != nil {
		t.Fatalf("OpenSecret: %v", err)
	}
	if got != want {
		t.Errorf("round trip = %q, want %q", got, want)
	}
}

func TestSealProducesDistinctCiphertexts(t *testing.T) {
	// Same plaintext twice must not produce identical bytes, or an observer
	// could tell that two rows hold the same licence key.
	a, err := SealSecret(testKey, "same-secret")
	if err != nil {
		t.Fatalf("SealSecret: %v", err)
	}
	b, err := SealSecret(testKey, "same-secret")
	if err != nil {
		t.Fatalf("SealSecret: %v", err)
	}
	if bytes.Equal(a, b) {
		t.Error("two seals of the same plaintext are byte-identical; nonce is not random")
	}
}

func TestOpenRejectsTamperedCiphertext(t *testing.T) {
	sealed, err := SealSecret(testKey, "LIC-TAMPER-TEST")
	if err != nil {
		t.Fatalf("SealSecret: %v", err)
	}
	sealed[len(sealed)-1] ^= 0xFF
	if _, err := OpenSecret(testKey, sealed); err == nil {
		t.Error("OpenSecret accepted a tampered ciphertext, want an error")
	}
}

func TestOpenRejectsWrongKey(t *testing.T) {
	sealed, err := SealSecret(testKey, "LIC-WRONG-KEY")
	if err != nil {
		t.Fatalf("SealSecret: %v", err)
	}
	other := []byte("another-32-byte-key-for-testing!")
	if _, err := OpenSecret(other, sealed); err == nil {
		t.Error("OpenSecret accepted the wrong key, want an error")
	}
}
