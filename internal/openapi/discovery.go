package openapi

import (
	"reflect"
	"strings"

	"github.com/idristarwala/agent-factory/internal/causal"
	"github.com/idristarwala/agent-factory/internal/economics"
	"github.com/idristarwala/agent-factory/internal/investigate"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/rollout"
)

// addDiscoverySchemas documents what discovery finds and what is done about it. The
// records that the engine defines are written out here, because this package may not
// import it. TestDiscoverySchemasMatchTheRecords compares the two.
func addDiscoverySchemas(components schemaDoc) {
	addStruct(components, "InvestigationTree", reflect.TypeOf(model.InvestigationTree{}))
	addStruct(components, "Hypothesis", reflect.TypeOf(model.HypothesisRecord{}))
	addStruct(components, "InvestigationFinding", reflect.TypeOf(model.InvestigationFinding{}))
	addStruct(components, "InvestigationRound", reflect.TypeOf(model.InvestigationRound{}))
	addStruct(components, "InvestigationPartition", reflect.TypeOf(model.InvestigationPartition{}))
	addStruct(components, "DiscoveryTrace", reflect.TypeOf(model.DiscoveryHypothesisTrace{}))
	addStruct(components, "DataRequest", reflect.TypeOf(investigate.DataRequest{}))
	addStruct(components, "Impact", reflect.TypeOf(economics.Impact{}))
	addStruct(components, "CausalReadout", reflect.TypeOf(causal.Readout{}))
	addStruct(components, "ReadoutSpec", reflect.TypeOf(causal.ReadoutSpec{}))
	addStruct(components, "RolloutValue", reflect.TypeOf(rollout.Value{}))
	addStruct(components, "RolloutGroups", reflect.TypeOf(rollout.Groups{}))
	addStruct(components, "RolloutReading", reflect.TypeOf(rollout.Reading{}))
	addStruct(components, "RolloutMeasure", reflect.TypeOf(rollout.Measure{}))

	text, number, yes := schemaDoc{"type": "string"}, schemaDoc{"type": "number"}, schemaDoc{"type": "boolean"}
	free := schemaDoc{"type": "object", "additionalProperties": true}
	list := func(item schemaDoc) schemaDoc { return schemaDoc{"type": "array", "items": item} }

	components["Pattern"] = objectSchema([]string{"id", "domain_id", "statement", "status", "created_at"}, schemaDoc{
		"id": text, "domain_id": text, "finding_id": text, "statement": text, "slice": text, "mechanism": text, "status": text,
		"verdict": text, "validation_status": text, "external": yes, "untrusted": yes, "confidence": number, "reason": text, "event_over": yes,
		"raw_p": number, "adjusted_p": number, "holdout": free, "match": free, "harm": free, "claimed_statistics": free, "verified_statistics": free,
		"supporting": list(free), "contradicting": list(free), "hypotheses": list(free), "monitor": free, "alerts": list(free), "audit": list(free),
		"lesson_id": text, "created_at": text, "updated_at": text, "summary": text, "scope": free, "measure": text, "onset": text,
		"impact": ref("Impact"), "investigation_id": text,
	})
	components["RolloutRequest"] = objectSchema([]string{"domain_id", "finding_id", "target", "content", "units_field", "units", "measure", "history"}, schemaDoc{
		"domain_id": text, "finding_id": text, "name": text, "target": text, "content": free, "units_field": text, "units": list(text),
		"scope": schemaDoc{"type": "object", "additionalProperties": list(text)}, "policy_effects": list(free), "measure": ref("RolloutMeasure"),
		"history": list(free), "source": text, "reserved_from": text, "simulation": free, "treatment": free, "dose": number, "experiment_id": text,
		"metric_worth_usd": number, "fixed_cost_usd": number, "cost_per_unit_usd": number,
	})
	components["Rollout"] = objectSchema([]string{"id", "domain_id", "finding_id", "status", "value", "groups", "stages", "created_at"}, schemaDoc{
		"id": text, "domain_id": text, "tenant_id": text, "finding_id": text, "status": text, "reason": text,
		"input": free, "value": ref("RolloutValue"), "evidence": free, "groups": ref("RolloutGroups"),
		"stages": list(objectSchema([]string{"name", "units", "action_id"}, schemaDoc{
			"name": text, "units": list(text), "action_id": text, "started_at": text, "outcome_id": text,
		})),
		"readings": schemaDoc{"type": "object", "additionalProperties": ref("RolloutReading")},
		"actor_id": text, "created_at": text, "updated_at": text,
	})
	components["ExperimentReadoutRequest"] = objectSchema([]string{"domain_id", "rows", "spec", "higher_is_better"}, schemaDoc{
		"domain_id": text, "rows": list(free), "spec": ref("ReadoutSpec"), "ended_at": text, "reserved_from": text, "source": text,
		"finding_id": text, "finding_type": text, "finding_claim": text, "higher_is_better": yes,
	})
	components["ExperimentReadout"] = objectSchema([]string{"id", "domain_id", "spec", "readout", "verified", "created_at"}, schemaDoc{
		"id": text, "domain_id": text, "finding_id": text, "spec": ref("ReadoutSpec"), "readout": ref("CausalReadout"), "data_hash": text,
		"verified": yes, "reason": text, "higher_is_better": yes, "outcome_id": text, "actor_id": text, "created_at": text,
	})
}

// discoveryResponse is the schema of a discovery route, or nil for every other one.
func discoveryResponse(route Route) schemaDoc {
	list := func(name string) schemaDoc { return schemaDoc{"type": "array", "items": ref(name)} }
	read := route.Method == "GET"
	switch route.Path {
	case "/api/investigations/{id}/tree":
		return ref("InvestigationTree")
	case "/api/hypotheses", "/api/investigations/{id}/hypotheses":
		return list("Hypothesis")
	case "/api/investigations/{id}/findings":
		if read {
			return list("InvestigationFinding")
		}
		return ref("InvestigationFinding")
	case "/api/investigations/{id}/rounds":
		return list("InvestigationRound")
	case "/api/investigations/{id}/partitions":
		return list("InvestigationPartition")
	case "/api/investigations/{id}/traces":
		return list("DiscoveryTrace")
	case "/api/data-requests":
		return list("DataRequest")
	case "/api/patterns":
		return list("Pattern")
	case "/api/patterns/{id}", "/api/patterns/{id}/review":
		return ref("Pattern")
	case "/api/rollouts":
		if read {
			return list("Rollout")
		}
		return ref("Rollout")
	case "/api/outcomes/experiments":
		if read {
			return list("ExperimentReadout")
		}
		return ref("ExperimentReadout")
	}
	if strings.HasPrefix(route.Path, "/api/rollouts/") {
		return ref("Rollout")
	}
	return nil
}

func discoveryParams(path string) []any {
	param := func(name string, schema schemaDoc) any {
		return schemaDoc{"name": name, "in": "query", "schema": schema}
	}
	switch path {
	case "/api/patterns":
		return []any{param("sort", schemaDoc{"type": "string", "enum": []any{"impact"}, "description": "impact puts what matters most in money first. Without it the newest comes first."})}
	case "/api/hypotheses", "/api/data-requests":
		return []any{param("investigation_id", schemaDoc{"type": "string"})}
	}
	return nil
}
