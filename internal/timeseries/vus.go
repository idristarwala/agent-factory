package timeseries

import "math"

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
	sumPR, sumROC := 0.0, 0.0
	count := 0
	for buf := 0; buf <= maxBuffer; buf++ {
		ranged := rangeLabels(labels[:n], buf)
		sumPR += prAUC(scores[:n], ranged)
		sumROC += rocAUC(scores[:n], ranged)
		count++
	}
	if count == 0 {
		count = 1
	}
	return VUSResult{VUSPR: round6(sumPR / float64(count)), VUSROC: round6(sumROC / float64(count)), MaxBuffer: maxBuffer, N: n}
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
	for i, y := range labels {
		if y == 0 {
			continue
		}
		start := i - buffer
		end := i + buffer
		if start < 0 {
			start = 0
		}
		if end >= n {
			end = n - 1
		}
		for j := start; j <= end; j++ {
			out[j] = 1
		}
	}
	return out
}

func prAUC(scores []float64, labels []int) float64 {
	order := rankOrder(scores)
	pos := 0
	for _, y := range labels {
		if y != 0 {
			pos++
		}
	}
	if pos == 0 {
		return 0
	}
	tp, fp := 0, 0
	prevRecall, prevPrec := 0.0, 1.0
	auc := 0.0
	for _, idx := range order {
		if labels[idx] != 0 {
			tp++
		} else {
			fp++
		}
		recall := float64(tp) / float64(pos)
		prec := float64(tp) / float64(tp+fp)
		auc += (recall - prevRecall) * (prec + prevPrec) / 2
		prevRecall, prevPrec = recall, prec
	}
	if math.IsNaN(auc) {
		return 0
	}
	return auc
}

func rocAUC(scores []float64, labels []int) float64 {
	order := rankOrder(scores)
	pos, neg := 0, 0
	for _, y := range labels {
		if y != 0 {
			pos++
		} else {
			neg++
		}
	}
	if pos == 0 || neg == 0 {
		return 0
	}
	tp, fp := 0, 0
	prevFPR, prevTPR := 0.0, 0.0
	auc := 0.0
	for _, idx := range order {
		if labels[idx] != 0 {
			tp++
		} else {
			fp++
		}
		tpr := float64(tp) / float64(pos)
		fpr := float64(fp) / float64(neg)
		auc += (fpr - prevFPR) * (tpr + prevTPR) / 2
		prevFPR, prevTPR = fpr, tpr
	}
	return auc
}

func rankOrder(scores []float64) []int {
	idx := make([]int, len(scores))
	for i := range idx {
		idx[i] = i
	}
	for i := 0; i < len(idx); i++ {
		for j := i + 1; j < len(idx); j++ {
			if scores[idx[j]] > scores[idx[i]] || (scores[idx[j]] == scores[idx[i]] && idx[j] < idx[i]) {
				idx[i], idx[j] = idx[j], idx[i]
			}
		}
	}
	return idx
}
