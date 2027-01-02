// Package secrets encrypts webhook and session secrets at rest.
package secrets

import (
	"container/list"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	MasterKeyEnv         = "AGENT_FACTORY_MASTER_KEY"
	PreviousMasterKeyEnv = "AGENT_FACTORY_MASTER_KEY_PREVIOUS"
	KMSKeyEnv            = "AGENT_FACTORY_KMS_KEY_ID"
	prefixV1             = "enc:v1:"
	prefixV2             = "enc:v2:"
	hkdfSalt             = "agent-factory-master-key-v1"
	hkdfInfo             = "aes-256-gcm-kek"
	defaultAAD           = "secrets::payload"
	dekWrapAAD           = "encryption_keys:active:wrapped_dek"
	// maxCachedDEKs bounds the unwrapped keys kept in memory. Old envelopes can
	// each carry their own wrapped key, and a KMS unwrap is a network call.
	maxCachedDEKs = 1024
)

// KeyPersister stores the process KMS/local wrapped DEK.
type KeyPersister interface {
	SaveEncryptionKey(id, wrappedDEK, kekID, createdAt string) error
	ActiveEncryptionKey() (id, wrappedDEK, kekID string, err error)
}

var (
	dekMu      sync.Mutex
	dekCache   = newKeyCache(maxCachedDEKs)
	processDEK []byte
	// processWrapped is processDEK wrapped by a master or KMS key.
	// Sealing reuses it, so it does not wrap again or call KMS.
	processWrapped wrappedKey
	persister      KeyPersister
	kmsCalls       int
)

// wrappedKey is a data key sealed by a key-encryption key.
type wrappedKey struct {
	bytes []byte
	kekID string
	// by names the exact key that did the wrapping, so a changed key is noticed.
	by string
}

// keyCache keeps the most recently used unwrapped keys.
type keyCache struct {
	max   int
	order *list.List
	items map[string]*list.Element
}

type cachedKey struct {
	wrapped string
	dek     []byte
}

func newKeyCache(max int) *keyCache {
	return &keyCache{max: max, order: list.New(), items: map[string]*list.Element{}}
}

func (c *keyCache) get(wrapped string) []byte {
	item := c.items[wrapped]
	if item == nil {
		return nil
	}
	c.order.MoveToFront(item)
	return item.Value.(cachedKey).dek
}

func (c *keyCache) put(wrapped string, dek []byte) {
	if item := c.items[wrapped]; item != nil {
		item.Value = cachedKey{wrapped: wrapped, dek: dek}
		c.order.MoveToFront(item)
		return
	}
	c.items[wrapped] = c.order.PushFront(cachedKey{wrapped: wrapped, dek: dek})
	for c.order.Len() > c.max {
		oldest := c.order.Back()
		c.order.Remove(oldest)
		delete(c.items, oldest.Value.(cachedKey).wrapped)
	}
}

// currentKEK names the key that wraps data keys now.
func currentKEK() string {
	if keyID := strings.TrimSpace(os.Getenv(KMSKeyEnv)); keyID != "" {
		return "kms:" + keyID
	}
	sum := sha256.Sum256(append([]byte("agent-factory-kek-name:"), MasterKey()...))
	return "local:" + hex.EncodeToString(sum[:])
}

// wrappedBy names the key behind a stored wrapped key, or returns "" when it is
// not the current one. KMS does not say which of its keys was used, so a KMS
// value counts as current until RotateProcessDEK wraps it again.
func wrappedBy(kekID string, wrapped []byte) string {
	usesKMS := strings.TrimSpace(os.Getenv(KMSKeyEnv)) != ""
	if kekID == "kms" {
		if usesKMS {
			return currentKEK()
		}
		return ""
	}
	if usesKMS {
		return ""
	}
	if _, err := gcmOpenCompat(MasterKey(), wrapped, []byte(dekWrapAAD)); err != nil {
		return ""
	}
	return currentKEK()
}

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
	return hkdfSHA256([]byte(raw), []byte(hkdfSalt), []byte(hkdfInfo), 32)
}

func hkdfSHA256(ikm, salt, info []byte, n int) []byte {
	if len(salt) == 0 {
		salt = make([]byte, sha256.Size)
	}
	extractor := hmac.New(sha256.New, salt)
	_, _ = extractor.Write(ikm)
	prk := extractor.Sum(nil)
	var out []byte
	var prev []byte
	counter := byte(1)
	for len(out) < n {
		mac := hmac.New(sha256.New, prk)
		_, _ = mac.Write(prev)
		_, _ = mac.Write(info)
		_, _ = mac.Write([]byte{counter})
		prev = mac.Sum(nil)
		out = append(out, prev...)
		counter++
	}
	return out[:n]
}

// BindKeyPersister wires encryption_keys storage used to cache the unwrapped DEK.
func BindKeyPersister(p KeyPersister) {
	dekMu.Lock()
	persister = p
	dekMu.Unlock()
}

// EnsureProcessDEK loads or creates the wrapped DEK and caches the plaintext key.
func EnsureProcessDEK() error {
	if !encryptionConfigured() {
		return nil
	}
	dekMu.Lock()
	if len(processDEK) == 32 {
		dekMu.Unlock()
		return nil
	}
	p := persister
	dekMu.Unlock()
	if p != nil {
		_, wrapped, kekID, err := p.ActiveEncryptionKey()
		if err != nil {
			return err
		}
		if wrapped != "" {
			raw, err := base64.StdEncoding.DecodeString(wrapped)
			if err != nil {
				return err
			}
			dek, err := unwrapDEK(kekID, raw)
			if err != nil {
				return err
			}
			setProcessDEK(dek, wrappedKey{bytes: raw, kekID: kekID, by: wrappedBy(kekID, raw)})
			return nil
		}
	}
	dek := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, dek); err != nil {
		return err
	}
	wrapped, kekID, err := wrapDEK(dek)
	if err != nil {
		return err
	}
	if p != nil {
		if err := p.SaveEncryptionKey("dek-active", base64.StdEncoding.EncodeToString(wrapped), kekID, keyTimestamp()); err != nil {
			return err
		}
	}
	setProcessDEK(dek, wrappedKey{bytes: wrapped, kekID: kekID, by: currentKEK()})
	return nil
}

// RotateProcessDEK wraps the data key stored in p under the current master or
// KMS key and saves it, so p opens again once the previous key is retired.
func RotateProcessDEK(p KeyPersister) error {
	if p == nil || !encryptionConfigured() {
		return nil
	}
	id, stored, kekID, err := p.ActiveEncryptionKey()
	if err != nil || stored == "" {
		return err
	}
	raw, err := base64.StdEncoding.DecodeString(stored)
	if err != nil {
		return err
	}
	dek, err := unwrapDEK(kekID, raw)
	if err != nil {
		return err
	}
	wrapped, kekID, err := wrapDEK(dek)
	if err != nil {
		return err
	}
	if err := p.SaveEncryptionKey(id, base64.StdEncoding.EncodeToString(wrapped), kekID, keyTimestamp()); err != nil {
		return err
	}
	setProcessDEK(dek, wrappedKey{bytes: wrapped, kekID: kekID, by: currentKEK()})
	return nil
}

func keyTimestamp() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000000000Z") }

func setProcessDEK(dek []byte, wrapped wrappedKey) {
	dekMu.Lock()
	defer dekMu.Unlock()
	processDEK = append([]byte(nil), dek...)
	processWrapped = wrapped
}

// sealingKey returns the process data key and its wrapped form. It wraps the key
// only when the master or KMS key changed since the last wrap.
func sealingKey() ([]byte, wrappedKey, error) {
	if err := EnsureProcessDEK(); err != nil {
		return nil, wrappedKey{}, err
	}
	dekMu.Lock()
	dek, wrapped := append([]byte(nil), processDEK...), processWrapped
	dekMu.Unlock()
	now := currentKEK()
	if wrapped.by == now {
		return dek, wrapped, nil
	}
	raw, kekID, err := wrapDEK(dek)
	if err != nil {
		return nil, wrappedKey{}, err
	}
	wrapped = wrappedKey{bytes: raw, kekID: kekID, by: now}
	setProcessDEK(dek, wrapped)
	return dek, wrapped, nil
}

func processDEKCopy() []byte {
	dekMu.Lock()
	defer dekMu.Unlock()
	if len(processDEK) != 32 {
		return nil
	}
	return append([]byte(nil), processDEK...)
}

// ResetDEKCacheForTest clears in-memory DEK state.
func ResetDEKCacheForTest() {
	dekMu.Lock()
	dekCache = newKeyCache(maxCachedDEKs)
	processDEK = nil
	processWrapped = wrappedKey{}
	kmsCalls = 0
	dekMu.Unlock()
}

// KMSCallCountForTest reports unwrap/wrap KMS calls since the last reset.
func KMSCallCountForTest() int {
	dekMu.Lock()
	defer dekMu.Unlock()
	return kmsCalls
}

func noteKMSCall() {
	dekMu.Lock()
	kmsCalls++
	dekMu.Unlock()
}

// ProcessDEKForTest returns a copy of the cached process DEK.
func ProcessDEKForTest() []byte { return processDEKCopy() }

// EnvelopeDEKForTest unwraps the DEK stored in an enc:v2 envelope.
func EnvelopeDEKForTest(stored string) []byte {
	if !strings.HasPrefix(stored, prefixV2) {
		return nil
	}
	rest := strings.TrimPrefix(stored, prefixV2)
	kekID, rest, ok := strings.Cut(rest, ":")
	if !ok {
		return nil
	}
	wrappedB64, _, ok := strings.Cut(rest, ":")
	if !ok {
		return nil
	}
	wrapped, err := base64.StdEncoding.DecodeString(wrappedB64)
	if err != nil {
		return nil
	}
	dek, err := unwrapDEK(kekID, wrapped)
	if err != nil {
		return nil
	}
	return dek
}

// IsSealed reports whether stored is an encrypted envelope.
func IsSealed(stored string) bool {
	return strings.HasPrefix(stored, prefixV1) || strings.HasPrefix(stored, prefixV2)
}

// Seal encrypts plaintext with AES-256-GCM envelope encryption when a master key or KMS key is configured.
func Seal(plain string) (string, error) {
	return SealAAD(plain, defaultAAD)
}

// SealAAD encrypts plaintext and binds ciphertext to aad.
func SealAAD(plain, aad string) (string, error) {
	if plain == "" {
		return "", nil
	}
	if IsSealed(plain) {
		return plain, nil
	}
	if !encryptionConfigured() {
		return plain, nil
	}
	return sealConfigured(plain, aad)
}

// SealRequired encrypts plaintext and refuses to return plaintext when no master key or KMS key is configured.
func SealRequired(plain, aad string) (string, error) {
	if plain == "" {
		return "", nil
	}
	if IsSealed(plain) {
		return plain, nil
	}
	if !encryptionConfigured() {
		return "", fmt.Errorf("connector credentials require AGENT_FACTORY_MASTER_KEY or AGENT_FACTORY_KMS_KEY_ID")
	}
	return sealConfigured(plain, aad)
}

func sealConfigured(plain, aad string) (string, error) {
	dek, wrapped, err := sealingKey()
	if err != nil {
		return "", err
	}
	payload, err := gcmSeal(dek, []byte(plain), []byte(aad))
	if err != nil {
		return "", err
	}
	return prefixV2 + wrapped.kekID + ":" + base64.StdEncoding.EncodeToString(wrapped.bytes) + ":" + base64.StdEncoding.EncodeToString(payload), nil
}

// Open decrypts enc:v2 envelopes and enc:v1 payloads, and returns legacy plaintext unchanged.
func Open(stored string) (string, error) {
	return OpenAAD(stored, defaultAAD)
}

// OpenAAD decrypts a sealed secret bound to aad, with a nil-AAD fallback for legacy envelopes.
func OpenAAD(stored, aad string) (string, error) {
	if stored == "" || !IsSealed(stored) {
		return stored, nil
	}
	if strings.HasPrefix(stored, prefixV1) {
		return openV1(stored, aad)
	}
	return openV2(stored, aad)
}

// Rotate re-wraps a sealed secret under the current KEK.
func Rotate(stored string) (string, error) {
	return RotateAAD(stored, defaultAAD)
}

// RotateAAD re-wraps a sealed secret using the same AAD.
func RotateAAD(stored, aad string) (string, error) {
	plain, err := OpenAAD(stored, aad)
	if err != nil {
		return "", err
	}
	if plain == "" {
		return stored, nil
	}
	if IsSealed(plain) {
		return stored, nil
	}
	if IsSealed(stored) {
		return sealConfigured(plain, aad)
	}
	return SealAAD(plain, aad)
}

func encryptionConfigured() bool {
	return len(MasterKey()) > 0 || strings.TrimSpace(os.Getenv(KMSKeyEnv)) != ""
}

func openV1(stored, aad string) (string, error) {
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
	plain, err := gcmOpenCompat(key, raw, []byte(aad))
	if err != nil {
		if prev := previousMasterKey(); len(prev) > 0 {
			plain, err = gcmOpenCompat(prev, raw, []byte(aad))
		}
	}
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func openV2(stored, aad string) (string, error) {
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
	plain, err := gcmOpenCompat(dek, payload, []byte(aad))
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
		cacheDEK(wrapped, dek)
		return wrapped, "kms", nil
	}
	kek := MasterKey()
	if len(kek) == 0 {
		return nil, "", fmt.Errorf("encrypted secret requires AGENT_FACTORY_MASTER_KEY")
	}
	wrapped, err := gcmSeal(kek, dek, []byte(dekWrapAAD))
	if err != nil {
		return nil, "", err
	}
	cacheDEK(wrapped, dek)
	return wrapped, "local", nil
}

func unwrapDEK(kekID string, wrapped []byte) ([]byte, error) {
	if dek := cachedDEK(wrapped); len(dek) > 0 {
		return dek, nil
	}
	if kekID == "kms" || strings.TrimSpace(os.Getenv(KMSKeyEnv)) != "" && kekID != "local" {
		dek, err := kmsUnwrap(wrapped)
		if err != nil {
			return nil, err
		}
		cacheDEK(wrapped, dek)
		return dek, nil
	}
	try := [][]byte{MasterKey(), previousMasterKey()}
	var last error
	for _, kek := range try {
		if len(kek) == 0 {
			continue
		}
		dek, err := gcmOpenCompat(kek, wrapped, []byte(dekWrapAAD))
		if err == nil {
			cacheDEK(wrapped, dek)
			return dek, nil
		}
		last = err
	}
	if last == nil {
		return nil, fmt.Errorf("encrypted secret requires AGENT_FACTORY_MASTER_KEY")
	}
	return nil, last
}

func cacheDEK(wrapped, dek []byte) {
	dekMu.Lock()
	dekCache.put(string(wrapped), append([]byte(nil), dek...))
	dekMu.Unlock()
}

func cachedDEK(wrapped []byte) []byte {
	dekMu.Lock()
	defer dekMu.Unlock()
	if dek := dekCache.get(string(wrapped)); len(dek) > 0 {
		return append([]byte(nil), dek...)
	}
	return nil
}

func gcmSeal(key, plain, aad []byte) ([]byte, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("AES-256-GCM requires a 32-byte key")
	}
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
	return gcm.Seal(nonce, nonce, plain, aad), nil
}

func gcmOpen(key, raw, aad []byte) ([]byte, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("AES-256-GCM requires a 32-byte key")
	}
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
	return gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], aad)
}

func gcmOpenCompat(key, raw, aad []byte) ([]byte, error) {
	plain, err := gcmOpen(key, raw, aad)
	if err == nil {
		return plain, nil
	}
	if len(aad) == 0 {
		return nil, err
	}
	legacy, legacyErr := gcmOpen(key, raw, nil)
	if legacyErr == nil {
		return legacy, nil
	}
	return nil, err
}
