package source

import (
	"fmt"
	"testing"
	"time"
)

func TestCacheStaysWithinItsCapAcrossCases(t *testing.T) {
	c := newTTLCache()
	c.put("soonest", Lookup{}, time.Minute)
	for i := range maxCacheEntries + 50 {
		c.put(fmt.Sprintf("case-%d", i), Lookup{Name: fmt.Sprint(i)}, time.Hour)
		if len(c.items) > maxCacheEntries {
			t.Fatalf("cache holds %d entries", len(c.items))
		}
	}
	if _, ok := c.get("soonest"); ok {
		t.Fatal("the entry closest to expiry should go first")
	}
	last := fmt.Sprintf("case-%d", maxCacheEntries+49)
	if _, ok := c.get(last); !ok {
		t.Fatal("the newest entry is missing")
	}
	c.put(last, Lookup{Name: "again"}, time.Hour)
	if got, _ := c.get(last); got.Name != "again" || len(c.items) != maxCacheEntries {
		t.Fatalf("replacing an entry gave %q with %d entries", got.Name, len(c.items))
	}
}

func TestCachePutSweepsExpiredEntries(t *testing.T) {
	c := newTTLCache()
	for i := range 20 {
		c.put(fmt.Sprint(i), Lookup{}, time.Nanosecond)
	}
	time.Sleep(time.Millisecond)
	c.nextSweep = time.Time{}
	c.put("live", Lookup{}, time.Hour)
	if len(c.items) != 1 {
		t.Fatalf("%d entries left after a sweep", len(c.items))
	}
}
