// Package elasticity estimates how units respond to price and promotions, from
// rows of sales. Every store and product keeps its own level, and every period its
// own season, so the answer rests on changes and not on which goods are dear.
package elasticity

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/idristarwala/agent-factory/internal/regress"
)

// The ways to estimate. Auto takes logs unless some rows sold nothing.
const (
	Auto    = "auto"
	LogLog  = "log_log"
	Poisson = "poisson"
)

const (
	columnPrice        = "log_price"
	columnPromo        = "promo"
	columnPromoBefore  = "promo_previous_period"
	columnRelatedPrice = "log_price_of_related_items"
	columnRelatedPromo = "share_of_related_items_on_promo"

	// fewClusters is the number of clusters below which their standard errors
	// cannot be trusted.
	fewClusters = 10
)

// Spec names the columns. Units and Price are required.
type Spec struct {
	Units string `json:"units"`
	Price string `json:"price"`
	// Promo is a yes or no column, or the depth of the promotion.
	Promo string `json:"promo,omitempty"`
	Item  string `json:"item,omitempty"`
	// Places are the other columns that name a series, such as the store.
	Places []string `json:"places,omitempty"`
	Time   string   `json:"time,omitempty"`
	// Related is a column such as the category. Items that share it, in the same
	// place and period, are checked for substitution and halo.
	Related  string   `json:"related,omitempty"`
	Controls []string `json:"controls,omitempty"`
	Method   string   `json:"method,omitempty"`
	Ridge    float64  `json:"ridge,omitempty"`
}

// Change is a percentage change in units with its 95% interval.
type Change struct {
	Percent float64 `json:"percent"`
	Low     float64 `json:"low"`
	High    float64 `json:"high"`
	PValue  float64 `json:"p_value"`
}

// Result is the estimate. An elasticity of -2 means that a 1% higher price sells
// 2% fewer units.
type Result struct {
	Elasticity regress.Coef `json:"elasticity"`
	// CrossPrice is positive when dearer related items sell more of this one.
	CrossPrice *regress.Coef `json:"cross_price_elasticity,omitempty"`
	PromoLift  *Change       `json:"promo_lift,omitempty"`
	// PullForward is what happens in the period after a promotion. Negative means
	// that customers stocked up.
	PullForward *Change `json:"after_promo,omitempty"`
	// RelatedPromo is the effect of every related item being on promotion. Negative
	// is cannibalization and positive is halo.
	RelatedPromo *Change        `json:"related_promo,omitempty"`
	Controls     []regress.Coef `json:"controls,omitempty"`
	Method       string         `json:"method"`
	Rows         int            `json:"rows"`
	Skipped      int            `json:"skipped_rows,omitempty"`
	Series       int            `json:"series"`
	Periods      int            `json:"periods,omitempty"`
	Notes        []string       `json:"notes"`
}

type sale struct {
	row          map[string]any
	units, price float64
	promo        float64
	item, place  string
	group, at    string
}

// Estimate fits the demand curve.
func Estimate(ctx context.Context, rows []map[string]any, spec Spec) (Result, error) {
	if spec.Units == "" || spec.Price == "" {
		return Result{}, fmt.Errorf("units and price columns are required")
	}
	if spec.Related != "" && (spec.Item == "" || spec.Time == "") {
		return Result{}, fmt.Errorf("related items need the item and time columns")
	}
	sales, controls, skipped := read(rows, spec)
	if len(sales) == 0 {
		return Result{}, fmt.Errorf("no row has a number in %s and a price above zero in %s", spec.Units, spec.Price)
	}
	out := Result{Rows: len(sales), Skipped: skipped, Method: spec.Method, Notes: []string{"prices in these rows were not set at random, so this is an estimate to test and not proof"}}
	zeros := 0
	for _, s := range sales {
		if s.units == 0 {
			zeros++
		}
	}
	switch out.Method {
	case "", Auto:
		out.Method = LogLog
		if zeros > 0 {
			out.Method = Poisson
		}
	case LogLog, Poisson:
	default:
		return Result{}, fmt.Errorf("unknown method %q: use auto, log_log, or poisson", spec.Method)
	}
	if out.Method == LogLog && zeros > 0 {
		return Result{}, fmt.Errorf("%d rows sold nothing and have no logarithm: use poisson", zeros)
	}
	data := build(sales, controls, spec, out.Method)
	family := regress.Gaussian
	if out.Method == Poisson {
		family = regress.Poisson
	}
	out.Series, out.Periods = distinct(data.Fixed[0]), 0
	if spec.Time != "" {
		out.Periods = distinct(data.Fixed[1])
	}
	switch {
	case out.Series >= fewClusters:
		data.Cluster = data.Fixed[0]
	case out.Periods >= fewClusters:
		data.Cluster = data.Fixed[1]
	default:
		out.Notes = append(out.Notes, "there are too few series and periods to allow for related rows, so the interval may be too narrow")
	}
	opt := regress.Options{Family: family, Ridge: spec.Ridge}
	fit, err := regress.Run(ctx, data, opt)
	if _, ok := fit.Coef(columnPrice); (err != nil || !ok) && len(data.Fixed) > 1 && ctx.Err() == nil {
		// Every series changed its price at the same moments.
		data.Fixed = data.Fixed[:1]
		out.Notes = append(out.Notes, "prices changed everywhere at the same time, so the season and other events of those periods are not separated from the price")
		fit, err = regress.Run(ctx, data, opt)
	}
	if err != nil {
		return Result{}, err
	}
	if fit.FreeRows < 1 {
		return Result{}, fmt.Errorf("%d rows are too few for this many series and periods, so no interval can be given", fit.Rows)
	}
	own, ok := fit.Coef(columnPrice)
	if !ok {
		return Result{}, fmt.Errorf("no series changed its price on its own, so the rows cannot show an elasticity")
	}
	out.Elasticity = own
	if own.Estimate > 0 {
		out.Notes = append(out.Notes, "higher prices went with more units, which usually means that demand moved the price")
	}
	if len(fit.Dropped) > 0 {
		out.Notes = append(out.Notes, "left out because other columns already explain it: "+strings.Join(fit.Dropped, ", "))
	}
	if c, ok := fit.Coef(columnRelatedPrice); ok {
		out.CrossPrice = &c
	}
	out.PromoLift, out.PullForward, out.RelatedPromo = change(fit, columnPromo), change(fit, columnPromoBefore), change(fit, columnRelatedPromo)
	for _, name := range spec.Controls {
		if c, ok := fit.Coef(name); ok {
			out.Controls = append(out.Controls, c)
		}
	}
	return out, nil
}

func read(rows []map[string]any, spec Spec) (sales []sale, controls [][]float64, skipped int) {
next:
	for _, row := range rows {
		units, ok := number(row[spec.Units])
		price, priced := number(row[spec.Price])
		if !ok || !priced || price <= 0 || units < 0 {
			skipped++
			continue
		}
		s := sale{row: row, units: units, price: math.Log(price), item: text(row[spec.Item]), at: text(row[spec.Time]), group: text(row[spec.Related])}
		if spec.Promo != "" {
			if s.promo, ok = number(row[spec.Promo]); !ok {
				skipped++
				continue
			}
		}
		extra := make([]float64, len(spec.Controls))
		for i, name := range spec.Controls {
			if extra[i], ok = number(row[name]); !ok {
				skipped++
				continue next
			}
		}
		places := make([]string, len(spec.Places))
		for i, name := range spec.Places {
			places[i] = text(row[name])
		}
		s.place = strings.Join(places, "\x00")
		sales, controls = append(sales, s), append(controls, extra)
	}
	return sales, controls, skipped
}

func build(sales []sale, controls [][]float64, spec Spec, method string) regress.Data {
	d := regress.Data{Names: []string{columnPrice}}
	if spec.Promo != "" {
		d.Names = append(d.Names, columnPromo)
		if spec.Time != "" {
			d.Names = append(d.Names, columnPromoBefore)
		}
	}
	if spec.Related != "" {
		d.Names = append(d.Names, columnRelatedPrice)
		if spec.Promo != "" {
			d.Names = append(d.Names, columnRelatedPromo)
		}
	}
	d.Names = append(d.Names, spec.Controls...)
	before := previousPromo(sales)
	type totals struct{ price, promo, n float64 }
	near := map[string]*totals{}
	key := func(s sale) string { return s.place + "\x01" + s.at + "\x01" + s.group }
	for _, s := range sales {
		t := near[key(s)]
		if t == nil {
			t = &totals{}
			near[key(s)] = t
		}
		t.price, t.promo, t.n = t.price+s.price, t.promo+s.promo, t.n+1
	}
	series, periods := map[string]int{}, map[string]int{}
	fixed := [][]int{make([]int, len(sales)), make([]int, len(sales))}
	for i, s := range sales {
		row := []float64{s.price}
		if spec.Promo != "" {
			row = append(row, s.promo)
			if spec.Time != "" {
				row = append(row, before[i])
			}
		}
		if spec.Related != "" {
			t := near[key(s)]
			price, promo := s.price, 0.0 // alone in its group: nothing to compare with
			if t.n > 1 {
				price, promo = (t.price-s.price)/(t.n-1), (t.promo-s.promo)/(t.n-1)
			}
			row = append(row, price)
			if spec.Promo != "" {
				row = append(row, promo)
			}
		}
		d.X = append(d.X, append(row, controls[i]...))
		y := s.units
		if method == LogLog {
			y = math.Log(s.units)
		}
		d.Y = append(d.Y, y)
		fixed[0][i], fixed[1][i] = code(series, s.item+"\x01"+s.place), code(periods, s.at)
	}
	d.Fixed = fixed[:1]
	if spec.Time != "" {
		d.Fixed = fixed
	}
	return d
}

// previousPromo is the promotion of each series one row earlier.
func previousPromo(sales []sale) []float64 {
	order := make([]int, len(sales))
	for i := range order {
		order[i] = i
	}
	name := func(i int) string { return sales[i].item + "\x01" + sales[i].place }
	sort.SliceStable(order, func(a, b int) bool {
		if x, y := name(order[a]), name(order[b]); x != y {
			return x < y
		}
		return earlier(sales[order[a]].at, sales[order[b]].at)
	})
	out := make([]float64, len(sales))
	for k, i := range order {
		if k > 0 && name(order[k-1]) == name(i) {
			out[i] = sales[order[k-1]].promo
		}
	}
	return out
}

// earlier compares period numbers as numbers and dates as text.
func earlier(a, b string) bool {
	x, errA := strconv.ParseFloat(a, 64)
	y, errB := strconv.ParseFloat(b, 64)
	if errA == nil && errB == nil {
		return x < y
	}
	return a < b
}

func change(fit regress.Fit, name string) *Change {
	c, ok := fit.Coef(name)
	if !ok {
		return nil
	}
	percent := func(v float64) float64 { return 100 * (math.Exp(v) - 1) }
	return &Change{Percent: percent(c.Estimate), Low: percent(c.Low), High: percent(c.High), PValue: c.PValue}
}

func code(seen map[string]int, name string) int {
	at, ok := seen[name]
	if !ok {
		at = len(seen)
		seen[name] = at
	}
	return at
}

func distinct(codes []int) int {
	seen := map[int]bool{}
	for _, c := range codes {
		seen[c] = true
	}
	return len(seen)
}

func number(v any) (float64, bool) {
	s := strings.ToLower(text(v))
	switch s {
	case "true", "yes":
		return 1, true
	case "false", "no":
		return 0, true
	}
	out, err := strconv.ParseFloat(s, 64)
	return out, err == nil && !math.IsNaN(out) && !math.IsInf(out, 0)
}

func text(v any) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}
