---
name: challenge-late-delivery
description: Classify a late retail delivery as a carrier delay or a warehouse miss.
---

# Late delivery challenge

Use only the promised day, delivered day, and warehouse ready day.

- If the warehouse ready day is after the promised day, answer `warehouse_miss`.
- If the warehouse was ready on time and delivery is late, answer `carrier_delay`.
- Cite the delivery evidence. Do not invent facts.
