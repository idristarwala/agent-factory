# Store inventory exception rules

Version 1. Thresholds are fixed before scoring and are not tuned on the held-out split.

The source file has no exception labels. Labels below are derived.

| Rule | Condition | exception_code | root_cause |
| --- | --- | --- | --- |
| stockout | `Units Sold` >= `Inventory Level`, or days of cover `Inventory Level / max(Units Sold, 1)` < 1.50 | P-STK | true_stockout |
| forecast divergence | absolute percent error between `Demand Forecast` and `Units Sold` > 0.50, and the row is not already a stockout | P-FCH | demand_promo_effect when `Holiday/Promotion` is 1 or `Seasonality` is Winter or Summer; otherwise other |
| promo-adjusted overstock | days of cover > 6.00 on a holiday or promotion day, or > 4.00 otherwise | P-EXC | demand_promo_effect when the day is a holiday or promotion; otherwise other |

Holiday, promotion, and weather days are not exceptions by themselves. A promo day with ordinary cover is a distractor.

Consecutive days of the same store, product, and exception code form one cluster. Later days get `duplicate_of` set to the first day of the run.

Planted rows, written with seed 834, add extra stockouts and promo distractors. The planted manifest stays out of the agent files.
