import type { Row } from "./types";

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

export async function getJSON(path: string): Promise<unknown> {
  const res = await fetch(path, { credentials: "include" });
  const data = await readBody(res);
  if (!res.ok) {
    throw new Error(String((data as Row).error ?? res.statusText));
  }
  return data;
}

export async function postJSON(path: string, body: unknown): Promise<unknown> {
  const res = await fetch(path, {
    method: "POST",
    credentials: "include",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  const data = await readBody(res);
  if (!res.ok) {
    throw new Error(String((data as Row).error ?? res.statusText));
  }
  return data;
}

export async function deleteJSON(path: string): Promise<unknown> {
  const res = await fetch(path, { method: "DELETE", credentials: "include" });
  const data = await readBody(res);
  if (!res.ok) {
    throw new Error(String((data as Row).error ?? res.statusText));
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
