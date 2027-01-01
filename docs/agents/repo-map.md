# Repo map in detail

Read this when you need more than the short map in `AGENTS.md`.

- `cmd/agent-factory` — CLI and process entry
- `internal/engine` — 16 operations, actions, and recovery. Scorecard generation still locks the evaluator and persists the run here; formatting and verification live in `internal/scorecard`. Trust ladder, arbiter, approvals, rules, critic, and standing permissions live in `internal/governance`. Case advance, propose, the tool loop, deferred tools, and specialists live in `internal/runtime`. Feedback, lessons, replay, drift, gaps, outcomes, and rule learning live in `internal/lessons`
- `internal/lessons` — feedback, lesson lifecycle, replay and assessment, conflicts, live drift, gap mining, check backtests, replication gates, outcomes, outcome autonomy, and rule learning. It does not import `internal/engine`. The engine supplies store, clock, case operations, governance, and throwaway rule scoring. The pack guard scans that folder for pack ids and pack-unique names. Lesson scoring, conflict settlement, and paired assessment stay in `internal/learning`
- `internal/runtime` — work-queue claim, lease, recover, case advance, propose, the tool loop, deferred tools, specialists, the case board, and verifiers, plus context compaction, loop healing, customer-reply checks, retry helpers, escalation detection, failure dossiers, and deferred-pause types. It does not import `internal/engine`. The engine supplies store, clock, check, tool implementations, and model fallback. The pack guard scans that folder for pack ids and pack-unique names.
- `internal/governance` — trust ladder, arbiter, approvals, rules, critic reviews, quorum, and standing permissions. It does not import `internal/engine`. The engine supplies store, clock, model routing, and throwaway rule scoring. The pack guard scans that folder for pack ids and pack-unique names.
- `internal/steward` — BuildSwarm, ImproveSwarm, the build spending budget, unseen practice cases, and past-answer checks. The engine still tries designs in throwaway factories and adopts the result.
- `internal/scorecard` — Prove It scorecard build, CSV and Markdown rendering, publication scans, and directory verification. It does not import `internal/engine`
- `internal/codemode` — in-process Starlark CodeMode evaluator with gas, allocation, and timeout caps
- `internal/streams` — Durable Streams backend (local SQLite/PostgreSQL by default, optional HTTP adapter)
- `internal/store` — SQLite WAL and PostgreSQL, with tenant-scoped queries and indexed `lesson_usage`. Files are named by topic, such as `wiki.go` and `outcome_audit.go`.
- `internal/providers` — OpenAI, Anthropic, Gemini, xAI, OpenAI-compatible, offline; strict `json_schema`, token streaming, fallback chains, and the USD pricing catalog
- `internal/domains` — YAML/JSON + `SKILL.md` loader
- `internal/mcp` — stdio and Streamable HTTP MCP client (`2024-11-05` newline-delimited JSON-RPC on stdio) with resources, prompts, list_changed refresh, resource subscribe/read, crash restart, Bearer headers, and OAuth 2.1 including interactive authorization-code + PKCE; domain `mcp` servers are connected on load and used by the worker tool loop. Pattern-finding domains also receive the built-in read-only tools `decompose_series`, `score_anomalies`, `detect_changepoints`, `score_subsequences`, `slice_drilldown`, `localize_multidim_rca`, `discover_causal_graph`, `estimate_causal_effect`, and `correlate_logs_traces`. Forecasting domains also receive labeled tools `forecast_series`, `backtest_forecast`, `select_forecast_model`, `forecast_tsfm`, `classify_demand_pattern`, `forecast_intermittent`, `impute_stockouts`, `reconcile_hierarchy`, `calibrate_intervals`, `forecast_global_panel`, `detect_regime_shifts`, and `residual_regime_critic`. Pure-Go fallbacks are named `go-fallback` and are never reported as statsforecast, LightGBM, Chronos, or TimesFM.
- `internal/forecast`, `internal/changepoint`, `tools/forecast_mcp` — labeled Go forecasting fallbacks, shared PELT/BOCPD change-point detectors, and an optional Python MCP sidecar for statsforecast, LightGBM, and TSFM adapters.
- `internal/source`, `internal/predicate`, `internal/discovery`, `internal/llm` — declarative evidence connectors, shared predicate algebra, dataset comparison, detectors, profiling, the discovery loop, and source/authority provenance
- `internal/eval` — baselines A–F, planted-lesson gate, synthetic generator
- `internal/timeseries`, `internal/rca`, `internal/causal` — MSTL residual anomaly scores, wrappers over shared `internal/changepoint` PELT/BOCPD detectors, multi-dimensional RCA, and lagged causal graphs with refuted effects
- `internal/reports` — reusable HTML templates for findings, scorecards, and run reports
- `internal/obs`, `internal/openapi`, `internal/supply`, `internal/domaintest` — slog/metrics/traces, embedded OpenAPI, signature verification, and domain-pack CI tests
- `web/` — React operator UI. `App.tsx` is the route shell; shared state lives in `web/src/hooks/`, and screens live in `web/src/views/` and page components. Built assets are copied to `internal/webui/dist` at build time; git keeps only `placeholder.html`.
- `pkg/target`, `pkg/source`, `pkg/factory` — public action-target and evidence-source APIs for custom binaries
- `sdk/go`, `sdk/ts`, `sdk/python` — typed HTTP clients
- `examples/` — starter domains
- `docs/` — architecture, domain authoring, customizing, releasing, handover
- `benchmarks/phase13/` — Phase 13 planted-pattern harness, dataset manifests, domain packs, and offline smoke. v1.7.0 reuses `generate_v170_scenario` and the hash-locked slice/mechanism grader. Standing domains 13–15 are `incident-rca`, `inventory-anomaly`, and `forecast-regime`. Run `python3 benchmarks/phase13/harness/standing.py` for the offline suite.
- `benchmarks/proveit/` — v1.3.0 baselines, sealed holdouts, the FDR release gate, and the published scorecard
