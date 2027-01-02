package secrets

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	keyOne = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	keyTwo = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
)

// memoryPersister holds one encryption_keys row.
type memoryPersister struct{ id, wrapped, kekID string }

func (m *memoryPersister) SaveEncryptionKey(id, wrapped, kekID, _ string) error {
	m.id, m.wrapped, m.kekID = id, wrapped, kekID
	return nil
}

func (m *memoryPersister) ActiveEncryptionKey() (string, string, string, error) {
	return m.id, m.wrapped, m.kekID, nil
}

func freshKeys(t *testing.T) *memoryPersister {
	t.Helper()
	p := &memoryPersister{}
	dekMu.Lock()
	before := persister
	dekMu.Unlock()
	ResetDEKCacheForTest()
	BindKeyPersister(p)
	t.Cleanup(func() { BindKeyPersister(before); ResetDEKCacheForTest() })
	return p
}

func envelopeWrap(t *testing.T, sealed string) string {
	t.Helper()
	parts := strings.Split(sealed, ":")
	if len(parts) != 5 {
		t.Fatalf("envelope = %q", sealed)
	}
	return parts[3]
}

// fakeKMS wraps by storing the plaintext, and counts calls by operation.
func fakeKMS(t *testing.T) (encrypts, decrypts *atomic.Int64) {
	t.Helper()
	encrypts, decrypts = &atomic.Int64{}, &atomic.Int64{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		if strings.HasSuffix(r.Header.Get("X-Amz-Target"), "Encrypt") {
			encrypts.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]string{"CiphertextBlob": in["Plaintext"]})
			return
		}
		decrypts.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]string{"Plaintext": in["CiphertextBlob"]})
	}))
	t.Cleanup(srv.Close)
	t.Setenv(KMSKeyEnv, "alias/one")
	t.Setenv("AGENT_FACTORY_KMS_ENDPOINT", srv.URL)
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	return encrypts, decrypts
}

func TestSealingReusesThePersistedWrappedKey(t *testing.T) {
	t.Setenv(MasterKeyEnv, keyOne)
	p := freshKeys(t)
	for i := 0; i < 20; i++ {
		sealed, err := SealAAD(fmt.Sprintf("secret-%d", i), "aad")
		if err != nil {
			t.Fatal(err)
		}
		if got := envelopeWrap(t, sealed); got != p.wrapped {
			t.Fatalf("seal %d wrapped the key again", i)
		}
	}
	// A restart loads the same wrapped key and keeps using it.
	ResetDEKCacheForTest()
	sealed, err := SealAAD("after restart", "aad")
	if err != nil || envelopeWrap(t, sealed) != p.wrapped {
		t.Fatalf("restart: %v", err)
	}
}

func TestSealingCallsKMSOnce(t *testing.T) {
	t.Setenv(MasterKeyEnv, "")
	encrypts, decrypts := fakeKMS(t)
	p := freshKeys(t)
	for i := 0; i < 10; i++ {
		sealed, err := SealAAD("secret", "aad")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := RotateAAD(sealed, "aad"); err != nil {
			t.Fatal(err)
		}
	}
	if encrypts.Load() != 1 || decrypts.Load() != 0 {
		t.Fatalf("KMS calls: %d encrypt, %d decrypt", encrypts.Load(), decrypts.Load())
	}
	t.Setenv(KMSKeyEnv, "alias/two")
	if err := RotateProcessDEK(p); err != nil {
		t.Fatal(err)
	}
	if _, err := SealAAD("secret", "aad"); err != nil {
		t.Fatal(err)
	}
	if encrypts.Load() != 2 {
		t.Fatalf("a new KMS key should wrap once more, got %d", encrypts.Load())
	}
}

func TestSealingAfterAKeyChangeUsesTheNewKey(t *testing.T) {
	t.Setenv(MasterKeyEnv, keyOne)
	p := freshKeys(t)
	if _, err := SealAAD("before", "aad"); err != nil {
		t.Fatal(err)
	}
	for _, restart := range []bool{false, true} {
		t.Setenv(PreviousMasterKeyEnv, keyOne)
		t.Setenv(MasterKeyEnv, keyTwo)
		if restart {
			ResetDEKCacheForTest()
		}
		sealed, err := SealAAD("after", "aad")
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv(PreviousMasterKeyEnv, "")
		dekMu.Lock()
		dekCache = newKeyCache(maxCachedDEKs)
		dekMu.Unlock()
		if got, err := OpenAAD(sealed, "aad"); err != nil || got != "after" {
			t.Fatalf("restart %v: sealed under the old key: %q %v", restart, got, err)
		}
	}
	// The stored key itself still needs the previous master key until it is rotated.
	t.Setenv(PreviousMasterKeyEnv, keyOne)
	if err := RotateProcessDEK(p); err != nil {
		t.Fatal(err)
	}
	t.Setenv(PreviousMasterKeyEnv, "")
	ResetDEKCacheForTest()
	if err := EnsureProcessDEK(); err != nil {
		t.Fatalf("the stored key was not rotated: %v", err)
	}
}

func TestKeyCacheStaysWithinItsBound(t *testing.T) {
	t.Setenv(MasterKeyEnv, keyOne)
	freshKeys(t)
	for i := 0; i < maxCachedDEKs+200; i++ {
		cacheDEK([]byte(fmt.Sprintf("wrapped-%d", i)), []byte("dek"))
		cachedDEK([]byte("wrapped-0"))
	}
	if got := len(dekCache.items); got != maxCachedDEKs || dekCache.order.Len() != got {
		t.Fatalf("cache holds %d keys, %d in order", got, dekCache.order.Len())
	}
	if cachedDEK([]byte("wrapped-0")) == nil {
		t.Fatal("a key in constant use was dropped")
	}
	if cachedDEK([]byte("wrapped-1")) != nil {
		t.Fatal("the oldest key was kept")
	}
}
