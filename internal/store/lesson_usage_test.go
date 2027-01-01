package store_test

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/store"
)

func usageSuffix(t *testing.T, dsn string) string {
	t.Helper()
	return t.Name() + "-" + filepath.Base(dsn) + "-" + fmt.Sprintf("%d", time.Now().UnixNano())
}

func TestLessonUsageIndexTracksProposalAndAction(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		suffix := usageSuffix(t, dsn)
		lessonID := "les-" + suffix
		propID := "prop-" + suffix
		actID := "act-" + suffix
		if err := st.Put("proposal", propID, map[string]any{
			"id": propID, "case_id": "case-" + suffix, "lesson_ids": []string{lessonID, "other"},
		}); err != nil {
			t.Fatal(err)
		}
		if err := st.Put("action", actID, map[string]any{
			"id": actID, "case_id": "case-" + suffix, "lesson_ids": []string{lessonID}, "state": "proposed",
		}); err != nil {
			t.Fatal(err)
		}
		got, err := st.ListLessonUsage(lessonID)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 {
			t.Fatalf("%s usage %#v", dsn, got)
		}
		if err := st.Put("proposal", propID, map[string]any{
			"id": propID, "case_id": "case-" + suffix, "lesson_ids": []string{"other"},
		}); err != nil {
			t.Fatal(err)
		}
		got, err = st.ListLessonUsage(lessonID)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].SubjectKind != "action" || got[0].SubjectID != actID {
			t.Fatalf("%s after rewrite %#v", dsn, got)
		}
		if err := st.Put("action", actID, map[string]any{
			"id": actID, "case_id": "case-" + suffix, "lesson_ids": []string{}, "state": "proposed",
		}); err != nil {
			t.Fatal(err)
		}
		got, err = st.ListLessonUsage(lessonID)
		if err != nil || len(got) != 0 {
			t.Fatalf("%s empty lesson_ids left usage %#v %v", dsn, got, err)
		}
		_ = st.Close()
	}
}

func TestLessonUsageBackfillOnUpgrade(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		suffix := usageSuffix(t, dsn)
		lessonID := "les-up-" + suffix
		propID := "prop-up-" + suffix
		actID := "act-up-" + suffix
		if err := st.Put("proposal", propID, map[string]any{
			"id": propID, "case_id": "case-up-" + suffix, "lesson_ids": []string{lessonID},
		}); err != nil {
			t.Fatal(err)
		}
		if err := st.Put("action", actID, map[string]any{
			"id": actID, "case_id": "case-up-" + suffix, "lesson_ids": []string{lessonID}, "state": "authorized",
		}); err != nil {
			t.Fatal(err)
		}
		if err := st.Rollback(24); err != nil {
			t.Fatalf("%s rollback: %v", dsn, err)
		}
		if err := st.Migrate(); err != nil {
			t.Fatalf("%s migrate: %v", dsn, err)
		}
		got, err := st.ListLessonUsage(lessonID)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 {
			t.Fatalf("%s backfill %#v", dsn, got)
		}
		_ = st.Close()
	}
}

func TestLessonUsageStaysInsideTenant(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		suffix := usageSuffix(t, dsn)
		a := st.For(store.WithTenant(context.Background(), "tenant-a"))
		b := st.For(store.WithTenant(context.Background(), "tenant-b"))
		propID := "shared-prop-" + suffix
		lessonID := "lesson-shared-" + suffix
		if err := a.Put("proposal", propID, map[string]any{
			"id": propID, "case_id": "case-a", "lesson_ids": []string{lessonID},
		}); err != nil {
			t.Fatal(err)
		}
		if err := b.Put("proposal", propID, map[string]any{
			"id": propID, "case_id": "case-b", "lesson_ids": []string{lessonID},
		}); err != nil {
			t.Fatal(err)
		}
		gotA, err := a.ListLessonUsage(lessonID)
		if err != nil || len(gotA) != 1 || gotA[0].CaseID != "case-a" {
			t.Fatalf("tenant a %#v %v", gotA, err)
		}
		gotB, err := b.ListLessonUsage(lessonID)
		if err != nil || len(gotB) != 1 || gotB[0].CaseID != "case-b" {
			t.Fatalf("tenant b %#v %v", gotB, err)
		}
		_ = st.Close()
	}
}
