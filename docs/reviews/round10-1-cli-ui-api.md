Material new gaps: YES

## Scope Covered
Fresh shallow clone of `origin/main` at `59ef646` (`/tmp/r10-1`). Reviewed line by line before deduping against `/workspace/reviews/*.md` (Rounds 1–9) and open issues `#850`–`#935`:
- `cmd/agent-factory` (12 non-test files: `addon.go`, `build.go`, `context.go`, `domain.go`, `forecast.go`, `main.go`, `ops.go`, `past_answers.go`, `pattern.go`, `pattern_eval.go`, `rules.go`, `spending.go`)
- `cmd/openapi-gen` (`main.go`)
- `internal/webui` (`embed.go`)
- `internal/openapi` (`embed.go`, `generate.go`, `openapi.json`)
- `internal/reports` (`attach.go`, `convert.go`, `model.go`, `render.go`, `templates/*.html`)
- `internal/quickstart` (`quickstart.go`)
- `internal/api` (all 29 non-test files, with focus on least-cited handlers: `business_value.go`, `case_board_addons.go`, `deliveries_triggers.go`, `done.go`, `drift_checks.go`, `findings.go`, `generality.go`, `governance.go`, `identity.go`, `investigations.go`, `limit.go`, `memory.go`, `outcome_autonomy.go`, `outcomes_discovery.go`, `proveit.go`, `replication.go`, `reports.go`, `routedef.go`, `routedef_table.go`, `routes.go`, `rules.go`, `scopes.go`, `server.go`, `streams.go`, `swarms.go`, `triage_intake.go`, `trust.go`, `turns_stream.go`, `wiki.go`)
- `web/src` (all 72 non-test TypeScript/TSX files, including `api.ts`, `streams.ts`, `hooks/useAppController.ts`, `SignIn.tsx`, `TriggersPanel.tsx`, `SwarmPanel.tsx`, `WebSources.tsx`, `ImageGallery.tsx`, `views/CasesView.tsx`, etc.)

*(Independently found and excluded as already covered: `enforceRouteSecurity` unregistered-method bypass on `DELETE /api/addons/{name}/remove` and `DELETE /api/pins/{id}/release` [Round 8-3 / #922]; scorecard `?version=` path traversal on `/api/reports/scorecard` and `/api/proveit/scorecard/report` [Round 8-3, Round 8-4 / #923]; unscoped multi-tenant webhook ingestion [Round 4-C / #883, #908]; `POST /api/auth/login` scoped token escalation [#883]; `domain test` boolean flag parsing [#911]; `runRetentionLoop` WaitGroup shutdown [#910]; 5-minute `WriteTimeout` on SSE streams [#887].)*

---

## Gap 1 (HIGH — Security / Multi-Tenancy): `forgetPerson()` fails to clear 44 of 60 root UI state slices (including `generatedSecret` webhook HMAC secrets) and `localStorage` stream offsets on sign-out / 401

- **Evidence:**
  - `web/src/hooks/useAppController.ts:277-295`: `forgetPerson()` is documented as `/** Leaves nothing of this person's on screen for whoever signs in next. */` and runs on `signOut()` (`line 446`) and on `401 Unauthorized` (`line 298-300`). However, out of 60 `useState` hooks declared in `useAppController`, `forgetPerson()` resets only 16. It leaves 44 state variables populated across sign-out, including:
    - `generatedSecret` (a one-time webhook HMAC secret rendered in `web/src/TriggersPanel.tsx:53-73`)
    - Tenant/user data slices: `caseDetail`, `caseLineage`, `streamReply`, `patterns`, `patternDetail`, `patternAlerts`, `triggers`, `triggerRuns`, `shadowRecords`, `shadowSummary`, `traces`, `groups`, `bulkPreview`, `sets`, `setDetail`, `pins`, `evalRuns`, `addons`, `addonPins`, `questions`, `conflicts`, `driftMetrics`, `circuitBreakers`, `notifications`, `gaps`, `memoryEnabled`, `notice`, `error`.
  - `web/src/streams.ts:8-24`: Stream offsets are persisted in `localStorage` under unscoped keys (`af.stream.offset.${streamPath}`) and are never cleared on logout or scoped by principal/tenant ID. A subsequent user signing in on the same browser inherits the prior tenant's stream offset, silently skipping events or failing offset validation.
- **Proposed Title:** `Security: Clear all root UI state (including webhook secrets) and localStorage stream offsets on sign-out and 401`
- **Body:**
  `useAppController.ts` remains mounted at the root of the SPA across sign-out and `401` session expiry. Its `forgetPerson()` cleanup clears only 16 of 60 state hooks, leaving sensitive state—most critically `generatedSecret` (one-time webhook HMAC secret) and 40+ tenant data collections (`caseDetail`, `patterns`, `triggers`, `shadowRecords`, `driftMetrics`, `gaps`, etc.)—visible to the next user who signs in on that browser tab. Additionally, `web/src/streams.ts` persists stream offsets in `localStorage` without tenant/user scoping or logout cleanup, causing cross-tenant stream offset leakage.
- **Acceptance Criteria:**
  - `forgetPerson()` resets every tenant/user-scoped state variable in `useAppController.ts` (including `generatedSecret`, `caseDetail`, `caseLineage`, `streamReply`, `patterns`, `patternDetail`, `patternAlerts`, `triggers`, `triggerRuns`, `shadowRecords`, `shadowSummary`, `traces`, `groups`, `bulkPreview`, `sets`, `setDetail`, `pins`, `evalRuns`, `addons`, `addonPins`, `questions`, `conflicts`, `driftMetrics`, `circuitBreakers`, `notifications`, `gaps`, `memoryEnabled`, `notice`, `error`), or mounts authenticated state inside a keyed child component that unmounts whenever `principal` becomes `null`.
  - `web/src/streams.ts` exposes a `clearOffsets()` helper called by `forgetPerson()` (and/or namespaces offset keys by principal/tenant ID).
  - Unit test verifies that after setting `generatedSecret`, `caseDetail`, `patterns`, and a `localStorage` stream offset, signing out (or receiving a `401`) wipes all of them before the next user signs in.

---

## Gap 2 (MEDIUM — Reliability / Protocol Correctness): `sseStream` breaks SSE framing on multiline payloads and allows SSE field injection

- **Evidence:**
  - `internal/api/streams.go:290-292`:
    ```go
    if len(got.Body) > 0 {
        fmt.Fprintf(w, "id: %s\nevent: data\ndata: %s\n\n", got.NextOffset, got.Body)
    }
    ```
  - `got.Body` is interpolated raw after a single `data: ` prefix without splitting on `\r\n` / `\n` and prefixing every line with `data: `. Per the WHATWG Server-Sent Events specification, any newline inside `got.Body` (such as NDJSON batches or multiline payloads) prematurely terminates the `data:` field; subsequent lines without `data: ` are silently dropped by `EventSource`, and embedded `\n\n` or `event:` / `id:` / `retry:` lines inject forged SSE frames into connected UI clients (`web/src/streams.ts:69-80`).
- **Proposed Title:** `Fix SSE multiline framing in internal/api/streams.go so newlines in stream bodies cannot truncate or inject events`
- **Body:**
  `Server.sseStream` writes `data: %s\n\n` directly for `got.Body`. Any stream payload containing `\n` or `\r\n` violates SSE wire framing, truncating messages in browser `EventSource` clients and allowing embedded SSE control directives (`event:`, `id:`, blank lines) to be interpreted as protocol frames.
- **Acceptance Criteria:**
  - Split `got.Body` on `\r\n`, `\r`, and `\n` and emit a `data: ` prefix for every line (e.g., via a shared `writeSSEData(w, id, event, body)` helper), and sanitize `got.NextOffset` against CR/LF.
  - Add a unit test in `internal/api/streams_test.go` appending a payload containing `\n`, `\r\n`, and `\n\nevent: control\ndata: {}` and verifying that every payload line is `data: `-prefixed within a single SSE event.

---

## Gap 3 (MEDIUM — Reliability / DoS Amplification): Unbounded 250 ms SSE reconnect tight loop and ignored HTTP errors in `web/src/streams.ts`

- **Evidence:**
  - `web/src/streams.ts:98-103`:
    ```ts
    source.onerror = () => {
      source?.close();
      if (!stopped) {
        window.setTimeout(open, 250);
      }
    };
    ```
  - `web/src/streams.ts:26-41`: `catchUp()` does not check `res.ok` or `res.status === 401`; it unconditionally calls `saveOffset(streamPath, next)` and attempts `JSON.parse`.
  - When a user's session expires (`401`), permissions change (`403`), or the backend is down, every open browser tab hammers `/api/v1/streams/events` every 250 ms forever with zero exponential backoff, zero jitter, no retry cap, and no call to `unauthorizedHandler` (so the UI stays stuck in a broken logged-in state).
- **Proposed Title:** `Add exponential backoff, retry limits, and 401 handling to web/src/streams.ts SSE client`
- **Body:**
  `subscribeStream` in `web/src/streams.ts` reconnects every 250 ms unconditionally on `EventSource` errors, and `catchUp()` ignores non-2xx HTTP statuses including `401`. On session expiry or server outage, idle browser tabs create a 4 req/s reconnect storm per tab and never transition back to the sign-in screen.
- **Acceptance Criteria:**
  - `catchUp()` checks `res.status === 401` (invoking the shared unauthorized handler and aborting subscription) and skips `saveOffset` when `!res.ok`.
  - `subscribeStream` uses capped exponential backoff with jitter (e.g., 500 ms up to 30 s) on `onerror`, resets backoff after a successful message/control event, and probes auth or stops retrying on `401`/`403`.
  - Add Vitest coverage for `401` handling in `catchUp` and backoff behavior in `subscribeStream`.

---

## Gap 4 (MEDIUM — Correctness / Operational Safety): `POST /api/domains/{id}/triggers` cannot disable a trigger via JSON `{"enabled": false}`

- **Evidence:**
  - `internal/api/deliveries_triggers.go:237-253`:
    ```go
    var in struct {
        model.InboundTrigger
        Secret string `json:"secret"`
    }
    ...
    if !in.Enabled && r.URL.Query().Get("enabled") != "0" {
        in.Enabled = true
    }
    ```
  - Because `model.InboundTrigger.Enabled` is a `bool` (not `*bool`), omitting `enabled` and explicitly passing `"enabled": false` in the JSON body are indistinguishable. The handler forces `in.Enabled = true` unless the undocumented query parameter `?enabled=0` is also supplied. Operators or automation trying to disable a runaway scheduled or webhook trigger via standard JSON `{"id": "...", "enabled": false}` silently re-enable it instead.
- **Proposed Title:** `Fix POST /api/domains/{id}/triggers ignoring JSON {"enabled": false} when disabling triggers`
- **Body:**
  `domainTriggers` in `internal/api/deliveries_triggers.go:250-252` overwrites `in.Enabled = true` whenever `in.Enabled` is `false` and the query string does not include `enabled=0`. This makes it impossible to disable a trigger using a normal JSON body `{"enabled": false}`, creating an operational safety hazard when stopping runaway scheduled or webhook triggers.
- **Acceptance Criteria:**
  - Decode `Enabled *bool `json:"enabled"`` on the request struct in `domainTriggers`: if `in.Enabled != nil`, honor `*in.Enabled`; only default to `true` when `in.Enabled == nil` and `r.URL.Query().Get("enabled") != "0"`.
  - Add an API test proving `POST /api/domains/{id}/triggers` with `{"id": "...", "kind": "schedule", "enabled": false}` persists `enabled == false` without requiring `?enabled=0`, while omitting `enabled` still defaults to `true`.

---

## Gap 5 (MEDIUM — Correctness / Governance): `agent-factory mcp oauth` exits immediately discarding OAuth state, and `agent-factory addon pin` auto-reviews addons with empty actor

- **Evidence:**
  - `cmd/agent-factory/main.go:1218-1251` (`runMCP`): `agent-factory mcp oauth --domain ID` opens a local `engine.Factory`, calls `f.StartMCPOAuth(*domainID, *server, *redirect)` (which stores the pending OAuth state/PKCE verifier solely in the in-memory `f.oauthPending` map), prints `started["authorization_url"]`, and immediately returns `0` and runs `defer f.Close()`. No HTTP callback server is started on `--redirect` (`http://127.0.0.1:8766/oauth/callback`) and the pending state is destroyed on process exit, making CLI MCP OAuth impossible to complete.
  - `cmd/agent-factory/addon.go:76-95` (`runAddon` `"pin"`): `agent-factory addon pin` unconditionally calls `f.ReviewAddon("", *name, *version)` immediately before `f.PinAddon("", *domainID, *name, *version)`, silently bypassing the add-on review gate and recording an empty actor `""` (while `addon install` and `addon remove` also pass `""` instead of `f.LocalOwner()`).
- **Proposed Title:** `Fix CLI mcp oauth callback lifecycle and remove silent auto-review with empty actor in addon pin`
- **Body:**
  1. `agent-factory mcp oauth` prints an authorization URL pointing to `http://127.0.0.1:8766/oauth/callback` and exits immediately, discarding the in-memory `oauthPending` state before the user can complete authorization.
  2. `agent-factory addon pin` automatically calls `ReviewAddon("", ...)` before `PinAddon("", ...)`, defeating the explicit review step for third-party add-ons and writing unattributed (`actor=""`) audit entries across `install`, `review`, `pin`, and `remove`.
- **Acceptance Criteria:**
  - `agent-factory mcp oauth` either starts a temporary loopback callback listener on `--redirect` (with timeout + state check) and calls `f.FinishMCPOAuth(state, code)` before exiting, or persists pending state and forwards to a running server's `/api/mcp/oauth/callback`.
  - `cmd/agent-factory/addon.go` resolves the actor via `f.LocalOwner()` for `install`, `review`, `pin`, and `remove`, adds an explicit `agent-factory addon review` subcommand, and stops `addon pin` from silently calling `ReviewAddon` unless an explicit `--approve-review` / `--yes` flag is passed (or fails closed telling the user to run `addon review` first).
  - Add CLI tests for both fixes.
