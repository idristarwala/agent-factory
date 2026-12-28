import { useState } from "react";
import type { ImageEvidence } from "./types";

function safeImageSrc(url: string | undefined): string {
  const value = String(url ?? "").trim();
  const lower = value.toLowerCase();
  if (lower.startsWith("https://")) {
    return value;
  }
  if (/^data:image\/(png|jpeg|jpg|webp|gif);base64,/i.test(value)) {
    return value;
  }
  return "";
}

export function ImageGallery({ images }: { images?: ImageEvidence[] }) {
  const [active, setActive] = useState<ImageEvidence | null>(null);
  const list = Array.isArray(images) ? images : [];
  if (list.length === 0) {
    return null;
  }
  return (
    <section aria-label="Image evidence">
      <h3>Images</h3>
      <div className="image-grid">
        {list.map((image) => {
          const src = safeImageSrc(image.url);
          const label = image.alt || image.caption || image.name || image.id || "Case image";
          return (
            <figure key={String(image.id ?? image.url)} className="image-card">
              {src ? (
                <button type="button" className="image-thumb" onClick={() => setActive(image)} aria-label={`Preview ${label}`}>
                  <img src={src} alt={label} />
                </button>
              ) : (
                <p>This image could not be rendered safely.</p>
              )}
              <figcaption>
                {label}
                {image.caption && image.caption !== label ? ` — ${image.caption}` : ""}
                {image.source ? ` (${image.source})` : ""}
              </figcaption>
            </figure>
          );
        })}
      </div>
      {active && safeImageSrc(active.url) && (
        <div className="lightbox" role="dialog" aria-label="Image preview">
          <img src={safeImageSrc(active.url)} alt={active.alt || active.caption || "Preview"} />
          <p>
            {active.caption || active.alt || active.name}
            {active.source ? ` — ${active.source}` : ""}
          </p>
          <button type="button" onClick={() => setActive(null)}>
            Close preview
          </button>
        </div>
      )}
    </section>
  );
}
