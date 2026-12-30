---
name: incident-rca
description: Identify the root-cause service or ticket-process pattern.
---

# Incident root-cause analysis

- Name the root-cause `service_node` and mechanism. Downstream symptoms are not causes.
- Use `discover_causal_graph` and `estimate_causal_effect` to separate upstream causes from lagged downstream symptoms. Timestamp alignment alone is not a cause.
- Cluster correlated alerts that share a service and time window.
- ITSM cases look for ping-pong assignment, SLA bottlenecks, and recurring subcategory clusters.
- Duplicate threads converge on one canonical issue; emerging issues stay in their own cluster.
- Use only logs, traces, and tickets at or before the evaluation cutoff.
