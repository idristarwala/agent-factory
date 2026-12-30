package timeseries

import "sort"

// VUSResult reports Volume Under the Surface for PR and ROC.
// Point-adjusted F1 is intentionally omitted: it inflates anomaly scores.
type VUSResult struct {
	VUSPR     float64 `json:"vus_pr"`
	VUSROC    float64 `json:"vus_roc"`
	MaxBuffer int     `json:"max_buffer"`
	N         int     `json:"n"`
}

// VUS computes VUS-PR and VUS-ROC over buffer lengths 0..maxBuffer.
func VUS(scores []float64, labels []int, maxBuffer int) VUSResult {
	n := len(scores)
	if len(labels) < n {
		n = len(labels)
	}
	if n == 0 {
		return VUSResult{}
	}
	if maxBuffer < 0 {
		maxBuffer = 0
	}
	if maxBuffer == 0 {
		maxBuffer = defaultBuffer(labels[:n])
	}
	if maxBuffer > n/4 && n >= 8 {
		maxBuffer = n / 4
	}
	groups := rankGroups(scores[:n])
	sumPR, sumROC := 0.0, 0.0
	count, rocCount := 0, 0
	for buf := 0; buf <= maxBuffer; buf++ {
		ranged := rangeLabels(labels[:n], buf)
		sumPR += prAUC(groups, ranged)
		// A wide label can leave no normal points. ROC is undefined there, so that
		// width is left out instead of counting as a score of zero.
		if _, neg := countLabels(ranged); neg > 0 {
			sumROC += rocAUC(groups, ranged)
			rocCount++
		}
		count++
	}
	return VUSResult{VUSPR: round6(sumPR / float64(count)), VUSROC: round6(sumROC / float64(max(rocCount, 1))), MaxBuffer: maxBuffer, N: n}
}

func defaultBuffer(labels []int) int {
	// Mean anomaly segment length, at least 1.
	total, segs, run := 0, 0, 0
	for _, y := range labels {
		if y != 0 {
			run++
			continue
		}
		if run > 0 {
			total += run
			segs++
			run = 0
		}
	}
	if run > 0 {
		total += run
		segs++
	}
	if segs == 0 {
		return 1
	}
	buf := total / segs
	if buf < 1 {
		buf = 1
	}
	return buf
}

func rangeLabels(labels []int, buffer int) []int {
	n := len(labels)
	out := make([]int, n)
	covered := 0 // first index not yet marked
	for i, y := range labels {
		if y == 0 {
			continue
		}
		for j := max(covered, i-buffer); j <= i+buffer && j < n; j++ {
			out[j] = 1
			covered = j + 1
		}
	}
	return out
}

// prAUC is average precision: each group of tied scores adds its recall gain
// times the precision after the whole group.
func prAUC(groups [][]int, labels []int) float64 {
	pos, _ := countLabels(labels)
	if pos == 0 {
		return 0
	}
	tp, seen := 0, 0
	auc := 0.0
	for _, group := range groups {
		gained := 0
		for _, idx := range group {
			if labels[idx] != 0 {
				gained++
			}
		}
		tp += gained
		seen += len(group)
		auc += float64(gained) / float64(pos) * float64(tp) / float64(seen)
	}
	return auc
}

func rocAUC(groups [][]int, labels []int) float64 {
	pos, neg := countLabels(labels)
	if pos == 0 || neg == 0 {
		return 0
	}
	tp, fp := 0, 0
	prevFPR, prevTPR := 0.0, 0.0
	auc := 0.0
	for _, group := range groups {
		for _, idx := range group {
			if labels[idx] != 0 {
				tp++
			} else {
				fp++
			}
		}
		tpr := float64(tp) / float64(pos)
		fpr := float64(fp) / float64(neg)
		auc += (fpr - prevFPR) * (tpr + prevTPR) / 2
		prevFPR, prevTPR = fpr, tpr
	}
	return auc
}

func countLabels(labels []int) (pos, neg int) {
	for _, y := range labels {
		if y != 0 {
			pos++
		} else {
			neg++
		}
	}
	return pos, neg
}

// rankGroups orders indexes by descending score. Equal scores share one group,
// so the order of the input never changes a curve.
func rankGroups(scores []float64) [][]int {
	idx := make([]int, len(scores))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(i, j int) bool { return scores[idx[i]] > scores[idx[j]] })
	var groups [][]int
	for start := 0; start < len(idx); {
		end := start + 1
		for end < len(idx) && scores[idx[end]] == scores[idx[start]] {
			end++
		}
		groups = append(groups, idx[start:end])
		start = end
	}
	return groups
}
