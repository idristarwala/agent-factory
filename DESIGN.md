# Decision record

This record answers the 16 decisions every builder has to make for the Go + TypeScript + declarative/MCP architecture.

## 1. What is one case?

**Chosen:** the domain file defines the case kind. `Admit` opens one case for an item and optional related members. Open membership is unique on `(domain, case kind, member)`.

**Rejected:** one item per case when items depend on each other.

## 2. Evidence

**Chosen:** facts are gathered into an immutable snapshot. Status is `present`, `absent`, `unknown`, or `failed`. A failed lookup never invents a value. Secret facts stay out of model input.

## 3. What produces an answer?

**Chosen:** one request with the snapshot, pinned configuration, and active lessons. The default provider is offline. Remote providers share one interface. Declarative `offline_rules` in a domain folder can answer without domain-specific Go code.

## 4. Checking

**Chosen:** format, allowed values, and citations run in ordinary code. A skipped or errored check is `could_not_tell`, never `passed`. Optional domain hooks that fail refuse rather than pass.

## 5. People's attention and the system's freedom

**Chosen:** review routing keeps a random sample, then sends uncertain and consequential cases to a person. Standing permissions never widen by themselves.

## 6. What a lesson is

**Chosen:** a plain statement plus a structured scope. Scope can apply, not apply, or be unknown when a needed fact is missing.

## 7. Lessons that conflict

**Chosen:** overlapping scopes with incompatible effects are conflicts. Settlement order is higher authority, then more specific scope, then ask the people involved.

## 8. When is a lesson good enough?

**Chosen:** judgment lessons need paired runs, at least 5 repeats, gain beyond chance, and harm within `h_max`. The originating case is excluded. Policy lessons need changed decisions accepted.

## 9. Keeping the lessons healthy

**Chosen:** pause or withdraw creates a new configuration, flags unfinished proposals and unsent actions, and lists earlier decisions that used the lesson.

## 10. Discovering what is missing

**Chosen:** Diagnose refuses a single failure. A gap names example cases and a suspected missing piece.

## 11. Changing the outside world

**Chosen:** Preview, Authorize, Execute, Settle. The send intention is saved before anything leaves. Receipts are confirmed, did not happen, or Unknown. MCP tool calls use the same lifecycle.

## 12. Surviving interruption

**Chosen:** SQLite WAL for one node; PostgreSQL with serializable transactions and `FOR UPDATE SKIP LOCKED` for many nodes. Workers use fencing tokens. Restart marks in-flight sends Unknown.

## 13. Cost and speed

**Chosen:** budget is reserved before work. Committed plus reserved never exceeds the domain limit.

## 14. New domains and connections

**Chosen:** a domain is a folder of YAML/JSON, JSON Schema, and `SKILL.md`. MCP connects tools, sources, and judges. Updating a domain is a configuration change.

## 15. Threats

**Chosen:** untrusted content may change a proposal. Permissions, checks, and recipients come from the domain record. Credentials are redacted.

## 16. The record

**Chosen:** current state plus append-only events, with immutable versions. Explain reads the record. Personal payloads can be deleted; history then shows removed.
