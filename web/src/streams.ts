export type StreamEvent = {
  kind?: string;
  case_id?: string;
  domain_id?: string;
  [key: string]: unknown;
};

const OFFSET_PREFIX = "af.stream.offset.";

export function loadOffset(streamPath: string): string {
  try {
    return localStorage.getItem(OFFSET_PREFIX + streamPath) || "-1";
  } catch {
    return "-1";
  }
}

export function saveOffset(streamPath: string, offset: string) {
  try {
    localStorage.setItem(OFFSET_PREFIX + streamPath, offset);
  } catch {
    // Ignore quota or private-mode failures; the next catch-up still works from -1.
  }
}

/** Goes up each time the offsets are cleared, so a stream of an earlier visit cannot write its offset back. */
let visit = 0;

/** Forgets every stream position kept in this browser. */
export function clearOffsets() {
  visit += 1;
  try {
    for (const key of Object.keys(localStorage)) {
      if (key.startsWith(OFFSET_PREFIX)) {
        localStorage.removeItem(key);
      }
    }
  } catch {
    // Without storage there is nothing to forget.
  }
}

export async function catchUp(streamPath: string, offset = loadOffset(streamPath)): Promise<{ events: StreamEvent[]; next: string; closed: boolean }> {
  const started = visit;
  const res = await fetch(`${streamPath}?offset=${encodeURIComponent(offset)}`, { credentials: "include" });
  const next = res.headers?.get?.("Stream-Next-Offset") || offset;
  const closed = res.headers?.get?.("Stream-Closed") === "true";
  const text = await res.text();
  if (started === visit) {
    saveOffset(streamPath, next);
  }
  if (!text) {
    return { events: [], next, closed };
  }
  try {
    const parsed = JSON.parse(text) as unknown;
    return { events: Array.isArray(parsed) ? (parsed as StreamEvent[]) : [parsed as StreamEvent], next, closed };
  } catch {
    return { events: [], next, closed };
  }
}

export function subscribeStream(streamPath: string, onEvents: (events: StreamEvent[]) => void): () => void {
  let stopped = false;
  const started = visit;
  const keep = (offset: string) => {
    if (!stopped && started === visit) {
      saveOffset(streamPath, offset);
    }
  };
  let source: EventSource | null = null;
  const start = async () => {
    const offset = loadOffset(streamPath);
    try {
      const caught = await catchUp(streamPath, offset);
      if (caught.events.length && !stopped) {
        onEvents(caught.events);
      }
      if (caught.closed || stopped) {
        return;
      }
    } catch {
      // Live tail still starts from the persisted offset.
    }
    if (typeof EventSource === "undefined" || stopped) {
      return;
    }
    const open = () => {
      if (stopped || typeof EventSource === "undefined") {
        return;
      }
      source?.close();
      const offset = loadOffset(streamPath);
      source = new EventSource(`${streamPath}?offset=${encodeURIComponent(offset)}&live=sse`, { withCredentials: true });
      source.addEventListener("data", (event) => {
        const message = event as MessageEvent;
        if (message.lastEventId) {
          keep(message.lastEventId);
        }
        try {
          const parsed = JSON.parse(message.data) as unknown;
          onEvents(Array.isArray(parsed) ? (parsed as StreamEvent[]) : [parsed as StreamEvent]);
        } catch {
          // Ignore malformed frames and wait for the next control offset.
        }
      });
      source.addEventListener("control", (event) => {
        const message = event as MessageEvent;
        if (message.lastEventId) {
          keep(message.lastEventId);
        }
        try {
          const control = JSON.parse(message.data) as { streamNextOffset?: string; streamClosed?: boolean };
          if (control.streamNextOffset) {
            keep(control.streamNextOffset);
          }
          if (control.streamClosed) {
            source?.close();
          }
        } catch {
          // Keep the last saved offset.
        }
      });
      source.onerror = () => {
        source?.close();
        if (!stopped) {
          window.setTimeout(open, 250);
        }
      };
    };
    open();
  };
  void start();
  return () => {
    stopped = true;
    source?.close();
  };
}
