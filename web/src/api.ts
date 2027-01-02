import type { Row } from "./types";

let unauthorizedHandler: (() => void) | null = null;

export function setUnauthorizedHandler(handler: (() => void) | null) {
  unauthorizedHandler = handler;
}

// Requests made outside this file, such as live streams, report a 401 here.
export function notifyUnauthorized() {
  unauthorizedHandler?.();
}

async function readBody(res: Response): Promise<unknown> {
  const text = await res.text();
  if (!text) {
    return {};
  }
  try {
    return JSON.parse(text) as unknown;
  } catch {
    return { error: text };
  }
}

function fail(res: Response, data: unknown, asker: typeof unauthorizedHandler): never {
  // A late refusal of an earlier visit's request must not end the current one.
  if (res.status === 401 && asker === unauthorizedHandler) {
    asker?.();
  }
  throw new Error(String((data as Row).error ?? res.statusText));
}

export async function getJSON(path: string): Promise<unknown> {
  const asker = unauthorizedHandler;
  const res = await fetch(path, { credentials: "include" });
  const data = await readBody(res);
  if (!res.ok) {
    fail(res, data, asker);
  }
  return data;
}

export async function postJSON(path: string, body: unknown): Promise<unknown> {
  const asker = unauthorizedHandler;
  const res = await fetch(path, {
    method: "POST",
    credentials: "include",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  const data = await readBody(res);
  if (!res.ok) {
    fail(res, data, asker);
  }
  return data;
}

export async function deleteJSON(path: string): Promise<unknown> {
  const asker = unauthorizedHandler;
  const res = await fetch(path, { method: "DELETE", credentials: "include" });
  const data = await readBody(res);
  if (!res.ok) {
    fail(res, data, asker);
  }
  return data;
}

export function asRows(data: unknown): Row[] {
  if (Array.isArray(data)) {
    return data as Row[];
  }
  if (data && typeof data === "object" && Array.isArray((data as Row).items)) {
    return (data as { items: Row[] }).items;
  }
  return [];
}

export function pageMeta(data: unknown): { next_cursor?: string; total?: number } {
  if (data && typeof data === "object" && !Array.isArray(data)) {
    return data as { next_cursor?: string; total?: number };
  }
  return {};
}
