---
name: inventory-anomaly
description: Diagnose inventory, delivery, and return patterns across slices.
---

# Inventory anomaly discovery

- Flagged stockouts with zero sales are censored demand, not true zero demand.
- Prefer `localize_multidim_rca` over overlapping slice rankings. Report the minimal store, category, supplier, or SKU combination and its contribution share.
- Score inventory series with `score_anomalies` and `detect_changepoints`; do not treat a single global z-score as a finding.
- On-hand greater than zero with zero sales is phantom inventory.
- Recurring stockouts with rising receipt lead times are lead-time drift; stable lead times with a low reorder point are misconfigured safety stock.
- Late deliveries are graded on the exact shipping-mode, region, and category slice.
- Cancellation invoices and negative quantities are returns. Seasonal returns are not shrinkage.
