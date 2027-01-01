import { useState } from "react";
import { postJSON } from "./api";

export function PreviewActionForm({
  caseId,
  onDone,
  onError,
}: {
  caseId: string;
  onDone: (notice: string) => void;
  onError: (message: string) => void;
}) {
  const [target, setTarget] = useState("");
  const [content, setContent] = useState("{}");
  return (
    <form
      aria-label="Preview action"
      onSubmit={(event) => {
        event.preventDefault();
        void (async () => {
          try {
            const parsed = JSON.parse(content) as Record<string, unknown>;
            await postJSON("/api/preview", { case_id: caseId, target, content: parsed });
            onDone("Preview recorded.");
          } catch (err) {
            onError(err instanceof Error ? err.message : String(err));
          }
        })();
      }}
    >
      <h3>Preview action</h3>
      <label>
        Target
        <input value={target} onChange={(event) => setTarget(event.target.value)} />
      </label>
      <label>
        Content JSON
        <textarea value={content} onChange={(event) => setContent(event.target.value)} rows={3} />
      </label>
      <button type="submit">Preview action</button>
    </form>
  );
}
