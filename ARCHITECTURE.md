# Architecture

Agent Factory is a Python library and CLI. One process owns a SQLite
database. That choice is deliberate: the paper's strict-consistency points
(authorization use, intention to send, configuration activation, one
decision per proposal, budget reservation) are ordinary transactions.

## Two loops

The design paper (p. 10) describes two loops that share one record.

**Work loop.** A case is admitted, evidence is observed into an immutable
snapshot, one configuration version proposes an answer, checks report
passed / failed / could not tell, a person or a standing permission
decides, and any outside change is previewed, authorized, sent, and
settled.

**Learning loop.** Feedback is recorded in the speaker's words. A
correction by someone with authority over the case applies at once.
A reusable lesson is understood, assessed, and only then activated as a
new configuration version. Phase 1 stores lessons, enforces the
activation gates (P4, P5), and answers every piece of feedback (P12).
Phase 2 fills Interpret, Assess, conflict settlement, lesson health,
and gap discovery on the same contracts.

Inside the system every input, version, decision, and result is recorded.
`Explain` reads that record. It never asks a model to reconstruct a reason.

## Foundation and packs

The foundation knows domains, cases, evidence, snapshots, configurations,
proposals, decisions, feedback, lessons, actions, receipts, and gaps. It
does not know any field of work.

A **domain pack** supplies the goal, what counts as a case, sources,
allowed answers and actions, checks, who decides what, risks and limits,
examples, and the words people see. Adding or updating a pack does not
edit foundation code. Pack code runs with declared permissions only. A
pack that crashes, hangs, or returns nonsense affects only its domain.

Model providers sit behind `ModelProvider`. The offline provider needs
no key. An OpenAI-compatible HTTP provider can be configured later
without changing operations.

## Storage and interruption

SQLite in WAL mode is the system of record. Work is claimed with a
fencing token so a slow worker cannot overwrite a replacement. Internal
steps are idempotent. On restart, every action left "being sent" becomes
Unknown and is settled, never guessed.

Dashboards and statistics may lag; they report their age.

## Safety

Outside effects go through one send path. Credentials never enter model
input, logs, lessons, or exports. Untrusted content may change a
proposal. It cannot change permissions, required approvals, checks, or
recipients.

## Phase 2 landing places

| Phase 2 work | Lands on |
|---|---|
| Interpret, Assess, Activate, Pause, Diagnose | `agent_factory.learning` contracts and lesson records |
| Three domains | `packs/` using `docs/domain-packs.md` |
| Quickstart and interfaces | CLI and `Factory` operations |
| Evaluation and 24 property tests | metrics, record, and the same operations |
