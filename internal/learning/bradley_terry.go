package learning

import (
	"fmt"
	"math"
)

// PairwiseResult is one judged comparison. Winner is 0 for A, 1 for B.
type PairwiseResult struct {
	A, B   int
	Winner int
}

// BradleyTerryMM estimates latent strengths with regularized minorization-maximization.
func BradleyTerryMM(n int, results []PairwiseResult, iterations int, ridge float64) ([]float64, error) {
	if n <= 0 {
		return nil, fmt.Errorf("bradley-terry needs at least one candidate")
	}
	if iterations <= 0 {
		iterations = 50
	}
	if ridge <= 0 {
		ridge = 0.01
	}
	wins := make([]float64, n)
	pair := make([][]float64, n)
	for i := range pair {
		pair[i] = make([]float64, n)
	}
	for _, result := range results {
		if result.A < 0 || result.B < 0 || result.A >= n || result.B >= n || result.A == result.B {
			return nil, fmt.Errorf("invalid comparison %v", result)
		}
		pair[result.A][result.B]++
		pair[result.B][result.A]++
		if result.Winner == 0 {
			wins[result.A]++
		} else {
			wins[result.B]++
		}
	}
	strength := make([]float64, n)
	for i := range strength {
		strength[i] = 1
	}
	for iter := 0; iter < iterations; iter++ {
		next := make([]float64, n)
		for i := 0; i < n; i++ {
			denom := ridge
			for j := 0; j < n; j++ {
				if i == j || pair[i][j] == 0 {
					continue
				}
				denom += pair[i][j] / (strength[i] + strength[j])
			}
			next[i] = (wins[i] + ridge) / denom
			if next[i] <= 0 || math.IsNaN(next[i]) || math.IsInf(next[i], 0) {
				next[i] = ridge
			}
		}
		strength = next
		normalizeStrengths(strength)
	}
	return strength, nil
}

func normalizeStrengths(strength []float64) {
	sum := 0.0
	for _, v := range strength {
		sum += v
	}
	if sum == 0 {
		return
	}
	scale := float64(len(strength)) / sum
	for i := range strength {
		strength[i] *= scale
	}
}

// RankByStrength returns candidate indexes from strongest to weakest.
func RankByStrength(strength []float64) []int {
	idx := make([]int, len(strength))
	for i := range idx {
		idx[i] = i
	}
	for i := 0; i < len(idx); i++ {
		for j := i + 1; j < len(idx); j++ {
			if strength[idx[j]] > strength[idx[i]] || (strength[idx[j]] == strength[idx[i]] && idx[j] < idx[i]) {
				idx[i], idx[j] = idx[j], idx[i]
			}
		}
	}
	return idx
}
