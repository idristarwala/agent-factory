# Hypothesis tree and debate in a discovery swarm

Read this when you change how the agents of a discovery swarm share ideas, or how their findings are questioned before confirmation.

- The tree (`internal/discovery/hypothesis_tree.go`, types in `internal/model/hypothesis_tree.go`) holds every idea of a run once. It is stored in `hypothesis_tree` of the investigation run after each partition and each debate, so a restart continues from it. The `hypothesis_ledger` rows stay, because the count of tried ideas comes from there.
- An idea goes from `proposed` to `tested` to `falsified` or `confirmed`. One that is held, or has no ruling, stays `tested`. Each step keeps who made it, the model, the round, and the reason. Falsified ideas keep the query and result that disproved them.
- Parents and children: a narrower slice of the same measure is a child of the broader one, and an idea of the critic is a child of the finding it came from. A link that would close a circle is refused.
- One idea is tested once. The fingerprint is slice, mechanism, measure, and how it is measured. `TeamContext.Settled` tells the loop what the others have found or ruled out, and a repeat is recorded in `repeats` without another test, debate, or ruling. A rejection by the engine's own checks binds only agents that search the same rows, because another partition can hold the evidence.
- From the second round on, each prompt has a `team` block with the shared board (`findingContext`) and a summary of the tree. It takes at most an eighth of the prompt. The first round stays independent.
- The debate (`internal/discovery/debate.go`) runs after each round on findings without a ruling, eight at a time:
  - Critic (steward model): objections, joins, and new ideas for the next round.
  - Falsifier (judge model): first asks for up to two SQL or Starlark checks for each finding, then gives a verdict on their results. Only a check that ran can falsify a finding. Doubt without one goes to the arbiter as an objection.
  - Arbiter (arbiter model): promotes, rejects, or holds, and says whether the next round keeps the lead or widens the search.
- A finding that is not promoted never reaches the holdout. When a call fails, its findings keep waiting and the next debate takes them up. After the last one they are reported as `inconclusive`. Nothing is promoted by default.
- `PickReviewers` needs four different models for worker, steward, judge, and arbiter. Otherwise there is no debate, `warning` names the clash, findings carry `debated: false`, and no round shows an arbiter verdict. Never fill in a verdict that no model gave. `swarm_policy.critic_enabled: false` skips only the critic.
- The single critic in `loop.go` checks the names of findings in runs without a debate. It blocks a name only with a reason, and a doubt stays with the finding as the check `critic_doubt`.
- Joins: findings must come from different partitions or tables. When they agree on mechanism, measure, and part of the slice, the engine tests that part on all discovery rows like any other finding. A joined idea is confirmed by its own test, or when it is promoted and everything it joins is confirmed.
- Every call goes through the run's `Budget`. `HoldBack` keeps 15 to 50 percent of the caps from the search, and `ReleaseHoldBack` frees it for the debate, so a search that uses its share still gets its findings judged.
- Prompts use `max_prompt_tokens`. `debateViews` shortens evidence and the tree until the prompt fits, and every finding of the batch stays in it.
- No debate prompt holds later rows, detector output, planted truths, or answer paths. Each call is added to `transcript`, and `AuditTranscript` checks the calls and the tree for canaries and hidden columns. A leak is written to `objective_flags`.
