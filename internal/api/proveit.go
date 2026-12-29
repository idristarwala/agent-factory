package api

import (
	"net/http"
	"strings"

	"github.com/idristarwala/agent-factory/internal/confine"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/learning"
)

func (s *Server) proveitCatalog(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/proveit/catalog")
		return
	}
	writeJSON(w, 200, map[string]any{"domains": engine.ProveItCatalog(), "holdouts": engine.HoldoutManifest()})
}

func (s *Server) proveitBaselines(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		rows, err := s.Factory.ListBaselineRuns()
		writeResult(w, rows, err)
	case http.MethodPost:
		var in map[string]any
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		run, err := s.Factory.RecordBaselineRun(in)
		writeResult(w, run, err)
	default:
		writeMethod(w, "GET or POST /api/proveit/baselines")
	}
}

func (s *Server) proveitBaselineByID(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/proveit/baselines/{id}")
		return
	}
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/proveit/baselines/"), "/")
	run, err := s.Factory.GetProveItRun(id)
	if err != nil {
		writeErr(w, err)
		return
	}
	if run == nil {
		writeJSON(w, 404, map[string]any{"error": "baseline run not found"})
		return
	}
	writeJSON(w, 200, run)
}

func (s *Server) proveitHoldouts(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, map[string]any{"holdouts": engine.HoldoutManifest()})
	case http.MethodPost:
		var in struct {
			ReleaseID string         `json:"release_id"`
			Parts     map[string]any `json:"parts"`
			DomainID  string         `json:"domain_id"`
			SplitID   string         `json:"split_id"`
			Purpose   string         `json:"purpose"`
			Action    string         `json:"action"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		switch strings.ToLower(strings.TrimSpace(in.Action)) {
		case "access":
			row, err := s.Factory.AccessSealedHoldout(actor(r).ID, in.DomainID, in.SplitID, in.Purpose)
			writeResult(w, row, err)
		default:
			row, err := s.Factory.FreezeRelease(in.ReleaseID, in.Parts)
			writeResult(w, row, err)
		}
	default:
		writeMethod(w, "GET or POST /api/proveit/holdouts")
	}
}

func (s *Server) proveitHoldoutByDomain(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/proveit/holdouts/{domain}")
		return
	}
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/proveit/holdouts/"), "/")
	for _, row := range engine.HoldoutManifest() {
		if row["domain_id"] == id {
			access, err := s.Factory.ListHoldoutAccess(id)
			if err != nil {
				writeErr(w, err)
				return
			}
			writeJSON(w, 200, map[string]any{"holdout": row, "access": access})
			return
		}
	}
	writeJSON(w, 404, map[string]any{"error": "unknown benchmark domain"})
}

func (s *Server) proveitFDRGate(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		row, err := s.Factory.LatestFDRGate()
		writeResult(w, row, err)
	case http.MethodPost:
		if err := s.requireOwnerOrPolicy(r, "FDR gate writes require owner or policy authority"); err != nil {
			writeErr(w, err)
			return
		}
		var in struct {
			Trials []engine.FDRTrial `json:"trials"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		report, run, err := s.Factory.RecordFDRGate(in.Trials)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"report": report, "run": run})
	default:
		writeMethod(w, "GET or POST /api/proveit/fdr-gate")
	}
}

func (s *Server) proveitReleaseGate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethod(w, "POST /api/proveit/release-gate")
		return
	}
	if err := s.requireOwnerOrPolicy(r, "release gate writes require owner or policy authority"); err != nil {
		writeErr(w, err)
		return
	}
	var in struct {
		ReleaseID      string            `json:"release_id"`
		ConfigHash     string            `json:"config_hash"`
		HoldoutResults map[string]any    `json:"holdout_results"`
		Trials         []engine.FDRTrial `json:"trials"`
		RetiredSeeds   []int             `json:"retired_seeds"`
		ReleaseSeed    int               `json:"release_seed"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	report, err := s.Factory.EvaluateReleaseGate(in.ReleaseID, in.ConfigHash, in.HoldoutResults, in.Trials, in.RetiredSeeds, in.ReleaseSeed)
	writeResult(w, report, err)
}

func (s *Server) proveitScorecards(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/proveit/scorecards")
		return
	}
	writeJSON(w, 200, map[string]any{"scorecards": engine.ListProveItScorecards()})
}

func (s *Server) proveitScorecard(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		card, err := engine.LoadProveItScorecard("latest")
		if err != nil {
			writeJSON(w, 404, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, 200, card)
	case http.MethodPost:
		var in struct {
			Recorded map[string]any `json:"recorded"`
			Version  string         `json:"version"`
			Commit   string         `json:"commit"`
			OutDir   string         `json:"out_dir"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		if err := s.requireOwnerOrPolicy(r, "scorecard writes require owner or policy authority"); err != nil {
			writeErr(w, err)
			return
		}
		if in.Recorded == nil {
			in.Recorded = map[string]any{}
		}
		if strings.TrimSpace(in.OutDir) != "" {
			confined, confErr := confine.PathForWrite(s.AllowedRoot, in.OutDir)
			if confErr != nil {
				writeErr(w, confineWriteError(confErr))
				return
			}
			in.OutDir = confined
		} else if strings.TrimSpace(s.AllowedRoot) == "" {
			writeErr(w, errs.NewForbidden("HTTP path loads require AGENT_FACTORY_ALLOWED_ROOT; send an inline payload"))
			return
		}
		report, err := s.Factory.GenerateProveItScorecard(in.Recorded, in.Version, in.Commit, in.OutDir)
		writeResult(w, report, err)
	default:
		writeMethod(w, "GET or POST /api/proveit/scorecard")
	}
}

func (s *Server) proveitScorecardByVersion(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/proveit/scorecard/{version}")
		return
	}
	version := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/proveit/scorecard/"), "/")
	if id := r.PathValue("version"); id != "" {
		version = id
	}
	if err := confine.SafeSegment(strings.TrimPrefix(version, "v")); err != nil {
		writeErr(w, err)
		return
	}
	card, err := engine.LoadProveItScorecard(version)
	if err != nil {
		writeJSON(w, 404, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, card)
}

func (s *Server) proveitDiscover(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethod(w, "POST /api/proveit/discover")
		return
	}
	var in struct {
		DomainID  string           `json:"domain_id"`
		Discovery []map[string]any `json:"discovery"`
		Holdout   []map[string]any `json:"holdout"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	result, err := s.Factory.ConfirmDiscovery(in.DomainID, in.Discovery, in.Holdout)
	writeResult(w, result, err)
}

func (s *Server) statsBinomial(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethod(w, "POST /api/stats/binomial")
		return
	}
	var in struct {
		K int `json:"k"`
		N int `json:"n"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"k": in.K, "n": in.N, "p_value": learning.BinomialTail(in.K, in.N)})
}

func (s *Server) statsAdjust(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethod(w, "POST /api/stats/adjust")
		return
	}
	var in struct {
		PValues []float64 `json:"p_values"`
		Method  string    `json:"method"`
		Alpha   float64   `json:"alpha"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	if in.Alpha <= 0 {
		in.Alpha = learning.DefaultAlpha
	}
	writeJSON(w, 200, map[string]any{
		"method": in.Method, "alpha": in.Alpha,
		"adjusted": learning.AdjustPValues(in.PValues, in.Method),
		"family":   learning.AdjustFamily(in.PValues, in.Method, in.Alpha),
	})
}

func (s *Server) statsSliceSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethod(w, "POST /api/stats/slice-search")
		return
	}
	var in struct {
		Records    []map[string]any `json:"records"`
		Dimensions []string         `json:"dimensions"`
		Outcome    string           `json:"outcome"`
		Threshold  float64          `json:"threshold"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"findings": engine.SQLSliceSearch(in.Records, in.Dimensions, in.Outcome, in.Threshold)})
}
