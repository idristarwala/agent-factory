---
name: exception-sensing
description: Detect, deduplicate, attribute, and route operational exceptions.
---

# Exception sensing

Turn one operational record into a detected, deduplicated, attributed, and routed exception.

Use these 24 codes from the Heizen taxonomy (CC BY 4.0). Credit Heizen (heizen.work). The source log is synthetic. The owner role follows the family.

Planning, owner Supply planner:
- `P-STK`: Projected stockout inside lead time
- `P-EXC`: Excess inventory above target
- `P-FCH`: Forecast change above threshold
- `P-CAP`: Capacity overload
- `P-MDM`: Planning master data error

Procurement, owner Buyer:
- `B-NCF`: No supplier confirmation
- `B-PRC`: Confirmed price outside tolerance
- `B-DTE`: Confirmed date later than need date
- `B-QTY`: Confirmed quantity outside tolerance
- `B-UOM`: Unit of measure mismatch
- `B-SUB`: Supplier substitution

Receiving and quality, owner Receiving lead:
- `Q-OVR`: Over or under delivery
- `Q-DMG`: Damaged goods
- `Q-INS`: Failed inspection
- `Q-RNP`: Receipt not posted

Logistics, owner Transport planner:
- `L-MPU`: Missed pickup
- `L-LTE`: Late delivery risk
- `L-TND`: Tender rejected
- `L-CUS`: Customs hold
- `L-FBV`: Freight bill variance

Finance, owner AP specialist:
- `F-HLD`: Invoice on hold (match failure)
- `F-DUP`: Possible duplicate invoice
- `F-DED`: Customer deduction
- `F-BNK`: Vendor bank change request

The taxonomy has no shrink code. A count below book with no movement explanation is `true_shrink`, coded as `Q-OVR` because the physical quantity is short of the recorded quantity. Do not use `P-EXC` for shrink: that code means excess inventory.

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
- A `judgment` resolution or severity `1` waits for a person in `hybrid` and `human_governed` mode, even when a standing permission is in place.
- Autonomous mode keeps the ordinary review queue until a person or a standing permission decides a case that `person_required` does not hold.
- Feedback must not widen authority. A lesson cannot change `governance_mode`, grant new actions, or treat judgment as a rule.

Cite the record evidence. Do not invent facts. Keep `unknown` and `failed` evidence distinct from `absent`.
