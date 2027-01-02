// Package affinity finds what goes together: items in one basket, and people,
// stores, or suppliers that share more than chance allows. What it reports are
// leads. A link between two customers is not proof of fraud.
package affinity

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/learning"
)

const (
	// MaxRows bounds the rows of one call, and maxPairs the work and memory.
	MaxRows  = 500_000
	maxPairs = 5_000_000
	// maxListed bounds how many rules or links come back.
	maxListed    = 200
	defaultLimit = 50
)

// RuleSpec asks which items are bought together.
type RuleSpec struct {
	Basket string `json:"basket"`
	Item   string `json:"item"`
	// MinSupport is the fewest baskets with all items of a rule.
	MinSupport int `json:"min_support,omitempty"`
	// MaxSize is how many items a rule can hold: 2, or 3.
	MaxSize int `json:"max_size,omitempty"`
	Limit   int `json:"limit,omitempty"`
}

// Rule says that baskets with If also hold Then, Lift times as often as they
// would by chance.
type Rule struct {
	If         []string `json:"if"`
	Then       string   `json:"then"`
	Baskets    int      `json:"baskets"`
	Support    float64  `json:"support"`
	Confidence float64  `json:"confidence"`
	Lift       float64  `json:"lift"`
	PValue     float64  `json:"p_value"`
	Adjusted   float64  `json:"adjusted_p"`
}

// Rules is the answer to a RuleSpec. Apart holds items that avoid each other,
// such as substitutes.
type Rules struct {
	Together []Rule `json:"together"`
	Apart    []Rule `json:"apart,omitempty"`
	Baskets  int    `json:"baskets"`
	Items    int    `json:"items"`
	// Tested counts every combination that was compared. The adjusted p-values pay
	// for all of them.
	Tested int `json:"tested"`
	Left   int `json:"left_out,omitempty"`
}

// Associate finds the pairs, and triples when asked, that appear together more or
// less often than chance. Each item counts once in a basket.
func Associate(ctx context.Context, rows []map[string]any, spec RuleSpec) (Rules, error) {
	if spec.Basket == "" || spec.Item == "" {
		return Rules{}, fmt.Errorf("basket and item columns are required")
	}
	if spec.MinSupport == 0 {
		spec.MinSupport = 5
	}
	if spec.MaxSize == 0 {
		spec.MaxSize = 2
	}
	if spec.MinSupport < 2 || spec.MaxSize < 2 || spec.MaxSize > 3 {
		return Rules{}, fmt.Errorf("min_support must be at least 2 and max_size 2 or 3")
	}
	sets, names, err := gather(rows, spec.Basket, spec.Item)
	if err != nil {
		return Rules{}, err
	}
	out := Rules{Together: []Rule{}, Baskets: len(sets), Items: len(names)}
	if len(sets) == 0 {
		return out, fmt.Errorf("no row has both %s and %s", spec.Basket, spec.Item)
	}
	single := make([]int, len(names))
	for _, set := range sets {
		for _, item := range set {
			single[item]++
		}
	}
	// An item in fewer baskets than the minimum cannot be part of a rule.
	for i, set := range sets {
		kept := set[:0]
		for _, item := range set {
			if single[item] >= spec.MinSupport {
				kept = append(kept, item)
			}
		}
		sets[i] = kept
	}
	pairs, err := count(ctx, sets, 2, nil)
	if err != nil {
		return Rules{}, err
	}
	n := float64(len(sets))
	var found []Rule
	frequent := map[[3]int]bool{}
	for a := range names {
		for b := a + 1; b < len(names); b++ {
			if single[a] < spec.MinSupport || single[b] < spec.MinSupport {
				continue
			}
			both := pairs[[3]int{a, b, -1}]
			expected := float64(single[a]) * float64(single[b]) / n
			if both < spec.MinSupport && expected < float64(spec.MinSupport) {
				continue
			}
			out.Tested++
			if both >= spec.MinSupport {
				frequent[[3]int{a, b, -1}] = true
			}
			// The rule reads from the rarer item, which says more about the other.
			from, to := a, b
			if single[a] > single[b] {
				from, to = b, a
			}
			found = append(found, rule([]string{names[from]}, names[to], both, single[from], single[to], len(sets)))
		}
	}
	if spec.MaxSize == 3 {
		triples, err := count(ctx, sets, 3, frequent)
		if err != nil {
			return Rules{}, err
		}
		for key, all := range triples {
			if all < spec.MinSupport {
				continue
			}
			out.Tested++
			// The pair against the third item, for the split with the least lift. The
			// other splits look strong whenever two of the three already go together.
			best := Rule{Lift: math.Inf(1)}
			for k := range 3 {
				x, y, z := key[(k+1)%3], key[(k+2)%3], key[k]
				pair := [3]int{min(x, y), max(x, y), -1}
				got := rule([]string{names[x], names[y]}, names[z], all, pairs[pair], single[z], len(sets))
				if got.Lift < best.Lift {
					best = got
				}
			}
			sort.Strings(best.If)
			found = append(found, best)
		}
	}
	adjust(found, out.Tested)
	sort.Slice(found, func(i, j int) bool {
		if found[i].PValue != found[j].PValue {
			return found[i].PValue < found[j].PValue
		}
		return strings.Join(found[i].If, "\x00")+"\x00"+found[i].Then < strings.Join(found[j].If, "\x00")+"\x00"+found[j].Then
	})
	limit := listed(spec.Limit)
	for _, r := range found {
		if r.Adjusted > learning.DefaultAlpha {
			continue
		}
		into := &out.Together
		if r.Lift < 1 {
			into = &out.Apart
		}
		if len(*into) >= limit {
			out.Left++
			continue
		}
		*into = append(*into, r)
	}
	return out, nil
}

func listed(limit int) int {
	if limit <= 0 {
		return defaultLimit
	}
	return min(limit, maxListed)
}

// gather lists the distinct items of every basket, as numbers.
func gather(rows []map[string]any, basket, item string) ([][]int, []string, error) {
	if len(rows) > MaxRows {
		return nil, nil, fmt.Errorf("%d rows are over the limit of %d", len(rows), MaxRows)
	}
	known := map[string]bool{}
	for _, row := range rows {
		if text(row[basket]) != "" && text(row[item]) != "" {
			known[text(row[item])] = true
		}
	}
	names := make([]string, 0, len(known))
	for name := range known {
		names = append(names, name)
	}
	sort.Strings(names)
	number := make(map[string]int, len(names))
	for i, name := range names {
		number[name] = i
	}
	at := map[string]int{}
	var sets []map[int]bool
	for _, row := range rows {
		b, i := text(row[basket]), text(row[item])
		if b == "" || i == "" {
			continue
		}
		k, ok := at[b]
		if !ok {
			k = len(sets)
			at[b] = k
			sets = append(sets, map[int]bool{})
		}
		sets[k][number[i]] = true
	}
	out := make([][]int, len(sets))
	for k, set := range sets {
		for i := range set {
			out[k] = append(out[k], i)
		}
		sort.Ints(out[k])
	}
	return out, names, nil
}

// count adds up how many baskets hold each pair or triple. Triples are only
// counted when all their pairs are frequent.
func count(ctx context.Context, sets [][]int, size int, frequent map[[3]int]bool) (map[[3]int]int, error) {
	out := map[[3]int]int{}
	work := 0
	for k, set := range sets {
		if k%256 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		for i, a := range set {
			for j := i + 1; j < len(set); j++ {
				b := set[j]
				if size == 2 {
					out[[3]int{a, b, -1}]++
					work++
					continue
				}
				if !frequent[[3]int{a, b, -1}] {
					continue
				}
				for _, c := range set[j+1:] {
					work++
					if frequent[[3]int{a, c, -1}] && frequent[[3]int{b, c, -1}] {
						out[[3]int{a, b, c}]++
					}
				}
			}
			if work > maxPairs {
				return nil, fmt.Errorf("the baskets hold too many combinations: raise min_support, group the items, or use fewer rows")
			}
		}
	}
	return out, nil
}

func rule(from []string, to string, both, ifs, thens, n int) Rule {
	r := Rule{If: from, Then: to, Baskets: both, Support: float64(both) / float64(n), PValue: 1}
	if ifs > 0 && thens > 0 {
		r.Confidence = float64(both) / float64(ifs)
		r.Lift = r.Confidence * float64(n) / float64(thens)
		r.PValue = togetherPValue(both, ifs, thens, n)
	}
	return r
}

func adjust(rules []Rule, tested int) {
	raw := make([]float64, len(rules))
	for i := range rules {
		raw[i] = rules[i].PValue
	}
	// The same baskets stand behind many rules, so the tests depend on each other.
	for i, p := range learning.AdjustPValuesInFamily(raw, "benjamini_yekutieli", tested) {
		rules[i].Adjusted = p
	}
}

// togetherPValue is Fisher's exact test, two-sided by doubling the smaller tail.
func togetherPValue(both, a, b, n int) float64 {
	low, high := max(0, a+b-n), min(a, b)
	if low == high {
		return 1
	}
	log := func(k int) float64 {
		return choose(a, k) + choose(n-a, b-k) - choose(n, b)
	}
	tail := func(from, step, end int) float64 {
		sum := 0.0
		for k := from; k != end+step; k += step {
			part := math.Exp(log(k))
			sum += part
			if part < sum*1e-14 && math.Abs(float64(k)-float64(a)*float64(b)/float64(n)) > 1 {
				break
			}
		}
		return sum
	}
	return math.Min(1, 2*math.Min(tail(both, 1, high), tail(both, -1, low)))
}

func choose(n, k int) float64 {
	if k < 0 || k > n {
		return math.Inf(-1)
	}
	a, _ := math.Lgamma(float64(n + 1))
	b, _ := math.Lgamma(float64(k + 1))
	c, _ := math.Lgamma(float64(n - k + 1))
	return a - b - c
}

func text(v any) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}
