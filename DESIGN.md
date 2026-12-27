# Decision record

This record answers the 16 decisions every builder has to make. Options come
from the design paper. Only the "Must achieve" lines are fixed. Code and tests
named here are the enforcement points.

Phase 1 implements the foundation, work loop, safety properties, and the
activation gates. Phase 2 fills the rest of the learning loop on these
contracts.

---

## 1. What is one case?

**Must achieve:** things that depend on each other are decided together, and
each thing belongs to at most one open case of the same kind.

**Chosen:** the domain pack defines what a case is. `Admit` takes an item and
optional related members and opens one case for that set. Open membership is
a unique key `(domain, case kind, member)`. Concurrent admits of the same
item produce one open case; the other caller is refused with a visible reason.

**Rejected:** one item per case, because dependent items would be decided
apart. Pairwise combine without a uniqueness rule, because one bad link can
merge groups and two open cases can claim the same item. Growing groups only
by arrival order, because the result would depend on order.

**Watch for:** cases that change while someone is reviewing them are pinned
to a snapshot; a later observe creates a new snapshot and Decide refuses an
out-of-date one. Groups are not split only because of a size limit; the pack
decides membership. Two open cases cannot claim the same item.

**Where:** `Factory.admit`, `open_members`, `tests/test_operations.py`.

---

## 2. Evidence

**Must achieve:** every fact can be traced to a source and time, and missing
knowledge is never presented as knowledge.

**Chosen:** a small core of facts is gathered up front into a snapshot. Each
fact stores value, source, time, status, sensitivity, and provenance. Status
is one of `present`, `absent`, `unknown`, `failed`. A failed lookup is stored
as `failed` with no value. When sources disagree, both facts stay in the
snapshot; the proposal may say it cannot answer. The model receives the
original facts, not a summary. A copied fact keeps `copied_from` so it is
not counted as a second independent source.

**Rejected:** on-demand lookup chosen by the model, because the record would
not know what was never seen. Ranking sources silently. Treating absent,
unknown, and failed as "no".

**Watch for:** failed is never read as no. Copies keep provenance. Text
inside a source is data (decision 15).

**Where:** `Evidence`, `Factory.observe`, `tests/test_model.py`.

---

## 3. What produces an answer?

**Must achieve:** a complete and allowed answer with reasons, or an honest
"cannot answer".

**Chosen:** one request with the snapshot, the pinned configuration, and the
active lessons. The default provider is offline and deterministic. A remote
provider can be configured later behind the same interface. Propose refuses
truncated output, incomplete answers, disallowed answers, and citations of
evidence that is not in the snapshot.

**Rejected:** a planner that chooses its own steps, because it is hard to
limit or test. Several specialists by default, because hand-offs lose
information. Voting among copies of one model, because their errors are
correlated.

**Watch for:** truncated but readable output is incomplete. Reasons may cite
only snapshot evidence. The first configuration uses a single request
(`team: ["single-request"]`); Phase 2 may add parts only when they earn it.

**Where:** `Factory.propose`, `OfflineProvider`, `tests/test_operations.py`.

---

## 4. Checking

**Must achieve:** each check reports passed, failed, or could not tell, and
its own error rate is known.

**Chosen:** certain checks run in ordinary code first: format, allowed
values, citations. Domain packs may add checks. A skipped, timed-out, or
errored check is `could_not_tell`, never `passed`. Checks run once; there is
no retry-until-pass loop. `measure_checker` scores a check against proposals
known to be wrong and records the rate.

**Rejected:** the same model as the only judge. Spending a model on format
checks. Skipping checks under load.

**Watch for:** a weak judge cannot be retried until it says yes. Checker
error rates are stored on the record. Checks are not skipped under load;
they return could not tell.

**Where:** `Factory.check`, `Factory.measure_checker`.

---

## 5. People's attention and the system's freedom

**Must achieve:** human attention goes where it changes outcomes, and more
freedom is earned from evidence that is not biased.

**Chosen:** review routing keeps a random sample, then sends uncertain and
consequential cases to a person. Standing permissions are granted only by a
person who holds the authority, with domain, case kind, action, configuration
range, amount, and end date. They narrow or stop when errors pass the limit,
the configuration leaves the range, or unfamiliar cases appear. They never
widen by themselves. Only a person can extend freedom, and only after enough
random review.

**Rejected:** showing people only doubtful cases. Counting acceptance as
proof of quality. Letting the system extend its own permission.

**Watch for:** random review stays on. Default routing does not hide the
system's answer as a required first click in this foundation; Phase 2
interfaces must keep that property. Reviewers are not treated as correct
merely because they accepted.

**Where:** `Factory.route_review`, standing-permission methods,
`tests/test_decide.py`.

---

## 6. What a lesson is

**Must achieve:** a person who does not write code can read a lesson, see
where it applies, question it, and withdraw it. The system can tell which
lessons affected an answer.

**Chosen:** a lesson is a plain statement plus a structured scope. Scope has
three outcomes: applies, does not apply, or unknown when a needed fact is
missing. Proposals record `lesson_ids`. Withdrawal is always available to
someone with authority.

**Rejected:** weight changes, because they cannot be inspected or withdrawn.
Generated code as the only form. Worked examples without a statement.

**Watch for:** a lesson stores origin feedback and scope, not only the
comment. One lesson is one statement. The originating case is not evidence
for activating it (decision 8). Personal data is not copied into a lesson;
deletion lists affected lessons.

**Where:** `Lesson`, `Factory.capture_lesson`, `Factory.withdraw_lesson`.
Phase 2 implements scope questions.

---

## 7. Lessons that conflict

**Must achieve:** for any case and set of active lessons, the outcome is
predictable and can be explained. Real disagreements reach people.

**Chosen:** conflicts are found by comparing scopes and by running both
lessons on real cases. Settlement order is fixed: higher authority, then
more specific scope, then ask the people involved. Equal authorities who
disagree are a question for people, never a coin toss. Newer does not win
by default.

**Rejected:** newer wins. Better evidence wins for policy. Silent choice by
the model.

**Watch for:** a conflict is recorded, not hidden. Pairwise agreement is not
enough when three lessons disagree together. Agreement is counted by
independent authorized people, not by repetition.

**Where:** authority and agreement helpers now; Phase 2 implements the full
conflict workflow. Activation already refuses a lesson that asks for more
power.

---

## 8. When is a lesson good enough?

**Must achieve:** useless and harmful lessons rarely become active, useful
ones usually do, and unclear evidence is reported as unclear.

**Chosen:** judgment lessons need paired runs on the same cases, repeats
averaged per case first, gain beyond chance, and harm within `h_max`. The
originating case is excluded. Policy lessons need compliance shown and
changed decisions accepted. Unclear evidence holds the lesson. Evidence
belongs to a configuration: if the configuration changed since assessment,
the evidence does not count until the lesson is assessed again. Activation
is refused unless an authorized person has seen which settled decisions
would change and the measured harm.

**Rejected:** "it fixed at least one case". Using the original case as
evidence. Stopping as soon as a result looks good. An AI judge as the only
source of truth.

**Watch for:** near copies of the originating case stay out of the test set
in Phase 2. Harm is reported beside a noise baseline from identical runs.
At the start, lessons stay on trial or people label a first set.

**Where:** `metrics.py`, `Factory.preview_activation`, `Factory.activate_lesson`,
`Factory.evidence_still_counts`.

---

## 9. Keeping the lessons healthy

**Must achieve:** harm that appears later is noticed, traced to a cause, and
reversed. The set of lessons does not become a burden.

**Chosen:** random review continues after activation. A suspected harm pauses
or withdraws the lesson. Withdrawal creates a new configuration, flags
unfinished proposals and unsent actions that used the lesson, and lists
earlier decisions that used it. People decide whether to reopen those
decisions. A merged lesson is a new lesson and needs its own evidence.
Relevant lessons are selected by the configuration's active set.

**Rejected:** retiring a lesson because it is rare. Trusting a stable average
that hides a slow decline.

**Watch for:** every active lesson has an authority. Rare lessons are not
removed for rarity. Phase 2 adds leave-one-out tracing.

**Where:** `Factory.withdraw_lesson`, random review routing.

---

## 10. Discovering what is missing

**Must achieve:** repeated failures lead to a specific, testable suggestion.
Additions have to earn their place, and parts that no longer help can be
removed.

**Chosen:** Diagnose refuses a single failure. A gap names example cases and
a suspected missing piece. A new source, tool, check, or agent starts with
no extra access. People approve additions. A part that no longer helps can
be removed by a new configuration version.

**Rejected:** treating one failure as a pattern. Letting a suggested agent
grant itself access. Searching designs against the final test set.

**Watch for:** a part is not credited for a gain that came from a lesson.
A suggestion must be testable by supplying the missing piece by hand.
The team stays explainable: the first configuration is one request.

**Where:** `Factory.diagnose`, pack permissions. Phase 2 fills the diagnosis
patterns.

---

## 11. Changing the outside world

**Must achieve:** P1, P2, and P3 through crashes, delays, and concurrent
changes.

**Chosen:** Preview shows exact content, reach, and reversibility. Authorize
binds that content for a limited time. Execute re-reads relied-on facts,
then in one transaction requires a valid unused authorization equal to the
content, and saves "being sent" with the stable action key before anything
leaves. Receipts are confirmed, did not happen, or unknown. On restart,
every action left being sent is Unknown. Settle resends only with the same
key, content, and authorization when the target still remembers the key;
looks up when the target can be asked, and believes "not found" only after
the longest delay; otherwise asks a person and never resends automatically.
Late proof corrects the outcome and never sends again. Undo is a separate
authorized action. Irreversible and offset-only changes need the stronger
approval the domain defines.

**Rejected:** a new key per attempt. Approving a summary while details
differ. Guessing an unknown outcome.

**Watch for:** keys stay stable. Previewed content is what is sent. A list
cannot change size between approval and send because the content hash must
match.

**Where:** `Factory.preview`, `authorize`, `execute`, `settle`,
`tests/test_actions.py`, `tests/test_properties.py`.

---

## 12. Surviving interruption

**Must achieve:** P2, P8, and P11 when any part stops at any moment.

**Chosen:** one process and SQLite in WAL mode. Internal steps are
idempotent through unique decisions, stable action keys, and stored
results. Workers claim work with a fencing token; a late result from a
presumed-dead worker cannot overwrite newer work. The five strict points
are transactions: using an authorization, saving the intention to send,
activating a configuration, one decision per proposal, and reserving
budget. Retries back off. Waiting for a person does not block other cases.

**Rejected:** an empty in-memory queue. A workflow engine as a required
dependency. Letting a slow worker finish over its replacement.

**Watch for:** admitted cases are rows, not only queue messages. Backoff
avoids a retry storm. A wait for a person leaves the case waiting and
frees the worker.

**Where:** `store.py`, `Factory.claim_work`, `Factory.complete_work`,
`Factory.recover`, `tests/test_store.py`.

---

## 13. Cost and speed

**Must achieve:** P13, and an owner who can see the likely cost before
starting.

**Chosen:** budget is reserved before work and settled or released after.
Committed plus reserved never exceeds the domain limit, including when many
workers start at once. `estimate_run_cost` shows the likely cost before a
run. Cost per accepted case includes review time.

**Rejected:** starting work and hoping the limit holds. Measuring only model
tokens and ignoring people.

**Watch for:** lesson assessment in Phase 2 uses the same reservation path.
Partial work is reported as partial.

**Where:** `Factory.reserve_budget`, `estimate_run_cost`,
`cost_per_accepted_case`.

---

## 14. New domains and connections

**Must achieve:** a new field of work is added without changing the
foundation. A faulty addition affects only the domain that uses it.

**Chosen:** a domain pack is a manifest plus optional isolated code with
listed permissions. The foundation has no names from any one field.
Updating a pack creates a new configuration and marks earlier evidence
stale. A harmful pack can be disabled. Undeclared access fails and is
visible.

**Rejected:** description-only as the only path, because some fields need
code. Pack code in the foundation process with full power.

**Watch for:** foundation identifiers stay generic. The pack contract is
documented in `docs/domain-packs.md`. Disable is the withdraw path for a
harmful addition.

**Where:** `packs.py`, `tests/test_packs.py`.

---

## 15. Threats

**Must achieve:** P1, P5, P9, and P10 against someone who is trying to
break them.

**Chosen:** untrusted content may change a proposal. Permissions, required
approvals, checks, and recipients come from the domain record, not from
the content. Credentials and marked secrets are redacted from model input,
logs, errors, lessons, and exports. Feedback or a lesson that asks to skip
approval or widen access is declined. Agreement counts independent
authorized people. High-risk steps can require two people. History is
append-only events plus immutable versions. Review speed and planted
errors can be measured. Packs run with declared access only.

**Rejected:** telling the model to ignore hostile text as the guarantee.
Trusting a lesson because it was copied from a record.

**Watch for:** lessons keep provenance and an untrusted-source flag.
Exports and errors are redacted. Outbound content does not include secrets.

**Where:** `redact.py`, `power.py`, `Factory.record_feedback`,
`tests/test_safety.py`.

---

## 16. The record

**Must achieve:** P7, and answers to the five record questions long after
the fact.

**Chosen:** current state plus an append-only event history, with immutable
configuration and snapshot versions. Explain reads recorded data; it never
asks a model to invent a reason. Missing history is reported as missing.
Personal payloads sit apart and can be deleted; the history then shows
removed, and affected lessons and test sets are listed. The CLI prints the
record in a form a non-engineer can read. An "improving" indicator states
the comparison, the number of cases, and the certainty. Logs are redacted.

**Rejected:** regenerating explanations after the fact. Keeping personal
data only inside immutable history. A record only engineers can query.

**Watch for:** explanations come from the record. Logs do not hold private
payloads. `agent-factory explain` is the Phase 1 product surface; Phase 2
adds the expert interface on the same data.

**Where:** `Factory.explain`, `Factory.delete_personal`,
`Factory.improving_indicator`, `cli.py`.
