package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/idristarwala/agent-factory/internal/auth"
	"github.com/idristarwala/agent-factory/internal/confine"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/model"
)

func (s *Server) confineCasesPath(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", nil
	}
	return confine.Path(s.AllowedRoot, path)
}

func confineWriteError(err error) error {
	if err == nil {
		return nil
	}
	if errs.IsForbidden(err) {
		return err
	}
	return errs.NewForbidden(err.Error())
}

func webhookPath(path string) bool {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	return len(parts) == 6 && parts[0] == "api" && parts[1] == "domains" && parts[3] == "triggers" && parts[4] == "webhook" && parts[2] != "" && parts[5] != ""
}

func (s *Server) deliveries(w http.ResponseWriter, r *http.Request) {
	s.actions(w, r)
}

func (s *Server) deliveryByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/deliveries/"), "/")
	if path == "" {
		s.deliveries(w, r)
		return
	}
	id, suffix, _ := strings.Cut(path, "/")
	switch suffix {
	case "verify":
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/deliveries/{id}/verify")
			return
		}
		action, err := s.fac(r).VerifyDelivery(id)
		writeResult(w, action, err)
	case "undo":
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/deliveries/{id}/undo")
			return
		}
		var in struct {
			Reason string `json:"reason"`
		}
		_ = readJSON(r, &in)
		action, err := s.fac(r).UndoDelivery(id, actor(r).ID, in.Reason)
		writeResult(w, action, err)
	default:
		if r.Method != http.MethodGet {
			writeMethod(w, "GET /api/deliveries/{id}")
			return
		}
		writeJSON(w, 200, s.fac(r).Explain(id))
	}
}

func (s *Server) actionByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/actions/"), "/")
	if path == "" {
		s.actions(w, r)
		return
	}
	cloned := r.Clone(r.Context())
	cloned.URL.Path = "/api/deliveries/" + path
	s.deliveryByID(w, cloned)
}

func (s *Server) domainWave2(w http.ResponseWriter, r *http.Request, path string) bool {
	parts := strings.Split(path, "/")
	if len(parts) < 2 {
		return false
	}
	domainID := parts[0]
	switch parts[1] {
	case "rules":
		s.domainRules(w, r, domainID, parts[2:])
		return true
	case "detectors":
		s.domainDetectors(w, r, domainID, parts[2:])
		return true
	case "past-answers":
		if len(parts) > 2 {
			return false
		}
		s.pastAnswers(w, r, domainID)
		return true
	case "spending":
		if len(parts) > 2 {
			return false
		}
		s.spending(w, r, domainID)
		return true
	case "improve":
		s.improveSwarm(w, r, domainID)
		return true
	case "evaluate":
		s.domainEvaluate(w, r, domainID)
		return true
	case "evaluations":
		if r.Method != http.MethodGet {
			writeMethod(w, "GET /api/domains/{id}/evaluations")
			return true
		}
		rows, err := s.fac(r).ListEvalRuns(domainID)
		writeResult(w, rows, err)
		return true
	case "decision-memory":
		s.domainDecisionMemory(w, r, domainID)
		return true
	case "memory":
		s.domainMemory(w, r, domainID)
		return true
	case "memory-curator":
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/domains/{id}/memory-curator")
			return true
		}
		out, err := s.fac(r).RunMemoryCurator(domainID)
		writeResult(w, out, err)
		return true
	case "triggers":
		s.domainTriggers(w, r, domainID, parts[2:])
		return true
	case "diagnose":
		s.domainDiagnose(w, r, domainID)
		return true
	case "drift":
		if r.Method != http.MethodGet {
			writeMethod(w, "GET /api/domains/{id}/drift")
			return true
		}
		if r.URL.Query().Get("attribution") == "1" || r.URL.Query().Get("leave_one_out") == "1" {
			rows, err := s.fac(r).LeaveOneOutDrift(domainID)
			writeResult(w, rows, err)
			return true
		}
		rows, err := s.fac(r).ListDriftMetrics(domainID)
		writeResult(w, rows, err)
		return true
	default:
		return false
	}
}

func (s *Server) domainEvaluate(w http.ResponseWriter, r *http.Request, domainID string) {
	if r.Method != http.MethodPost {
		writeMethod(w, "POST /api/domains/{id}/evaluate")
		return
	}
	var in struct {
		CasesPath string               `json:"cases_path"`
		Cases     []engine.LabeledCase `json:"cases"`
		Mode      string               `json:"mode"`
		Live      bool                 `json:"live"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	mode := in.Mode
	if in.Live {
		mode = "live"
	}
	casesPath, err := s.confineCasesPath(in.CasesPath)
	if err != nil {
		writeErr(w, err)
		return
	}
	run, err := s.fac(r).EvaluateLabeledCases(domainID, actor(r).ID, casesPath, mode, in.Cases)
	writeResult(w, run, err)
}

func (s *Server) domainDecisionMemory(w http.ResponseWriter, r *http.Request, domainID string) {
	switch r.Method {
	case http.MethodGet:
		rows, err := s.fac(r).ListDomains()
		if err != nil {
			writeErr(w, err)
			return
		}
		for _, d := range rows {
			if d.ID == domainID {
				writeJSON(w, 200, d.DecisionMemory)
				return
			}
		}
		writeErr(w, errs.Refuse("unknown domain "+domainID))
	case http.MethodPost:
		var in struct {
			Enabled bool `json:"enabled"`
			TopK    int  `json:"top_k"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		d, err := s.fac(r).SetDecisionMemory(domainID, actor(r).ID, in.Enabled, in.TopK)
		writeResult(w, d.Public(), err)
	default:
		writeMethod(w, "GET or POST /api/domains/{id}/decision-memory")
	}
}

func (s *Server) domainTriggers(w http.ResponseWriter, r *http.Request, domainID string, rest []string) {
	if len(rest) >= 2 && rest[0] == "webhook" {
		s.ingestWebhook(w, r, domainID, rest[1])
		return
	}
	if len(rest) == 1 && rest[0] == "runs" {
		rows, err := s.fac(r).ListTriggerRuns(domainID, r.URL.Query().Get("trigger_id"))
		writeResult(w, rows, err)
		return
	}
	if len(rest) == 0 {
		switch r.Method {
		case http.MethodGet:
			rows, err := s.fac(r).ListTriggers(domainID)
			writeResult(w, rows, err)
		case http.MethodPost:
			var in struct {
				model.InboundTrigger
				Secret  string `json:"secret"`
				Enabled *bool  `json:"enabled"`
			}
			if err := readJSON(r, &in); err != nil {
				writeErr(w, err)
				return
			}
			in.InboundTrigger.Secret = in.Secret
			in.DomainID = domainID
			if in.Kind == "" {
				in.Kind = "schedule"
			}
			in.InboundTrigger.Enabled = r.URL.Query().Get("enabled") != "0"
			if in.Enabled != nil {
				in.InboundTrigger.Enabled = *in.Enabled
			}
			tr, err := s.fac(r).UpsertTrigger(actor(r).ID, in.InboundTrigger)
			if err == nil && tr.Kind == "webhook" {
				// Return the generated secret once so the operator can configure the sender.
				if stored, getErr := s.fac(r).Store.GetTrigger(tr.ID); getErr == nil && stored != nil {
					writeJSON(w, 200, map[string]any{
						"id": stored.ID, "domain_id": stored.DomainID, "kind": stored.Kind, "enabled": stored.Enabled,
						"has_secret": stored.Secret != "", "secret": stored.Secret, "replay_window_seconds": stored.ReplayWindowSec,
					})
					return
				}
			}
			writeResult(w, tr, err)
		default:
			writeMethod(w, "GET or POST /api/domains/{id}/triggers")
		}
		return
	}
	writeErr(w, errs.Refuse("unknown trigger route"))
}

func (s *Server) ingestWebhook(w http.ResponseWriter, r *http.Request, domainID, triggerID string) {
	if r.Method != http.MethodPost {
		writeMethod(w, "POST /api/domains/{id}/triggers/webhook/{trigger_id}")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErr(w, err)
		return
	}
	sig := r.Header.Get(auth.SignatureHeader)
	if sig == "" {
		sig = r.Header.Get(auth.HubSignatureHeader)
	}
	run, err := s.fac(r).IngestWebhookContext(r.Context(), domainID, triggerID, sig, r.Header.Get(auth.TimestampHeader), r.Header.Get("Idempotency-Key"), body)
	writeResult(w, run, err)
}

func (s *Server) triggerRuns(w http.ResponseWriter, r *http.Request) {
	rows, err := s.fac(r).ListTriggerRuns(r.URL.Query().Get("domain_id"), r.URL.Query().Get("trigger_id"))
	writeResult(w, rows, err)
}

func (s *Server) evaluations(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		var in struct {
			DomainID  string               `json:"domain_id"`
			CasesPath string               `json:"cases_path"`
			Cases     []engine.LabeledCase `json:"cases"`
			Mode      string               `json:"mode"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeErr(w, err)
			return
		}
		casesPath, pathErr := s.confineCasesPath(in.CasesPath)
		if pathErr != nil {
			writeErr(w, pathErr)
			return
		}
		run, err := s.fac(r).EvaluateLabeledCases(in.DomainID, actor(r).ID, casesPath, in.Mode, in.Cases)
		writeResult(w, run, err)
		return
	}
	rows, err := s.fac(r).ListEvalRuns(r.URL.Query().Get("domain_id"))
	writeResult(w, rows, err)
}
