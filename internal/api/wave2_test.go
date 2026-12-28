package api_test

import (
	"fmt"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestHTTPAssessAndPreviewRejectCallerScores(t *testing.T) {
	f, srv, token := startAPI(t, "wave2-scores.db")
	dir := writeDomain(t)
	loaded := post(t, token, srv.URL+"/api/domains/load", map[string]any{
		"path": dir,
		"people": []map[string]any{
			{"id": "owner-1", "name": "Owner", "authorities": []string{"owner", "expert"}},
		},
	})
	domainID := loaded["domain"].(map[string]any)["id"].(string)
	lesson, err := f.CaptureLesson(domainID, "Never split, put all products in the same group", "owner", "", map[string]any{"kind": "all"}, model.LessonJudgment)
	if err != nil {
		t.Fatal(err)
	}
	_ = post(t, token, srv.URL+"/api/lessons/prepare-activation", map[string]any{
		"lesson_id": lesson.ID, "actor_id": "spoofed", "kind": "judgment",
	})
	code, body := postStatus(t, token, srv.URL+"/api/lessons/assess", map[string]any{
		"lesson_id": lesson.ID,
		"baseline": map[string]any{
			"other-1": []float64{0, 0, 0, 0, 0}, "other-2": []float64{0, 0, 0, 0, 0},
			"other-3": []float64{0, 0, 0, 0, 0},
		},
		"candidate": map[string]any{
			"other-1": []float64{1, 1, 1, 1, 1}, "other-2": []float64{1, 1, 1, 1, 1},
			"other-3": []float64{1, 1, 1, 1, 1},
		},
	})
	if code < 400 {
		t.Fatalf("assess accepted caller scores: %d %#v", code, body)
	}
	code, body = postStatus(t, token, srv.URL+"/api/lessons/preview-activation", map[string]any{
		"lesson_id": lesson.ID,
		"settled":   map[string]any{},
		"baseline":  map[string]any{"other-1": []float64{1, 1, 1, 1, 1}},
		"candidate": map[string]any{"other-1": []float64{1, 1, 1, 1, 1}},
		"harm":      0,
	})
	if code < 400 {
		t.Fatalf("preview accepted caller figures: %d %#v", code, body)
	}
}

func TestHTTPActivationRecordsAuthenticatedActor(t *testing.T) {
	f, srv, token := startAPI(t, "wave2-actor.db")
	dir := writeDomain(t)
	loaded := post(t, token, srv.URL+"/api/domains/load", map[string]any{
		"path": dir,
		"people": []map[string]any{
			{"id": "owner-1", "name": "Owner", "authorities": []string{"owner", "expert"}},
		},
	})
	domainID := loaded["domain"].(map[string]any)["id"].(string)
	for i := 0; i < 3; i++ {
		settleHTTPCase(t, token, srv.URL, domainID, fmt.Sprintf("cluster-wave2-%d", i))
	}
	lesson, err := f.CaptureLesson(domainID, "Keep normalized clusters normalized", "owner", "", map[string]any{"kind": "all"}, model.LessonJudgment)
	if err != nil {
		t.Fatal(err)
	}
	_ = post(t, token, srv.URL+"/api/lessons/prepare-activation", map[string]any{
		"lesson_id": lesson.ID, "kind": "judgment",
	})
	assessed := post(t, token, srv.URL+"/api/lessons/assess", map[string]any{"lesson_id": lesson.ID})
	if assessed["replay"] != true {
		t.Fatalf("http assess was not replay: %#v", assessed)
	}
	_ = post(t, token, srv.URL+"/api/lessons/preview-activation", map[string]any{"lesson_id": lesson.ID})
	activated := post(t, token, srv.URL+"/api/lessons/activate", map[string]any{
		"lesson_id": lesson.ID, "actor_id": "spoofed-owner",
	})
	if activated["id"] == nil {
		t.Fatalf("activate=%#v", activated)
	}
	stored, _ := f.Store.Get("lesson", lesson.ID)
	if fmt.Sprint(stored["activated_by"]) != "owner-1" {
		t.Fatalf("activated_by=%v want owner-1", stored["activated_by"])
	}

	blocked, _ := f.CaptureLesson(domainID, "Flip normalized clusters", "owner", "", map[string]any{"kind": "all"}, model.LessonJudgment)
	blocked.Effect = map[string]any{"answer": "split"}
	_ = f.Store.Put("lesson", blocked.ID, blocked)
	_ = post(t, token, srv.URL+"/api/lessons/prepare-activation", map[string]any{"lesson_id": blocked.ID, "kind": "judgment"})
	_ = post(t, token, srv.URL+"/api/lessons/assess", map[string]any{"lesson_id": blocked.ID})
	_ = post(t, token, srv.URL+"/api/lessons/preview-activation", map[string]any{"lesson_id": blocked.ID})
	code, body := postStatus(t, token, srv.URL+"/api/lessons/activate", map[string]any{
		"lesson_id": blocked.ID, "force": true,
	})
	if code < 400 {
		t.Fatalf("force without override_reason succeeded: %d %#v", code, body)
	}
}
