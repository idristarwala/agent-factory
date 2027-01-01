# Planted perpetual-inventory scenarios

The generator is seeded with 835. Train uses stores S1xx and SKUs K1xx. Held-out uses stores S2xx and SKUs K2xx. Agent ids are ordinary `PI-` values and do not name the scenario. Rows are shuffled with the seed before ids, stores, and SKUs are assigned, and each split uses a different shuffle.

Quantities, case sizes, suppliers, and windows are drawn from the seed. Each split has several cases of every scenario, at least 40 null controls, and near misses. Repeated-discrepancy suppliers also appear on clean receipts.

| Scenario | What is planted | root_cause |
| --- | --- | --- |
| negative_on_hand | book quantity below zero | data_receiving_error |
| zero_sale_positive_stock | no sales across the window, stock stays positive | other |
| repeated_receiving_discrepancy | the same supplier is short on two receipts | data_receiving_error |
| case_each_uom | received quantity is the ordered cases times the case size | data_receiving_error |
| unposted_transfer | a transfer left the shelf and was not posted, so book is the transfer above the count and the peer store has no matching receipt | data_receiving_error |
| true_shrink | physical count is below book, no transfer is open, and no posted adjustment explains the gap | true_shrink |
| null_control | ordinary receipts, sales, and counts | none |

Near misses stay null controls: a short receipt that happens once, a transfer that was posted, and a low count explained by a posted `adjustment_qty`.

Repeated receiving discrepancies of the same supplier are one cluster. Later rows get `duplicate_of`. Dedup scores that link, not just the scenario name.

Null controls must produce no confirmed exceptions. False-discovery rate is false discoveries divided by everything flagged. The stated limit is 0.05.
