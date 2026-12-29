---
name: inventory-anomaly
description: Diagnose inventory, delivery, and return patterns across slices.
---

# Inventory anomaly discovery

- Flagged stockouts with zero sales are censored demand, not true zero demand.
- On-hand greater than zero with zero sales is phantom inventory.
- Recurring stockouts with rising receipt lead times are lead-time drift; stable lead times with a low reorder point are misconfigured safety stock.
- Late deliveries are graded on the exact shipping-mode, region, and category slice.
- Cancellation invoices and negative quantities are returns. Seasonal returns are not shrinkage.
