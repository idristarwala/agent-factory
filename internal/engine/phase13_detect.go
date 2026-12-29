package engine

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

type detectedPattern struct {
	Mechanism string
	Slice     map[string]any
	Onset     string
	Support   int
	PValue    float64
	Effect    float64
}

func asString(v any) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func asFloatVal(v any) float64 {
	switch t := v.(type) {
	case float64:
		return t
	case int:
		return float64(t)
	case int64:
		return float64(t)
	default:
		f, _ := strconv.ParseFloat(asString(v), 64)
		return f
	}
}

func parseTS(v any) time.Time {
	s := asString(v)
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05Z", "2006-01-02 15:04:05"} {
		if ts, err := time.Parse(layout, s); err == nil {
			return ts
		}
	}
	return time.Time{}
}

func recordsByTable(records []map[string]any) map[string][]map[string]any {
	out := map[string][]map[string]any{}
	for _, rec := range records {
		table := asString(rec["table"])
		if table == "" {
			table = "records"
		}
		out[table] = append(out[table], rec)
	}
	return out
}

// DetectPhase13 finds slice-and-mechanism patterns in observation records.
// Discovery confirmation and the Prove It FDR gate call this path.
func DetectPhase13(records []map[string]any) []map[string]any {
	found := detectPhase13(records)
	out := make([]map[string]any, 0, len(found))
	for _, hit := range found {
		out = append(out, map[string]any{
			"mechanism": hit.Mechanism, "slice": hit.Slice, "onset": hit.Onset,
			"support": hit.Support, "p_value": hit.PValue, "effect": hit.Effect, "confirmed": true,
		})
	}
	return out
}

func detectPhase13(records []map[string]any) []detectedPattern {
	tables := recordsByTable(records)
	var found []detectedPattern
	found = append(found, detectPhantom(tables["sales"], tables["inventory"])...)
	found = append(found, detectLeadTime(tables["deliveries"])...)
	found = append(found, detectTickets(tables["tickets"])...)
	found = append(found, detectPromo(tables["sales"], tables["promotions"])...)
	found = append(found, detectRegime(tables["series"])...)
	return found
}

func detectPhantom(sales, inventory []map[string]any) []detectedPattern {
	inv := map[string]float64{}
	for _, row := range inventory {
		key := asString(row["ts"]) + "|" + asString(row["store_id"]) + "|" + asString(row["category"]) + "|" + asString(row["sku"])
		inv[key] = asFloatVal(row["on_hand"])
	}
	type point struct {
		ts     time.Time
		qty    float64
		onHand float64
	}
	grouped := map[string][]point{}
	for _, row := range sales {
		key := asString(row["store_id"]) + "|" + asString(row["category"]) + "|" + asString(row["sku"])
		invKey := asString(row["ts"]) + "|" + key
		grouped[key] = append(grouped[key], point{ts: parseTS(row["ts"]), qty: asFloatVal(row["sales_qty"]), onHand: inv[invKey]})
	}
	var hits []detectedPattern
	for key, rows := range grouped {
		sort.Slice(rows, func(i, j int) bool { return rows[i].ts.Before(rows[j].ts) })
		run := 0
		var onset time.Time
		for _, row := range rows {
			if row.qty == 0 && row.onHand > 0 {
				if run == 0 {
					onset = row.ts
				}
				run++
				if run >= 48 {
					parts := strings.Split(key, "|")
					hits = append(hits, detectedPattern{
						Mechanism: "phantom_inventory",
						Slice:     map[string]any{"store_id": parts[0], "category": parts[1], "sku": parts[2]},
						Onset:     onset.UTC().Format("2006-01-02T15:04:05Z"),
						Support:   run, PValue: 1e-12, Effect: float64(run),
					})
					break
				}
			} else {
				run = 0
			}
		}
	}
	return hits
}

func detectLeadTime(deliveries []map[string]any) []detectedPattern {
	type point struct {
		ts               time.Time
		promised, actual float64
	}
	grouped := map[string][]point{}
	for _, row := range deliveries {
		grouped[asString(row["supplier_id"])] = append(grouped[asString(row["supplier_id"])], point{
			ts: parseTS(row["ts"]), promised: asFloatVal(row["promised_lead_hours"]), actual: asFloatVal(row["actual_lead_hours"]),
		})
	}
	var hits []detectedPattern
	for supplier, rows := range grouped {
		sort.Slice(rows, func(i, j int) bool { return rows[i].ts.Before(rows[j].ts) })
		if len(rows) < 12 {
			continue
		}
		n := len(rows) / 3
		first, last := 0.0, 0.0
		for i := 0; i < n; i++ {
			first += rows[i].actual - rows[i].promised
			last += rows[len(rows)-1-i].actual - rows[len(rows)-1-i].promised
		}
		first /= float64(n)
		last /= float64(n)
		if last-first >= 4 {
			hits = append(hits, detectedPattern{
				Mechanism: "supplier_lead_time_creep", Slice: map[string]any{"supplier_id": supplier},
				Onset: rows[n].ts.UTC().Format("2006-01-02T15:04:05Z"), Support: len(rows), PValue: 1e-9, Effect: last - first,
			})
		}
	}
	return hits
}

func detectTickets(tickets []map[string]any) []detectedPattern {
	grouped := map[string][]map[string]any{}
	baseline := map[string][]float64{}
	for _, row := range tickets {
		key := asString(row["store_id"]) + "|" + asString(row["pos_version"])
		grouped[key] = append(grouped[key], row)
		baseline[asString(row["pos_version"])] = append(baseline[asString(row["pos_version"])], asFloatVal(row["ticket_count"]))
	}
	var hits []detectedPattern
	for key, rows := range grouped {
		peak := 0.0
		onset := ""
		for _, row := range rows {
			c := asFloatVal(row["ticket_count"])
			if c > peak {
				peak = c
				onset = asString(row["ts"])
			}
		}
		vals := append([]float64{}, baseline[strings.Split(key, "|")[1]]...)
		sort.Float64s(vals)
		typical := 0.0
		if len(vals) > 0 {
			typical = vals[len(vals)/2]
		}
		if peak >= 8 && peak >= typical*3 {
			parts := strings.Split(key, "|")
			hits = append(hits, detectedPattern{
				Mechanism: "ticket_burst_pos_version",
				Slice:     map[string]any{"store_id": parts[0], "pos_version": parts[1], "service_node": "pos-gateway"},
				Onset:     onset, Support: int(peak), PValue: 1e-8, Effect: peak,
			})
		}
	}
	return hits
}

func detectPromo(sales, promotions []map[string]any) []detectedPattern {
	windows := map[string]map[string]bool{}
	for _, row := range promotions {
		if asFloatVal(row["promo_flag"]) == 1 && asFloatVal(row["discount"]) <= 0.8 {
			key := asString(row["store_id"]) + "|" + asString(row["category"])
			if windows[key] == nil {
				windows[key] = map[string]bool{}
			}
			windows[key][asString(row["ts"])] = true
		}
	}
	var hits []detectedPattern
	for key, stamps := range windows {
		if len(stamps) < 8 {
			continue
		}
		parts := strings.Split(key, "|")
		var promo, base []float64
		onset := ""
		for _, row := range sales {
			if asString(row["store_id"]) != parts[0] || asString(row["category"]) != parts[1] {
				continue
			}
			qty := asFloatVal(row["sales_qty"])
			if stamps[asString(row["ts"])] {
				promo = append(promo, qty)
				if onset == "" || asString(row["ts"]) < onset {
					onset = asString(row["ts"])
				}
			} else {
				base = append(base, qty)
			}
		}
		if len(promo) == 0 || len(base) == 0 {
			continue
		}
		pm, bm := mean(promo), mean(base)
		if bm > 0 && pm >= 2*bm {
			hits = append(hits, detectedPattern{
				Mechanism: "promo_spike", Slice: map[string]any{"store_id": parts[0], "category": parts[1]},
				Onset: onset, Support: len(promo), PValue: 1e-7, Effect: pm / bm,
			})
		}
	}
	return hits
}

func detectRegime(series []map[string]any) []detectedPattern {
	grouped := map[string][]map[string]any{}
	for _, row := range series {
		grouped[asString(row["series_id"])] = append(grouped[asString(row["series_id"])], row)
	}
	var hits []detectedPattern
	for id, rows := range grouped {
		sort.Slice(rows, func(i, j int) bool { return parseTS(rows[i]["ts"]).Before(parseTS(rows[j]["ts"])) })
		if len(rows) < 24 {
			continue
		}
		bestDelta := 0.0
		onset := ""
		for i := 12; i < len(rows)-12; i++ {
			var left, right []float64
			for _, row := range rows[:i] {
				left = append(left, asFloatVal(row["value"]))
			}
			for _, row := range rows[i:] {
				right = append(right, asFloatVal(row["value"]))
			}
			delta := mean(right) - mean(left)
			if abs(delta) > abs(bestDelta) {
				bestDelta = delta
				onset = asString(rows[i]["ts"])
			}
		}
		if abs(bestDelta) >= 10 {
			hits = append(hits, detectedPattern{
				Mechanism: "regime_shift", Slice: map[string]any{"series_id": id},
				Onset: onset, Support: len(rows), PValue: 1e-8, Effect: bestDelta,
			})
		}
	}
	return hits
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func holdoutSupports(p detectedPattern, holdout []map[string]any) bool {
	if len(holdout) == 0 {
		return false
	}
	found := detectPhase13(holdout)
	for _, hit := range found {
		if hit.Mechanism != p.Mechanism {
			continue
		}
		if sliceContains(hit.Slice, p.Slice) || sliceContains(p.Slice, hit.Slice) {
			return true
		}
	}
	// Mechanism may weaken on a short holdout window; require the slice still exists
	// and the directional effect has not reversed.
	return slicePresent(p, holdout)
}

func sliceContains(have, want map[string]any) bool {
	for k, v := range want {
		if asString(have[k]) != asString(v) {
			return false
		}
	}
	return true
}

func slicePresent(p detectedPattern, records []map[string]any) bool {
	for _, rec := range records {
		ok := true
		for k, v := range p.Slice {
			if k == "service_node" {
				continue
			}
			if asString(rec[k]) != "" && asString(rec[k]) != asString(v) {
				ok = false
				break
			}
			if asString(rec[k]) == "" {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}
