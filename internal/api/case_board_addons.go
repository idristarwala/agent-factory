package api

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/idristarwala/agent-factory/internal/confine"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/model"
)

func (s *Server) caseLineage(w http.ResponseWriter, r *http.Request, caseID string) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/cases/{id}/lineage")
		return
	}
	view, err := s.fac(r).CaseLineage(caseID)
	writeResult(w, view, err)
}

func (s *Server) caseBoard(w http.ResponseWriter, r *http.Request, caseID string) {
	switch r.Method {
	case http.MethodGet:
		view, err := s.fac(r).CaseBoardView(caseID)
		writeResult(w, view, err)
	case http.MethodPost:
		var in struct {
			Kind         string   `json:"kind"`
			Body         string   `json:"body"`
			Message      string   `json:"message"`
			Mentions     []string `json:"mentions"`
			EvidenceRefs []string `json:"evidence_refs"`
			// The Idempotency-Key header works too.
			IdempotencyKey string `json:"idempotency_key"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		body := in.Body
		if body == "" {
			body = in.Message
		}
		msg, err := s.fac(r).PostBoardMessage(caseID, engine.BoardPostInput{
			ActorID: actor(r).ID, AuthorRole: "operator", Kind: in.Kind, Body: body,
			Mentions: in.Mentions, EvidenceRefs: in.EvidenceRefs, IdempotencyKey: cmp.Or(in.IdempotencyKey, r.Header.Get("Idempotency-Key")),
		})
		writeResult(w, msg, err)
	default:
		writeMethod(w, "GET or POST /api/cases/{id}/board")
	}
}

func (s *Server) caseBoardStream(w http.ResponseWriter, r *http.Request, caseID string) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/cases/{id}/board/stream")
		return
	}
	if _, err := s.fac(r).CaseBoardView(caseID); err != nil {
		writeErr(w, err)
		return
	}
	stream, ok := openStream(w)
	if !ok {
		return
	}
	// Subscribe before reading the board, so a message posted in between is not
	// lost. It can then arrive twice, and the sequence number tells.
	ch, cancel := s.fac(r).SubscribeBoard(caseID)
	defer cancel()
	sent := 0
	view, _ := s.fac(r).CaseBoardView(caseID)
	for _, msg := range view.Messages {
		sent = max(sent, msg.Seq)
		raw, _ := json.Marshal(msg)
		fmt.Fprintf(stream, "event: board\ndata: %s\n\n", raw)
	}
	stream.Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			if msg.Seq > 0 && msg.Seq <= sent {
				continue
			}
			raw, _ := json.Marshal(msg)
			fmt.Fprintf(stream, "event: board\ndata: %s\n\n", raw)
			stream.Flush()
		}
	}
}

func (s *Server) addons(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		rows, err := s.fac(r).ListAddons()
		writeResult(w, rows, err)
	case http.MethodPost:
		var in struct {
			Path    string              `json:"path"`
			Package *model.AddonPackage `json:"package"`
			Global  bool                `json:"global"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		var (
			addon model.InstalledAddon
			err   error
		)
		if strings.TrimSpace(in.Path) != "" {
			confined, confErr := confine.Path(s.AllowedRoot, in.Path)
			if confErr != nil {
				writeErr(w, confErr)
				return
			}
			addon, err = s.fac(r).InstallAddonDir(actor(r).ID, confined, in.Global)
		} else if in.Package != nil {
			addon, err = s.fac(r).InstallAddon(actor(r).ID, *in.Package, in.Global)
		} else {
			writeErr(w, errs.Refuse("path or package is required"))
			return
		}
		writeResult(w, addon, err)
	default:
		writeMethod(w, "GET or POST /api/addons")
	}
}

func (s *Server) addonByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/addons/"), "/")
	if path == "" {
		s.addons(w, r)
		return
	}
	parts := strings.Split(path, "/")
	name := parts[0]
	version := r.URL.Query().Get("version")
	if len(parts) >= 2 && parts[1] != "review" && parts[1] != "pin" && parts[1] != "remove" {
		version = parts[1]
	}
	action := ""
	if len(parts) >= 2 {
		action = parts[len(parts)-1]
	}
	switch action {
	case "review":
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/addons/{name}/review")
			return
		}
		var in struct {
			Version string `json:"version"`
		}
		_ = readJSON(r, &in)
		if in.Version != "" {
			version = in.Version
		}
		addon, err := s.fac(r).ReviewAddon(actor(r).ID, name, version)
		writeResult(w, addon, err)
	case "pin":
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/addons/{name}/pin")
			return
		}
		var in struct {
			Version  string `json:"version"`
			DomainID string `json:"domain_id"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		if in.Version != "" {
			version = in.Version
		}
		pin, err := s.fac(r).PinAddon(actor(r).ID, in.DomainID, name, version)
		writeResult(w, pin, err)
	case "remove":
		if r.Method != http.MethodPost && r.Method != http.MethodDelete {
			writeMethod(w, "POST or DELETE /api/addons/{name}/remove")
			return
		}
		var in struct {
			Version  string `json:"version"`
			DomainID string `json:"domain_id"`
		}
		_ = readJSON(r, &in)
		if in.Version != "" {
			version = in.Version
		}
		if in.DomainID != "" {
			err := s.fac(r).UnpinAddon(actor(r).ID, in.DomainID, name)
			writeResult(w, map[string]any{"ok": err == nil, "domain_id": in.DomainID, "name": name}, err)
			return
		}
		err := s.fac(r).RemoveAddon(actor(r).ID, name, version)
		writeResult(w, map[string]any{"ok": err == nil, "name": name, "version": version}, err)
	default:
		if r.Method != http.MethodGet {
			writeMethod(w, "GET /api/addons/{name}")
			return
		}
		view, err := s.fac(r).InspectAddon(name, version)
		writeResult(w, view, err)
	}
}

func (s *Server) domainPipelines(w http.ResponseWriter, r *http.Request, domainID string) {
	switch r.Method {
	case http.MethodGet:
		d, err := s.fac(r).ListDomains()
		if err != nil {
			writeErr(w, err)
			return
		}
		for _, item := range d {
			if item.ID == domainID {
				writeJSON(w, 200, map[string]any{"domain_id": domainID, "pipeline_links": item.PipelineLinks, "downstream_domains": item.DownstreamDomains})
				return
			}
		}
		writeErr(w, errs.Refuse("unknown domain "+domainID))
	case http.MethodPost:
		var in struct {
			Links             []model.PipelineLink `json:"links"`
			PipelineLinks     []model.PipelineLink `json:"pipeline_links"`
			DownstreamDomains []model.PipelineLink `json:"downstream_domains"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		links := in.Links
		if len(links) == 0 {
			links = in.PipelineLinks
		}
		if len(links) == 0 {
			links = in.DownstreamDomains
		}
		d, err := s.fac(r).SetPipelineLinks(domainID, actor(r).ID, links)
		writeResult(w, d.Public(), err)
	default:
		writeMethod(w, "GET or POST /api/domains/{id}/pipelines")
	}
}

func (s *Server) domainAddons(w http.ResponseWriter, r *http.Request, domainID string) {
	if r.Method == http.MethodGet {
		pins, err := s.fac(r).Store.ListAddonPins(domainID)
		writeResult(w, pins, err)
		return
	}
	if r.Method != http.MethodPost {
		writeMethod(w, "GET or POST /api/domains/{id}/addons")
		return
	}
	var in struct {
		Name    string `json:"name"`
		Version string `json:"version"`
		Action  string `json:"action"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	if in.Action == "unpin" || in.Action == "remove" {
		err := s.fac(r).UnpinAddon(actor(r).ID, domainID, in.Name)
		writeResult(w, map[string]any{"ok": err == nil}, err)
		return
	}
	pin, err := s.fac(r).PinAddon(actor(r).ID, domainID, in.Name, in.Version)
	writeResult(w, pin, err)
}
