// Package optimize solves small linear and integer programs and simulates stock
// and price policies. It computes a plan. It never carries one out.
package optimize

import (
	"context"
	"fmt"
	"math"
	"sort"
)

const (
	// MaxVariables and MaxConstraints bound the memory of one problem.
	MaxVariables   = 200
	MaxConstraints = 300
	// maxNodes bounds the search for whole numbers.
	maxNodes = 5000

	small     = 1e-9
	wholeness = 1e-6
)

// The outcomes of a solve. A feasible plan is the best one found before a limit
// was reached, and Gap says how much better another could be.
const (
	StatusOptimal    = "optimal"
	StatusFeasible   = "feasible"
	StatusInfeasible = "infeasible"
	StatusUnbounded  = "unbounded"
	StatusLimit      = "no_plan_before_the_limit"
)

// Variable is one decision. Low is zero unless it is set. A High of nil is no limit.
type Variable struct {
	Name      string   `json:"name"`
	Objective float64  `json:"objective"`
	Low       float64  `json:"low,omitempty"`
	High      *float64 `json:"high,omitempty"`
	Integer   bool     `json:"integer,omitempty"`
}

// Constraint is a weighted sum of variables compared with a value. Op is <=, >=,
// or =.
type Constraint struct {
	Name  string             `json:"name,omitempty"`
	Terms map[string]float64 `json:"terms"`
	Op    string             `json:"op"`
	Value float64            `json:"value"`
}

// Problem is a linear program, or an integer program when a variable is whole.
type Problem struct {
	Maximize    bool         `json:"maximize,omitempty"`
	Variables   []Variable   `json:"variables"`
	Constraints []Constraint `json:"constraints,omitempty"`
}

// Use is how close a plan comes to one constraint. A binding one has no slack.
type Use struct {
	Name    string  `json:"name"`
	Used    float64 `json:"used"`
	Limit   float64 `json:"limit"`
	Slack   float64 `json:"slack"`
	Binding bool    `json:"binding"`
}

// Solution is the plan, or the reason there is none.
type Solution struct {
	Status      string             `json:"status"`
	Objective   *float64           `json:"objective,omitempty"`
	Values      map[string]float64 `json:"values,omitempty"`
	Constraints []Use              `json:"constraints,omitempty"`
	Gap         float64            `json:"gap,omitempty"`
	Nodes       int                `json:"nodes,omitempty"`
}

// Solve finds the best plan. It checks the plan against every constraint before
// it returns one.
func Solve(ctx context.Context, p Problem) (Solution, error) {
	if err := p.check(); err != nil {
		return Solution{}, err
	}
	low, high := make([]float64, len(p.Variables)), make([]float64, len(p.Variables))
	whole := false
	for i, v := range p.Variables {
		low[i], high[i] = v.Low, math.Inf(1)
		if v.High != nil {
			high[i] = *v.High
		}
		if v.Integer {
			whole = true
			low[i], high[i] = math.Ceil(low[i]-wholeness), math.Floor(high[i]+wholeness)
		}
	}
	x, value, status, err := p.relax(ctx, low, high)
	if err != nil {
		return Solution{}, err
	}
	if status != StatusOptimal {
		return Solution{Status: status}, nil
	}
	if !whole {
		return p.solution(StatusOptimal, x, value, 0, 0)
	}
	return p.branch(ctx, low, high, x, value)
}

func (p Problem) check() error {
	if len(p.Variables) == 0 || len(p.Variables) > MaxVariables {
		return fmt.Errorf("the problem needs 1 to %d variables and has %d", MaxVariables, len(p.Variables))
	}
	if len(p.Constraints) > MaxConstraints {
		return fmt.Errorf("%d constraints are over the limit of %d", len(p.Constraints), MaxConstraints)
	}
	known := map[string]bool{}
	for _, v := range p.Variables {
		if v.Name == "" || known[v.Name] {
			return fmt.Errorf("every variable needs a name of its own: %q", v.Name)
		}
		known[v.Name] = true
		if !finite(v.Objective) || !finite(v.Low) || v.High != nil && math.IsNaN(*v.High) {
			return fmt.Errorf("variable %s has a value that is not a finite number", v.Name)
		}
	}
	for i, c := range p.Constraints {
		if c.Op != "<=" && c.Op != ">=" && c.Op != "=" {
			return fmt.Errorf("constraint %s has the operator %q: use <=, >=, or =", c.label(i), c.Op)
		}
		if len(c.Terms) == 0 || !finite(c.Value) {
			return fmt.Errorf("constraint %s needs terms and a finite value", c.label(i))
		}
		for name, weight := range c.Terms {
			if !known[name] {
				return fmt.Errorf("constraint %s names an unknown variable %q", c.label(i), name)
			}
			if !finite(weight) {
				return fmt.Errorf("constraint %s has a weight that is not a finite number", c.label(i))
			}
		}
	}
	return nil
}

func (c Constraint) label(i int) string {
	if c.Name != "" {
		return c.Name
	}
	return fmt.Sprintf("constraint %d", i+1)
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

type node struct {
	low, high []float64
	x         []float64
	value     float64
}

// branch searches for the best plan with whole numbers, most promising part first.
func (p Problem) branch(ctx context.Context, low, high, x []float64, value float64) (Solution, error) {
	sign := 1.0
	if p.Maximize {
		sign = -1
	}
	open := []node{{low, high, x, value}}
	var best []float64
	bestValue, nodes := math.Inf(1), 0
	bound := sign * value
	for len(open) > 0 && nodes < maxNodes && ctx.Err() == nil {
		// Smallest bound last, so it is taken first.
		sort.SliceStable(open, func(i, j int) bool { return sign*open[i].value > sign*open[j].value })
		at := open[len(open)-1]
		open = open[:len(open)-1]
		bound = sign * at.value
		if bound >= bestValue-small*(1+math.Abs(bestValue)) {
			bound, open = bestValue, nil
			break
		}
		nodes++
		split, worst := -1, wholeness
		for i, v := range p.Variables {
			if part := math.Abs(at.x[i] - math.Round(at.x[i])); v.Integer && part > worst {
				split, worst = i, part
			}
		}
		if split < 0 {
			got := p.rounded(at.x)
			if err := p.verify(got, low, high); err == nil && sign*p.objective(got) < bestValue {
				best, bestValue = got, sign*p.objective(got)
			}
			continue
		}
		for _, up := range []bool{false, true} {
			lo, hi := append([]float64{}, at.low...), append([]float64{}, at.high...)
			if up {
				lo[split] = math.Ceil(at.x[split])
			} else {
				hi[split] = math.Floor(at.x[split])
			}
			y, value, status, err := p.relax(ctx, lo, hi)
			if err != nil {
				if ctx.Err() != nil {
					open = append(open, at)
					break
				}
				return Solution{}, err
			}
			if status == StatusOptimal && sign*value < bestValue {
				open = append(open, node{lo, hi, y, value})
			}
		}
	}
	if best == nil {
		if len(open) > 0 || ctx.Err() != nil {
			return Solution{Status: StatusLimit, Nodes: nodes}, nil
		}
		return Solution{Status: StatusInfeasible, Nodes: nodes}, nil
	}
	if len(open) == 0 {
		return p.solution(StatusOptimal, best, sign*bestValue, 0, nodes)
	}
	for _, o := range open {
		bound = math.Min(bound, sign*o.value)
	}
	return p.solution(StatusFeasible, best, sign*bestValue, bestValue-bound, nodes)
}

func (p Problem) rounded(x []float64) []float64 {
	out := append([]float64{}, x...)
	for i, v := range p.Variables {
		if v.Integer {
			out[i] = math.Round(out[i])
		}
	}
	return out
}

func (p Problem) objective(x []float64) float64 {
	sum := 0.0
	for i, v := range p.Variables {
		sum += v.Objective * x[i]
	}
	return sum
}

func (p Problem) used(c Constraint, x []float64) (sum, size float64) {
	size = 1 + math.Abs(c.Value)
	for i, v := range p.Variables {
		if w := c.Terms[v.Name]; w != 0 {
			sum += w * x[i]
			size = math.Max(size, math.Abs(w*x[i]))
		}
	}
	return sum, size
}

// verify checks a plan against the problem as it was given.
func (p Problem) verify(x, low, high []float64) error {
	for i, v := range p.Variables {
		if slack := 1e-6 * (1 + math.Abs(x[i])); x[i] < low[i]-slack || x[i] > high[i]+slack {
			return fmt.Errorf("the plan breaks the limits of %s", v.Name)
		}
	}
	for i, c := range p.Constraints {
		used, size := p.used(c, x)
		over := used - c.Value
		if c.Op == "<=" && over > 1e-6*size || c.Op == ">=" && -over > 1e-6*size || c.Op == "=" && math.Abs(over) > 1e-6*size {
			return fmt.Errorf("the plan breaks %s", c.label(i))
		}
	}
	return nil
}

func (p Problem) solution(status string, x []float64, value, gap float64, nodes int) (Solution, error) {
	low, high := make([]float64, len(x)), make([]float64, len(x))
	for i, v := range p.Variables {
		low[i], high[i] = v.Low, math.Inf(1)
		if v.High != nil {
			high[i] = *v.High
		}
	}
	if err := p.verify(x, low, high); err != nil {
		return Solution{}, fmt.Errorf("the numbers in this problem are too far apart to solve exactly: %w", err)
	}
	value = round(value)
	out := Solution{Status: status, Objective: &value, Values: map[string]float64{}, Gap: round(gap), Nodes: nodes}
	for i, v := range p.Variables {
		out.Values[v.Name] = round(x[i])
	}
	for i, c := range p.Constraints {
		used, size := p.used(c, x)
		slack := c.Value - used
		if c.Op == ">=" {
			slack = -slack
		}
		out.Constraints = append(out.Constraints, Use{Name: c.label(i), Used: round(used), Limit: c.Value, Slack: round(slack), Binding: math.Abs(slack) <= 1e-6*size})
	}
	return out, nil
}

func round(v float64) float64 {
	if v = math.Round(v*1e6) / 1e6; v == 0 {
		return 0 // never minus zero
	}
	return v
}

// relax solves the problem without whole numbers, by the two-phase simplex method.
func (p Problem) relax(ctx context.Context, low, high []float64) ([]float64, float64, string, error) {
	n := len(p.Variables)
	type line struct {
		w  []float64
		op string
		b  float64
	}
	lines := []line{}
	for i := range p.Variables {
		if low[i] > high[i] {
			return nil, 0, StatusInfeasible, nil
		}
		if !math.IsInf(high[i], 1) {
			w := make([]float64, n)
			w[i] = 1
			lines = append(lines, line{w, "<=", high[i] - low[i]})
		}
	}
	for _, c := range p.Constraints {
		w, b, size := make([]float64, n), c.Value, 0.0
		for i, v := range p.Variables {
			w[i] = c.Terms[v.Name]
			b -= w[i] * low[i]
			size = math.Max(size, math.Abs(w[i]))
		}
		if size > 0 {
			for i := range w {
				w[i] /= size
			}
			b /= size
		}
		lines = append(lines, line{w, c.Op, b})
	}
	m := len(lines)
	extra, artificial := 0, 0
	for i := range lines {
		l := &lines[i]
		if l.b < 0 {
			for k := range l.w {
				l.w[k] = -l.w[k]
			}
			l.b = -l.b
			switch l.op {
			case "<=":
				l.op = ">="
			case ">=":
				l.op = "<="
			}
		}
		if l.op != "=" {
			extra++
		}
		if l.op != "<=" {
			artificial++
		}
	}
	t := &tableau{rows: make([][]float64, m), basis: make([]int, m), width: n + extra + artificial}
	slack, art := n, n+extra
	for i, l := range lines {
		row := make([]float64, t.width+1)
		copy(row, l.w)
		row[t.width] = l.b
		switch l.op {
		case "<=":
			row[slack], t.basis[i] = 1, slack
			slack++
		case ">=":
			row[slack] = -1
			slack++
			fallthrough
		default:
			row[art], t.basis[i] = 1, art
			art++
		}
		t.rows[i] = row
	}
	if artificial > 0 {
		cost := make([]float64, t.width)
		for j := n + extra; j < t.width; j++ {
			cost[j] = 1
		}
		t.price(cost)
		if _, err := t.pivot(ctx, t.width); err != nil {
			return nil, 0, "", err
		}
		size := 1.0
		for _, l := range lines {
			size = math.Max(size, math.Abs(l.b))
		}
		if -t.cost[t.width] > 1e-7*size {
			return nil, 0, StatusInfeasible, nil
		}
		t.dropArtificial(n + extra)
	}
	cost := make([]float64, t.width)
	for i, v := range p.Variables {
		cost[i] = v.Objective
		if p.Maximize {
			cost[i] = -v.Objective
		}
	}
	t.price(cost)
	bounded, err := t.pivot(ctx, n+extra)
	if err != nil {
		return nil, 0, "", err
	}
	if !bounded {
		return nil, 0, StatusUnbounded, nil
	}
	x := append([]float64{}, low...)
	for i, b := range t.basis {
		if b < n {
			x[b] += math.Max(0, t.rows[i][t.width])
		}
	}
	return x, p.objective(x), StatusOptimal, nil
}

// tableau is the working table of the simplex method. Its last column is the
// right-hand side, and cost is the reduced cost row.
type tableau struct {
	rows  [][]float64
	cost  []float64
	basis []int
	width int
}

func (t *tableau) price(cost []float64) {
	t.cost = append(append([]float64{}, cost...), 0)
	for i, b := range t.basis {
		if w := cost[b]; w != 0 {
			for j := range t.cost {
				t.cost[j] -= w * t.rows[i][j]
			}
		}
	}
}

// pivot improves the plan until nothing helps. It is not bounded when the plan can
// improve forever. Only the first `usable` columns may enter.
func (t *tableau) pivot(ctx context.Context, usable int) (bounded bool, err error) {
	limit := 200 * (len(t.rows) + t.width + 10)
	for step := 0; step < limit; step++ {
		if step%32 == 0 && ctx.Err() != nil {
			return false, ctx.Err()
		}
		// The steepest column is fast. The first one never cycles, so it takes over
		// when a problem needs many steps.
		enter, least := -1, -small
		for j := range usable {
			if t.cost[j] < least {
				enter, least = j, t.cost[j]
				if step > limit/2 {
					break
				}
			}
		}
		if enter < 0 {
			return true, nil
		}
		leave, ratio := -1, math.Inf(1)
		for i, row := range t.rows {
			if row[enter] <= small {
				continue
			}
			r := row[t.width] / row[enter]
			if r < ratio-1e-12 || r <= ratio+1e-12 && leave >= 0 && t.basis[i] < t.basis[leave] {
				leave, ratio = i, r
			}
		}
		if leave < 0 {
			return false, nil
		}
		t.enter(leave, enter)
	}
	return false, fmt.Errorf("the problem did not settle within its step limit")
}

func (t *tableau) enter(leave, enter int) {
	row := t.rows[leave]
	scale := row[enter]
	for j := range row {
		row[j] /= scale
	}
	row[enter] = 1
	clear := func(other []float64) {
		w := other[enter]
		if w == 0 {
			return
		}
		for j := range other {
			other[j] -= w * row[j]
		}
		other[enter] = 0
	}
	for i, other := range t.rows {
		if i != leave {
			clear(other)
		}
	}
	clear(t.cost)
	t.basis[leave] = enter
}

// dropArtificial takes the helper columns of the first phase out of the plan.
func (t *tableau) dropArtificial(from int) {
	rows, basis := t.rows[:0], t.basis[:0]
	for i := 0; i < len(t.rows); i++ {
		if t.basis[i] >= from {
			at := -1
			for j := range from {
				if math.Abs(t.rows[i][j]) > 1e-7 {
					at = j
					break
				}
			}
			if at < 0 {
				continue // the constraint repeats others
			}
			t.cost = make([]float64, t.width+1)
			t.enter(i, at)
		}
		rows, basis = append(rows, t.rows[i]), append(basis, t.basis[i])
	}
	t.rows, t.basis = rows, basis
}
