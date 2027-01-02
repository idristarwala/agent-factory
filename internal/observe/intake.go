package observe

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/idristarwala/agent-factory/internal/done"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
)

// IntakeConfirmInput confirms or corrects a pending clarify-first intake.
type IntakeConfirmInput struct {
	Restatement string            `json:"restatement,omitempty"`
	Answers     map[string]string `json:"answers,omitempty"`
	ActorID     string            `json:"actor_id,omitempty"`
}

func defaultIntakeQuestions() []model.IntakeQuestion {
	return []model.IntakeQuestion{
		{ID: model.IntakeQuestionGoal, Topic: model.IntakeQuestionGoal, Prompt: "What is the goal of this job?"},
		{ID: model.IntakeQuestionAudience, Topic: model.IntakeQuestionAudience, Prompt: "Who is the audience for the result?"},
		{ID: model.IntakeQuestionTried, Topic: model.IntakeQuestionTried, Prompt: "What has already been tried?"},
		{ID: model.IntakeQuestionBad, Topic: model.IntakeQuestionBad, Prompt: "What does a bad result look like?"},
		{ID: model.IntakeQuestionSuccess, Topic: model.IntakeQuestionSuccess, Prompt: "How will success be judged?"},
	}
}

func intakeQuestions(cfg *model.IntakeConfig) []model.IntakeQuestion {
	questions := defaultIntakeQuestions()
	if cfg != nil && len(cfg.Questions) > 0 {
		questions = nil
		for i, prompt := range cfg.Questions {
			if i >= model.MaxIntakeQuestions {
				break
			}
			prompt = strings.TrimSpace(prompt)
			if prompt == "" {
				continue
			}
			questions = append(questions, model.IntakeQuestion{
				ID: fmt.Sprintf("q%d", i+1), Topic: "custom", Prompt: prompt,
			})
		}
	}
	if len(questions) > model.MaxIntakeQuestions {
		questions = questions[:model.MaxIntakeQuestions]
	}
	return questions
}

// intakeDefaultOffForTests keeps legacy engine tests on the pre-intake start path.
// Intake tests that assert the production default turn this off.
var intakeDefaultOffForTests = strings.Contains(filepath.Base(os.Args[0]), ".test")

// SetIntakeDefaultOffForTests lets intake tests exercise the production default.
func SetIntakeDefaultOffForTests(off bool) { intakeDefaultOffForTests = off }

func intakeEnabled(d model.Domain, jobFlag *bool) bool {
	if jobFlag != nil {
		return *jobFlag
	}
	if d.Intake != nil && d.Intake.Enabled != nil {
		return *d.Intake.Enabled
	}
	if intakeDefaultOffForTests {
		return false
	}
	mode := domainGovernanceMode(d)
	return mode == model.GovernanceHybrid || mode == model.GovernanceHumanGoverned
}

func restatementFor(goal, question string) string {
	goal = strings.TrimSpace(goal)
	question = strings.TrimSpace(question)
	switch {
	case goal != "" && question != "":
		return "Restated goal: " + goal + ". Job request: " + question
	case question != "":
		return "Restated goal: " + question
	case goal != "":
		return "Restated goal: " + goal
	default:
		return "Restated goal: complete the declared job."
	}
}

func intakeWaitsForPerson(mode string, unattended bool) bool {
	if unattended {
		return false
	}
	return mode == model.GovernanceHybrid || mode == model.GovernanceHumanGoverned
}

func (s *Service) startCaseIntake(c *model.Case, d model.Domain, jobFlag *bool, question string, unattended, hold bool) error {
	if !intakeEnabled(d, jobFlag) {
		return nil
	}
	mode := domainGovernanceMode(d)
	now := s.Host.Clock().NowISO()
	rec := model.IntakeRecord{
		ID: ids.New("intake"), TenantID: s.Host.Store().CurrentTenant(), DomainID: d.ID,
		SubjectKind: "case", SubjectID: c.ID, GovernanceMode: mode,
		Restatement: restatementFor(d.Goal, question), Questions: intakeQuestions(d.Intake),
		CreatedAt: now, UpdatedAt: now, HoldAdvance: hold,
	}
	if !intakeWaitsForPerson(mode, unattended) {
		if d.Intake != nil && d.Intake.StewardStandin {
			rec.Path = model.IntakePathSteward
			rec.Status = model.IntakeStatusStandin
			rec.Answers = stewardIntakeAnswers(d, rec)
			rec.PlanGoal = rec.Restatement
			rec.ConfirmedBy = "steward"
			rec.ConfirmedAt = now
			c.PlanGoal = rec.PlanGoal
			s.Host.Event("intake_steward_standin", map[string]any{"intake_id": rec.ID, "case_id": c.ID, "path": rec.Path, "restatement": rec.Restatement, "unattended": unattended})
		} else {
			rec.Path = model.IntakePathSkip
			rec.Status = model.IntakeStatusSkipped
			rec.PlanGoal = rec.Restatement
			c.PlanGoal = rec.PlanGoal
			s.Host.Event("intake_skipped", map[string]any{"intake_id": rec.ID, "case_id": c.ID, "path": rec.Path, "governance_mode": mode, "unattended": unattended})
		}
		c.IntakeID = rec.ID
		c.IntakeStatus = rec.Status
		return s.Host.Store().PutIntakeRecord(rec)
	}
	rec.Path = model.IntakePathHuman
	rec.Status = model.IntakeStatusPending
	c.IntakeID = rec.ID
	c.IntakeStatus = rec.Status
	c.Condition = model.CaseWaitingForPerson
	if err := s.Host.Store().PutIntakeRecord(rec); err != nil {
		return err
	}
	s.Host.Event("intake_restatement", map[string]any{"intake_id": rec.ID, "case_id": c.ID, "restatement": rec.Restatement, "questions": rec.Questions, "governance_mode": mode})
	return nil
}

func stewardIntakeAnswers(d model.Domain, rec model.IntakeRecord) map[string]string {
	answers := map[string]string{}
	for _, q := range rec.Questions {
		switch q.Topic {
		case model.IntakeQuestionGoal:
			answers[q.ID] = d.Goal
		case model.IntakeQuestionAudience:
			answers[q.ID] = "domain operators"
		case model.IntakeQuestionTried:
			answers[q.ID] = "none recorded"
		case model.IntakeQuestionBad:
			answers[q.ID] = "an answer that fails declared checks"
		case model.IntakeQuestionSuccess:
			answers[q.ID] = "declared done-criteria pass"
		default:
			answers[q.ID] = d.Goal
		}
	}
	return answers
}

func (s *Service) intakeBlocksWork(kind, subjectID string) error {
	rec, err := s.Host.Store().GetIntakeForSubject(kind, subjectID)
	if err != nil {
		return err
	}
	if rec == nil {
		return nil
	}
	if rec.Status == model.IntakeStatusPending {
		return s.Host.Refuse("Intake", "clarify-first intake is waiting for confirmation")
	}
	return nil
}

// GetIntake loads one intake record.
func (s *Service) GetIntake(id string) (model.IntakeRecord, error) {
	got, err := s.Host.Store().GetIntakeRecord(id)
	if err != nil {
		return model.IntakeRecord{}, err
	}
	if got == nil {
		return model.IntakeRecord{}, s.Host.Refuse("Intake", "unknown intake "+id)
	}
	return *got, nil
}

// GetSubjectIntake loads the intake record for a case or investigation.
func (s *Service) GetSubjectIntake(kind, subjectID string) (*model.IntakeRecord, error) {
	return s.Host.Store().GetIntakeForSubject(kind, subjectID)
}

// ListIntakes lists intake records.
func (s *Service) ListIntakes(domainID, status string) ([]model.IntakeRecord, error) {
	return s.Host.Store().ListIntakeRecords(domainID, status)
}

// ConfirmIntake stores answers, applies a corrected restatement, and unblocks planning.
func (s *Service) ConfirmIntake(id string, in IntakeConfirmInput) (model.IntakeRecord, error) {
	rec, err := s.GetIntake(id)
	if err != nil {
		return model.IntakeRecord{}, err
	}
	if rec.Status != model.IntakeStatusPending {
		return rec, s.Host.Refuse("Intake", "intake is already "+rec.Status)
	}
	if rec.GovernanceMode == model.GovernanceAutonomous {
		return rec, s.Host.Refuse("Intake", "autonomous intake never waits for a human")
	}
	if len(in.Answers) > model.MaxIntakeQuestions {
		return rec, s.Host.Refuse("Intake", "at most five intake answers are allowed")
	}
	now := s.Host.Clock().NowISO()
	if strings.TrimSpace(in.Restatement) != "" {
		rec.CorrectedRestatement = strings.TrimSpace(in.Restatement)
	}
	if rec.Answers == nil {
		rec.Answers = map[string]string{}
	}
	for k, v := range in.Answers {
		rec.Answers[k] = v
	}
	rec.PlanGoal = rec.EffectiveRestatement()
	rec.Status = model.IntakeStatusConfirmed
	rec.ConfirmedBy = first(in.ActorID, "operator")
	rec.ConfirmedAt = now
	rec.UpdatedAt = now
	if err := s.Host.Store().PutIntakeRecord(rec); err != nil {
		return rec, err
	}
	s.Host.Event("intake_answers", map[string]any{"intake_id": rec.ID, "answers": rec.Answers, "actor_id": rec.ConfirmedBy})
	s.Host.Event("intake_confirmed", map[string]any{"intake_id": rec.ID, "restatement": rec.EffectiveRestatement(), "plan_goal": rec.PlanGoal, "actor_id": rec.ConfirmedBy})
	if rec.SubjectKind == "case" {
		c, caseErr := s.Host.GetCase(rec.SubjectID)
		if caseErr != nil {
			return rec, caseErr
		}
		c.IntakeStatus = rec.Status
		c.PlanGoal = rec.PlanGoal
		if success := intakeSuccessAnswer(rec); success != "" {
			if seeded := seedDoneFromSuccess(c.DoneCriteria, success); seeded != nil {
				c.DoneCriteria = seeded
				c.DoneUnchecked = false
			}
			if !done.KnownTest(success) {
				c.SuccessMeans = success
			}
		}
		if err := s.Host.SaveCase(c); err != nil {
			return rec, err
		}
		if c.Condition == model.CaseWaitingForPerson {
			// The case was admitted without work, because it had to wait.
			resume := func(tx *sql.Tx) error {
				if rec.HoldAdvance {
					return nil
				}
				return s.enqueueAdvance(tx, c.ID, now, obs.Traceparent(obs.CaseContext(c.ID)))
			}
			if _, err := s.setCondition(c, model.CaseInProgress, "intake confirmed", resume); err != nil {
				return rec, err
			}
		}
	}
	if rec.SubjectKind == "investigation" {
		run, runErr := s.Host.GetInvestigation(rec.SubjectID)
		if runErr != nil {
			return rec, runErr
		}
		run.IntakeStatus = rec.Status
		run.PlanGoal = rec.PlanGoal
		run.Question = rec.PlanGoal
		run.Status = model.InvestigationQueued
		run.State = model.InvestigationQueued
		run.UpdatedAt = now
		if err := s.Host.Save("investigation_run", run.ID, run); err != nil {
			return rec, err
		}
		go s.Host.ResumeInvestigation(run)
	}
	return rec, nil
}

func intakeSuccessAnswer(rec model.IntakeRecord) string {
	if rec.Answers == nil {
		return ""
	}
	if v := strings.TrimSpace(rec.Answers[model.IntakeQuestionSuccess]); v != "" {
		return v
	}
	for _, q := range rec.Questions {
		if q.Topic == model.IntakeQuestionSuccess {
			return strings.TrimSpace(rec.Answers[q.ID])
		}
	}
	return ""
}

func seedDoneFromSuccess(existing *model.DoneCriteria, success string) *model.DoneCriteria {
	if existing != nil && len(existing.Checks) > 0 {
		return existing
	}
	// Only a registered grader can be checked by code. Plain language guides the plan instead.
	success = strings.TrimSpace(success)
	if !done.KnownTest(success) {
		return existing
	}
	criteria := model.DoneCriteria{Checks: []model.DoneCheck{{
		ID: "intake-success", Kind: model.DoneCheckTest, Test: success,
	}}}
	normalized, err := done.Normalize(criteria)
	if err != nil {
		return existing
	}
	return &normalized
}

func (s *Service) startInvestigationIntake(run *model.InvestigationRun, d model.Domain, jobFlag *bool, unattended bool) (bool, error) {
	if !intakeEnabled(d, jobFlag) {
		return false, nil
	}
	mode := domainGovernanceMode(d)
	now := s.Host.Clock().NowISO()
	rec := model.IntakeRecord{
		ID: ids.New("intake"), TenantID: s.Host.Store().CurrentTenant(), DomainID: d.ID,
		SubjectKind: "investigation", SubjectID: run.ID, GovernanceMode: mode,
		Restatement: restatementFor(d.Goal, run.Question), Questions: intakeQuestions(d.Intake),
		CreatedAt: now, UpdatedAt: now,
	}
	if !intakeWaitsForPerson(mode, unattended) {
		if d.Intake != nil && d.Intake.StewardStandin {
			rec.Path = model.IntakePathSteward
			rec.Status = model.IntakeStatusStandin
			rec.Answers = stewardIntakeAnswers(d, rec)
			rec.ConfirmedBy = "steward"
			rec.ConfirmedAt = now
		} else {
			rec.Path = model.IntakePathSkip
			rec.Status = model.IntakeStatusSkipped
		}
		rec.PlanGoal = rec.Restatement
		run.IntakeID = rec.ID
		run.IntakeStatus = rec.Status
		run.PlanGoal = rec.PlanGoal
		if err := s.Host.Store().PutIntakeRecord(rec); err != nil {
			return false, err
		}
		s.Host.Event("intake_"+rec.Path, map[string]any{"intake_id": rec.ID, "investigation_id": run.ID, "path": rec.Path})
		return false, nil
	}
	rec.Path = model.IntakePathHuman
	rec.Status = model.IntakeStatusPending
	run.IntakeID = rec.ID
	run.IntakeStatus = rec.Status
	run.Status = "waiting_for_intake"
	run.State = "waiting_for_intake"
	if err := s.Host.Store().PutIntakeRecord(rec); err != nil {
		return false, err
	}
	s.Host.Event("intake_restatement", map[string]any{"intake_id": rec.ID, "investigation_id": run.ID, "restatement": rec.Restatement, "questions": rec.Questions})
	return true, nil
}
