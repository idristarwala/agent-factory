import { notifyUnauthorized } from "./api";

export type StreamEvent = {
  kind?: string;
  case_id?: string;
  domain_id?: string;
  [key: string]: unknown;
};

const OFFSET_PREFIX = "af.stream.offset.";
const RETRY_BASE_MS = 250;
const RETRY_CAP_MS = 30_000;

class SignedOutError extends Error {}

// reconnectDelay doubles from RETRY_BASE_MS up to RETRY_CAP_MS. The random part
// keeps many tabs from reconnecting at the same moment.
export function reconnectDelay(failures: number): number {
  const full = Math.min(RETRY_CAP_MS, RETRY_BASE_MS * 2 ** failures);
  return full / 2 + (Math.random() * full) / 2;
}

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
  if (res.status === 401) {
    // A late refusal of an earlier visit's stream must not end the current one.
    if (started === visit) {
      notifyUnauthorized();
    }
    throw new SignedOutError("signed out");
  }
  if (!res.ok) {
    throw new Error(`stream catch-up failed with status ${res.status}`);
  }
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
  let timer: number | undefined;
  let failures = 0;

  const retry = () => {
    if (stopped) {
      return;
    }
    timer = window.setTimeout(() => void connect(), reconnectDelay(failures));
    failures += 1;
  };

  // EventSource does not show why it failed, so every attempt catches up with
  // fetch first. That is where a 401 shows.
  const connect = async () => {
    try {
      const caught = await catchUp(streamPath);
      if (caught.events.length && !stopped) {
        onEvents(caught.events);
      }
      if (caught.closed) {
        return;
      }
    } catch (err) {
      if (!(err instanceof SignedOutError)) {
        retry();
      }
      return;
    }
    if (!stopped && typeof EventSource !== "undefined") {
      open();
    }
  };

  const open = () => {
    const live = new EventSource(`${streamPath}?offset=${encodeURIComponent(loadOffset(streamPath))}&live=sse`, { withCredentials: true });
    source = live;
    live.addEventListener("data", (event) => {
      const message = event as MessageEvent;
      failures = 0;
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
    live.addEventListener("control", (event) => {
      const message = event as MessageEvent;
      failures = 0;
      if (message.lastEventId) {
        keep(message.lastEventId);
      }
      try {
        const control = JSON.parse(message.data) as { streamNextOffset?: string; streamClosed?: boolean };
        if (control.streamNextOffset) {
          keep(control.streamNextOffset);
        }
        if (control.streamClosed) {
          live.close();
        }
      } catch {
        // Keep the last saved offset.
      }
    });
    live.onerror = () => {
      live.close();
      retry();
    };
  };

  void connect();
  return () => {
    stopped = true;
    window.clearTimeout(timer);
    source?.close();
  };
}
