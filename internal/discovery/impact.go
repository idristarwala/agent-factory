package discovery

import (
	"regexp"
	"sort"

	"github.com/idristarwala/agent-factory/internal/economics"
)

// averaged matches a values query whose readings are averages or ratios. The rows
// behind each one are gone, so its readings do not add up to an amount of money.
var averaged = regexp.MustCompile(`(?i)\b(avg|mean|median)\s*\(|/`)

// weighFindings works out what each finding is worth. It reads the same records
// the agent saw, and says so when they do not hold what is needed.
func weighFindings(found []Pattern, records []map[string]any, plan DiscoveryQueryPlan) {
	if len(found) == 0 {
		return
	}
	valuer := plan.Valuer
	if valuer == nil {
		valuer = economics.NewValuer(records, economics.Economics{})
	}
	for i := range found {
		found[i].Impact = FindingImpact(found[i], records, valuer, first(found[i].Measure, plan.Measure), plan.TimeFields)
	}
}

// FindingImpact values one finding on the rows it is about. A slice is compared
// with the other rows, and a change over time with the slice's own past, less
// what moved everywhere.
func FindingImpact(hit Pattern, records []map[string]any, valuer *economics.Valuer, measure string, timeFields []string) *economics.Impact {
	pool := hit.pool(records)
	if hit.Basis != nil && hit.Basis.Query != "" {
		if hit.computed == nil {
			return economics.Unknown("the values query has not run on these rows")
		}
		if averaged.MatchString(hit.Basis.Query) {
			return economics.Unknown("the values query returns averages or ratios, which do not add up to an amount")
		}
	}
	if len(pool) == 0 {
		return economics.Unknown("there are no rows to value")
	}
	sides := make([]economics.Side, len(pool))
	in, rest := 0, 0
	for i, row := range pool {
		if _, ok := measureValue(row, measure); !ok {
			continue
		}
		sides[i] = economics.SideBaseline
		rest++
		if SliceMatches(hit.Slice, row) {
			sides[i] = economics.SideAffected
			in, rest = in+1, rest-1
		}
	}
	if hit.LevelShift || hit.Basis != nil && hit.Basis.Past || rest == 0 {
		start := changeStart(hit, pool, sides, measure, timeFields)
		if start == "" {
			return economics.Unknown("the data does not show when the change began")
		}
		fields := impactTimeFields(timeFields)
		for i, row := range pool {
			later := stampOf(row, fields) >= start
			switch {
			case sides[i] == economics.SideAffected && !later:
				sides[i] = economics.SideBaseline
			case sides[i] == economics.SideBaseline && later:
				sides[i] = economics.SidePeersAfter
			case sides[i] == economics.SideBaseline:
				sides[i] = economics.SidePeersBefore
			}
		}
	}
	return valuer.Estimate(pool, measure, hit.Slice, func(i int) economics.Side { return sides[i] })
}

func impactTimeFields(timeFields []string) []string {
	return append(append([]string{}, timeFields...), "ts", "timestamp", "date", "day")
}

// changeStart is the first moment of the changed part of a slice.
func changeStart(hit Pattern, pool []map[string]any, sides []economics.Side, measure string, timeFields []string) string {
	fields := impactTimeFields(timeFields)
	sums, counts := map[string]float64{}, map[string]float64{}
	for i, row := range pool {
		stamp := stampOf(row, fields)
		if sides[i] != economics.SideAffected || stamp == "" {
			continue
		}
		v, _ := measureValue(row, measure)
		sums[stamp] += v
		counts[stamp]++
	}
	stamps := make([]string, 0, len(sums))
	for stamp := range sums {
		stamps = append(stamps, stamp)
	}
	sort.Strings(stamps)
	if counts[hit.Onset] > 0 && len(stamps) > 0 && hit.Onset != stamps[0] {
		return hit.Onset
	}
	values := make([]float64, len(stamps))
	for i, stamp := range stamps {
		values[i] = sums[stamp] / counts[stamp]
	}
	if at := bestSplit(values); at > 0 {
		return stamps[at]
	}
	return ""
}
