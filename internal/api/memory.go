package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
)

func (s *Server) domainMemory(w http.ResponseWriter, r *http.Request, domainID string) {
	switch r.Method {
	case http.MethodGet:
		d, err := s.fac(r).ListDomains()
		if err != nil {
			writeErr(w, err)
			return
		}
		for _, item := range d {
			if item.ID == domainID {
				writeJSON(w, 200, map[string]any{"decision_memory": item.DecisionMemory, "memory": item.Memory})
				return
			}
		}
		writeErr(w, errUnknownDomain(domainID))
	case http.MethodPost:
		var in struct {
			Enabled        bool   `json:"enabled"`
			GovernanceMode string `json:"governance_mode"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		d, err := s.fac(r).SetMemoryConfig(domainID, actor(r).ID, in.Enabled, in.GovernanceMode)
		writeResult(w, d.Public(), err)
	default:
		writeMethod(w, "GET or POST /api/domains/{id}/memory")
	}
}

func (s *Server) memories(w http.ResponseWriter, r *http.Request) {
	domainID := r.URL.Query().Get("domain_id")
	if domainID == "" {
		writeJSON(w, 400, map[string]any{"error": "domain_id is required"})
		return
	}
	rows, err := s.fac(r).ListDomainMemories(domainID, r.URL.Query().Get("kind"))
	writeResult(w, rows, err)
}

func (s *Server) memoryByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/memories/"), "/")
	parts := strings.Split(path, "/")
	if len(parts) == 0 || parts[0] == "" {
		writeMethod(w, "GET /api/memories/{id}")
		return
	}
	id := parts[0]
	if len(parts) == 2 && parts[1] == "promote" {
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/memories/{id}/promote")
			return
		}
		rec, err := s.fac(r).PromoteMemory(id, actor(r).ID)
		writeResult(w, rec, err)
		return
	}
	if len(parts) == 2 && parts[1] == "quarantine" {
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/memories/{id}/quarantine")
			return
		}
		var in struct {
			Reason string `json:"reason"`
		}
		_ = readJSON(r, &in)
		rec, err := s.fac(r).QuarantineMemory(id, actor(r).ID, in.Reason)
		writeResult(w, rec, err)
		return
	}
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/memories/{id}")
		return
	}
	rec, err := s.fac(r).GetMemory(id)
	writeResult(w, rec, err)
}

func (s *Server) memoryMCP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethod(w, "POST /api/mcp")
		return
	}
	var req struct {
		JSONRPC string         `json:"jsonrpc"`
		ID      any            `json:"id"`
		Method  string         `json:"method"`
		Params  map[string]any `json:"params"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, 400, map[string]any{"error": "invalid JSON-RPC body"})
		return
	}
	if req.Method == "tools/call" {
		name, _ := req.Params["name"].(string)
		if name == "submit_finding" {
			if err := s.requireScope(r, "findings"); err != nil {
				writeErr(w, err)
				return
			}
		}
	}
	result, err := s.fac(r).HandleOperatorMCP(actor(r).ID, req.Method, req.Params)
	if err != nil {
		writeJSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32000, "message": err.Error()}})
		return
	}
	writeJSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
}

func errUnknownDomain(id string) error {
	return &domainError{id: id}
}

type domainError struct{ id string }

func (e *domainError) Error() string { return "unknown domain " + e.id }

var _ = model.MemoryRecord{}
