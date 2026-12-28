export type Json = Record<string, unknown>;

export class AgentFactoryClient {
  constructor(
    public readonly baseUrl: string,
    public readonly token = "",
    private readonly fetchImpl: typeof fetch = fetch,
  ) {}

  private url(path: string): string {
    return this.baseUrl.replace(/\/$/, "") + path;
  }

  private async request<T>(method: string, path: string, body?: unknown): Promise<T> {
    const headers: Record<string, string> = {};
    if (body !== undefined) headers["Content-Type"] = "application/json";
    if (this.token) headers.Authorization = `Bearer ${this.token}`;
    const resp = await this.fetchImpl(this.url(path), {
      method,
      headers,
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    const text = await resp.text();
    if (!resp.ok) {
      throw new Error(`agent-factory ${method} ${path}: HTTP ${resp.status}: ${text}`);
    }
    return (text ? JSON.parse(text) : {}) as T;
  }

  health(): Promise<Json> {
    return this.request("GET", "/healthz");
  }

  ready(): Promise<Json> {
    return this.request("GET", "/readyz");
  }

  openapi(): Promise<Json> {
    return this.request("GET", "/api/v1/openapi.json");
  }

  status(): Promise<Json> {
    return this.request("GET", "/api/v1/status");
  }

  loadDomain(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/domains/load", body);
  }

  admit(body: Json): Promise<Json> {
    return this.request("POST", "/api/v1/cases", body);
  }

  getCase(id: string): Promise<Json> {
    return this.request("GET", `/api/v1/cases/${encodeURIComponent(id)}`);
  }

  listCases(): Promise<unknown> {
    return this.request("GET", "/api/v1/cases");
  }

  decide(proposalId: string, verdict: "accept" | "reject"): Promise<Json> {
    return this.request("POST", "/api/v1/decide", { proposal_id: proposalId, verdict });
  }
}
