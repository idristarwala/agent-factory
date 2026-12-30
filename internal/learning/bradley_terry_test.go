package learning

import "testing"

func TestBradleyTerryRanksClearWinner(t *testing.T) {
	results := []PairwiseResult{
		{A: 0, B: 1, Winner: 0},
		{A: 0, B: 1, Winner: 0},
		{A: 0, B: 2, Winner: 0},
		{A: 1, B: 2, Winner: 0},
		{A: 1, B: 2, Winner: 1},
	}
	strength, err := BradleyTerryMM(3, results, 80, 0.05)
	if err != nil {
		t.Fatal(err)
	}
	rank := RankByStrength(strength)
	if rank[0] != 0 {
		t.Fatalf("expected candidate 0 strongest, got %v strengths %v", rank, strength)
	}
	again, err := BradleyTerryMM(3, results, 80, 0.05)
	if err != nil {
		t.Fatal(err)
	}
	for i := range strength {
		if strength[i] != again[i] {
			t.Fatal("solver must be deterministic")
		}
	}
}

func TestBradleyTerrySparseRegularization(t *testing.T) {
	strength, err := BradleyTerryMM(4, []PairwiseResult{{A: 0, B: 1, Winner: 0}}, 40, 0.1)
	if err != nil {
		t.Fatal(err)
	}
	if strength[0] <= strength[1] {
		t.Fatalf("winner should rank above loser: %v", strength)
	}
	if strength[2] <= 0 || strength[3] <= 0 {
		t.Fatalf("uncompared candidates need positive regularized strength: %v", strength)
	}
}
