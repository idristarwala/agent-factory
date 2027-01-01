# Round 8-3 Independent Code Review: Security, Auth, Supply Chain, MCP, API & Web UI

**Verdict:** Material new gaps: YES
**Commit reviewed:** `1852ee1` (`origin/main`)
**Slice reviewed:** `internal/secrets`, `internal/auth`, `internal/egress`, `internal/redact`, `internal/supply`, `internal/images`, `internal/webui`, `internal/confine`, `internal/mcp`, `internal/api`, and `web/src` (with follow-through into `internal/engine`, `internal/store`, `internal/lessons`, and `internal/scorecard`).

---

## Executive Summary

Five material new gaps (**4 High, 1 Medium**) were identified that are **not** covered by prior reviews (`/workspace/reviews/*.md`, Rounds 1–7 and Round 8-1) or GitHub Issues `#858–#905` / `#883`.

Four additional issues were independently found during the blind review and deduplicated against prior rounds:
- `POST /api/auth/login` token-to-session scope escalation & cross-tenant escape -> already covered in Round 4 Area C (Gap C1 / `#883`).
- Inbound webhook `POST /api/domains/{id}/triggers/webhook/{trigger_id}` skipping tenant binding -> already covered in Round 4 Area C (Gap C1 / `#883`).
- `confine.CommandPolicy.Evaluate` default-deny inversion, `mcp.Client.enforceCommandPolicy` ignoring `CmdAsk`, and shell AST unpacking bypasses -> already covered in Round 7 Fresh Eyes (Gap 2).
- `internal/mcp/oauth_interactive.go` `http.DefaultClient` fallback without SSRF protection -> already covered in Round 5 Area C (Gap C5-2).

`web/src` was audited for XSS and token handling and found clean (cookie-based sessions with `credentials: "include"`, no tokens in `localStorage`/`sessionStorage`, `ImageGallery` and `WebSources` properly constrain URLs and sandbox `srcDoc` iframes).

---

## Material New Gaps

### Gap 1 (HIGH): `enforceRouteSecurity` skips scope, authority, and path confinement on unregistered HTTP methods for registered paths

- **Severity:** High
- **Evidence:**
  - `internal/api/routedef.go:146-157`: When `LookupRoute(r.Method, r.URL.Path)` returns `ok == false`, `enforceRouteSecurity` checks `if pathRegistered(canonicalAPIPath(r.URL.Path)) { return r, true }` and returns **without** enforcing `ReadScope`/`WriteScope`, `MinAuthority`, or `ConfinedPathFields`.
  - `internal/api/case_board_addons.go:182-201`: `addonByID` handles `case "remove": if r.Method != http.MethodPost && r.Method != http.MethodDelete`, accepting `DELETE /api/addons/{name}/remove`. However, `internal/api/routedef_table.go:181` only registers `POST /api/addons/{name}/remove` (`WriteScope: "policy", MinAuthority: "owner_or_policy"`). A `["decide"]`-scoped token belonging to an owner/policy actor can therefore delete or unpin any add-on via `DELETE /api/addons/{name}/remove`, completely bypassing `requireScope("policy")`.
  - `internal/api/server.go:940-952`: `shadowByID` runs `if path == "outcomes" || r.Method == http.MethodPost { s.shadowOutcome(w, r); return }`, accepting `POST /api/shadow/{id}`. However, `internal/api/routedef_table.go:113` only registers `GET /api/shadow/{id}`. Because `pathRegistered("/api/shadow/x")` is `true`, `POST /api/shadow/x` bypasses `enforceRouteSecurity` (`WriteScope: "policy"`) and invokes `RecordShadowOutcome` (`internal/lessons/practice.go:85-88`, which checks only that `actorID` exists).
- **Why not already covered:** Zero mentions of `pathRegistered`, `DELETE /api/addons/{name}/remove`, or `POST /api/shadow/{id}` across `/workspace/reviews/*.md` and Issues `#858–#905` / `#883`.
- **Proposed Issue Title:** `fix(api): fail closed on unregistered HTTP methods in enforceRouteSecurity and close DELETE /api/addons/{name}/remove + POST /api/shadow/{id} authz bypasses`
- **Proposed Issue Body & Acceptance Criteria:**
  `enforceRouteSecurity` (`internal/api/routedef.go:146-157`) currently lets any request through without scope, authority, or path-confinement checks whenever the path exists for *some other* HTTP method (`pathRegistered`). Prefix handlers that accept methods omitted from `routedef_table.go` (`DELETE /api/addons/{name}/remove` and `POST /api/shadow/{id}`) inherit an authz bypass.
  - **Acceptance Criteria:**
    1. Return `405 Method Not Allowed` directly from `enforceRouteSecurity` when `LookupRoute(r.Method, r.URL.Path)` fails and `pathRegistered(canonicalAPIPath(r.URL.Path))` is true (instead of returning `r, true` unguarded).
    2. Either remove `http.MethodDelete` from `case_board_addons.go:183` and `r.Method == http.MethodPost` from `shadowByID` (`server.go:947`), or register those exact `(Method, Path)` entries in `routes.go` / `routedef_table.go` with their required scopes and `MinAuthority`.
    3. Add regression tests in `internal/api/scope_rbac_test.go` verifying that `DELETE /api/addons/{name}/remove` and `POST /api/shadow/{id}` are refused (403/405) for a `decide`-scoped token and for a `clerk` actor.

---

### Gap 2 (HIGH): Low-privilege `clerk` session/unscoped-token users can invoke 15+ policy-scoped mutations and owner-scoped actor reads

- **Severity:** High
- **Evidence:**
  - `internal/api/identity.go:315-319`: `requireScope` returns `nil` whenever `p.Token.ID == ""` (which is true for every browser session cookie and every legacy actor token from `IssueToken`).
  - `internal/api/routedef.go:164-175`: `enforceRouteSecurity` enforces actor RBAC **only** when `desc.MinAuthority` is `"owner"` or `"owner_or_policy"`.
  - `internal/api/routedef_table.go` leaves `MinAuthority: ""` on owner-scoped reads and 15+ policy-scoped mutations whose underlying engine methods do **not** check actor authority (most do not even accept `actorID`):
    - Owner-scoped reads: `GET /api/actors` (line 18) and `GET /api/actors/{id}` (line 20) -> `internal/api/identity.go:33,57` (`ListActors()`, `GetActor(id)` perform no authority check).
    - Policy-scoped mutations with no authority check in engine:
      - `POST /api/review/tick` (line 36) -> `TickReviewOps()` (`identity.go:212`)
      - `POST /api/domains/{id}/memory-curator` (line 102) -> `RunMemoryCurator(domainID)` (`deliveries_triggers.go:135`, `engine/memory_hygiene.go:145`)
      - `POST /api/domains/{id}/diagnose` (line 107) -> `Diagnose`/`MineGaps` (`drift_checks.go:223,227`)
      - `POST /api/shadow` (line 110) & `POST /api/shadow/outcomes` (line 112) -> `RecordShadowOutcome` (`server.go:973`, `lessons/practice.go:85-88`)
      - `POST /api/lessons/assess` (line 138), `POST /api/lessons/assess-estimate` (line 139), `POST /api/lessons/preview-activation` (line 141) -> `server.go:1455,1475,1501`
      - `POST /api/discovery-runs/{id}/hypotheses` (line 148), `POST /api/discovery-runs/{id}/close` (line 149) -> `outcomes_discovery.go:184,191`
      - `POST /api/patterns/validate` (line 150), `POST /api/patterns/monitor` (line 156) -> `outcomes_discovery.go:212`, `findings.go:95`, `engine/pattern_monitor.go:51`
      - `POST /api/proposal-sets` (line 171) -> `CreateProposalSet` (`governance.go:106`)
      - `POST /api/checks/backtest` (line 192), `POST /api/check-drafts/{id}/backtest` (line 217) -> `drift_checks.go:103,107,137`
  - Test gap: `internal/api/scope_rbac_test.go:41-62` (`TestClerkCannotCallPrivilegedMutations`) only tests 6 routes and never tests `GET /api/actors` or any of the routes listed above.
- **Why not already covered:** Zero mentions of `MinAuthority: ""` gaps on `GET /api/actors`, `memory-curator`, `patterns/monitor`, `patterns/validate`, `discovery-runs/{id}/close`, `review/tick`, `lessons/assess`, `proposal-sets`, or `shadow/outcomes` across `/workspace/reviews/*.md` and Issues `#858–#905` / `#883`.
- **Proposed Issue Title:** `fix(api): enforce MinAuthority on owner-scoped reads and policy-scoped mutations for session and legacy-token callers`
- **Proposed Issue Body & Acceptance Criteria:**
  Because `requireScope` is a no-op for session cookies and unscoped tokens (`p.Token.ID == ""`), every route in `routedef_table.go` with `ReadScope: "owner"` or `WriteScope: "policy"` and `MinAuthority: ""` is callable by any `clerk` unless the engine method checks actor authority. At least 17 such routes perform no authority check in the engine.
  - **Acceptance Criteria:**
    1. Set `MinAuthority: "owner"` on `GET /api/actors` and `GET /api/actors/{id}` (and any other `ReadScope: "owner"` / `WriteScope: "owner"` routes where non-owners must not access them).
    2. Set `MinAuthority: "owner_or_policy"` on all `WriteScope: "policy"` routes in `scripts/generate_routedef.py` / `routedef_table.go` (or explicitly document and test any intentional exception).
    3. Add a table-driven test in `internal/api/scope_rbac_test.go` that iterates `RouteDescriptors()` and asserts a `clerk` session/token receives `403` on every `ReadScope: "owner"` and `WriteScope: "policy"` route (and that `routedef_test.go` fails if a new `owner`/`policy` route is added with empty `MinAuthority`).

---

### Gap 3 (HIGH): Path traversal via `?version=` query param on scorecard report routes + case-insensitive JSON key bypass in `confineDeclaredPaths`

- **Severity:** High
- **Evidence:**
  - **Query-parameter path traversal:** `internal/api/reports.go:103-109,116-125` (`scorecardReport`, serving `GET /api/reports/scorecard` and `GET /api/proveit/scorecard/report`) reads `version := strings.TrimSpace(r.URL.Query().Get("version"))` and passes it directly to `engine.LoadProveItScorecard(version)` without calling `confine.SafeSegment`. In `internal/scorecard/scorecard.go:607-616,773-789`, `scorecardDir(version)` returns `filepath.Join(repoRootGuess(), "benchmarks", "proveit", "scorecards", "v"+version)`. Supplying `?version=/../../../../some/dir` escapes `benchmarks/proveit/scorecards/`, reads `scorecard.json`/`SCORECARD.md`/`manifest.json` from arbitrary host directories, and runs `Verify(dir)` (which walks the target directory). By contrast, `GET /api/proveit/scorecard/{version}` and `GET /api/reports/scorecard/{version}` explicitly confine `version` with `SafeSegment`.
  - **Case-insensitive JSON key bypass in middleware confinement:** `internal/api/routedef.go:200-240` (`confineDeclaredPaths`) decodes the request body into `map[string]any` and looks up `body[field.Name]` case-sensitively (line 217), whereas downstream Go handlers decode into structs via `encoding/json` (which matches JSON keys case-insensitively). Sending `{"Path": "/etc/passwd"}` or `{"Cases_Path": "/etc/passwd"}` causes `confineDeclaredPaths` to see `""` and pass the raw unconfinable path through to the handler. While the 7 current JSON-confined handlers happen to call `confine` again internally, the declarative middleware guarantee in `routedef.go` is completely bypassable.
- **Why not already covered:** Zero mentions of `scorecardReport`/`?version=` path traversal or `confineDeclaredPaths` case-insensitive JSON key bypass in `/workspace/reviews/*.md` or Issues `#858–#905` / `#883`.
- **Proposed Issue Title:** `fix(api): block ?version= path traversal on scorecard reports and fix case-insensitive JSON key bypass in confineDeclaredPaths`
- **Proposed Issue Body & Acceptance Criteria:**
  1. `GET /api/reports/scorecard?version=...` and `GET /api/proveit/scorecard/report?version=...` pass an unvalidated query parameter into `scorecard.Load(version)` -> `filepath.Join(..., "v"+version)`, allowing directory traversal outside `benchmarks/proveit/scorecards/`.
  2. `confineDeclaredPaths` (`internal/api/routedef.go:217`) only checks exact-case `body[field.Name]`, whereas Go's `encoding/json` matches struct tags case-insensitively.
  - **Acceptance Criteria:**
    1. Validate `version` with `confine.SafeSegment(strings.TrimPrefix(version, "v"))` inside both `writeScorecardHTML` (`internal/api/reports.go:116`) and `scorecard.Load` (`internal/scorecard/scorecard.go:773`) before constructing a filesystem path.
    2. In `confineDeclaredPaths` (`internal/api/routedef.go:217`), iterate all keys in `body` with `strings.EqualFold(k, field.Name)` (and refuse duplicate case-colliding keys), confining every matching value and rewriting it back.
    3. Add tests covering `GET /api/reports/scorecard?version=/../../../../tmp` (expect 400/403) and `{"Path": "/etc/passwd"}` / `{"CASES_PATH": "/etc/passwd"}` against `confineDeclaredPaths` (expect 403 at middleware layer).

---

### Gap 4 (HIGH): Airgap Sigstore keyless verification trusts attacker-controlled `integratedTime` without Rekor SET verification and uses substring matching on OIDC issuer

- **Severity:** High
- **Evidence:**
  - **Untrusted `integratedTime` bypasses certificate expiration:** `internal/supply/sigstore.go:46-50` sets `verifyAt = time.Unix(bundle.IntegratedTime, 0).UTC()` directly from the unverified bundle JSON and passes it to `verifyFulcioChain`. Even when `bundle.HasProof` is true, `verifyRekorAttestation` (`sigstore.go:452-479`) only requires `CheckpointSig` (which signs `TreeSize` and `RootHash`, **not** `IntegratedTime`) and only checks `SET` if `len(bundle.SET) > 0`. Worse, when neither `AGENT_FACTORY_REQUIRE_SIGNATURES` nor `AGENT_FACTORY_REQUIRE_REKOR` is set, `bundle.HasProof == false` skips Rekor completely while still trusting `bundle.IntegratedTime`. An attacker holding an expired Fulcio certificate can set `integratedTime` to any timestamp inside the expired cert's validity window and pass verification.
  - **Substring match on OIDC issuer:** `internal/supply/sigstore.go:421-431` (`leafHasOIDCIssuer`) checks `strings.Contains(string(ext.Value), want)` instead of exact equality on the decoded ASN.1/UTF8String extension value. A certificate issued by `https://accounts.google.com.evil.example` or `https://evil.example/?r=https://accounts.google.com` matches `AGENT_FACTORY_TRUSTED_OIDC_ISSUER=https://accounts.google.com`.
- **Why not already covered:** `internal/supply` was explicitly listed as unreviewed in `round7-fresh-eyes.md:134`, with zero mentions of `IntegratedTime` or `leafHasOIDCIssuer` in any prior review or issue.
- **Proposed Issue Title:** `fix(supply): require verified Rekor SET for integratedTime and exact ASN.1 equality for Fulcio OIDC issuer`
- **Proposed Issue Body & Acceptance Criteria:**
  In the airgap keyless verification path (`internal/supply/sigstore.go`), `bundle.IntegratedTime` is trusted before any cryptographic attestation binds it, and `leafHasOIDCIssuer` matches via `strings.Contains`.
  - **Acceptance Criteria:**
    1. Only use `bundle.IntegratedTime` as `verifyAt` when a valid Rekor `SET` signature over `(Canonical, IntegratedTime, LogIndex)` has been verified against `AGENT_FACTORY_REKOR_PUBKEYS` (and `Canonical` is bound to the bundle leaf cert, digest, and signature); otherwise verify the Fulcio chain at `time.Now()`.
    2. Parse Fulcio OIDC issuer extensions (`1.3.6.1.4.1.57264.1.1` raw string and `1.3.6.1.4.1.57264.1.8` ASN.1 UTF8String via `encoding/asn1.Unmarshal`) and require exact equality `== want` instead of `strings.Contains`.
    3. Add unit tests in `internal/supply/sigstore_test.go` verifying that (a) an expired cert with a forged `integratedTime` and no valid `SET` is rejected, and (b) a cert with issuer `https://trusted.example.com.attacker.test` is rejected when `AGENT_FACTORY_TRUSTED_OIDC_ISSUER=https://trusted.example.com`.

---

### Gap 5 (MEDIUM): Unbounded buffer growth in `StreamRedactor` on unclosed `-----BEGIN` and stack-overflow recursion in `redact.ContainsSecret`

- **Severity:** Medium
- **Evidence:**
  - **Unbounded memory in `StreamRedactor`:** `internal/redact/stream.go:124-127,148-165` — `holdPoint` calls `incompletePEMStart(raw)` first; whenever `-----BEGIN` appears without a subsequent `-----END...-----`, `holdPoint` returns `begin` and stops emitting all subsequent bytes forever until `Flush()`. Any long-running stream (tool stdout, model SSE output, or logs) containing a literal `-----BEGIN` without a closing `-----END` buffers unboundedly in `r.buf`, causing OOM.
  - **Infinite recursion panic in `ContainsSecret`:** `internal/redact/redact.go:150-154` — for any non-JSON-primitive value (`Map`, `Slice`, `Array`, `Struct`, `Pointer`), `containsSecret` recurses into `containsSecret(normalize(v))`. However, `normalize(v)` (`redact.go:57-71`) returns `v` unchanged if `json.Marshal(v)` returns an error (e.g., `map[int]string`, a struct containing a `func`/`chan`, or `math.NaN()`), causing infinite recursion and a process-crashing stack overflow.
- **Why not already covered:** Zero mentions of `StreamRedactor`, `incompletePEMStart`, or `containsSecret` recursion across `/workspace/reviews/*.md` and Issues `#858–#905` / `#883`.
- **Proposed Issue Title:** `fix(redact): cap PEM holdback in StreamRedactor and prevent infinite recursion in ContainsSecret`
- **Proposed Issue Body & Acceptance Criteria:**
  1. `StreamRedactor` holds all streamed bytes after `-----BEGIN` indefinitely if no `-----END...-----` arrives, risking OOM on long streams.
  2. `containsSecret` recurses infinitely when `normalize(v)` fails `json.Marshal` and returns `v` unchanged.
  - **Acceptance Criteria:**
    1. Cap the PEM holdback window in `internal/redact/stream.go` (e.g., 16 KiB max PEM block size); if `len(raw) - begin > maxPEMHoldback`, emit/redact up to the normal holdback boundary instead of holding forever.
    2. Guard `containsSecret` (`internal/redact/redact.go:150-156`) so that if `normalize(v)` fails to convert `v` into a JSON-normalized type (or returns the same non-primitive value), it falls back cleanly instead of recursing infinitely.
    3. Add unit tests in `internal/redact/stream_test.go` and `internal/redact/redact_test.go` covering an unclosed `-----BEGIN` followed by 64 KiB of streamed data and `ContainsSecret(struct{ F func() }{F: func() {}}, "")`.

---

## Packages Audited & Verified Clean (Aside from Gaps Above & Already-Filed Issues)

- `internal/secrets` (`broker.go`, `kms.go`, `seal.go`): AES-256-GCM envelope encryption, AAD binding, SigV4 signing, constant-time lease matching, and env sanitization are sound.
- `internal/auth` (`auth.go`, `oidc.go`, `webhook.go`): HMAC-SHA256 session/webhook signing, constant-time comparisons, RS256 JWKS verification, and replay-window enforcement are sound.
- `internal/egress` (`egress.go`): Private/loopback/link-local/CGNAT/NAT64/6to4 IP blocking, dial-time IP validation, and cross-origin redirect credential stripping are sound.
- `internal/images` (`images.go`): MIME allowlist, magic-byte validation, SVG/script rejection, decoded size caps, and SSRF-safe snapshot fetching are sound.
- `internal/webui` (`embed.go`): Embedded FS readiness and SPA asset checks are sound.
- `web/src`: Cookie-only auth (`credentials: "include"`), no bearer token persistence in web storage, safe URL validation in `ImageGallery.tsx` and `WebSources.tsx`, and sandboxed `srcDoc` iframe without `allow-scripts` or `allow-same-origin`.
