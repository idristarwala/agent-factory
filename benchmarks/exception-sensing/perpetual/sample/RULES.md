# Planted perpetual-inventory scenarios

The generator is seeded with 835. Train uses stores S1xx and SKUs K1xx. Held-out uses stores S2xx and SKUs K2xx.

| Scenario | What is planted | root_cause |
| --- | --- | --- |
| negative_on_hand | book quantity below zero | data_receiving_error |
| zero_sale_positive_stock | no sales across the window, stock stays positive | other |
| repeated_receiving_discrepancy | the same supplier is short on two receipts | data_receiving_error |
| case_each_uom | received quantity is off by a case multiple of 12 | data_receiving_error |
| unposted_transfer | one store drops stock and the other store has no matching receipt | data_receiving_error |
| true_shrink | physical count is below book with no movement that explains it | true_shrink |
| null_control | ordinary receipts, sales, and counts | none |

Repeated receiving discrepancies of the same supplier are one cluster. Later rows get `duplicate_of`.

Null controls must produce no confirmed exceptions. The stated false-discovery limit is 0.05.
