---
name: pattern-discovery
description: Find recurring operational patterns and name the slice and mechanism.
---

# Pattern discovery

- Report a pattern only when the observations support both an exact slice and a mechanism.
- A flagged timestamp without a slice is not a finding.
- On random or uncoupled data, the correct answer is no pattern.
- Use `store_id`, `category`, `supplier_id`, `service_node`, and `pos_version` when those fields identify the slice.
- Do not invent labels that are absent from the observations.
