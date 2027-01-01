package store_test

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/store"
)

func TestBuildLeaseLiveExpiredAndCrashedOwner(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
		ttl := 20 * time.Second
		suffix := strings.ReplaceAll(t.Name()+"-"+filepath.Base(dsn)+"-"+time.Now().Format("150405.000000000"), "/", "-")

		liveID := "build-lease-live-" + suffix
		held, err := st.ClaimBuildLease(liveID, "owner", ttl, now)
		if err != nil || !held {
			t.Fatalf("%s live claim held=%v err=%v", dsn, held, err)
		}
		held, err = st.ClaimBuildLease(liveID, "other", ttl, now.Add(5*time.Second))
		if err != nil || held {
			t.Fatalf("%s live lease was taken: held=%v err=%v", dsn, held, err)
		}
		renewed, err := st.RenewBuildLease(liveID, "owner", ttl, now.Add(5*time.Second))
		if err != nil || !renewed {
			t.Fatalf("%s live renew: %v %v", dsn, renewed, err)
		}

		expiredID := "build-lease-expired-" + suffix
		held, err = st.ClaimBuildLease(expiredID, "owner", ttl, now)
		if err != nil || !held {
			t.Fatalf("%s expired setup: %v %v", dsn, held, err)
		}
		held, err = st.ClaimBuildLease(expiredID, "other", ttl, now.Add(ttl))
		if err != nil || !held {
			t.Fatalf("%s expired lease stayed held: %v %v", dsn, held, err)
		}

		// A crash leaves the owner token in place and stops the heartbeat.
		crashedID := "build-lease-crash-" + suffix
		held, err = st.ClaimBuildLease(crashedID, "crashed", ttl, now)
		if err != nil || !held {
			t.Fatalf("%s crash setup: %v %v", dsn, held, err)
		}
		held, err = st.ClaimBuildLease(crashedID, "next", ttl, now.Add(ttl+time.Second))
		if err != nil || !held {
			t.Fatalf("%s crashed owner still held the lease: %v %v", dsn, held, err)
		}
		renewed, err = st.RenewBuildLease(crashedID, "crashed", ttl, now.Add(ttl+2*time.Second))
		if err != nil || renewed {
			t.Fatalf("%s crashed owner renewed after takeover: %v %v", dsn, renewed, err)
		}
		if err := st.ReleaseBuildLease(crashedID, "next"); err != nil {
			t.Fatal(err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBuildLeaseLetsOnlyOneClaimThrough(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		id := "build-lease-race-" + t.Name() + "-" + filepath.Base(dsn) + "-" + time.Now().Format("150405.000000000")
		now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
		var wg sync.WaitGroup
		won := make(chan string, 2)
		for _, token := range []string{"a", "b"} {
			wg.Add(1)
			go func(token string) {
				defer wg.Done()
				held, err := st.ClaimBuildLease(id, token, 20*time.Second, now)
				if err != nil {
					t.Errorf("%s claim %s: %v", dsn, token, err)
					return
				}
				if held {
					won <- token
				}
			}(token)
		}
		wg.Wait()
		close(won)
		var winners []string
		for token := range won {
			winners = append(winners, token)
		}
		if len(winners) != 1 {
			t.Fatalf("%s winners %v", dsn, winners)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
