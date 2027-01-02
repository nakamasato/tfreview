# Auditing existing rules

Run when the repository already has a `.tfreview.yaml`. The subject is every entry under
`checkpoints_for_resource`, plus any `aspects[].checks` that differ from the built-ins of the
tfreview version the repository runs. Built-in checks left as copied are not audited here; a
change to one goes under "Proposed edits to generic checks".

When the request names resource types, audit only the rules of those types.

## The two kinds of rule

| | checkpoint | check |
| --- | --- | --- |
| resource type | the key under `checkpoints_for_resource` | `match.types`, if any, and the types its text names |
| rule text | `guidance` | `instructions` and `criteria` |
| sources | `references` | none: the schema has no such field |

The tests below say "rule text", "type" and "sources"; read them through this table.
`writing-checkpoints.md` governs the rule text of both kinds.

## Tests

Apply in order. The first one a rule fails decides the finding. A rule that fails none is a
keep and gets no row in the report.

1. **Stale type.** A type of the rule is not in the **unfiltered** coverage map: compare against
   the map built for all roots, not the rows kept for a request that names types. Absence is not
   proof, because the map follows only local module sources; a type planned only through a git
   or registry module is missing from it. Before dropping, check that no root reaches the type
   through a module source the map did not follow (the sources the coverage step lists as
   skipped, and `grep -rn <type>` in the roots). If one might, keep the rule and mark it
   **unverified**. Otherwise the finding is: drop the rule, or drop the type from its list when
   others remain.
2. **Not decidable.** The trigger its text asks about fails gate 3 or gate 4 of
   `extraction-criteria.md` (needs the previous value, a deleted resource's `after`, ordering
   between resources, or HCL structure without `requires: [diff]`). Finding: rewrite to ask
   only about what the plan shows, or drop when nothing plan-visible is left.
3. **Source drift.** A URL in `references` no longer states the claim, or a provider default
   the text asserts no longer holds at the version the root pins. Finding: rewrite, or drop
   when the consequence is gone. A mechanism claim that has no source:
   - checkpoint: remove the sentence, keep the condition;
   - check: confirm the claim in the provider docs at the pinned version or in the repository's
     code. A confirmed claim stays, because the criteria's exclusions often rest on it. Rewrite
     only when it is contradicted or cannot be confirmed.
4. **Rule text quality.** It breaks a rule in `writing-checkpoints.md`: no attribute or value,
   incident narrative, remediation, a step only a person can take (assigning a reviewer), or a
   `severity` outside the definitions there. A named project, product or label is a defect
   only when it merely illustrates; when it scopes the rule it is a plan-visible condition and
   passes (`extraction-criteria.md`, last paragraph). Finding: rewrite, same id.
5. **Redundant.** A generic check hits on the same trigger, or another rule of the type asks
   the same question. Finding: merge into the older id and drop the other.
6. **Stale names.** The text names a product, project, label or resource that the roots no
   longer contain. Search each named entity in the roots (`grep -rn`, and `git log -S` for a
   rename). No hit, or only a successor under another name: rewrite to the current name, or
   drop when nothing remains.
7. **Precision.** A trigger attribute that is generic (`value`, `name`, `id`, `labels`,
   `description`) can appear on resources the rule is not about. Fetch 2-3 recent plans with
   `tfreview fetch`, and for each trigger attribute list the types it appears on:

   ```bash
   jq -r --arg a <attribute> '.resources[]
     | select(([(.after // {}) | paths | .[-1] | strings] | index($a)) != null
              or ((.changed_keys // []) | index($a)) != null)
     | .type' <plan-dir>/*.json | sort | uniq -c | sort -rn
   ```

   Types outside the intended class mean the rule can hit on unrelated changes: rewrite so
   the attribute counts only together with the types it is about. This tests the opportunity
   to misfire, not what the model answers. No plan artifact: mark the rule **unverified**.
8. **Missed.** Only for a rule that has a failure it was written for (a history card, or an
   apply failure its evidence names). A PR newer than the one that added the rule
   (`git log -S'<id>' --oneline -- .tfreview.yaml` finds it; PR numbers grow with time)
   failed apply for that failure. Work out why: the trigger was not asked (widen the text),
   the trigger is not plan-visible (note it, change nothing), or the severity was too low.
   Finding: rewrite when widening or raising severity is possible. A rule for data loss,
   exposure or privilege has no apply failure to look for: this test does not apply to it.

A rule is never dropped because no incident has followed it: a rule that has not fired may be
the reason there was no incident. Every row needs the evidence for its finding (the gate, the
URL, the search, the plan, or the PR).

Edits to a rule keep its id. Dropping a rule removes its id; the judgments `state.json` keeps
for it are simply never read again.
