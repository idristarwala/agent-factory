package runtime

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

type boardHost struct {
	*fakeHost
	st *store.Store
}

func (h boardHost) Store() *store.Store { return h.st }

func TestBoardSubscribersCanLeaveDuringABurst(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "board.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r := New(boardHost{newFakeHost(), st})
	const caseID = "case-burst"
	stop := make(chan struct{})
	var work sync.WaitGroup
	work.Add(1)
	go func() {
		defer work.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			msg := model.CaseBoardMessage{ID: fmt.Sprintf("m-%d", i), CaseID: caseID, Kind: "note", Body: "x", CreatedAt: "2027-01-01T00:00:00Z"}
			if _, err := st.AppendBoardMessage(msg); err != nil {
				t.Errorf("append: %v", err)
				return
			}
		}
	}()
	for range 8 {
		work.Add(1)
		go func() {
			defer work.Done()
			for range 40 {
				ch, cancel := r.SubscribeBoard(caseID)
				select {
				case <-ch:
				case <-time.After(20 * time.Millisecond):
				}
				cancel()
				cancel()
				closed := time.After(5 * time.Second)
				for open := true; open; {
					select {
					case _, open = <-ch:
					case <-closed:
						t.Error("the channel stayed open after cancel")
						return
					}
				}
			}
		}()
	}
	time.AfterFunc(2*time.Second, func() { close(stop) })
	work.Wait()
	r.boardMu.Lock()
	defer r.boardMu.Unlock()
	if len(r.boardSubs) != 0 {
		t.Fatalf("subscribers left behind: %d", len(r.boardSubs[caseID]))
	}
}
