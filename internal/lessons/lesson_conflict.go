package lessons

import (
	"fmt"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
)

func (s *Service) SurfaceLessonConflicts(lesson model.Lesson) {
	conflicts := learning.FindConflicts(lesson, s.PeerLessons(lesson))
	if len(conflicts) == 0 {
		return
	}
	s.RecordLessonConflict(lesson, conflicts[0])
}

// recordLessonConflict opens the conflict and tells both people. It needs ruleMu,
// because it saves the lesson again.
func (s *Service) RecordLessonConflict(lesson, other model.Lesson) {
	if existing, _ := s.Store().Get("conflict", lesson.ID); existing != nil {
		s.NotifyLessonConflict(lesson, other, existing)
		return
	}
	settlement := learning.Settle(lesson, other)
	settlement["id"] = lesson.ID
	settlement["other_id"] = other.ID
	settlement["status"] = "open"
	_ = s.Host.Save("conflict", lesson.ID, settlement)
	lesson.RelatedLessonIDs = appendUnique(lesson.RelatedLessonIDs, other.ID)
	_ = s.Host.Save("lesson", lesson.ID, lesson)
	s.NotifyLessonConflict(lesson, other, settlement)
}

func (s *Service) NotifyLessonConflict(left, right model.Lesson, settlement map[string]any) {
	leftPerson := s.LessonPerson(left)
	rightPerson := s.LessonPerson(right)
	recipients := uniqueNonEmpty([]string{leftPerson, rightPerson})
	if len(recipients) == 0 {
		recipients = uniqueNonEmpty([]string{left.Owner, right.Owner})
	}
	title := "Two lessons disagree"
	body := fmt.Sprintf("Lesson %s (%s) disagrees with lesson %s (%s).", left.ID, left.Statement, right.ID, right.Statement)
	for _, recipient := range recipients {
		note := model.OwnerNotification{
			ID: ids.New("ntf"), DomainID: left.DomainID, Kind: "lesson_conflict",
			Title: title, Body: body, RefID: left.ID, RecipientID: recipient,
			Payload: map[string]any{
				"lesson_id": left.ID, "other_lesson_id": right.ID,
				"left_person": leftPerson, "right_person": rightPerson,
				"recipients": recipients, "settlement": settlement,
				"left_state": left.State, "right_state": right.State,
			},
			CreatedAt: s.Clock().NowISO(),
		}
		_ = s.Host.Save("owner_notification", note.ID, note)
		s.Host.Event("owner_notification", map[string]any{
			"id": note.ID, "kind": note.Kind, "recipient_id": recipient,
			"lesson_id": left.ID, "other_lesson_id": right.ID,
		})
	}
	s.Host.Event("lesson_conflict", map[string]any{
		"lesson_id": left.ID, "other_lesson_id": right.ID,
		"recipients": recipients, "left_state": left.State, "right_state": right.State,
	})
}

func (s *Service) LessonPerson(lesson model.Lesson) string {
	if lesson.UnderstoodBy != "" {
		return lesson.UnderstoodBy
	}
	if lesson.OriginFeedbackID != "" {
		if raw, err := s.Store().Get("feedback", lesson.OriginFeedbackID); err == nil && raw != nil {
			if speaker, _ := raw["speaker_id"].(string); speaker != "" {
				return speaker
			}
			if fb, err := decode[model.Feedback](raw); err == nil && fb.SpeakerID != "" {
				return fb.SpeakerID
			}
		}
	}
	if lesson.PolicyConfirmedBy != "" {
		return lesson.PolicyConfirmedBy
	}
	return ""
}
