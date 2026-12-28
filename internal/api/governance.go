package api

import (
	"net/http"
	"strings"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/errs"
)

func (s *Server) pins(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		rows, err := s.Factory.ListPins(r.URL.Query().Get("domain_id"), r.URL.Query().Get("active") != "0")
		writeResult(w, rows, err)
	case http.MethodPost:
		var in struct {
			DomainID  string `json:"domain_id"`
			SubjectID string `json:"subject_id"`
			Field     string `json:"field"`
			Value     any    `json:"value"`
			Reason    string `json:"reason"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		pin, err := s.Factory.PinValue(in.DomainID, in.SubjectID, in.Field, actor(r).ID, in.Reason, in.Value)
		writeResult(w, pin, err)
	default:
		writeErr(w, errs.Refuse("GET or POST /api/pins is required"))
	}
}

func (s *Server) pinByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/pins/"), "/")
	if path == "" {
		s.pins(w, r)
		return
	}
	id := strings.TrimSuffix(path, "/release")
	id = strings.Trim(id, "/")
	if r.Method == http.MethodDelete || (r.Method == http.MethodPost && strings.HasSuffix(path, "/release")) {
		var in struct {
			Reason string `json:"reason"`
		}
		if r.Method == http.MethodPost {
			_ = readJSON(r, &in)
		}
		pin, err := s.Factory.ReleasePin(id, actor(r).ID, in.Reason)
		writeResult(w, pin, err)
		return
	}
	writeErr(w, errs.Refuse("DELETE /api/pins/{id} or POST /api/pins/{id}/release is required"))
}

func (s *Server) domainPins(w http.ResponseWriter, r *http.Request, path string) {
	parts := strings.Split(path, "/")
	if len(parts) < 2 || parts[1] != "pins" {
		writeErr(w, errs.Refuse("GET /api/domains/{id}/pins is required"))
		return
	}
	domainID := parts[0]
	if len(parts) == 2 {
		switch r.Method {
		case http.MethodGet:
			rows, err := s.Factory.ListPins(domainID, r.URL.Query().Get("active") != "0")
			writeResult(w, rows, err)
		case http.MethodPost:
			var in struct {
				SubjectID string `json:"subject_id"`
				Field     string `json:"field"`
				Value     any    `json:"value"`
				Reason    string `json:"reason"`
			}
			if err := readJSON(r, &in); err != nil {
				writeErr(w, err)
				return
			}
			pin, err := s.Factory.PinValue(domainID, in.SubjectID, in.Field, actor(r).ID, in.Reason, in.Value)
			writeResult(w, pin, err)
		default:
			writeErr(w, errs.Refuse("GET or POST /api/domains/{id}/pins is required"))
		}
		return
	}
	pinID := parts[2]
	if r.Method == http.MethodDelete || (r.Method == http.MethodPost && len(parts) >= 4 && parts[3] == "release") {
		pin, err := s.Factory.ReleasePin(pinID, actor(r).ID, "")
		writeResult(w, pin, err)
		return
	}
	writeErr(w, errs.Refuse("DELETE /api/domains/{id}/pins/{pin} is required"))
}

func (s *Server) proposalSets(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		rows, err := s.Factory.ListProposalSets(r.URL.Query().Get("domain_id"))
		writeResult(w, rows, err)
	case http.MethodPost:
		var in engine.CreateSetInput
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		set, err := s.Factory.CreateProposalSet(in)
		writeResult(w, set, err)
	default:
		writeErr(w, errs.Refuse("GET or POST /api/proposal-sets is required"))
	}
}

func (s *Server) proposalSetByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/proposal-sets/"), "/")
	if path == "" {
		s.proposalSets(w, r)
		return
	}
	if strings.HasSuffix(path, "/decide") {
		if r.Method != http.MethodPost {
			writeErr(w, errs.Refuse("POST /api/proposal-sets/{id}/decide is required"))
			return
		}
		id := strings.Trim(strings.TrimSuffix(path, "/decide"), "/")
		var in struct {
			Verdict         string `json:"verdict"`
			Comment         string `json:"comment"`
			ExpectedVersion int    `json:"expected_version"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		set, err := s.Factory.DecideProposalSet(id, actor(r).ID, in.Verdict, in.Comment, in.ExpectedVersion)
		writeResult(w, set, err)
		return
	}
	if r.Method != http.MethodGet {
		writeErr(w, errs.Refuse("GET /api/proposal-sets/{id} is required"))
		return
	}
	view, err := s.Factory.ProposalSetView(path)
	writeResult(w, view, err)
}

func (s *Server) approvalGroups(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, errs.Refuse("GET /api/approvals/groups is required"))
		return
	}
	rows, err := s.Factory.ListReviewGroups(r.URL.Query().Get("domain_id"))
	writeResult(w, rows, err)
}

func (s *Server) bulkPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, errs.Refuse("POST /api/approvals/bulk-preview is required"))
		return
	}
	var in struct {
		GroupKey    string   `json:"group_key"`
		ProposalIDs []string `json:"proposal_ids"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	preview, err := s.Factory.BulkPreview(actor(r).ID, in.GroupKey, in.ProposalIDs)
	writeResult(w, preview, err)
}

func (s *Server) bulkDecide(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, errs.Refuse("POST /api/approvals/bulk-decide is required"))
		return
	}
	var in struct {
		PreviewID   string                  `json:"preview_id"`
		PreviewHash string                  `json:"preview_hash"`
		Verdict     string                  `json:"verdict"`
		Comment     string                  `json:"comment"`
		Reason      string                  `json:"reason"`
		Items       []engine.BulkDecideItem `json:"items"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	result, err := s.Factory.BulkDecide(actor(r).ID, in.PreviewID, in.PreviewHash, in.Verdict, in.Comment, in.Reason, in.Items)
	writeResult(w, result, err)
}
