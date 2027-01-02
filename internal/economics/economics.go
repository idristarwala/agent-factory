// Package economics turns units, prices, and costs into money. It holds the
// formulas that grade a finished run and that weigh a finding while a run is
// going, and it reads only the rows it is given. It knows nothing about answers.
package economics

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
)

// StockoutCost is the margin lost on unmet units plus the penalty of each event.
func StockoutCost(unmet, events, marginPerUnit, penaltyPerEvent float64) float64 {
	return unmet*marginPerUnit + events*penaltyPerEvent
}

// CarryingCost is what it costs to hold units for a number of days.
func CarryingCost(units, unitCost, annualRate, days float64) float64 {
	return units * unitCost * annualRate * (days / 365.0)
}

// LaborCost is the cost of working hours.
func LaborCost(hours, hourly float64) float64 { return hours * hourly }

// The roles a column can play in unit economics.
const (
	RoleUnits        = "units"
	RoleUnitPrice    = "unit_price"
	RoleUnitCost     = "unit_cost"
	RoleUnitMargin   = "unit_margin"
	RoleRevenue      = "revenue"
	RoleMargin       = "margin"
	RoleMarginRate   = "margin_rate"
	RoleCostOfGoods  = "cost_of_goods"
	RoleUnmetUnits   = "unmet_units"
	RoleStockout     = "stockout"
	RoleOnHand       = "on_hand"
	RoleLostUnits    = "lost_units"
	RoleReturned     = "returned_units"
	RoleLaborHours   = "labor_hours"
	RoleLaborMinutes = "labor_minutes"
	RoleWage         = "hourly_wage"
	RoleExpense      = "expense"
	RoleCarryingRate = "annual_carrying_rate"
	RoleHoldingDays  = "holding_days"
	RolePenalty      = "stockout_penalty_per_event"
)

const (
	// immaterialShare is the share of the gross margin in the data below which a
	// finding does not matter, when the caller sets no amount.
	immaterialShare = 0.001
	// impactMinRows is the fewest rows on each side that give an interval.
	impactMinRows = 3
	// impactMinFilled is the share of rows that must carry every input. The rest
	// would otherwise be guessed.
	impactMinFilled = 0.8
)

// Economics is what the caller knows about the money in the data. All of it is
// optional. Columns names the column for a role when its own name does not say so,
// and Rates gives a value for a role that no column holds.
type Economics struct {
	Currency    string             `json:"currency,omitempty"`
	Columns     map[string]string  `json:"columns,omitempty"`
	Rates       map[string]float64 `json:"rates,omitempty"`
	MinMaterial float64            `json:"min_material,omitempty"`
}

// Validate refuses unknown roles and rates that are not usable numbers.
func (e Economics) Validate() error {
	known := map[string]bool{}
	for _, role := range []string{RoleUnits, RoleUnitPrice, RoleUnitCost, RoleUnitMargin, RoleRevenue, RoleMargin, RoleMarginRate, RoleCostOfGoods,
		RoleUnmetUnits, RoleStockout, RoleOnHand, RoleLostUnits, RoleReturned, RoleLaborHours, RoleLaborMinutes, RoleWage, RoleExpense,
		RoleCarryingRate, RoleHoldingDays, RolePenalty} {
		known[role] = true
	}
	for role := range e.Columns {
		if !known[role] {
			return fmt.Errorf("economics names an unknown role %q", role)
		}
	}
	for role, rate := range e.Rates {
		if !known[role] {
			return fmt.Errorf("economics names an unknown role %q", role)
		}
		if math.IsNaN(rate) || math.IsInf(rate, 0) || rate < 0 {
			return fmt.Errorf("the rate for %s is negative or invalid", role)
		}
	}
	if math.IsNaN(e.MinMaterial) || math.IsInf(e.MinMaterial, 0) || e.MinMaterial < 0 {
		return fmt.Errorf("min_material is negative or invalid")
	}
	return nil
}

// Amount is a change in profit over the rows that were looked at. A loss is
// negative. Low and High are a 95% interval, and RiskAdjusted is the end of it
// nearest to zero: what the data supports even if luck helped the finding.
type Amount struct {
	Expected     float64 `json:"expected"`
	Low          float64 `json:"low"`
	High         float64 `json:"high"`
	RiskAdjusted float64 `json:"risk_adjusted"`
}

// Impact says what a finding is worth. Amount is nil when that is not known, and
// Reason and Missing then say why. An unknown impact is never reported as zero.
type Impact struct {
	Amount   *Amount `json:"amount,omitempty"`
	Currency string  `json:"currency,omitempty"`
	// Material is false when the amount could be nothing, or is too small to act on.
	Material bool `json:"material"`
	// UnprofitableLift marks sales that went up while the margin went down.
	UnprofitableLift bool     `json:"unprofitable_lift,omitempty"`
	Basis            string   `json:"basis,omitempty"`
	Inputs           []string `json:"inputs,omitempty"`
	Rows             int      `json:"rows,omitempty"`
	Reason           string   `json:"reason,omitempty"`
	Missing          []string `json:"missing,omitempty"`
}

// Known reports whether the impact could be estimated.
func (i *Impact) Known() bool { return i != nil && i.Amount != nil }

// Unknown is an impact nobody can put a number on, and why.
func Unknown(reason string, missing ...string) *Impact {
	return &Impact{Reason: "impact unknown: " + reason, Missing: missing}
}

func (i *Impact) bucket() int {
	switch {
	case !i.Known():
		return 1
	case i.Material:
		return 0
	default:
		return 2
	}
}

func (i *Impact) stake() float64 {
	if !i.Known() {
		return 0
	}
	if i.UnprofitableLift {
		return i.Amount.RiskAdjusted
	}
	return math.Abs(i.Amount.RiskAdjusted)
}

// Compare orders two findings by what is at stake. It is negative when a matters
// more, and zero when the money does not decide. Findings that matter come first,
// then those with an unknown impact, then those known not to matter. A lift that
// loses margin ranks below every lift that earns some.
func Compare(a, b *Impact) int {
	if x, y := a.bucket(), b.bucket(); x != y {
		return x - y
	}
	switch x, y := a.stake(), b.stake(); {
	case x > y:
		return -1
	case x < y:
		return 1
	}
	return 0
}

// Side says which part of a comparison a row belongs to.
type Side int

// The sides of a comparison. Peers are the other rows before and after a change,
// and take out the movement that everything shares.
const (
	SideNone Side = iota
	SideAffected
	SideBaseline
	SidePeersBefore
	SidePeersAfter
)

// Valuer puts a value on findings in one set of records. It reads only those
// records and the economics it was given. It is safe for concurrent use.
type Valuer struct {
	econ   Economics
	tables []*lookupTable

	mu     sync.Mutex
	worth  map[string]*worth
	cols   map[string]string
	shared map[string][][]string
}

type lookupTable struct {
	name  string
	cols  map[string]bool
	roles map[string]string
	rows  []map[string]any
	index map[string]map[string]map[string]any
}

// worth is the profit that each row of a pool stands for.
type worth struct {
	// pool is kept so that its address stays its own while it is the cache key.
	pool    []map[string]any
	keys    map[string]keyCodes
	values  []float64
	ok      []bool
	measure []float64
	basis   string
	inputs  []string
	missing []string
	lift    bool
	scale   float64
}

// NewValuer reads the tables in the records. Rows name their table in "table".
func NewValuer(records []map[string]any, econ Economics) *Valuer {
	tables := map[string][]map[string]any{}
	for _, row := range records {
		name := text(row["table"])
		tables[name] = append(tables[name], row)
	}
	return NewTableValuer(tables, econ)
}

// NewTableValuer is NewValuer for rows that are already split by table.
func NewTableValuer(tables map[string][]map[string]any, econ Economics) *Valuer {
	v := &Valuer{econ: econ, worth: map[string]*worth{}, cols: map[string]string{}, shared: map[string][][]string{}}
	for _, name := range sortedKeys(tables) {
		t := &lookupTable{name: name, rows: tables[name], cols: map[string]bool{}, roles: map[string]string{}, index: map[string]map[string]map[string]any{}}
		for _, row := range t.rows {
			for col := range row {
				t.cols[col] = true
			}
		}
		v.tables = append(v.tables, t)
		for _, col := range sortedKeys(t.cols) {
			if role := v.roleOf(col); role != "" && t.roles[role] == "" {
				t.roles[role] = col
			}
		}
	}
	return v
}

// Estimate values the difference between the affected rows of a pool and its
// baseline. slice holds the columns that name the affected rows.
func (v *Valuer) Estimate(pool []map[string]any, measure string, slice map[string]any, side func(int) Side) *Impact {
	if v == nil || len(pool) == 0 {
		return Unknown("there are no rows to value")
	}
	role := v.roleOf(measure)
	if role == "" {
		return Unknown(fmt.Sprintf("nothing says what one unit of %q is worth", measure), "a money value for "+measure)
	}
	w := v.worthOf(pool, measure, role)
	if len(w.missing) > 0 {
		return Unknown("the data has no "+strings.Join(w.missing, " or "), w.missing...)
	}
	groups := map[Side][]int{}
	filled := map[Side]int{}
	for i := range pool {
		at := side(i)
		if at == SideNone {
			continue
		}
		filled[at]++
		if w.ok[i] {
			groups[at] = append(groups[at], i)
		}
	}
	for _, at := range []Side{SideAffected, SideBaseline} {
		if len(groups[at]) < impactMinRows {
			return Unknown("there are too few rows to compare")
		}
		if float64(len(groups[at])) < impactMinFilled*float64(filled[at]) {
			return Unknown(fmt.Sprintf("%d of %d rows lack an input", filled[at]-len(groups[at]), filled[at]), w.inputs...)
		}
	}
	values := w.values
	if other := otherProducts(pool, groups, slice); other != "" {
		switch role {
		case RoleUnitPrice, RoleUnitCost, RoleUnitMargin, RoleMarginRate:
			return Unknown(fmt.Sprintf("the %s of another %s says nothing about this one; compare it with its own past", measure, other))
		}
		values = w.atOwnWorth(groups[SideAffected])
	}
	gain, spread := w.excess(values, groups, slice)
	// Rows without every input are taken to be like the ones that have them.
	grow := float64(filled[SideAffected]) / float64(len(groups[SideAffected]))
	amount := Amount{Expected: gain * grow, Low: (gain - spread) * grow, High: (gain + spread) * grow}
	switch {
	case amount.Low > 0:
		amount.RiskAdjusted = amount.Low
	case amount.High < 0:
		amount.RiskAdjusted = amount.High
	}
	out := &Impact{Amount: &amount, Currency: v.currency(pool[groups[SideAffected][0]], measure), Basis: w.basis, Inputs: w.inputs, Rows: filled[SideAffected]}
	floor := v.econ.MinMaterial
	if floor == 0 {
		floor = immaterialShare * w.scale
	}
	out.Material = amount.RiskAdjusted != 0 && math.Abs(amount.RiskAdjusted) >= floor
	if w.lift && amount.Expected < 0 {
		more, _ := w.excess(w.measure, groups, slice)
		out.UnprofitableLift = more > 0
	}
	amount.Expected, amount.Low, amount.High, amount.RiskAdjusted = round4(amount.Expected), round4(amount.Low), round4(amount.High), round4(amount.RiskAdjusted)
	return out
}

// otherProducts names the column when the baseline is about other goods. A dear
// product earns more than a cheap one on any day, and that is not an effect.
func otherProducts(pool []map[string]any, groups map[Side][]int, slice map[string]any) string {
	for _, col := range sortedKeys(slice) {
		if !productLike(col) {
			continue
		}
		own := text(pool[groups[SideAffected][0]][col])
		for _, i := range groups[SideBaseline] {
			if text(pool[i][col]) != own {
				return col
			}
		}
	}
	return ""
}

// atOwnWorth values every row at what one unit of the affected goods is worth, so
// that only the difference in quantity counts.
func (w *worth) atOwnWorth(affected []int) []float64 {
	var worth, units float64
	for _, i := range affected {
		worth, units = worth+w.values[i], units+w.measure[i]
	}
	each := 0.0
	if units != 0 {
		each = worth / units
	}
	out := make([]float64, len(w.measure))
	for i, m := range w.measure {
		out[i] = m * each
	}
	return out
}

// excess is the total the affected rows have above their baseline, and half the
// width of its 95% interval. Rows are compared within the same store, product, or
// other key when both sides have enough of them, so that a different mix of goods
// does not count as an effect.
func (w *worth) excess(values []float64, groups map[Side][]int, slice map[string]any) (total, half float64) {
	in, base := groups[SideAffected], groups[SideBaseline]
	ratio, ratioVar := peerRatio(values, groups, w.keys[""])
	best := stratify(values, in, base, w.keys[""])
	for _, col := range sortedKeys(w.keys) {
		if _, used := slice[col]; used || col == "" {
			continue
		}
		got := stratify(values, in, base, w.keys[col])
		if got.covered >= len(in) && got.noise() < best.noise() {
			best = got
		}
	}
	var expected, variance float64
	for _, s := range best.strata {
		n, m := float64(s.in.n), float64(s.base.n)
		total += s.in.sum
		expected += n * s.base.sum / m
		variance += n*best.inVar + n*n*ratio*ratio*best.baseVar/m
	}
	total -= ratio * expected
	variance += expected * expected * ratioVar
	df := float64(min(len(in), len(base)) - len(best.strata))
	return total, tCritical(math.Max(df, 2)) * math.Sqrt(variance)
}

// peerRatio is how much the other rows moved between the two periods.
func peerRatio(values []float64, groups map[Side][]int, one keyCodes) (ratio, variance float64) {
	before, after := groups[SidePeersBefore], groups[SidePeersAfter]
	if len(before) < 2*impactMinRows || len(after) < 2*impactMinRows {
		return 1, 0
	}
	b, a := summarize(values, before), summarize(values, after)
	if b.mean() <= 0 || a.mean() <= 0 {
		return 1, 0
	}
	ratio = a.mean() / b.mean()
	spread := func(s summary, at []int) float64 {
		wider := togetherness(values, at, one, func(int) (float64, bool) { return s.mean(), true })
		return s.variance() * wider / float64(s.n) / (s.mean() * s.mean())
	}
	rel := spread(b, before) + spread(a, after)
	return ratio, ratio * ratio * rel
}

type summary struct {
	n       int
	sum, sq float64
}

func (s *summary) add(x float64) { s.n++; s.sum += x; s.sq += x * x }
func (s summary) mean() float64  { return s.sum / float64(s.n) }
func (s summary) squares() float64 {
	if s.n == 0 {
		return 0
	}
	return math.Max(0, s.sq-s.sum*s.sum/float64(s.n))
}
func (s summary) variance() float64 { return s.squares() / math.Max(1, float64(s.n-1)) }

func summarize(values []float64, at []int) summary {
	var s summary
	for _, i := range at {
		s.add(values[i])
	}
	return s
}

type stratum struct{ in, base summary }

type stratification struct {
	strata         []*stratum
	covered        int
	inVar, baseVar float64
}

func (s stratification) noise() float64 { return s.inVar + s.baseVar }

// keyCodes numbers the values of one key column, so that grouping is cheap.
type keyCodes struct {
	of []int
	n  int
}

func codesFor(pool []map[string]any, col string) keyCodes {
	out := keyCodes{of: make([]int, len(pool))}
	seen := map[string]int{}
	for i, row := range pool {
		name := text(row[col])
		at, ok := seen[name]
		if !ok {
			at = len(seen)
			seen[name] = at
		}
		out.of[i] = at
	}
	out.n = len(seen)
	return out
}

// stratify compares like with like. Only strata that have baseline rows count.
func stratify(values []float64, in, base []int, keys keyCodes) stratification {
	all := make([]stratum, keys.n)
	for _, i := range in {
		all[keys.of[i]].in.add(values[i])
	}
	for _, i := range base {
		all[keys.of[i]].base.add(values[i])
	}
	out := stratification{}
	var inSq, baseSq float64
	inN, baseN := 0, 0
	for k := range all {
		s := &all[k]
		if s.in.n == 0 || s.base.n == 0 {
			continue
		}
		out.strata = append(out.strata, s)
		inSq, baseSq = inSq+s.in.squares(), baseSq+s.base.squares()
		inN, baseN = inN+s.in.n, baseN+s.base.n
	}
	kept := len(out.strata)
	if inN <= kept || baseN <= kept {
		// One row for each key leaves nothing to tell the noise from.
		return out
	}
	out.covered = inN
	out.inVar = inSq / float64(inN-kept) * togetherness(values, in, keys, func(k int) (float64, bool) {
		return all[k].in.mean(), all[k].base.n > 0
	})
	out.baseVar = baseSq / float64(baseN-kept) * togetherness(values, base, keys, func(k int) (float64, bool) {
		return all[k].base.mean(), all[k].in.n > 0
	})
	return out
}

// togetherness is how much wider an interval must be because neighbouring rows
// of one key resemble each other. Related rows say less than the same number of
// unrelated ones.
func togetherness(values []float64, at []int, keys keyCodes, mean func(int) (float64, bool)) float64 {
	last, seen := make([]float64, keys.n), make([]bool, keys.n)
	var cross, square float64
	for _, i := range at {
		k := keys.of[i]
		level, ok := mean(k)
		if !ok {
			continue
		}
		r := values[i] - level
		square += r * r
		if seen[k] {
			cross += r * last[k]
		}
		last[k], seen[k] = r, true
	}
	if square == 0 || len(at) < 2*impactMinRows {
		return 1
	}
	r := math.Min(cross/square, 0.95)
	if r <= 0 {
		return 1
	}
	return math.Min((1+r)/(1-r), float64(len(at))/impactMinRows)
}

// tCritical is the two-sided 95% point of Student's t.
func tCritical(df float64) float64 {
	const z = 1.959963984540054
	z3, z5, z7 := z*z*z, z*z*z*z*z, z*z*z*z*z*z*z
	return z + (z3+z)/(4*df) + (5*z5+16*z3+3*z)/(96*df*df) + (3*z7+19*z5+17*z3-15*z)/(384*df*df*df)
}

// worthOf works out the profit behind each row once for each pool and measure.
func (v *Valuer) worthOf(pool []map[string]any, measure, role string) *worth {
	v.mu.Lock()
	defer v.mu.Unlock()
	key := fmt.Sprintf("%p|%d|%s", &pool[0], len(pool), measure)
	if got := v.worth[key]; got != nil {
		return got
	}
	w := &worth{pool: pool, keys: map[string]keyCodes{"": {of: make([]int, len(pool)), n: 1}}, values: make([]float64, len(pool)), ok: make([]bool, len(pool)), measure: make([]float64, len(pool))}
	used, lacking := map[string]bool{}, map[string]int{}
	for _, col := range keyColumns(pool[0]) {
		w.keys[col] = codesFor(pool, col)
	}
	value := v.formula(pool, role, w)
	carry := 0
	for i, row := range pool {
		m, ok := number(row[measure])
		if !ok {
			continue
		}
		carry++
		w.measure[i] = m
		got := &inputs{v: v, row: row, used: used}
		got.have(role, measure, m)
		x, ok := value(got)
		if !ok {
			for _, name := range got.missing {
				lacking[name]++
			}
			continue
		}
		w.values[i], w.ok[i] = x, true
		if margin, ok := grossMargin(got); ok {
			w.scale += math.Abs(margin)
		}
	}
	valued := 0
	for _, ok := range w.ok {
		if ok {
			valued++
		}
	}
	if valued == 0 {
		w.missing = sortedKeys(lacking)
		if len(w.missing) == 0 {
			w.missing = []string{"number in " + measure}
		}
	}
	w.inputs = sortedKeys(used)
	// A query writes a new pool for each finding, so old ones are let go.
	if len(v.worth) > 64 {
		v.worth = map[string]*worth{}
	}
	v.worth[key] = w
	return w
}

// formula picks how a measure turns into profit.
func (v *Valuer) formula(pool []map[string]any, role string, w *worth) func(*inputs) (float64, bool) {
	switch role {
	case RoleUnits, RoleRevenue, RoleMargin, RoleUnitPrice, RoleUnitCost, RoleUnitMargin, RoleMarginRate, RoleCostOfGoods:
		w.basis, w.lift = "gross margin", role == RoleUnits || role == RoleRevenue
		return grossMargin
	case RoleUnmetUnits:
		w.basis = "margin lost on unmet units"
		return func(in *inputs) (float64, bool) {
			units, _ := in.get(RoleUnmetUnits)
			margin, ok := unitMargin(in)
			if !ok {
				return 0, false
			}
			events := 0.0
			if units > 0 {
				events = 1
			}
			penalty, _ := in.optional(RolePenalty)
			return -StockoutCost(math.Max(units, 0), events, margin, penalty), true
		}
	case RoleStockout:
		w.basis = "margin lost on usual sales while out of stock"
		usual := v.usualUnits(pool)
		return func(in *inputs) (float64, bool) {
			events, _ := in.get(RoleStockout)
			margin, ok := unitMargin(in)
			units, sold := usual(in.row)
			if !sold {
				in.lack(RoleUnits)
			}
			if !ok || !sold {
				return 0, false
			}
			penalty, _ := in.optional(RolePenalty)
			return -StockoutCost(events*units, events, margin, penalty), true
		}
	case RoleOnHand:
		w.basis = "cost of carrying stock"
		return func(in *inputs) (float64, bool) {
			units, _ := in.get(RoleOnHand)
			cost, a := in.get(RoleUnitCost)
			rate, b := in.get(RoleCarryingRate)
			days, c := in.get(RoleHoldingDays)
			return -CarryingCost(math.Max(units, 0), cost, rate, days), a && b && c
		}
	case RoleLostUnits:
		w.basis = "cost of lost goods"
		return func(in *inputs) (float64, bool) {
			units, _ := in.get(RoleLostUnits)
			cost, ok := in.get(RoleUnitCost)
			return -units * cost, ok
		}
	case RoleReturned:
		w.basis = "margin given back on returns"
		return func(in *inputs) (float64, bool) {
			units, _ := in.get(RoleReturned)
			margin, ok := unitMargin(in)
			return -units * margin, ok
		}
	case RoleLaborHours, RoleLaborMinutes:
		w.basis = "labor cost"
		return func(in *inputs) (float64, bool) {
			hours, _ := in.get(role)
			if role == RoleLaborMinutes {
				hours /= 60
			}
			wage, ok := in.get(RoleWage)
			return -LaborCost(hours, wage), ok
		}
	case RoleExpense:
		w.basis = "money spent"
		return func(in *inputs) (float64, bool) {
			spent, _ := in.get(RoleExpense)
			return -spent, true
		}
	}
	w.basis = role
	return func(in *inputs) (float64, bool) {
		in.lack("a formula for " + role)
		return 0, false
	}
}

// usualUnits is how much a row sells when it is in stock, for the same store,
// product, or other key when there are such rows.
func (v *Valuer) usualUnits(pool []map[string]any) func(map[string]any) (float64, bool) {
	all, byKey := summary{}, map[string]*summary{}
	name := func(row map[string]any) string {
		parts := []string{}
		for _, col := range keyColumns(row) {
			parts = append(parts, text(row[col]))
		}
		return strings.Join(parts, "\x00")
	}
	for _, row := range pool {
		in := &inputs{v: v, row: row, used: map[string]bool{}}
		out, ok := in.get(RoleStockout)
		units, sold := in.get(RoleUnits)
		if !ok || !sold || out != 0 {
			continue
		}
		all.add(units)
		key := name(row)
		if byKey[key] == nil {
			byKey[key] = &summary{}
		}
		byKey[key].add(units)
	}
	return func(row map[string]any) (float64, bool) {
		if s := byKey[name(row)]; s != nil {
			return s.mean(), true
		}
		if all.n == 0 {
			return 0, false
		}
		return all.mean(), true
	}
}

func unitMargin(in *inputs) (float64, bool) {
	if margin, ok := in.optional(RoleUnitMargin); ok {
		return margin, true
	}
	price, a := in.optional(RoleUnitPrice)
	cost, b := in.optional(RoleUnitCost)
	if a && b {
		return price - cost, true
	}
	if rate, ok := in.optional(RoleMarginRate); ok && a {
		return price * share(rate), true
	}
	if !a {
		in.lack(RoleUnitPrice)
	}
	if !b {
		in.lack(RoleUnitCost)
	}
	return 0, false
}

func grossMargin(in *inputs) (float64, bool) {
	if margin, ok := in.optional(RoleMargin); ok {
		return margin, true
	}
	units, sold := in.optional(RoleUnits)
	revenue, earned := in.optional(RoleRevenue)
	if earned {
		if goods, ok := in.optional(RoleCostOfGoods); ok {
			return revenue - goods, true
		}
		if cost, ok := in.optional(RoleUnitCost); ok && sold {
			return revenue - units*cost, true
		}
		if rate, ok := in.optional(RoleMarginRate); ok {
			return revenue * share(rate), true
		}
	}
	if !sold {
		if !earned {
			in.lack(RoleUnits)
		}
		in.lack(RoleUnitCost)
		return 0, false
	}
	margin, ok := unitMargin(in)
	return units * margin, ok
}

// share reads 35 and 0.35 as the same percentage.
func share(rate float64) float64 {
	if math.Abs(rate) > 1 {
		return rate / 100
	}
	return rate
}

// inputs reads the roles of one row: from the row itself, then from a table that
// describes it, then from the rates the caller gave.
type inputs struct {
	v       *Valuer
	row     map[string]any
	used    map[string]bool
	fixed   map[string]float64
	missing []string
}

func (in *inputs) have(role, col string, value float64) {
	in.fixed = map[string]float64{role: value}
	in.used[col] = true
}

func (in *inputs) lack(role string) { in.missing = append(in.missing, role) }

func (in *inputs) get(role string) (float64, bool) {
	got, ok := in.optional(role)
	if !ok {
		in.lack(role)
	}
	return got, ok
}

func (in *inputs) optional(role string) (float64, bool) {
	if got, ok := in.fixed[role]; ok {
		return got, true
	}
	if col := in.v.columnFor(in.row, role); col != "" {
		if got, ok := number(in.row[col]); ok {
			in.used[col] = true
			return got, true
		}
	}
	for _, t := range in.v.tables {
		col := t.roles[role]
		if col == "" || t.name == text(in.row["table"]) && t.name != "" {
			continue
		}
		if got, ok := number(in.v.describe(t, in.row)[col]); ok {
			in.used[strings.TrimPrefix(t.name+"."+col, ".")] = true
			return got, true
		}
	}
	if rate, ok := in.v.econ.Rates[role]; ok {
		in.used["given "+role] = true
		return rate, true
	}
	return 0, false
}

// columnFor finds the column of a row that plays a role.
func (v *Valuer) columnFor(row map[string]any, role string) string {
	if col := v.econ.Columns[role]; col != "" {
		if _, ok := row[col]; ok {
			return col
		}
		return ""
	}
	best := ""
	for col := range row {
		if v.cachedRole(col) == role && (best == "" || col < best) {
			best = col
		}
	}
	return best
}

func (v *Valuer) cachedRole(col string) string {
	role, ok := v.cols[col]
	if !ok {
		role = v.roleOf(col)
		v.cols[col] = role
	}
	return role
}

// describe finds the one row of a table that describes this row, such as the
// product a sale was of. A table with several candidates describes nothing.
func (v *Valuer) describe(t *lookupTable, row map[string]any) map[string]any {
	for _, cols := range v.joins(t, row) {
		index := t.index[strings.Join(cols, "\x00")]
		if found := index[joinKey(row, cols)]; found != nil {
			return found
		}
	}
	return nil
}

func (v *Valuer) joins(t *lookupTable, row map[string]any) [][]string {
	both := []string{}
	for col := range row {
		if t.cols[col] && col != "table" && col != "id" && v.cachedRole(col) == "" {
			both = append(both, col)
		}
	}
	sort.Strings(both)
	memo := t.name + "\x01" + strings.Join(both, "\x00")
	if got, ok := v.shared[memo]; ok {
		return got
	}
	keys := []string{}
	for _, col := range both {
		if keyLike(col) {
			keys = append(keys, col)
		}
	}
	out := [][]string{}
	for _, cols := range [][]string{keys, both} {
		if len(cols) > 0 && t.unique(cols) {
			out = append(out, cols)
		}
	}
	v.shared[memo] = out
	return out
}

func (t *lookupTable) unique(cols []string) bool {
	name := strings.Join(cols, "\x00")
	if index, ok := t.index[name]; ok {
		return index != nil
	}
	index := make(map[string]map[string]any, len(t.rows))
	for _, row := range t.rows {
		key := joinKey(row, cols)
		if index[key] != nil {
			t.index[name] = nil
			return false
		}
		index[key] = row
	}
	t.index[name] = index
	return true
}

func joinKey(row map[string]any, cols []string) string {
	parts := make([]string, len(cols))
	for i, col := range cols {
		parts[i] = text(row[col])
	}
	return strings.Join(parts, "\x00")
}

func (v *Valuer) currency(row map[string]any, measure string) string {
	if v.econ.Currency != "" {
		return v.econ.Currency
	}
	if got := text(row["currency"]); got != "" {
		return got
	}
	cols := []string{measure}
	for _, t := range v.tables {
		cols = append(cols, sortedKeys(t.cols)...)
	}
	for _, col := range cols {
		for _, word := range nameWords(col) {
			switch word {
			case "usd", "eur", "gbp", "cad", "aud", "inr", "jpy":
				return strings.ToUpper(word)
			}
		}
	}
	return ""
}

// roleOf reads the role of a column from its name. A name that could mean two
// things has no role, because a wrong guess would put a wrong price on a finding.
func (v *Valuer) roleOf(col string) string {
	for _, role := range sortedKeys(v.econ.Columns) {
		if v.econ.Columns[role] == col {
			return role
		}
	}
	words := nameWords(col)
	has := func(names ...string) bool {
		for _, word := range words {
			for _, name := range names {
				if word == name {
					return true
				}
			}
		}
		return false
	}
	unit := has("unit", "per", "each")
	money := has("amount", "usd", "eur", "gbp", "cad", "aud", "inr", "jpy", "dollar", "value", "cost")
	rate := has("rate", "pct", "percent", "percentage", "ratio", "share")
	count := has("unit", "qty", "quantity", "count", "piece")
	switch {
	case has("carrying") && rate:
		return RoleCarryingRate
	case has("holding") && has("day"):
		return RoleHoldingDays
	case has("margin") && rate:
		return RoleMarginRate
	case rate, has("forecast", "predicted", "target", "planned", "budget", "avg", "average", "mean", "median", "std", "competitor", "previous", "prior", "index", "score"):
		return ""
	case has("margin", "profit"):
		if unit {
			return RoleUnitMargin
		}
		return RoleMargin
	case has("wage") || has("hourly") && !has("unit"):
		return RoleWage
	case has("labor", "labour", "staff", "overtime", "worked"):
		switch {
		case has("hour", "hr"):
			return RoleLaborHours
		case has("minute", "min"):
			return RoleLaborMinutes
		case money:
			return RoleExpense
		}
		return ""
	case has("stockout", "oos") || has("out") && has("stock"):
		switch {
		case money:
			return RoleExpense
		case has("day", "hour", "minute", "week"):
			return ""
		case has("unit", "qty", "quantity"):
			return RoleUnmetUnits
		}
		return RoleStockout
	case has("unmet", "lost") && (count || has("demand", "sale")) && !money:
		return RoleUnmetUnits
	case has("waste", "wasted", "shrink", "shrinkage", "spoiled", "spoilage", "damaged", "expired", "writeoff", "stolen"):
		if money {
			return RoleExpense
		}
		if count || len(words) == 1 {
			return RoleLostUnits
		}
		return ""
	case has("return", "returned", "refund", "refunded"):
		if money {
			return RoleExpense
		}
		if count {
			return RoleReturned
		}
		return ""
	case has("onhand", "inventory") || has("on") && has("hand") || has("stock") && count:
		if money {
			return ""
		}
		return RoleOnHand
	case has("price"):
		if has("list", "regular", "base", "msrp", "original", "old", "change", "gap") {
			return ""
		}
		return RoleUnitPrice
	case has("cogs") || has("cost") && has("good"):
		if unit {
			return RoleUnitCost
		}
		return RoleCostOfGoods
	case has("cost") && (unit || has("item", "product", "landed", "wholesale", "purchase")):
		return RoleUnitCost
	case has("cost", "fee", "expense", "discount", "penalty", "spend", "markdown"):
		if unit || has("code", "type", "id", "name") {
			return ""
		}
		return RoleExpense
	case has("revenue") || has("sale") && (money || has("net", "gross")):
		if count {
			return ""
		}
		return RoleRevenue
	case has("ordered", "order", "received", "shipped", "transfer", "reorder", "demand", "pack", "case", "capacity", "max", "min", "lead"):
		return ""
	case count && !has("count") || has("sold"):
		return RoleUnits
	}
	return ""
}

func round4(v float64) float64 { return math.Round(v*10000) / 10000 }

func keyColumns(row map[string]any) []string {
	out := []string{}
	for col := range row {
		if keyLike(col) {
			out = append(out, col)
		}
	}
	sort.Strings(out)
	return out
}

// keyLike says whether a column names a thing, such as a store or a product.
func keyLike(col string) bool {
	words := nameWords(col)
	if len(words) == 0 || len(words) == 1 && words[0] == "id" {
		return false
	}
	switch words[len(words)-1] {
	case "id", "sku", "upc", "item", "product", "store", "shop", "site", "location", "supplier", "vendor", "warehouse", "category", "department":
		return true
	}
	return false
}

// productLike says whether a column tells goods apart, which have their own prices.
func productLike(col string) bool {
	for _, word := range nameWords(col) {
		switch word {
		case "sku", "upc", "item", "product", "category", "department", "brand", "article", "subcategory":
			return true
		}
	}
	return false
}

// nameWords splits a column name into lower-case singular words.
func nameWords(name string) []string {
	var out []string
	var cur []rune
	flush := func() {
		word := strings.ToLower(string(cur))
		cur = cur[:0]
		if len(word) > 3 && strings.HasSuffix(word, "s") && !strings.HasSuffix(word, "ss") && word != "cogs" {
			word = strings.TrimSuffix(word, "s")
		}
		if word != "" {
			out = append(out, word)
		}
	}
	lower := false
	for _, r := range name {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			lower = false
			continue
		}
		if unicode.IsUpper(r) && lower {
			flush()
		}
		cur = append(cur, r)
		lower = unicode.IsLower(r)
	}
	flush()
	return out
}

func number(v any) (float64, bool) {
	var out float64
	switch t := v.(type) {
	case nil:
		return 0, false
	case float64:
		out = t
	case int:
		out = float64(t)
	case int64:
		out = float64(t)
	case bool:
		if t {
			return 1, true
		}
		return 0, true
	default:
		s := strings.ToLower(text(v))
		switch s {
		case "true", "yes":
			return 1, true
		case "false", "no":
			return 0, true
		}
		got, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return 0, false
		}
		out = got
	}
	return out, !math.IsNaN(out) && !math.IsInf(out, 0)
}

func text(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(t)
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for key := range m {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}
