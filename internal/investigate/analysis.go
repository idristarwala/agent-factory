package investigate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/affinity"
	"github.com/idristarwala/agent-factory/internal/causal"
	"github.com/idristarwala/agent-factory/internal/elasticity"
	"github.com/idristarwala/agent-factory/internal/optimize"
)

// The analysis tools. They calculate from the rows of the run and change nothing.
const (
	ToolElasticity     = "estimate_elasticity"
	ToolOptimize       = "optimize_plan"
	ToolSimulatePolicy = "simulate_policy"
	ToolAssociations   = "mine_associations"
	ToolEntityGraph    = "build_entity_graph"
	ToolTreatment      = "estimate_treatment_effect"
	ToolDesign         = "design_experiment"
	ToolReadout        = "read_experiment"
)

var analysisToolNames = []string{ToolElasticity, ToolOptimize, ToolSimulatePolicy, ToolAssociations, ToolEntityGraph, ToolTreatment, ToolDesign, ToolReadout}

func object(required []any, properties map[string]any) map[string]any {
	out := map[string]any{"type": "object", "properties": properties}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

func analysisTools() []Tool {
	text, number, whole, yes := map[string]any{"type": "string"}, map[string]any{"type": "number"}, map[string]any{"type": "integer"}, map[string]any{"type": "boolean"}
	texts, numbers := map[string]any{"type": "array", "items": text}, map[string]any{"type": "array", "items": number}
	query := map[string]any{"type": "string", "description": "a SELECT that returns the rows, when they need a join"}
	experimentKinds := map[string]any{"type": "string", "enum": []any{causal.MatchedPairs, causal.GeoSplit, causal.Switchback}}
	return []Tool{
		{ToolElasticity, "Estimate how units respond to price and promotions, with 95% intervals. Every store and product keeps its own level and every period its own season. With item, time, and related it also gives the cross-price elasticity and the cannibalization or halo of promotions on related items.", object([]any{"units", "price"}, map[string]any{
			"table": text, "query": query, "units": text, "price": text, "promo": text, "item": text, "places": texts, "time": text, "related": text, "controls": texts,
			"method": map[string]any{"type": "string", "enum": []any{elasticity.Auto, elasticity.LogLog, elasticity.Poisson}}, "ridge": number,
		})},
		{ToolOptimize, "Solve a linear program, or an integer program when a variable is an integer, for markdown, assortment, replenishment, or labor plans. It returns a plan that keeps every constraint, or says that none exists. It does not carry the plan out.", object([]any{"variables"}, map[string]any{
			"maximize": yes,
			"variables": map[string]any{"type": "array", "items": object([]any{"name"}, map[string]any{
				"name": text, "objective": number, "low": number, "high": number, "integer": yes,
			})},
			"constraints": map[string]any{"type": "array", "items": object([]any{"terms", "op", "value"}, map[string]any{
				"name": text, "terms": map[string]any{"type": "object", "additionalProperties": number}, "op": map[string]any{"type": "string", "enum": []any{"<=", ">=", "="}}, "value": number,
			})},
		})},
		{ToolSimulatePolicy, "Compare stock policies or prices on the same made-up futures, with the range of profit for each. kind stock needs demand, or a table and column in time order, and policies of reorder_point and order_up_to. kind price needs prices, current_price, current_units, elasticity, and periods.", object([]any{"kind"}, map[string]any{
			"kind": map[string]any{"type": "string", "enum": []any{"stock", "price"}}, "table": text, "query": query, "column": text, "demand": numbers,
			"policies":  map[string]any{"type": "array", "items": object(nil, map[string]any{"name": text, "reorder_point": number, "order_up_to": number})},
			"lead_time": whole, "unit_margin": number, "unit_cost": number, "annual_carrying_rate": number, "stockout_penalty_per_event": number, "order_cost": number, "days_per_period": number,
			"prices": numbers, "current_price": number, "current_units": number, "elasticity": number, "elasticity_se": number, "periods": number, "stock": number, "salvage": number,
			"runs": whole, "seed": whole,
		})},
		{ToolAssociations, "Find items that appear together, or avoid each other, more than chance allows: support, confidence, lift, and a p-value adjusted for every combination tested.", object([]any{"basket", "item"}, map[string]any{
			"table": text, "query": query, "basket": text, "item": text, "min_support": whole, "max_size": whole, "limit": whole,
		})},
		{ToolEntityGraph, "Link customers, employees, stores, or suppliers that share more values than chance allows, such as cards, addresses, or approvers, and group them. A link is a lead and not proof.", object([]any{"entity", "shared"}, map[string]any{
			"table": text, "query": query, "entity": text, "shared": texts, "min_shared": whole, "limit": whole,
		})},
		{ToolTreatment, "Estimate what a treatment such as a discount does to an outcome, adjusted for confounders such as holidays, promotions, season, and store tier, overall and for each segment. Put columns with many values, such as the store, in hold. Give unit and time, or the placebo check cannot run and the verdict stays untested. Believe only a supported verdict, and read hidden_bias for what an unmeasured cause could do.", object([]any{"outcome", "treatment"}, map[string]any{
			"table": text, "query": query, "outcome": text, "treatment": text, "confounders": texts, "hold": texts, "segments": texts, "unit": text, "time": text,
		})},
		{ToolDesign, "Plan a test that would settle a question: matched_pairs of units, geo_split of whole regions, or switchback schedules. It gives the groups, the power from the history, and the smallest effect the test can find. It starts nothing.", object([]any{"kind", "outcome", "unit", "time", "periods", "min_effect_percent"}, map[string]any{
			"table": text, "query": query, "kind": experimentKinds, "outcome": text, "unit": text, "time": text, "region": text, "periods": whole, "min_effect_percent": number, "power": number, "pairs": whole, "block": whole, "washout": whole, "seed": whole,
		})},
		{ToolReadout, "Measure the lift of a finished test by difference in differences, with a 95% interval and a check that the groups moved alike before it.", object([]any{"kind", "outcome", "unit", "time", "start", "end"}, map[string]any{
			"table": text, "query": query, "kind": experimentKinds, "outcome": text, "unit": text, "time": text, "group": text, "treated": texts, "pair": text, "region": text, "start": text, "end": text, "washout": whole,
		})},
	}
}

// analyze runs one analysis tool within the time limit of a call. It is not
// handled when the name belongs to another tool.
func (s *Session) analyze(ctx context.Context, name string, args map[string]any, lim Limits) (got any, handled bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(lim.TimeoutMS)*time.Millisecond)
	defer cancel()
	switch name {
	case ToolElasticity:
		got, err = onRows(ctx, s, args, lim, func(rows []map[string]any, spec elasticity.Spec) (any, error) {
			return elasticity.Estimate(ctx, rows, spec)
		})
	case ToolOptimize:
		var p optimize.Problem
		if err = decodeArgs(args, &p); err == nil {
			got, err = optimize.Solve(ctx, p)
		}
	case ToolSimulatePolicy:
		got, err = s.simulate(ctx, args, lim)
	case ToolAssociations:
		got, err = onRows(ctx, s, args, lim, func(rows []map[string]any, spec affinity.RuleSpec) (any, error) {
			if err := refusePersonal(spec.Item); err != nil {
				return nil, err
			}
			return affinity.Associate(ctx, rows, spec)
		})
	case ToolEntityGraph:
		got, err = onRows(ctx, s, args, lim, func(rows []map[string]any, spec affinity.GraphSpec) (any, error) {
			if err := refusePersonal(spec.Entity); err != nil {
				return nil, err
			}
			return affinity.Connect(ctx, rows, spec)
		})
	case ToolTreatment:
		got, err = onRows(ctx, s, args, lim, func(rows []map[string]any, spec causal.TreatmentSpec) (any, error) {
			for _, name := range spec.Segments {
				if err := refusePersonal(name); err != nil {
					return nil, err
				}
			}
			return causal.EstimateTreatment(ctx, rows, spec)
		})
	case ToolDesign:
		got, err = onRows(ctx, s, args, lim, func(rows []map[string]any, spec causal.DesignSpec) (any, error) {
			if err := refusePersonal(spec.Unit); err != nil {
				return nil, err
			}
			return causal.DesignExperiment(ctx, rows, spec)
		})
	case ToolReadout:
		got, err = onRows(ctx, s, args, lim, func(rows []map[string]any, spec causal.ReadoutSpec) (any, error) {
			if err := refusePersonal(spec.Unit); err != nil {
				return nil, err
			}
			return causal.ReadExperiment(ctx, rows, spec)
		})
	default:
		return nil, false, nil
	}
	if errors.Is(err, context.DeadlineExceeded) {
		err = fmt.Errorf("%s ran out of its %d ms: use fewer rows or a smaller problem", name, lim.TimeoutMS)
	}
	if err != nil {
		return nil, true, err
	}
	return got, true, nil
}

func onRows[S any](ctx context.Context, s *Session, args map[string]any, lim Limits, run func([]map[string]any, S) (any, error)) (any, error) {
	var spec S
	if err := decodeArgs(args, &spec); err != nil {
		return nil, err
	}
	rows, err := s.inputRows(ctx, args, lim)
	if err != nil {
		return nil, err
	}
	return run(rows, spec)
}

// inputRows reads a table, or the rows of a read-only query. A query that was cut
// short is refused, because an estimate from part of the rows looks like one from
// all of them.
func (s *Session) inputRows(ctx context.Context, args map[string]any, lim Limits) ([]map[string]any, error) {
	query := cleanText(args["query"])
	if query == "" {
		return s.tableRows(args)
	}
	got, err := s.Data.Query(ctx, query, lim)
	if err != nil {
		return nil, err
	}
	if got.Truncated {
		return nil, fmt.Errorf("the query returns more than %d rows or %d bytes: aggregate it or choose fewer columns", lim.MaxRows, lim.MaxBytes)
	}
	return got.Rows, nil
}

func (s *Session) simulate(ctx context.Context, args map[string]any, lim Limits) (any, error) {
	var (
		out []optimize.Outcome
		err error
	)
	switch kind := cleanText(args["kind"]); kind {
	case "stock":
		var plan optimize.StockPlan
		if err = decodeArgs(args, &plan); err != nil {
			return nil, err
		}
		if column := cleanText(args["column"]); len(plan.Demand) == 0 && column != "" {
			rows, err := s.inputRows(ctx, args, lim)
			if err != nil {
				return nil, err
			}
			if plan.Demand, err = numericColumn(rows, column); err != nil {
				return nil, err
			}
		}
		out, err = optimize.SimulateStock(ctx, plan)
	case "price":
		var plan optimize.PricePlan
		if err = decodeArgs(args, &plan); err != nil {
			return nil, err
		}
		out, err = optimize.SimulatePrices(ctx, plan)
	default:
		return nil, fmt.Errorf("unknown kind %q: use stock or price", kind)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"options": out, "best": out[0].Name, "note": "simulated from past data and the numbers given; nothing was changed"}, nil
}

// decodeArgs reads tool arguments into a typed request. Models often send numbers
// as text, and those are refused with the name of the field.
func decodeArgs(args map[string]any, into any) error {
	raw, err := json.Marshal(args)
	if err != nil {
		return fmt.Errorf("the arguments cannot be read: %w", err)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		var wrong *json.UnmarshalTypeError
		if errors.As(err, &wrong) {
			return fmt.Errorf("the argument %s cannot be a %s", wrong.Field, wrong.Value)
		}
		return fmt.Errorf("the arguments cannot be read: %w", err)
	}
	return nil
}

// refusePersonal keeps names and contact details out of results that list the
// values of a column.
func refusePersonal(column string) error {
	if column != "" && personalKey(column) {
		return fmt.Errorf("%s holds personal details: use an id column", strings.TrimSpace(column))
	}
	return nil
}
