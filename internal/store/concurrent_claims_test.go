package store_test

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestConcurrentClaimsAndDuplicatesKeepOneRecord(t *testing.T) {
	const at = "2027-01-01T00:00:00Z"
	for _, dsn := range backends(t) {
		// Two stores stand in for two nodes.
		var nodes [2]*store.Store
		for i := range nodes {
			st, err := store.Open(dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			nodes[i] = st
		}
		suffix := fmt.Sprint(time.Now().UnixNano())
		on, off := "on-"+suffix, "off-"+suffix
		for id, enabled := range map[string]bool{on: true, off: false} {
			if err := nodes[0].PutTrigger(model.InboundTrigger{ID: id, DomainID: "dom", Kind: "schedule", Enabled: enabled, IntervalSeconds: 60, CreatedAt: at, UpdatedAt: at}); err != nil {
				t.Fatal(err)
			}
		}
		for _, id := range []string{off, "missing-" + suffix} {
			if claimed, err := nodes[0].ClaimScheduleFire(id, "w", at); err != nil || claimed {
				t.Fatalf("%s %s: claimed=%v %v", nodes[0].Dialect(), id, claimed, err)
			}
		}
		for round := range 10 {
			key := fmt.Sprintf("%s-%d", suffix, round)
			var mu sync.Mutex
			claims, inserts, fresh := 0, 0, 0
			runs, remembered := map[string]bool{}, map[string]bool{}
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i := range 8 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					st, me := nodes[i%2], fmt.Sprintf("%s-%d", key, i)
					<-start
					claimed, claimErr := st.ClaimScheduleFire(on, "w-"+key, at)
					run, inserted, runErr := st.PutTriggerRun(model.TriggerRun{ID: me, TriggerID: on, DomainID: "dom", IdempotencyKey: "k-" + key, Status: "started", CreatedAt: at})
					old, rememberErr := st.Remember(key, map[string]any{"id": me})
					mu.Lock()
					defer mu.Unlock()
					for _, err := range []error{claimErr, runErr, rememberErr} {
						if err != nil {
							t.Errorf("%s: %v", st.Dialect(), err)
						}
					}
					if claimed {
						claims++
					}
					if inserted {
						inserts++
					}
					runs[run.ID] = true
					if old == nil {
						fresh++
						old = map[string]any{"id": me}
					}
					remembered[fmt.Sprint(old["id"])] = true
				}()
			}
			close(start)
			wg.Wait()
			if claims != 1 || inserts != 1 || fresh != 1 || len(runs) != 1 || len(remembered) != 1 {
				t.Fatalf("%s: %d claims, %d inserts, %d remembered; runs %v, results %v", nodes[0].Dialect(), claims, inserts, fresh, runs, remembered)
			}
		}
	}
}
