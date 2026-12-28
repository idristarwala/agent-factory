package store

import (
	"database/sql"
	"encoding/json"

	"github.com/idristarwala/agent-factory/internal/model"
)

func (s *Store) PutDeferred(req model.DeferredToolRequest) error {
	rawReq, err := json.Marshal(req.Request)
	if err != nil {
		return err
	}
	var rawResult any
	if req.Result != nil {
		encoded, encErr := json.Marshal(req.Result)
		if encErr != nil {
			return encErr
		}
		rawResult = string(encoded)
	}
	return s.retryBusy(func() error {
		_, execErr := s.db.Exec(s.q(`INSERT INTO deferred_tool_requests(id, case_id, run_id, turn, tool_name, tool_call_id, kind, status, request, result, created_at, resolved_at, resolved_by, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET status = excluded.status, result = excluded.result, resolved_at = excluded.resolved_at, resolved_by = excluded.resolved_by, tenant_id = excluded.tenant_id`),
			req.ID, req.CaseID, req.RunID, req.Turn, req.ToolName, req.ToolCallID, req.Kind, req.Status, string(rawReq), rawResult, req.CreatedAt, nullIfEmpty(req.ResolvedAt), nullIfEmpty(req.ResolvedBy), emptyToNil(s.currentTenantID()))
		return execErr
	})
}

func (s *Store) GetDeferred(id string) (*model.DeferredToolRequest, error) {
	query, args := s.withTenant(`SELECT id, case_id, run_id, turn, tool_name, tool_call_id, kind, status, request, result, created_at, resolved_at, resolved_by FROM deferred_tool_requests WHERE id = ?`, []any{id})
	row := s.reader().QueryRow(s.q(query), args...)
	return scanDeferred(row)
}

func (s *Store) ListDeferred(status, caseID string) ([]model.DeferredToolRequest, error) {
	query := `SELECT id, case_id, run_id, turn, tool_name, tool_call_id, kind, status, request, result, created_at, resolved_at, resolved_by FROM deferred_tool_requests WHERE 1=1`
	args := []any{}
	if status != "" {
		query += ` AND status = ?`
		args = append(args, status)
	}
	if caseID != "" {
		query += ` AND case_id = ?`
		args = append(args, caseID)
	}
	query, args = s.withTenant(query, args)
	query += ` ORDER BY created_at, id`
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.DeferredToolRequest
	for rows.Next() {
		item, scanErr := scanDeferred(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		if item != nil {
			out = append(out, *item)
		}
	}
	return out, rows.Err()
}

func (s *Store) PendingDeferredForCase(caseID string) (*model.DeferredToolRequest, error) {
	rows, err := s.ListDeferred("pending", caseID)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return &rows[0], nil
}

func scanDeferred(scanner interface{ Scan(dest ...any) error }) (*model.DeferredToolRequest, error) {
	var rec model.DeferredToolRequest
	var toolCall, result, resolvedAt, resolvedBy sql.NullString
	var request string
	if err := scanner.Scan(&rec.ID, &rec.CaseID, &rec.RunID, &rec.Turn, &rec.ToolName, &toolCall, &rec.Kind, &rec.Status, &request, &result, &rec.CreatedAt, &resolvedAt, &resolvedBy); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	rec.ToolCallID = toolCall.String
	rec.ResolvedAt = resolvedAt.String
	rec.ResolvedBy = resolvedBy.String
	_ = json.Unmarshal([]byte(request), &rec.Request)
	if result.Valid && result.String != "" {
		_ = json.Unmarshal([]byte(result.String), &rec.Result)
	}
	return &rec, nil
}

func (s *Store) PutCheckpoint(cp model.StepCheckpoint) error {
	raw, err := json.Marshal(cp.Payload)
	if err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, execErr := s.db.Exec(s.q(`INSERT INTO step_checkpoints(id, case_id, run_id, turn_index, step, kind, status, payload, created_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET status = excluded.status, payload = excluded.payload, tenant_id = excluded.tenant_id`),
			cp.ID, cp.CaseID, cp.RunID, cp.Turn, cp.Step, cp.Kind, cp.Status, string(raw), cp.CreatedAt, emptyToNil(s.currentTenantID()))
		return execErr
	})
}

func (s *Store) GetCheckpoint(caseID, runID string, turn, step int, kind string) (*model.StepCheckpoint, error) {
	query, args := s.withTenant(`SELECT id, case_id, run_id, turn_index, step, kind, status, payload, created_at FROM step_checkpoints WHERE case_id = ? AND run_id = ? AND turn_index = ? AND step = ? AND kind = ?`,
		[]any{caseID, runID, turn, step, kind})
	row := s.reader().QueryRow(s.q(query), args...)
	return scanCheckpoint(row)
}

func (s *Store) ListCheckpoints(caseID, runID string) ([]model.StepCheckpoint, error) {
	query, args := s.withTenant(`SELECT id, case_id, run_id, turn_index, step, kind, status, payload, created_at FROM step_checkpoints WHERE case_id = ? AND run_id = ?`, []any{caseID, runID})
	query += ` ORDER BY turn_index, step, kind`
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.StepCheckpoint
	for rows.Next() {
		item, scanErr := scanCheckpoint(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		if item != nil {
			out = append(out, *item)
		}
	}
	return out, rows.Err()
}

func (s *Store) LatestRunID(caseID string) (string, error) {
	var runID sql.NullString
	query, args := s.withTenant(`SELECT run_id FROM step_checkpoints WHERE case_id = ?`, []any{caseID})
	query += ` ORDER BY created_at DESC, id DESC LIMIT 1`
	err := s.reader().QueryRow(s.q(query), args...).Scan(&runID)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return runID.String, err
}

func scanCheckpoint(scanner interface{ Scan(dest ...any) error }) (*model.StepCheckpoint, error) {
	var rec model.StepCheckpoint
	var payload string
	if err := scanner.Scan(&rec.ID, &rec.CaseID, &rec.RunID, &rec.Turn, &rec.Step, &rec.Kind, &rec.Status, &payload, &rec.CreatedAt); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	_ = json.Unmarshal([]byte(payload), &rec.Payload)
	return &rec, nil
}
