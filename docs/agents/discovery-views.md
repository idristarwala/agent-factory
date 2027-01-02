# Discovery API responses and screens

Read this when you change what the API or the app shows about investigations, findings, experiments, or rollouts.

- What a run returns: `GET /api/investigations/{id}/tree` (`internal/engine/hypothesis_tree.go`) joins ideas, debate, and cost. It uses the `hypothesis_tree` stored on the run, or else the ledger and the shared board. An idea without a trace has no cost, which does not mean that it was free. Every run response goes through `withoutSealedRows`, which removes `holdout_records` and `intake_records`. `GET /api/patterns?sort=impact` ranks by money with `economics.Compare`. The schemas are in `internal/openapi/discovery.go`, and `TestDiscoverySchemasMatchTheRecords` fails when a record gains a field that they lack.
- Screens: `web/src/FindingsPage.tsx` (route `/findings`) lists changes, findings, searches, tests, and wanted data. `findings.ts` turns every status into plain words. Show an unknown value as not known, never as zero, and show a failed load as a failed load, never as an empty list.
