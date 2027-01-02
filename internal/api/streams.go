package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/streams"
)

func (s *Server) eventsStreamAlias(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/events/stream")
		return
	}
	q := r.URL.Query()
	if q.Get("live") == "" {
		q.Set("live", "sse")
	}
	if q.Get("offset") == "" {
		q.Set("offset", "-1")
	}
	r.URL.RawQuery = q.Encode()
	s.serveStream(w, r, engine.StreamEventsID())
}

func (s *Server) streams(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/streams"), "/")
	if path == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"streams": []string{"/api/v1/streams/events", "/api/v1/streams/domains/{id}/events", "/api/v1/streams/cases/{id}"},
		})
		return
	}
	id, err := s.resolveStreamID(path)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.serveStream(w, r, id)
}

func (s *Server) resolveStreamID(path string) (string, error) {
	switch {
	case path == "events":
		return engine.StreamEventsID(), nil
	case strings.HasPrefix(path, "domains/") && strings.HasSuffix(path, "/events"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "domains/"), "/events")
		id = strings.Trim(id, "/")
		if id == "" {
			return "", fmt.Errorf("unknown stream")
		}
		return engine.StreamDomainEventsID(id), nil
	case strings.HasPrefix(path, "cases/"):
		id := strings.Trim(strings.TrimPrefix(path, "cases/"), "/")
		if id == "" {
			return "", fmt.Errorf("unknown stream")
		}
		return engine.StreamCaseID(id), nil
	default:
		return "", fmt.Errorf("unknown stream")
	}
}

func (s *Server) serveStream(w http.ResponseWriter, r *http.Request, id string) {
	s.fac(r).EnsureStream(id)
	switch r.Method {
	case http.MethodPut:
		if err := s.requireStreamMutator(r); err != nil {
			writeErr(w, err)
			return
		}
		s.createStream(w, r, id)
	case http.MethodPost:
		if err := s.requireStreamMutator(r); err != nil {
			writeErr(w, err)
			return
		}
		s.appendStream(w, r, id)
	case http.MethodHead:
		s.headStream(w, r, id)
	case http.MethodGet:
		s.readStream(w, r, id)
	default:
		writeMethod(w, "GET, PUT, POST, or HEAD "+r.URL.Path)
	}
}

func (s *Server) createStream(w http.ResponseWriter, r *http.Request, id string) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	contentType := r.Header.Get("Content-Type")
	if contentType == "" {
		contentType = streams.DefaultContentType
	}
	closed := strings.EqualFold(r.Header.Get("Stream-Closed"), "true")
	if err := streams.RefuseForged(body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	rec, created, err := s.fac(r).StreamsBackend().Create(r.Context(), id, contentType, closed, body)
	if err != nil {
		if strings.Contains(err.Error(), "mismatch") {
			w.Header().Set("Content-Type", rec.ContentType)
			writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
			return
		}
		writeErr(w, err)
		return
	}
	w.Header().Set("Content-Type", rec.ContentType)
	w.Header().Set("Stream-Next-Offset", rec.TailOffset)
	if rec.Closed {
		w.Header().Set("Stream-Closed", "true")
	}
	if created {
		w.WriteHeader(http.StatusCreated)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (s *Server) appendStream(w http.ResponseWriter, r *http.Request, id string) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	opts, err := producerOpts(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	opts.Close = strings.EqualFold(r.Header.Get("Stream-Closed"), "true")
	if len(body) == 0 && !opts.Close {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "empty body"})
		return
	}
	if err := streams.RefuseForged(body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if len(body) > 0 {
		ct := r.Header.Get("Content-Type")
		head, headErr := s.fac(r).StreamsBackend().Head(r.Context(), id)
		if headErr != nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "stream not found"})
			return
		}
		if ct != "" && head.ContentType != "" && ct != head.ContentType {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "content type mismatch"})
			return
		}
	}
	result, err := s.fac(r).StreamsBackend().Append(r.Context(), id, body, opts)
	if result.StaleEpoch {
		w.Header().Set("Producer-Epoch", strconv.FormatInt(result.ProducerEpoch, 10))
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "stale producer epoch"})
		return
	}
	if result.SeqGap {
		w.Header().Set("Producer-Expected-Seq", strconv.FormatInt(result.ExpectedSeq, 10))
		w.Header().Set("Producer-Received-Seq", strconv.FormatInt(result.ReceivedSeq, 10))
		writeJSON(w, http.StatusConflict, map[string]any{"error": "producer sequence gap"})
		return
	}
	if err != nil {
		if strings.Contains(err.Error(), "closed") {
			w.Header().Set("Stream-Closed", "true")
			writeJSON(w, http.StatusConflict, map[string]any{"error": "stream closed"})
			return
		}
		if strings.Contains(err.Error(), "not found") {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "stream not found"})
			return
		}
		if strings.Contains(err.Error(), "epoch must start") {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		writeErr(w, err)
		return
	}
	w.Header().Set("Stream-Next-Offset", result.NextOffset)
	if result.Closed {
		w.Header().Set("Stream-Closed", "true")
	}
	if opts.HasProducer {
		w.Header().Set("Producer-Epoch", strconv.FormatInt(result.ProducerEpoch, 10))
		w.Header().Set("Producer-Seq", strconv.FormatInt(result.ProducerSeq, 10))
	}
	if result.Duplicate || opts.Close && len(body) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if opts.HasProducer {
		w.WriteHeader(http.StatusOK)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) headStream(w http.ResponseWriter, r *http.Request, id string) {
	rec, err := s.fac(r).StreamsBackend().Head(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "stream not found"})
		return
	}
	w.Header().Set("Content-Type", rec.ContentType)
	w.Header().Set("Stream-Next-Offset", rec.TailOffset)
	if rec.Closed {
		w.Header().Set("Stream-Closed", "true")
	}
	w.WriteHeader(http.StatusOK)
}

func (s *Server) readStream(w http.ResponseWriter, r *http.Request, id string) {
	live := r.URL.Query().Get("live")
	offset := r.URL.Query().Get("offset")
	if live == "sse" {
		s.sseStream(w, r, id, offset)
		return
	}
	if live == "long-poll" {
		if offset == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "offset is required"})
			return
		}
		got, err := s.fac(r).StreamsBackend().Wait(r.Context(), id, offset, 20*time.Second)
		if err != nil {
			writeErr(w, err)
			return
		}
		traceConsume(r.Context(), id, got.Messages)
		s.writeCatchup(w, got, true)
		return
	}
	got, err := s.fac(r).StreamsBackend().Read(r.Context(), id, offset, 1000)
	if err != nil {
		if strings.Contains(err.Error(), "invalid offset") {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid offset"})
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "stream not found"})
		return
	}
	traceConsume(r.Context(), id, got.Messages)
	s.writeCatchup(w, got, false)
}

func (s *Server) writeCatchup(w http.ResponseWriter, got streams.ReadResult, longPoll bool) {
	w.Header().Set("Content-Type", streamContentType(got.Stream.ContentType, streams.DefaultContentType))
	w.Header().Set("Stream-Next-Offset", got.NextOffset)
	w.Header().Set("ETag", fmt.Sprintf(`"%s:%s:%s"`, got.Stream.ID, got.NextOffset, got.Stream.TailOffset))
	if got.Cursor != "" && !got.Closed {
		w.Header().Set("Stream-Cursor", got.Cursor)
	}
	if got.UpToDate {
		w.Header().Set("Stream-Up-To-Date", "true")
	}
	if got.Closed {
		w.Header().Set("Stream-Closed", "true")
	}
	if longPoll && len(got.Messages) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.WriteHeader(http.StatusOK)
	if len(got.Body) > 0 {
		_, _ = w.Write(got.Body)
	}
}

func (s *Server) sseStream(w http.ResponseWriter, r *http.Request, id, offset string) {
	if last := strings.TrimSpace(r.Header.Get("Last-Event-ID")); last != "" {
		offset = last
	}
	if offset == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "offset is required"})
		return
	}
	// Fix "now" before the client sees the response and before the subscribe below,
	// so every later append counts as new.
	var headErr error
	if strings.TrimSpace(offset) == "now" {
		var head model.DurableStream
		head, headErr = s.fac(r).StreamsBackend().Head(r.Context(), id)
		if head.TailOffset != "" {
			offset = head.TailOffset
		}
	}
	stream, ok := openStream(w)
	if !ok || headErr != nil {
		return
	}
	deadline := time.Now().Add(55 * time.Second)
	next := offset
	// Subscribe before reading, so an append between a read and the wait below
	// still wakes this loop.
	wake, cancel := s.fac(r).StreamsBackend().Subscribe(id)
	defer cancel()
	for {
		got, err := s.fac(r).StreamsBackend().Read(r.Context(), id, next, 1000)
		if err != nil {
			return
		}
		traceConsume(r.Context(), id, got.Messages)
		if len(got.Body) > 0 {
			writeStreamEvent(stream, got.NextOffset, "data", got.Body)
		}
		control := map[string]any{"streamNextOffset": got.NextOffset}
		if got.UpToDate {
			control["upToDate"] = true
		}
		if got.Closed {
			control["streamClosed"] = true
			control["upToDate"] = true
		} else if got.Cursor != "" {
			control["streamCursor"] = got.Cursor
		}
		raw, _ := json.Marshal(control)
		writeStreamEvent(stream, got.NextOffset, "control", raw)
		stream.Flush()
		next = got.NextOffset
		if got.Closed {
			return
		}
		if time.Now().After(deadline) {
			return
		}
		if len(got.Messages) > 0 {
			continue
		}
		timer := time.NewTimer(time.Until(deadline))
		select {
		case <-r.Context().Done():
			timer.Stop()
			return
		case <-wake:
			timer.Stop()
		case <-timer.C:
			fmt.Fprintf(stream, ": keepalive\n\n")
			stream.Flush()
			return
		}
	}
}

var (
	sseLineBreaks = strings.NewReplacer("\r\n", "\n", "\r", "\n")
	sseNoBreaks   = strings.NewReplacer("\r", "", "\n", "")
)

// writeStreamEvent writes one event. Every line of data gets its own data field, so a
// line break in a payload cannot end the event or start a forged one.
func writeStreamEvent(w io.Writer, id, event string, data []byte) {
	var b strings.Builder
	b.WriteString("id: " + sseNoBreaks.Replace(id) + "\nevent: " + event + "\n")
	for _, line := range strings.Split(sseLineBreaks.Replace(string(data)), "\n") {
		b.WriteString("data: " + line + "\n")
	}
	b.WriteString("\n")
	_, _ = io.WriteString(w, b.String())
}

func producerOpts(r *http.Request) (model.StreamAppend, error) {
	id := strings.TrimSpace(r.Header.Get("Producer-Id"))
	epochRaw := strings.TrimSpace(r.Header.Get("Producer-Epoch"))
	seqRaw := strings.TrimSpace(r.Header.Get("Producer-Seq"))
	if id == "" && epochRaw == "" && seqRaw == "" {
		return model.StreamAppend{}, nil
	}
	if id == "" || epochRaw == "" || seqRaw == "" {
		return model.StreamAppend{}, fmt.Errorf("producer headers must be provided together")
	}
	epoch, err := strconv.ParseInt(epochRaw, 10, 64)
	if err != nil || epoch < 0 {
		return model.StreamAppend{}, fmt.Errorf("invalid Producer-Epoch")
	}
	seq, err := strconv.ParseInt(seqRaw, 10, 64)
	if err != nil || seq < 0 {
		return model.StreamAppend{}, fmt.Errorf("invalid Producer-Seq")
	}
	return model.StreamAppend{ProducerID: id, Epoch: epoch, Seq: seq, HasProducer: true}, nil
}

func streamContentType(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func (s *Server) listDeferred(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/deferred")
		return
	}
	rows, err := s.fac(r).ListDeferred(r.URL.Query().Get("status"), r.URL.Query().Get("case_id"))
	writeResult(w, rows, err)
}

func (s *Server) deferredByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/deferred/"), "/")
	webhook := strings.HasSuffix(path, "/webhook")
	id := strings.TrimSuffix(path, "/webhook")
	id = strings.Trim(strings.TrimSuffix(id, "/resolve"), "/")
	if r.Method == http.MethodGet {
		got, err := s.fac(r).GetDeferred(id)
		writeResult(w, got, err)
		return
	}
	if r.Method != http.MethodPost {
		writeMethod(w, "GET or POST /api/deferred/{id}")
		return
	}
	var in struct {
		Approved bool           `json:"approved"`
		Output   map[string]any `json:"output"`
		Result   map[string]any `json:"result"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	output := in.Output
	if output == nil {
		output = in.Result
	}
	_ = webhook
	got, err := s.fac(r).ResolveDeferred(id, actor(r).ID, model.DeferredToolResult{
		RequestID: id, Approved: in.Approved, Output: output, ActorID: actor(r).ID,
	})
	if err == nil && got.Stopped == "deferred" && got.Reply == "pending_second_approval" {
		approvals := 1
		if got.Deferred != nil {
			if raw, ok := got.Deferred.Request["approvals"].([]string); ok {
				approvals = len(raw)
			} else if raw, ok := got.Deferred.Request["approvals"].([]any); ok {
				approvals = len(raw)
			}
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"status": "pending_second_approval", "approvals": approvals, "deferred": got.Deferred})
		return
	}
	writeResult(w, got, err)
}

func (s *Server) requireStreamMutator(r *http.Request) error {
	return s.requireOwnerOrPolicy(r, "stream writes require owner or policy authority")
}

func (s *Server) requireOwner(r *http.Request, reason string) error {
	for _, role := range actor(r).Authorities {
		if role == "owner" {
			return nil
		}
	}
	return errs.NewForbidden(reason)
}

func (s *Server) requireOwnerOrPolicy(r *http.Request, reason string) error {
	person := actor(r)
	for _, role := range person.Authorities {
		if role == "owner" || role == "policy" {
			return nil
		}
	}
	return errs.NewForbidden(reason)
}
