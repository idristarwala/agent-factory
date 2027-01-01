# Derived routing rules

DataCo has late-delivery labels. It does not have severity, owner role, or resolution kind. These routing fields are derived and must be reported as derived.

| Condition | is_exception | exception_code | severity | owner_role | resolution_kind |
| --- | --- | --- | --- | --- | --- |
| `Delivery Status` is `Shipping canceled` | false | none | none | none | none |
| late, and `Shipping Mode` is First Class or Same Day | true | L-LTE | 1 | Transport planner | judgment |
| late, and `Shipping Mode` is Second Class | true | L-LTE | 2 | Transport planner | rule |
| late, and `Shipping Mode` is Standard Class | true | L-LTE | 3 | Transport planner | rule |
| on time or advance shipping | false | none | none | none | none |

Canceled shipments are not scored as on time. Detection precision and recall leave them out and report the canceled count separately.

Dedup: later order items of the same `Order Id` get `duplicate_of` set to the first item id. The agent sees each item and is not given `duplicate_of`.
