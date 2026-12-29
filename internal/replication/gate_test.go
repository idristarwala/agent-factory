package replication

import "testing"

func TestWorstOfNTiesErrorsAndShortRuns(t *testing.T) {
	ties := []Run{
		{Index: 0, Score: 0.9, Passed: true, DoneOK: true},
		{Index: 1, Score: 0.9, Passed: true, DoneOK: true},
		{Index: 2, Score: 0.9, Passed: true, DoneOK: true},
	}
	got := WorstOfN(ties, 3, 0.8)
	if !got.Passed || got.Worst != 0.9 || got.Mean != 0.9 {
		t.Fatalf("ties %#v", got)
	}

	mixed := []Run{
		{Index: 0, Score: 1, Passed: true, DoneOK: true},
		{Index: 1, Score: 1, Passed: true, DoneOK: true},
		{Index: 2, Score: 0.2, Passed: false, DoneOK: true},
	}
	got = WorstOfN(mixed, 3, 1)
	if got.Passed || got.Worst != 0 {
		t.Fatalf("best pass worst fail %#v", got)
	}

	errored := []Run{
		{Index: 0, Score: 1, Passed: true, DoneOK: true},
		{Index: 1, Score: 1, Passed: true, DoneOK: true},
		{Index: 2, Error: "timeout", DoneOK: true},
	}
	got = WorstOfN(errored, 3, 1)
	if got.Passed {
		t.Fatalf("error must fail %#v", got)
	}

	short := []Run{
		{Index: 0, Score: 1, Passed: true, DoneOK: true},
		{Index: 1, Score: 1, Passed: true, DoneOK: true},
	}
	got = WorstOfN(short, 3, 1)
	if got.Passed || got.Reason == "" {
		t.Fatalf("short %#v", got)
	}
}

func TestNormalizeN(t *testing.T) {
	if NormalizeN(0) != 3 || NormalizeN(-1) != 3 || NormalizeN(5) != 5 {
		t.Fatal("normalize n")
	}
}
