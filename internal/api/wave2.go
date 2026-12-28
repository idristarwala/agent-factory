package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/idristarwala/agent-factory/internal/auth"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/model"
)

func webhookPath(path string) bool {
	return strings.Contains(path, "/triggers/webhook/")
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
			writeErr(w, errs.Refuse("POST /api/deliveries/{id}/verify is required"))
			return
		}
		action, err := s.Factory.VerifyDelivery(id)
		writeResult(w, action, err)
	case "undo":
		if r.Method != http.MethodPost {
			writeErr(w, errs.Refuse("POST /api/deliveries/{id}/undo is required"))
			return
		}
		var in struct {
			Reason string `json:"reason"`
		}
		_ = readJSON(r, &in)
		action, err := s.Factory.UndoDelivery(id, actor(r).ID, in.Reason)
		writeResult(w, action, err)
	default:
		if r.Method != http.MethodGet {
			writeErr(w, errs.Refuse("GET /api/deliveries/{id} is required"))
			return
		}
		writeJSON(w, 200, s.Factory.Explain(id))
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
	case "evaluate":
		s.domainEvaluate(w, r, domainID)
		return true
	case "evaluations":
		if r.Method != http.MethodGet {
			writeErr(w, errs.Refuse("GET /api/domains/{id}/evaluations is required"))
			return true
		}
		rows, err := s.Factory.ListEvalRuns(domainID)
		writeResult(w, rows, err)
		return true
	case "decision-memory":
		s.domainDecisionMemory(w, r, domainID)
		return true
	case "triggers":
		s.domainTriggers(w, r, domainID, parts[2:])
		return true
	default:
		return false
	}
}

func (s *Server) domainEvaluate(w http.ResponseWriter, r *http.Request, domainID string) {
	if r.Method != http.MethodPost {
		writeErr(w, errs.Refuse("POST /api/domains/{id}/evaluate is required"))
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
	run, err := s.Factory.EvaluateLabeledCases(domainID, actor(r).ID, in.CasesPath, mode, in.Cases)
	writeResult(w, run, err)
}

func (s *Server) domainDecisionMemory(w http.ResponseWriter, r *http.Request, domainID string) {
	switch r.Method {
	case http.MethodGet:
		rows, err := s.Factory.ListDomains()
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
		d, err := s.Factory.SetDecisionMemory(domainID, actor(r).ID, in.Enabled, in.TopK)
		writeResult(w, d, err)
	default:
		writeErr(w, errs.Refuse("GET or POST /api/domains/{id}/decision-memory is required"))
	}
}

func (s *Server) domainTriggers(w http.ResponseWriter, r *http.Request, domainID string, rest []string) {
	if len(rest) >= 2 && rest[0] == "webhook" {
		s.ingestWebhook(w, r, domainID, rest[1])
		return
	}
	if len(rest) == 1 && rest[0] == "runs" {
		rows, err := s.Factory.ListTriggerRuns(domainID, r.URL.Query().Get("trigger_id"))
		writeResult(w, rows, err)
		return
	}
	if len(rest) == 0 {
		switch r.Method {
		case http.MethodGet:
			rows, err := s.Factory.ListTriggers(domainID)
			writeResult(w, rows, err)
		case http.MethodPost:
			var in model.InboundTrigger
			if err := readJSON(r, &in); err != nil {
				writeErr(w, err)
				return
			}
			in.DomainID = domainID
			if in.Kind == "" {
				in.Kind = "schedule"
			}
			if !in.Enabled && r.URL.Query().Get("enabled") != "0" {
				in.Enabled = true
			}
			tr, err := s.Factory.UpsertTrigger(actor(r).ID, in)
			if err == nil && tr.Kind == "webhook" {
				// Return the generated secret once so the operator can configure the sender.
				if stored, getErr := s.Factory.Store.GetTrigger(tr.ID); getErr == nil && stored != nil {
					writeJSON(w, 200, map[string]any{
						"id": stored.ID, "domain_id": stored.DomainID, "kind": stored.Kind, "enabled": stored.Enabled,
						"has_secret": stored.Secret != "", "secret": stored.Secret, "replay_window_seconds": stored.ReplayWindowSec,
					})
					return
				}
			}
			writeResult(w, tr, err)
		default:
			writeErr(w, errs.Refuse("GET or POST /api/domains/{id}/triggers is required"))
		}
		return
	}
	writeErr(w, errs.Refuse("unknown trigger route"))
}

func (s *Server) ingestWebhook(w http.ResponseWriter, r *http.Request, domainID, triggerID string) {
	if r.Method != http.MethodPost {
		writeErr(w, errs.Refuse("POST /api/domains/{id}/triggers/webhook/{trigger_id} is required"))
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
	run, err := s.Factory.IngestWebhook(domainID, triggerID, sig, r.Header.Get(auth.TimestampHeader), r.Header.Get("Idempotency-Key"), body)
	writeResult(w, run, err)
}

func (s *Server) triggerRuns(w http.ResponseWriter, r *http.Request) {
	rows, err := s.Factory.ListTriggerRuns(r.URL.Query().Get("domain_id"), r.URL.Query().Get("trigger_id"))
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
		run, err := s.Factory.EvaluateLabeledCases(in.DomainID, actor(r).ID, in.CasesPath, in.Mode, in.Cases)
		writeResult(w, run, err)
		return
	}
	rows, err := s.Factory.ListEvalRuns(r.URL.Query().Get("domain_id"))
	writeResult(w, rows, err)
}
