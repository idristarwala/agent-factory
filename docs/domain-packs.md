# Domain packs

A domain pack brings Agent Factory to a new field of work. Adding or updating
a pack does not change foundation code.

## Manifest

Each pack is a directory with `pack.json`:

| Field | Meaning |
|---|---|
| `id`, `version` | Pack identity. An update is a new version. |
| `goal` | What the domain is for |
| `case_definition` | What counts as a case |
| `allowed_answers`, `allowed_actions` | What the system may propose or do |
| `authorities` | Who may decide what |
| `risk` | Domain risk |
| `spending_limit`, `h_max`, `expert_time_limit` | Limits B, h_max, and T |
| `cannot_answer_score`, `person_must_decide_score` | Scores fixed before testing |
| `sources` | Evidence the domain looks up |
| `checks` | Domain checks |
| `examples` | Starting examples |
| `words` | Words people see |
| `permissions` | Declared access, such as `op:check` |

Optional `pack.py` may define `handle(request) -> dict`. That code runs in a
separate process with a timeout. It receives only the request. Undeclared
operations fail and are logged.

## Rules

- The foundation contains no names from any one field.
- A pack that crashes, hangs, or returns nonsense affects only its domain.
- Updating a pack creates a new configuration version and marks earlier
  evidence as possibly stale.
- A harmful pack can be disabled. Its domain stops; other domains continue.
- A new part starts with no extra access, whatever it says about itself.

## Minimal example

See `tests/fixtures/packs/parcels/pack.json`. The fixture uses synthetic
parcel data only.
