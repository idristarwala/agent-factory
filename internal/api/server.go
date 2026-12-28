package api

import (
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/model"
)

type Server struct {
	Factory *engine.Factory
	UI      fs.FS
}

func New(f *engine.Factory, ui fs.FS) *Server { return &Server{Factory: f, UI: ui} }

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.health)
	mux.HandleFunc("/api/status", s.status)
	mux.HandleFunc("/api/cases", s.cases)
	mux.HandleFunc("/api/proposals", s.proposals)
	mux.HandleFunc("/api/lessons", s.lessons)
	mux.HandleFunc("/api/actions", s.actions)
	mux.HandleFunc("/api/explain/", s.explain)
	mux.HandleFunc("/api/define", s.define)
	mux.HandleFunc("/api/admit", s.admit)
	mux.HandleFunc("/api/observe", s.observe)
	mux.HandleFunc("/api/propose", s.propose)
	mux.HandleFunc("/api/check", s.check)
	mux.HandleFunc("/api/decide", s.decide)
	mux.HandleFunc("/api/preview", s.preview)
	mux.HandleFunc("/api/authorize", s.authorize)
	mux.HandleFunc("/api/execute", s.execute)
	mux.HandleFunc("/api/settle", s.settle)
	mux.HandleFunc("/api/feedback", s.feedback)
	mux.HandleFunc("/api/lessons/pause", s.pause)
	mux.HandleFunc("/api/lessons/withdraw", s.withdraw)
	mux.HandleFunc("/api/lessons/activate", s.activate)
	mux.HandleFunc("/api/conflicts", s.conflicts)
	if s.UI != nil {
		mux.Handle("/", spa(s.UI))
	}
	return limit(mux)
}

func (s *Server) Listen(addr string) error {
	srv := &http.Server{
		Addr: addr, Handler: s.Handler(),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second,
	}
	return srv.ListenAndServe()
}

func limit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		next.ServeHTTP(w, r)
	})
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) status(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{"counts": s.Factory.CaseCounts(""), "provider": s.Factory.Provider.Name()})
}

func (s *Server) cases(w http.ResponseWriter, _ *http.Request) {
	rows, _ := s.Factory.Store.All("case")
	writeJSON(w, 200, rows)
}

func (s *Server) proposals(w http.ResponseWriter, r *http.Request) {
	if id := r.URL.Query().Get("id"); id != "" {
		writeJSON(w, 200, s.Factory.Explain(id))
		return
	}
	rows, _ := s.Factory.Store.All("proposal")
	writeJSON(w, 200, rows)
}

func (s *Server) lessons(w http.ResponseWriter, _ *http.Request) {
	rows, _ := s.Factory.Store.All("lesson")
	writeJSON(w, 200, rows)
}

func (s *Server) actions(w http.ResponseWriter, _ *http.Request) {
	rows, _ := s.Factory.Store.All("action")
	writeJSON(w, 200, rows)
}

func (s *Server) explain(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/explain/")
	writeJSON(w, 200, s.Factory.Explain(id))
}

func (s *Server) define(w http.ResponseWriter, r *http.Request) {
	var in engine.DefineInput
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	d, cfg, err := s.Factory.Define(in)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"domain": d, "configuration": cfg})
}

func (s *Server) admit(w http.ResponseWriter, r *http.Request) {
	var in struct {
		DomainID string   `json:"domain_id"`
		ItemID   string   `json:"item_id"`
		Related  []string `json:"related"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	c, err := s.Factory.Admit(in.DomainID, in.ItemID, in.Related, "")
	writeResult(w, c, err)
}

func (s *Server) observe(w http.ResponseWriter, r *http.Request) {
	var in struct {
		CaseID string   `json:"case_id"`
		Facts  []string `json:"facts"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	snap, err := s.Factory.Observe(in.CaseID, in.Facts)
	writeResult(w, snap, err)
}

func (s *Server) propose(w http.ResponseWriter, r *http.Request) {
	var in struct {
		CaseID          string `json:"case_id"`
		ConfigurationID string `json:"configuration_id"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	prop, err := s.Factory.Propose(in.CaseID, in.ConfigurationID)
	writeResult(w, prop, err)
}

func (s *Server) check(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProposalID string   `json:"proposal_id"`
		Skip       []string `json:"skip"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	skip := map[string]bool{}
	for _, name := range in.Skip {
		skip[name] = true
	}
	res, err := s.Factory.Check(in.ProposalID, skip)
	writeResult(w, res, err)
}

func (s *Server) decide(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProposalID string `json:"proposal_id"`
		ActorID    string `json:"actor_id"`
		Verdict    string `json:"verdict"`
		Comment    string `json:"comment"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	dec, err := s.Factory.Decide(in.ProposalID, in.ActorID, in.Verdict, in.Comment, "")
	writeResult(w, dec, err)
}

func (s *Server) preview(w http.ResponseWriter, r *http.Request) {
	var in struct {
		CaseID        string              `json:"case_id"`
		Target        string              `json:"target"`
		Content       map[string]any      `json:"content"`
		ReliedOn      map[string]any      `json:"relied_on"`
		Reversibility model.Reversibility `json:"reversibility"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	action, preview, err := s.Factory.Preview(in.CaseID, in.Target, in.Content, in.ReliedOn, in.Reversibility, nil, "")
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"action": action, "preview": preview})
}

func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PreviewID string `json:"preview_id"`
		ActorID   string `json:"actor_id"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	auth, err := s.Factory.Authorize(in.PreviewID, in.ActorID, 1, "", "")
	writeResult(w, auth, err)
}

func (s *Server) execute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ActionID string `json:"action_id"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	receipt, err := s.Factory.Execute(in.ActionID, nil)
	writeResult(w, receipt, err)
}

func (s *Server) settle(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ActionID string `json:"action_id"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	receipt, err := s.Factory.Settle(in.ActionID, nil)
	writeResult(w, receipt, err)
}

func (s *Server) feedback(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Speaker    string         `json:"speaker_id"`
		Words      string         `json:"words"`
		LookingAt  map[string]any `json:"looking_at"`
		CaseID     string         `json:"case_id"`
		ProposalID string         `json:"proposal_id"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	fb, err := s.Factory.RecordFeedback(in.Speaker, in.Words, in.LookingAt, in.CaseID, in.ProposalID, nil)
	writeResult(w, fb, err)
}

func (s *Server) pause(w http.ResponseWriter, r *http.Request) {
	var in struct{ LessonID, ActorID string }
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	res, err := s.Factory.PauseLesson(in.LessonID, in.ActorID)
	writeResult(w, res, err)
}

func (s *Server) withdraw(w http.ResponseWriter, r *http.Request) {
	var in struct{ LessonID, ActorID string }
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	res, err := s.Factory.WithdrawLesson(in.LessonID, in.ActorID)
	writeResult(w, res, err)
}

func (s *Server) activate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		LessonID string   `json:"lesson_id"`
		ActorID  string   `json:"actor_id"`
		Consent  []string `json:"consented_case_ids"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	cfg, err := s.Factory.ActivateLesson(in.LessonID, in.ActorID, in.Consent)
	writeResult(w, cfg, err)
}

func (s *Server) conflicts(w http.ResponseWriter, _ *http.Request) {
	rows, _ := s.Factory.Store.All("conflict")
	writeJSON(w, 200, rows)
}

func spa(ui fs.FS) http.Handler {
	fileServer := http.FileServer(http.FS(ui))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path == "" {
			path = "index.html"
		}
		if _, err := fs.Stat(ui, path); err != nil {
			r.URL.Path = "/"
			w.Header().Set("Cache-Control", "no-store")
			fileServer.ServeHTTP(w, r)
			return
		}
		if strings.Contains(path, ".") && path != "index.html" {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-store")
		}
		fileServer.ServeHTTP(w, r)
	})
}

func readJSON(r *http.Request, dest any) error {
	defer r.Body.Close()
	return json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(dest)
}

func writeResult(w http.ResponseWriter, v any, err error) {
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, v)
}

func writeErr(w http.ResponseWriter, err error) {
	code := 400
	if errs.IsConflict(err) {
		code = 409
	}
	writeJSON(w, code, map[string]any{"error": err.Error()})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
