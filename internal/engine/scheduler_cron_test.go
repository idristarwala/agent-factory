package engine

import (
	"testing"
	"time"
)

func TestCronSundayIsZeroAndSeven(t *testing.T) {
	sunday := time.Date(2027, 1, 3, 9, 0, 0, 0, time.UTC)
	for expr, want := range map[string]string{
		"* * * * 5-7":   "1000011",
		"* * * * 7":     "1000000",
		"* * * * 0-6":   "1111111",
		"* * * * 7-2":   "1110000",
		"* * * * 1-7/2": "1101010",
		"* * * * */2":   "1010101",
		"* * * * 1,7":   "1100000",
	} {
		if err := validateCron(expr); err != nil {
			t.Errorf("%s: %v", expr, err)
			continue
		}
		got := ""
		for day := 0; day < 7; day++ {
			ok, err := cronMatches(expr, sunday.AddDate(0, 0, day))
			if err != nil {
				t.Fatal(err)
			}
			got += map[bool]string{true: "1", false: "0"}[ok]
		}
		if got != want {
			t.Errorf("%s matches %s from Sunday, want %s", expr, got, want)
		}
	}
	if err := validateCron("* * * * 6-2"); err == nil {
		t.Error("a reversed range was accepted")
	}
}

func TestSchedulerStopsRightAfterItStarts(t *testing.T) {
	f := openDoneFactory(t)
	for i := 0; i < 20; i++ {
		stop := make(chan struct{})
		wg := f.StartScheduler(stop)
		close(stop)
		wg.Wait()
	}
}
