package main

import (
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/store"
)

const (
	retentionLease    = "retention"
	retentionLeaseTTL = 2 * time.Minute
	retentionInterval = time.Hour
)

// retentionHolderID names this process. The process id alone is not enough,
// because in containers every replica is usually process 1.
func retentionHolderID() string {
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "node"
	}
	return fmt.Sprintf("%s-%d-%s", host, os.Getpid(), ids.New("retain"))
}

// startRetention deletes expired records every hour until stop is closed. Wait on
// the result before closing the store.
func startRetention(st *store.Store, stop <-chan struct{}) *sync.WaitGroup {
	return goRetention(st, retentionInterval, stop, func() error {
		_, err := st.Retain(store.RetentionFromEnv(), time.Now().UTC())
		return err
	})
}

func goRetention(st *store.Store, every time.Duration, stop <-chan struct{}, retain func() error) *sync.WaitGroup {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		runRetentionLoop(st, retentionHolderID(), every, stop, retain)
	}()
	return &wg
}

func runRetentionLoop(st *store.Store, holder string, every time.Duration, stop <-chan struct{}, retain func() error) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			if _, err := retainOnce(st, holder, retain); err != nil {
				slog.Error("retention failed", "err", err)
			}
		}
	}
}

// retainOnce runs retain while this process holds the lease, and reports whether
// it did. The lease is renewed while a long run is still going.
func retainOnce(st *store.Store, holder string, retain func() error) (bool, error) {
	fence := ids.New("lease")
	_, held, err := st.AcquireLease(retentionLease, holder, fence, retentionLeaseTTL, time.Now().UTC())
	if err != nil || !held {
		return false, err
	}
	done := make(chan struct{})
	var renewing sync.WaitGroup
	renewing.Add(1)
	go func() {
		defer renewing.Done()
		ticker := time.NewTicker(retentionLeaseTTL / 4)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				held, err := st.HeartbeatLease(retentionLease, holder, fence, retentionLeaseTTL, time.Now().UTC())
				if err != nil || !held {
					slog.Error("retention lease renewal failed", "held", held, "err", err)
				}
			}
		}
	}()
	err = retain()
	close(done)
	renewing.Wait()
	if releaseErr := st.ReleaseLease(retentionLease, holder, fence); err == nil {
		err = releaseErr
	}
	return true, err
}
