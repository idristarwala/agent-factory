// Package secrets encrypts webhook and session secrets at rest.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	MasterKeyEnv         = "AGENT_FACTORY_MASTER_KEY"
	PreviousMasterKeyEnv = "AGENT_FACTORY_MASTER_KEY_PREVIOUS"
	KMSKeyEnv            = "AGENT_FACTORY_KMS_KEY_ID"
	prefixV1             = "enc:v1:"
	prefixV2             = "enc:v2:"
)

// MasterKey returns a 32-byte key when AGENT_FACTORY_MASTER_KEY is set.
func MasterKey() []byte {
	return parseKey(os.Getenv(MasterKeyEnv))
}

func previousMasterKey() []byte {
	return parseKey(os.Getenv(PreviousMasterKeyEnv))
}

func parseKey(raw string) []byte {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if decoded, err := hex.DecodeString(raw); err == nil && len(decoded) == 32 {
		return decoded
	}
	if decoded, err := base64.StdEncoding.DecodeString(raw); err == nil && len(decoded) == 32 {
		return decoded
	}
	sum := sha256.Sum256([]byte(raw))
	return sum[:]
}

// IsSealed reports whether stored is an encrypted envelope.
func IsSealed(stored string) bool {
	return strings.HasPrefix(stored, prefixV1) || strings.HasPrefix(stored, prefixV2)
}

// Seal encrypts plaintext with AES-256-GCM envelope encryption when a master key or KMS key is configured.
func Seal(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	if IsSealed(plain) {
		return plain, nil
	}
	if !encryptionConfigured() {
		return plain, nil
	}
	dek := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, dek); err != nil {
		return "", err
	}
	payload, err := gcmSeal(dek, []byte(plain))
	if err != nil {
		return "", err
	}
	wrapped, kekID, err := wrapDEK(dek)
	if err != nil {
		return "", err
	}
	return prefixV2 + kekID + ":" + base64.StdEncoding.EncodeToString(wrapped) + ":" + base64.StdEncoding.EncodeToString(payload), nil
}

// Open decrypts enc:v2 envelopes and enc:v1 payloads, and returns legacy plaintext unchanged.
func Open(stored string) (string, error) {
	if stored == "" || !IsSealed(stored) {
		return stored, nil
	}
	if strings.HasPrefix(stored, prefixV1) {
		return openV1(stored)
	}
	return openV2(stored)
}

// Rotate re-wraps a sealed secret under the current KEK.
func Rotate(stored string) (string, error) {
	plain, err := Open(stored)
	if err != nil {
		return "", err
	}
	if plain == "" {
		return stored, nil
	}
	if IsSealed(plain) {
		return stored, nil
	}
	// Force a fresh envelope even when the previous value was already sealed.
	if IsSealed(stored) {
		dek := make([]byte, 32)
		if _, err := io.ReadFull(rand.Reader, dek); err != nil {
			return "", err
		}
		payload, err := gcmSeal(dek, []byte(plain))
		if err != nil {
			return "", err
		}
		wrapped, kekID, err := wrapDEK(dek)
		if err != nil {
			return "", err
		}
		return prefixV2 + kekID + ":" + base64.StdEncoding.EncodeToString(wrapped) + ":" + base64.StdEncoding.EncodeToString(payload), nil
	}
	return Seal(plain)
}

func encryptionConfigured() bool {
	return len(MasterKey()) > 0 || strings.TrimSpace(os.Getenv(KMSKeyEnv)) != ""
}

func openV1(stored string) (string, error) {
	key := MasterKey()
	if len(key) == 0 {
		key = previousMasterKey()
	}
	if len(key) == 0 {
		return "", fmt.Errorf("encrypted secret requires AGENT_FACTORY_MASTER_KEY")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, prefixV1))
	if err != nil {
		return "", err
	}
	plain, err := gcmOpen(key, raw)
	if err != nil {
		if prev := previousMasterKey(); len(prev) > 0 {
			plain, err = gcmOpen(prev, raw)
		}
	}
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func openV2(stored string) (string, error) {
	rest := strings.TrimPrefix(stored, prefixV2)
	kekID, rest, ok := strings.Cut(rest, ":")
	if !ok {
		return "", fmt.Errorf("encrypted secret is truncated")
	}
	wrappedB64, payloadB64, ok := strings.Cut(rest, ":")
	if !ok {
		return "", fmt.Errorf("encrypted secret is truncated")
	}
	wrapped, err := base64.StdEncoding.DecodeString(wrappedB64)
	if err != nil {
		return "", err
	}
	payload, err := base64.StdEncoding.DecodeString(payloadB64)
	if err != nil {
		return "", err
	}
	dek, err := unwrapDEK(kekID, wrapped)
	if err != nil {
		return "", err
	}
	plain, err := gcmOpen(dek, payload)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func wrapDEK(dek []byte) ([]byte, string, error) {
	if keyID := strings.TrimSpace(os.Getenv(KMSKeyEnv)); keyID != "" {
		wrapped, err := kmsWrap(keyID, dek)
		if err != nil {
			return nil, "", err
		}
		return wrapped, "kms", nil
	}
	kek := MasterKey()
	if len(kek) == 0 {
		return nil, "", fmt.Errorf("encrypted secret requires AGENT_FACTORY_MASTER_KEY")
	}
	wrapped, err := gcmSeal(kek, dek)
	if err != nil {
		return nil, "", err
	}
	return wrapped, "local", nil
}

func unwrapDEK(kekID string, wrapped []byte) ([]byte, error) {
	if kekID == "kms" || strings.TrimSpace(os.Getenv(KMSKeyEnv)) != "" && kekID != "local" {
		return kmsUnwrap(wrapped)
	}
	try := [][]byte{MasterKey(), previousMasterKey()}
	var last error
	for _, kek := range try {
		if len(kek) == 0 {
			continue
		}
		dek, err := gcmOpen(kek, wrapped)
		if err == nil {
			return dek, nil
		}
		last = err
	}
	if last == nil {
		return nil, fmt.Errorf("encrypted secret requires AGENT_FACTORY_MASTER_KEY")
	}
	return nil, last
}

func gcmSeal(key, plain []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, plain, nil), nil
}

func gcmOpen(key, raw []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(raw) < gcm.NonceSize() {
		return nil, fmt.Errorf("encrypted secret is truncated")
	}
	return gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], nil)
}
