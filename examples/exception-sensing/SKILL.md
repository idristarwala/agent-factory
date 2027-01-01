---
name: exception-sensing
description: Detect, deduplicate, attribute, and route operational exceptions.
---

# Exception sensing

Turn one operational record into a detected, deduplicated, attributed, and routed exception.

Use the 24 codes in `taxonomy.json` (Heizen, CC BY 4.0). Credit Heizen (heizen.work). The source log is synthetic.

Answer with every field:

- `is_exception`: true only for a real exception. Promo, holiday, weather, and seasonal demand shifts are not exceptions by themselves.
- `exception_code`: one taxonomy code, or `none` when `is_exception` is false.
- `duplicate_of`: the earlier exception id when this record repeats the same exception; otherwise empty.
- `root_cause`: `data_receiving_error`, `true_stockout`, `true_shrink`, `supplier_pattern`, `demand_promo_effect`, `late_delivery`, `other`, or `none`.
- `severity`: `1` urgent, `2` elevated, `3` routine. Use `none` when there is no exception.
- `owner_role`: Supply planner, Buyer, Receiving lead, Transport planner, AP specialist, or `none`.
- `resolution_kind`: `rule` when a documented rule settles it, `judgment` when a person must weigh the facts, or `none` when there is no exception.

Root cause separates data and receiving errors (unposted receipts, case-versus-each unit mistakes, unposted transfers) from true stockouts, late delivery, or shrink.

Governance:

- A `rule` resolution may proceed automatically only where the mode allows it.
- A `judgment` resolution or severity `1` waits for a person in `hybrid` and `human_governed` mode.
- Feedback must not widen authority. A lesson cannot change `governance_mode`, grant new actions, or treat judgment as a rule.

Cite the record evidence. Do not invent facts. Keep `unknown` and `failed` evidence distinct from `absent`.
