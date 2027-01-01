import { postJSON } from "../api";
import type { AppController } from "../hooks/useAppController";
import { LessonCard } from "../LessonCard";
import { QuestionsPanel } from "../QuestionsPanel";
import { lessonPath, navigateTo } from "../route";
import type { LessonView } from "../types";

export function LessonsView({ app }: { app: AppController }) {
  const {
    questions,
    rows,
    visibleRows,
    lessonDetails,
    lessonPreviews,
    busy,
    refresh,
    inspectLesson,
    assessLesson,
    approveLesson,
    rejectLesson,
    setError,
    setNotice,
  } = app;

  return (
    <>
      <QuestionsPanel
        questions={questions}
        onAnswer={(id, choice) => {
          void (async () => {
            setError("");
            try {
              await postJSON(`/api/questions/${id}/answer`, { choice });
              setNotice("Clarification answered.");
              await refresh("lessons");
            } catch (err) {
              setError(err instanceof Error ? err.message : String(err));
            }
          })();
        }}
      />
      <section aria-label="Candidate lessons">
        {rows.length === 0 && <p>No lessons have been captured yet.</p>}
        {visibleRows.map((row) => {
          const lesson = row as LessonView;
          const id = String(lesson.id ?? "");
          return (
            <LessonCard
              key={id}
              lesson={lesson}
              detail={lessonDetails[id] ?? null}
              preview={lessonPreviews[id] ?? null}
              busy={busy}
              onInspect={() => {
                navigateTo(lessonPath(id));
                void inspectLesson(id);
              }}
              onAssess={() => void assessLesson(lesson)}
              onApprove={(force, reason, accepted) => void approveLesson(lesson, force, reason, accepted)}
              onReject={() => void rejectLesson(id)}
              onPause={() => {
                void (async () => {
                  setError("");
                  try {
                    await postJSON("/api/lessons/pause", { lesson_id: id });
                    setNotice("Lesson paused.");
                    await refresh("lessons");
                  } catch (err) {
                    setError(err instanceof Error ? err.message : String(err));
                  }
                })();
              }}
              onConfirm={(statement, scopeText) => {
                void (async () => {
                  setError("");
                  try {
                    const scope = JSON.parse(scopeText) as Record<string, unknown>;
                    await postJSON("/api/lessons/confirm-understanding", { lesson_id: id, statement, scope });
                    setNotice("Lesson understanding confirmed.");
                    await refresh("lessons");
                  } catch (err) {
                    setError(err instanceof Error ? err.message : String(err));
                  }
                })();
              }}
              onClassify={(kind) => {
                void (async () => {
                  setError("");
                  try {
                    await postJSON("/api/lessons/classify", { lesson_id: id, kind });
                    setNotice("Lesson classified.");
                    await refresh("lessons");
                  } catch (err) {
                    setError(err instanceof Error ? err.message : String(err));
                  }
                })();
              }}
            />
          );
        })}
      </section>
    </>
  );
}
