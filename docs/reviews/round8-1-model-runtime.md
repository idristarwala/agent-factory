# Round 8-1 Independent Fresh-Eyes Review: Model, Runtime Utilities & CLI

**Commit reviewed:** `1852ee1577669bc7adfd82747f546bfb53b1c4fd` (`origin/main`)  
**Slice reviewed (line-by-line):** `internal/model`, `internal/llm`, `pkg/factory`, `pkg/source`, `internal/canonical`, `internal/quickstart`, `internal/domaintest`, `internal/openapi`, `internal/clock`, `internal/errs`, `internal/ids`, and `cmd/` (`cmd/agent-factory`, `cmd/openapi-gen`).  
**Methodology:** All non-test files and tests in the slice were read before consulting `/workspace/reviews/*.md` or GitHub issues `#858–#905` / `#883`. Calls into `internal/engine`, `internal/api`, `internal/store`, and `internal/domains` were followed to verify impact end-to-end.

## Verdict

**Material new gaps: YES** — 6 material new gaps found (2 High, 4 Medium), none of which are covered by Rounds 1–7 or Issues `#858–#905` / `#883`.

---

## Gap 1 — [HIGH] Webhook trigger HMAC secrets stored in plaintext on `model.Domain` and leaked by `GET /api/domains` and `GET /api/domains/{id}`

- **Severity:** High (Security / Secret Exposure & Webhook Forgery)
- **Evidence:**
  - `internal/model/model.go:663-674`: `TriggerSpec.Secret` is tagged `json:"secret,omitempty" yaml:"secret"` (contrast `InboundTrigger.Secret` at `internal/model/model.go:1190`, which is properly tagged `json:"-"`).
  - `internal/engine/factory.go:904` & `1249`: `Define` and `LoadDomain` persist `in.Triggers` (including plaintext `Secret`) directly onto `model.Domain.Triggers`.
  - `internal/engine/connector_vault.go:47-90`: `persistDomainSecrets(d *model.Domain)` (invoked by `f.save("domain", ...)` at `internal/engine/factory.go:520-526`) strips `d.ActionTargets[i].Token`, `d.ActionTargets[i].Headers`, and `d.MCP[i].Headers`, but **never strips `d.Triggers[i].Secret`**.
  - `internal/engine/practice.go:25-45` (`ListDomains`) and `internal/api/server.go:849-850, 911-918`: `GET /api/domains` and `GET /api/domains/{id}` serialize `model.Domain` directly with `d.Triggers[i].Secret` intact.
  - `internal/api/routedef_table.go:86-87`: Both `GET /api/domains` and `GET /api/domains/{id}` require only `ReadScope: "decide"` and `MinAuthority: ""` (accessible to any regular authenticated user, not just owners).
  - Note: `internal/engine/triggers.go:233-234` explicitly redacts `InboundTrigger.Secret` for `GET /api/domains/{id}/triggers`, confirming webhook secrets are intended to remain secret.
- **Impact:** Any authenticated non-owner user with basic `decide` read scope can call `GET /api/domains` or `GET /api/domains/{id}`, read every webhook trigger's plaintext HMAC secret, and forge valid signed requests to the public `/api/domains/{id}/triggers/webhook/{trigger_id}` endpoint to admit arbitrary cases/inputs into the domain. The secrets also remain stored unencrypted in the `records` table instead of the encrypted connector vault.
- **Why not already covered:** 0 mentions across `/workspace/reviews/*.md` (Rounds 1–7) and Issues `#858–#905` / `#883`. Prior reviews covered webhook multi-tenancy (`IngestWebhookContext` default tenant) and pattern-monitor webhook SSRF, not `TriggerSpec.Secret` persistence and exposure via `GET /api/domains`.
- **Proposed Issue Title:** `Strip and vault TriggerSpec.Secret on model.Domain so GET /api/domains cannot leak webhook HMAC secrets`
- **Proposed Issue Body & Acceptance Criteria:**
  - **Problem:** `model.TriggerSpec.Secret` (`internal/model/model.go:669`) is serialized in JSON on `model.Domain.Triggers` and is omitted from `persistDomainSecrets` (`internal/engine/connector_vault.go:47-90`). As a result, `GET /api/domains` and `GET /api/domains/{id}` (callable by any `decide`-scoped actor) return plaintext webhook HMAC signing secrets, allowing webhook forgery against public webhook routes, and secrets sit unencrypted in the `records` table.
  - **Acceptance Criteria:**
    1. Tag `model.TriggerSpec.Secret` with `json:"-"` (or add a separate `HasSecret bool` and strip `Secret` before persistence/serialization) and ensure `persistDomainSecrets` strips `d.Triggers[i].Secret` before saving `model.Domain`, storing trigger secrets only via the encrypted connector vault / redacted trigger storage.
    2. Ensure `GET /api/domains`, `GET /api/domains/{id}`, and `load-domain` CLI JSON output never include plaintext trigger secrets.
    3. Add a regression test loading a domain with a webhook trigger `secret` and asserting that (a) the stored `domain` record JSON in SQLite/Postgres does not contain the secret, and (b) `GET /api/domains` and `GET /api/domains/{id}` responses do not contain the secret.

---

## Gap 2 — [HIGH] `cmd/agent-factory` writes PostgreSQL `DATABASE_URL` credentials into world-readable directory names on disk

- **Severity:** High (Security / Credential Exposure on Disk)
- **Evidence:**
  - `cmd/agent-factory/main.go:358` (`runServeAddr`): `_ = os.MkdirAll(filepath.Dir(db), 0o755)`
  - `cmd/agent-factory/main.go:1711` (`runGenerality`): `_ = os.MkdirAll(filepath.Dir(dbPath()), 0o755)`
  - `cmd/agent-factory/main.go:1739` (`runLearningCurve`): `_ = os.MkdirAll(filepath.Dir(dbPath()), 0o755)`
  - Contrast `cmd/agent-factory/main.go:272-276` (`openFactory`), which guards directory creation with `if path := strings.TrimPrefix(db, "sqlite:"); !strings.Contains(path, "://") && !strings.HasPrefix(path, "file:")`.
- **Impact:** When running `agent-factory serve` (or `generality` / `learning-curve`) with a PostgreSQL DSN such as `DATABASE_URL=postgres://user:secret@db.internal:5432/agentfactory`, `filepath.Dir(db)` evaluates to `postgres:/user:secret@db.internal:5432`. `os.MkdirAll(..., 0o755)` creates a world-readable directory tree in the working directory whose path literally contains the plaintext database password, exposing credentials in filesystem listings, backups, and container layers.
- **Why not already covered:** 0 mentions across `/workspace/reviews/*.md` (Rounds 1–7) and Issues `#858–#905` / `#883`.
- **Proposed Issue Title:** `Guard os.MkdirAll against URI/PostgreSQL DSNs in cmd/agent-factory so DB passwords are never written as directory names`
- **Proposed Issue Body & Acceptance Criteria:**
  - **Problem:** `runServeAddr` (`cmd/agent-factory/main.go:358`), `runGenerality` (`:1711`), and `runLearningCurve` (`:1739`) call `os.MkdirAll(filepath.Dir(db), 0o755)` without checking whether `db` is a URI/PostgreSQL DSN (`postgres://...`, `postgresql://...`, `file:...`). This creates a world-readable `./postgres:/user:password@host:port` directory on disk containing plaintext DB credentials.
  - **Acceptance Criteria:**
    1. Extract a shared helper (e.g., `ensureSQLiteDir(dsn string) error`) that only runs `os.MkdirAll` for local SQLite filesystem paths (skipping any DSN containing `"://"`, starting with `"file:"`, or `:memory:`) and use it in `openFactory`, `runServeAddr`, `runGenerality`, and `runLearningCurve`.
    2. Add a unit test passing `postgres://user:s3cr3t@127.0.0.1:5432/af` to the helper (and to `runServeAddr` with a temp working directory) and asserting no `postgres:` directory is created on disk.

---

## Gap 3 — [MEDIUM] Retention loop uses PID-only lease holder (`retain-%d`) and runs unwaited on shutdown

- **Severity:** Medium (Scale / Multi-Replica Race & Shutdown Safety)
- **Evidence:**
  - `cmd/agent-factory/main.go:443`: `holder := fmt.Sprintf("retain-%d", os.Getpid())`
  - `internal/store/leases.go:63`: `if current.Holder == holder || expired { ... held = true }`
  - `cmd/agent-factory/main.go:398, 465-483`: `go runRetentionLoop(f.Store, stopRetain)` is not tracked by a `sync.WaitGroup`, and `shutdownRuntime` closes `stopRetain` then immediately calls `f.Close()`.
- **Impact:**
  1. In containerized multi-replica deployments (Docker, Kubernetes, Cloud Run), every pod runs `agent-factory serve` as PID 1, so every replica uses the identical lease holder ID `"retain-1"`. Because `Store.AcquireLease` allows the same `holder` to re-acquire/renew an active lease, all replicas simultaneously hold the `"retention"` lease and execute `st.Retain(...)` concurrently, defeating distributed mutual exclusion; when one replica shuts down, its `defer st.ReleaseLease("retention", "retain-1")` deletes the lease while other replicas are active.
  2. During graceful shutdown, `f.Close()` closes the database handle while `runRetentionLoop` may still be running `st.Retain(...)` or `st.ReleaseLease(...)`, risking closed-DB errors or truncated archival.
- **Why not already covered:** Round 6 (`#886`) added an HTTP timeout to `putS3Object` in `internal/store/s3.go`, and Round 7 flagged missing fencing-token validation in `internal/store/leases.go`, but neither covers `cmd/agent-factory/main.go`'s PID-only holder collision or unwaited shutdown goroutine.
- **Proposed Issue Title:** `Use unique instance lease holder ID and WaitGroup shutdown for runRetentionLoop`
- **Proposed Issue Body & Acceptance Criteria:**
  - **Problem:** `runRetentionLoop` (`cmd/agent-factory/main.go:440-463`) identifies itself with `fmt.Sprintf("retain-%d", os.Getpid())`, which collides as `"retain-1"` across every container replica, breaking distributed lease mutual exclusion. It also runs as an untracked goroutine, racing with `f.Close()` during `shutdownRuntime` (`cmd/agent-factory/main.go:465-483`).
  - **Acceptance Criteria:**
    1. Generate a globally unique holder ID per process (e.g., `hostname + "-" + pid + "-" + ids.New("retain")`) and a fresh fencing token per acquisition attempt.
    2. Track `runRetentionLoop` with a `sync.WaitGroup` and wait for it to exit in `shutdownRuntime` (and the `BootstrapAuth` error path at lines 400-411) before calling `f.Close()`.
    3. Add a test verifying two concurrent retention-loop instances in the same process/container obtain distinct holder IDs so only one holds the `"retention"` lease at a time, and that shutdown waits for the goroutine to exit before closing the store.

---

## Gap 4 — [MEDIUM] `domaintest.RunTree` `SkillsDisabled: true` is dead code and never disables skills

- **Severity:** Medium (Correctness / Evaluation Validity)
- **Evidence:**
  - `internal/domaintest/tree.go:56-62`:
    ```go
    d, _, err := f.LoadDomain(domainDir, nil)
    ...
    if opts.SkillsDisabled {
        d.Skill = ""
    }
    ```
  - `f.LoadDomain` persists the domain (with full `Skill`) to `f.Store` and caches `LoadedDomain{Skill: loaded.Skill, ...}` in `f.Domains[d.ID]` (`internal/engine/factory.go:1287-1293`), then returns a value copy `d`. Setting `d.Skill = ""` only modifies the local struct copy and never updates `f.Store` or `f.Domains[d.ID]`.
  - When `f.Propose(c.ID, "")` runs at `internal/domaintest/tree.go:74`, it reads the skill from `f.Store`/`f.Domains`, so skills are never disabled.
  - `internal/domaintest/tree_test.go:32`: `_ = SkillLift(report, disabled)` discards the result and never verifies that `SkillsDisabled: true` actually removes `SKILL.md` from the provider prompt.
- **Impact:** Any skill-ablation or `SkillLift` evaluation using `domaintest.RunTree` compares skills-enabled against skills-still-enabled, producing invalid zero-lift results.
- **Why not already covered:** 0 mentions across `/workspace/reviews/*.md` (Rounds 1–7) and Issues `#858–#905` / `#883`.
- **Proposed Issue Title:** `Fix domaintest.RunTree so SkillsDisabled actually strips SKILL.md from the stored and loaded domain`
- **Proposed Issue Body & Acceptance Criteria:**
  - **Problem:** `domaintest.RunTree` (`internal/domaintest/tree.go:60-62`) clears `d.Skill` only on a local value copy returned by `f.LoadDomain`, leaving `f.Store` and `f.Domains[d.ID]` untouched so `f.Propose` still injects the full `SKILL.md` into the model prompt. `TestHermeticTreeHarnessRunsOffline` never inspects the prompt or asserts skill removal.
  - **Acceptance Criteria:**
    1. When `opts.SkillsDisabled` is true, clear `Skill` in both `f.Store` (domain + active configuration instructions if copied there) and `f.Domains[d.ID]` before running `f.Propose`.
    2. Update `TestHermeticTreeHarnessRunsOffline` (or add a dedicated test) with a recording provider that inspects `providers.Request` and asserts that `SKILL.md` content is present when `SkillsDisabled: false` and completely absent when `SkillsDisabled: true`.

---

## Gap 5 — [MEDIUM] `domaintest.Run` lets pack-local `test.yaml` silently override caller/CLI thresholds, and `domain test` boolean flags swallow `<dir>`

- **Severity:** Medium (Correctness / CI Gate Integrity)
- **Evidence:**
  - `internal/domaintest/test.go:48-53` vs `72-79`: Caller/CLI `opts.MinExactMatch` and `opts.MinCheckPass` are applied first, then `readThresholds(dir)` unconditionally overwrites them with any positive values in `test.yaml` / `test.yml` / `test.json`.
  - `cmd/agent-factory/domain.go:130-139`: `runDomainTest` treats every `-flag` without `=` as taking the following non-`-` argument as its value, so passing boolean flags before the directory (e.g. `agent-factory domain test --require-eval examples/product-grouping` or `--json examples/product-grouping`) consumes the directory path into `flagArgs`, leaves `dir == ""`, and exits with `usage: agent-factory domain test <dir>`.
- **Impact:** A domain pack containing `test.yaml` with low thresholds (e.g. `min_exact_match: 0.1`) silently overrides stricter CI flags (`--min-exact-match 0.8`), defeating CI quality gates. Additionally, standard flag ordering (`domain test --require-eval <dir>`) fails in CI scripts.
- **Why not already covered:** 0 mentions across `/workspace/reviews/*.md` (Rounds 1–7) and Issues `#858–#905` / `#883`.
- **Proposed Issue Title:** `Preserve CLI/caller threshold precedence in domaintest.Run and fix boolean flag parsing in domain test`
- **Proposed Issue Body & Acceptance Criteria:**
  - **Problem:** `domaintest.Run` (`internal/domaintest/test.go:48-79`) overwrites explicit `opts.MinExactMatch` / `opts.MinCheckPass` with pack-local `test.yaml` values, letting a pack lower CI-enforced accuracy gates. `runDomainTest` (`cmd/agent-factory/domain.go:130-139`) also swallows the positional `<dir>` argument whenever a boolean flag (`--json`, `--require-eval`) precedes it.
  - **Acceptance Criteria:**
    1. Apply precedence `default (0.8) < test.yaml < explicit opts.MinExactMatch / opts.MinCheckPass` so caller/CLI flags always win over pack-local `test.yaml`.
    2. Fix `runDomainTest` flag parsing so only value-taking flags (`--min-exact-match`, `--min-check-pass`) consume a following token, allowing `agent-factory domain test --json --require-eval <dir>` to succeed.
    3. Add unit tests for both (a) `opts` overriding a lower `test.yaml` threshold, and (b) `domain test --require-eval --json <dir>` parsing cleanly.

---

## Gap 6 — [MEDIUM] `internal/llm/provenance.go` skips taint tracking for unrecognized or non-canonical authority strings

- **Severity:** Medium (Security / Prompt-Injection Taint Tracking)
- **Evidence:**
  - `internal/llm/provenance.go:44-52`: `Rank` normalizes via `strings.ToLower(strings.TrimSpace(authority))` and maps any unrecognized string to rank `1` (same as `AuthorityNone`).
  - `internal/llm/provenance.go:93` (`Window.Add`) & `121` (`Window.Provenance`): Both check exact string equality `part.Authority == AuthorityNone` instead of `Rank(part.Authority) <= Rank(AuthorityNone)` (or canonicalizing `part.Authority` on entry).
  - `internal/llm/provenance.go:54-65`: `Cap(authority, ceiling)` returns an unrecognized `authority` string verbatim when `Rank(authority) <= Rank(ceiling)` instead of normalizing to `AuthorityNone`.
- **Impact:** Any part added with an unrecognized or non-canonical authority string (e.g. `"NONE"`, `"none "`, `"untrusted"`, `"external"`) has `AuthorityNone` rank yet does **not** set `w.Tainted = true`, does not append to `w.TaintSources`, and reports `"tainted": false` in `Provenance()`. Downstream prompt-injection defenses that block write tools on tainted windows fail open.
- **Why not already covered:** 0 mentions of `internal/llm/provenance.go` across `/workspace/reviews/*.md` (Rounds 1–7) and Issues `#858–#905` / `#883`.
- **Proposed Issue Title:** `Canonicalize and fail-closed on unrecognized authority strings in internal/llm/provenance.go`
- **Proposed Issue Body & Acceptance Criteria:**
  - **Problem:** `Window.Add`, `Window.Provenance`, and `Cap` in `internal/llm/provenance.go` rely on exact equality `part.Authority == AuthorityNone` rather than canonicalizing/checking `Rank`, so unrecognized or non-canonical authority strings fail to taint the context window.
  - **Acceptance Criteria:**
    1. Add a canonicalization helper (e.g. `NormalizeAuthority(string) string`) that trims/lowercases and maps any unrecognized value to `AuthorityNone`.
    2. Use `NormalizeAuthority` in `Window.Add`, `Window.Provenance`, and `Cap` so any authority with `Rank <= Rank(AuthorityNone)` is stored as `AuthorityNone` and always sets `w.Tainted = true` and `"tainted": true`.
    3. Add tests in `internal/llm/provenance_test.go` covering `"NONE"`, `" none "`, and `"untrusted"` in `Window.Add`, `Window.Provenance`, and `Cap`.

---

## Packages Verified Clean (No Material Gaps Found)

- `pkg/factory` (`factory.go`, `factory_test.go`)
- `pkg/source` (`source.go`)
- `internal/canonical` (`canonical.go`, `canonical_test.go`)
- `internal/quickstart` (`quickstart.go`, `quickstart_test.go`)
- `internal/openapi` (`embed.go`, `generate.go`, `generate_test.go`) & `cmd/openapi-gen/main.go`
- `internal/clock` (`clock.go`, `clock_test.go`)
- `internal/errs` (`errs.go`, `errs_test.go`)
- `internal/ids` (`ids.go`, `ids_test.go`)
