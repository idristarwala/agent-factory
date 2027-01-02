package affinity

import (
	"context"
	"fmt"
	"math"
	"sort"

	"github.com/idristarwala/agent-factory/internal/learning"
)

// GraphSpec asks which entities share more than chance allows.
type GraphSpec struct {
	// Entity is the column to link, such as customer_id or employee_id.
	Entity string `json:"entity"`
	// Shared are the columns whose values tie entities together, such as an
	// address, a card, a cashier, or a device.
	Shared []string `json:"shared"`
	// MinShared is the fewest values two entities must have in common.
	MinShared int `json:"min_shared,omitempty"`
	Limit     int `json:"limit,omitempty"`
}

// Link ties two entities. Expected is how many values they would share if each
// met its values at random, so popular values count for little.
type Link struct {
	A        string   `json:"a"`
	B        string   `json:"b"`
	Shared   int      `json:"shared"`
	Expected float64  `json:"expected"`
	Through  []string `json:"through"`
	PValue   float64  `json:"p_value"`
	Adjusted float64  `json:"adjusted_p"`
}

// Group is a set of entities that the links hold together. Density is the share
// of its possible links that exist: near one is a ring, near zero a chain.
type Group struct {
	Members []string `json:"members"`
	Size    int      `json:"size"`
	Links   int      `json:"links"`
	Density float64  `json:"density"`
	// Hub is the member with the most links.
	Hub string `json:"hub"`
}

// Graph is the network of entities.
type Graph struct {
	Groups   []Group  `json:"groups"`
	Links    []Link   `json:"links"`
	Entities int      `json:"entities"`
	Tested   int      `json:"tested"`
	Left     int      `json:"left_out,omitempty"`
	Notes    []string `json:"notes"`
}

// maxGroupListed bounds the members written out for one group.
const maxGroupListed = 50

// Connect links the entities that share unusually many values, and groups them.
func Connect(ctx context.Context, rows []map[string]any, spec GraphSpec) (Graph, error) {
	if spec.Entity == "" || len(spec.Shared) == 0 || len(spec.Shared) > 10 {
		return Graph{}, fmt.Errorf("an entity column and 1 to 10 shared columns are required")
	}
	if spec.MinShared == 0 {
		spec.MinShared = 1
	}
	if spec.MinShared < 1 {
		return Graph{}, fmt.Errorf("min_shared must be at least 1")
	}
	out := Graph{Groups: []Group{}, Links: []Link{}, Notes: []string{"a link means that two entities share more than chance allows; it does not say why"}}
	type tie struct {
		shared  int
		through map[string]bool
		mean    float64
	}
	ties := map[[2]string]*tie{}
	entities := map[string]bool{}
	degree := map[string]map[string]int{} // column, then entity: how many values it has
	values := map[string][][]string{}     // column: the entities of each value
	for _, col := range spec.Shared {
		if col == spec.Entity {
			return Graph{}, fmt.Errorf("the entity column cannot also be shared")
		}
		sets, names, err := gather(rows, col, spec.Entity)
		if err != nil {
			return Graph{}, err
		}
		degree[col] = map[string]int{}
		for _, set := range sets {
			who := make([]string, len(set))
			for i, at := range set {
				who[i] = names[at]
				entities[names[at]] = true
				degree[col][names[at]]++
			}
			values[col] = append(values[col], who)
		}
	}
	out.Entities = len(entities)
	if len(entities) < 2 {
		return out, fmt.Errorf("fewer than two values of %s share those columns", spec.Entity)
	}
	work := 0
	for _, col := range spec.Shared {
		for _, who := range values[col] {
			if ctx.Err() != nil {
				return Graph{}, ctx.Err()
			}
			// A value that a tenth of a large population has, such as a city, ties
			// nobody together. Counting it would also take far too many pairs.
			if len(who) > max(20, len(entities)/10) {
				out.Left++
				continue
			}
			for i, a := range who {
				for _, b := range who[i+1:] {
					if work++; work > maxPairs {
						return Graph{}, fmt.Errorf("the entities share too many values: use columns with more distinct values or fewer rows")
					}
					key := [2]string{a, b}
					if ties[key] == nil {
						ties[key] = &tie{through: map[string]bool{}}
					}
					ties[key].shared++
					ties[key].through[col] = true
				}
			}
		}
	}
	if out.Left > 0 {
		out.Notes = append(out.Notes, fmt.Sprintf("%d values that very many entities share were left out", out.Left))
	}
	// If each entity met its values at random, two of them would share the value v
	// with the chance degree*degree*size^2/total^2, roughly.
	squares, totals := map[string]float64{}, map[string]float64{}
	for _, col := range spec.Shared {
		for _, who := range values[col] {
			n := float64(len(who))
			totals[col] += n
			if len(who) <= max(20, len(entities)/10) {
				squares[col] += n * n
			}
		}
	}
	links := []Link{}
	for key, t := range ties {
		for _, col := range spec.Shared {
			t.mean += float64(degree[col][key[0]]) * float64(degree[col][key[1]]) * squares[col] / (totals[col] * totals[col])
		}
		if t.shared < spec.MinShared {
			continue
		}
		through := make([]string, 0, len(t.through))
		for col := range t.through {
			through = append(through, col)
		}
		sort.Strings(through)
		links = append(links, Link{A: key[0], B: key[1], Shared: t.shared, Expected: t.mean, Through: through, PValue: poissonTail(t.shared, t.mean)})
	}
	// Every pair could have been linked, so every pair counts as a test.
	out.Tested = len(entities) * (len(entities) - 1) / 2
	raw := make([]float64, len(links))
	for i := range links {
		raw[i] = links[i].PValue
	}
	kept := links[:0]
	for i, p := range learning.AdjustPValuesInFamily(raw, "benjamini_hochberg", out.Tested) {
		links[i].Adjusted = p
	}
	for _, l := range links {
		if l.Adjusted <= learning.DefaultAlpha {
			kept = append(kept, l)
		}
	}
	links = kept
	sort.Slice(links, func(i, j int) bool {
		if links[i].PValue != links[j].PValue {
			return links[i].PValue < links[j].PValue
		}
		if links[i].A != links[j].A {
			return links[i].A < links[j].A
		}
		return links[i].B < links[j].B
	})
	out.Groups = groups(links)
	limit := listed(spec.Limit)
	out.Links = links[:min(len(links), limit)]
	out.Groups = out.Groups[:min(len(out.Groups), limit)]
	return out, nil
}

// groups joins linked entities, largest and densest groups first.
func groups(links []Link) []Group {
	parent, degree := map[string]string{}, map[string]int{}
	var root func(string) string
	root = func(x string) string {
		if parent[x] == "" {
			parent[x] = x
		}
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	for _, l := range links {
		degree[l.A]++
		degree[l.B]++
		if a, b := root(l.A), root(l.B); a != b {
			parent[max(a, b)] = min(a, b)
		}
	}
	by := map[string]*Group{}
	for name := range degree {
		at := root(name)
		if by[at] == nil {
			by[at] = &Group{}
		}
		by[at].Members = append(by[at].Members, name)
	}
	for _, l := range links {
		by[root(l.A)].Links++
	}
	out := []Group{}
	for _, g := range by {
		sort.Strings(g.Members)
		g.Size, g.Hub = len(g.Members), g.Members[0]
		for _, m := range g.Members {
			if degree[m] > degree[g.Hub] {
				g.Hub = m
			}
		}
		g.Density = float64(g.Links) / (float64(g.Size) * float64(g.Size-1) / 2)
		g.Members = g.Members[:min(g.Size, maxGroupListed)]
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		if a, b := float64(out[i].Links)*out[i].Density, float64(out[j].Links)*out[j].Density; a != b {
			return a > b
		}
		return out[i].Members[0] < out[j].Members[0]
	})
	return out
}

// poissonTail is the chance of at least k events when mean are expected.
func poissonTail(k int, mean float64) float64 {
	if k <= 0 {
		return 1
	}
	if mean <= 0 {
		return 0
	}
	lg, _ := math.Lgamma(float64(k + 1))
	term := math.Exp(float64(k)*math.Log(mean) - mean - lg)
	sum := 0.0
	for i := k; i < k+10000; i++ {
		sum += term
		term *= mean / float64(i+1)
		if float64(i) > mean && term < sum*1e-15 {
			break
		}
	}
	return math.Min(1, sum)
}
