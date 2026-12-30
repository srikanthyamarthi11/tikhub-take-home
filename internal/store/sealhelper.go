package store

import "github.com/tikhub/marketplace/internal/domain"

// SealForSeed exposes secret sealing to commands that load demo or verification
// stock without reaching into the domain package directly.
func SealForSeed(key []byte, plaintext string) ([]byte, error) {
	return domain.SealSecret(key, plaintext)
}
