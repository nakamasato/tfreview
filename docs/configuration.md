# Configuration

Configuration is read from `.tfreview.yaml` at the repository root. Set
`--config` in the CLI or the action's `config` input to use another path. With
no file, tfreview uses its built-in checks. If `aspects` is present, it
replaces the built-in checks entirely.

Here is a small example:

```yaml
language: en
llm:
  light_check:
    provider: anthropic # anthropic | claude-cli | jev | mock
    model: claude-sonnet-5-5
aspects:
  - id: resource-deletion
    title: Resource deletion
    checks:
      - id: resource-deletion
        severity: critical
        match:
          actions: [delete]
        verdict_on_match: ask
        instructions: |
          The change at `focus` removes or recreates a resource that serves requests.
        criteria:
          true: the action is destroy or replace, and the resource serves requests
          false: anything else, including an add or change action
```

The full configuration also supports language, model limits, pricing for the
cost estimate, a second-pass check, and Jev scoring options. Each phase has
its own provider and model: `light_check` runs first and `deep_check` handles
individual judgments for undecided results.

```yaml
language: en
llm:
  light_check:
    provider: jev
    model: jev-latest
  deep_check:
    provider: anthropic
    model: claude-sonnet-5-5
  max_plan_chars: 100000
  max_tokens: 128000
  pricing: # USD per million tokens; used for the comment estimate
    input: 5.00
    cache_write: 6.25
    cache_read: 0.50
    output: 25.00
  jev: # used when light_check.provider: jev; requires TYPESAFE_API_KEY
    hit_threshold: 0.70
    miss_threshold: 0.30
    max_value_chars: 2000
    concurrency: 4
aspects:
  - id: resource-deletion
    title: Resource deletion
    checks:
      - id: resource-deletion
        severity: critical
        match: { actions: [delete] }
        verdict_on_match: ask
        instructions: |
          The change at `focus` removes or recreates a resource that serves requests.
        criteria:
          true: the action is destroy or replace, and the resource serves requests
          false: anything else, including an add or change action
```

## Aspects and checks

An aspect groups checks and has a title. Each check has a unique `id`, a
`severity` (`none`, `medium`, `high`, or `critical`), and one or both of:

- `match`: deterministic filters over plan actions, resource types, or targets.
- `instructions`: a proposition judged using the plan and an LLM.

`verdict_on_match` controls a matching rule: `hit` (default), `ask` (ask the
LLM whether the matched change is risky), or `unverifiable` (report that the
plan cannot establish the condition). `severity` always comes from the
configuration; the LLM only returns hit or miss with a reason.

| Check form | What it means | Uses LLM |
| --- | --- | --- |
| `match` | A fact visible in the plan | No |
| `instructions` | A visible change that needs judgment | Yes |
| `match` + `instructions` + `verdict_on_match: ask` | The match finds a change; judgment determines risk | Yes |
| `match` + `verdict_on_match: unverifiable` | The plan cannot establish this condition | No |

IDs must be unique among aspects and among checks. Invalid severity, unknown
`match` keys, duplicate IDs, or a check with neither `match` nor
`instructions` are configuration errors. The configuration SHA-256 is part of
the incremental-state key.

## Writing instructions

Write `instructions` as a proposition. `criteria.true` defines what makes it
true, and `criteria.false` describes the complement, including exclusions.
This keeps prose-based and score-based judges aligned.

`focus` identifies the change under review. `focus.changed_keys` lists changed
attributes, `focus.after` contains resulting attributes, and
`focus.referred_by` lists other changes that refer to it. The `before` values
are not sent to the judge, so it can determine that an attribute changed but
not whether a number or string increased or decreased.

For `jev`, scores at or above `hit_threshold` are hits and scores at or below
`miss_threshold` are misses. Scores in between are `unverifiable`. These
thresholds are starting points, not calibrated recommendations.

## Judging against your own documents

`context_files` gives a judged check the documents its proposition refers to,
such as written design rules:

```yaml
aspects:
  - id: design
    title: Design rules
    checks:
      - id: design-rules
        severity: high
        context_files: [docs/design-rules.md]
        instructions: The change breaks a rule written in docs/design-rules.md.
        criteria:
          true: a changed resource breaks a rule, and none of its exceptions apply
          false: no changed resource breaks a rule, or an exception applies
```

The judge compares the plan with the rules and names the broken one in its
reason. The documents are rules, not evidence: a rule about something the plan
does not show cannot be checked.

- Paths are relative to the configuration file and must stay inside its
  directory. Only regular `.md` files up to 64 KiB each are accepted. An
  absolute path, `..`, a symlink, or a missing file is a configuration error.
- The content is sent to the LLM provider, and editing a document re-judges
  every target.
- Jev only returns scores, so with `light_check.provider: jev` these checks skip
  it and go straight to the `deep_check` model, one call per target. Leaving
  `deep_check.provider` unset is then a configuration error.

Write each rule so that the plan can settle it, and list existing exceptions.
The plan shows the whole value of a changed attribute, so a long-standing
exception that is not listed is reported on every change to that resource.

## Built-in checks and examples

The provider-neutral built-ins are used when no `aspects` are configured:

| Aspect | Check | Severity | Summary |
| --- | --- | --- | --- |
| resource-deletion | resource-deletion | critical | Ask about deleted resources that serve requests. |
| data-loss | stateful-delete | critical | Match deletion of major database or storage types. |
| data-loss | data-loss | critical | Judge data store destruction or a relaxed guard. |
| polp | polp | high | Judge broad write access, wildcards, public access, or `0.0.0.0/0`. |
| cost | cost | high | Judge increases in recurring charges. |

See [`examples/aws.yaml`](../examples/aws.yaml) and
[`examples/gcp.yaml`](../examples/gcp.yaml) for provider-specific starting
points. Set `language: ja` for Japanese fixed comment text and judging
instructions.

## Customizing the comment

The PR comment and the approving review are rendered from
[Go `text/template`](https://pkg.go.dev/text/template) files. Both are optional;
without them tfreview uses its built-in text.

```yaml
comment:
  template_file: .tfreview/comment.tmpl # the PR comment
  approve_template_file: .tfreview/approve.tmpl # the body of the approving review (`--approve`)
```

Paths are relative to the directory of the config file and must end in
`.tmpl`. Absolute paths, `..`, symlinks and anything that is not a regular file
are rejected, and a file must be at most 64 KiB. The `.tmpl` rule keeps files
the job generated in the same directory, such as a plan JSON, from being posted
to the PR. A template that does not parse or refers to an unknown field fails the
command with exit code 2; tfreview does not fall back to the built-in text.
`tfreview review` (for `comment.md`) and `tfreview comment` both read the config,
so pass the same `--config` to both. The action does this.

A template can use every field of `result.json` (`.Score`, `.Label`, `.Categories`,
`.Targets`, `.HeadSHA`, …), the localized fixed texts as `.T` (`.T.Checks`, …),
and `plural`. The built-in sections are available as blocks, each ending with
the blank line the next one expects and empty when it does not apply:

| Block | Content |
| --- | --- |
| `.Heading` | `## 🔴 Risk: critical` |
| `.Badges` | shields.io badges |
| `.CategoryTable` | hits per category |
| `.LightReview`, `.DeepReview` | per-phase details |
| `.CheckTable` | every check with its verdict and reason |
| `.TargetTable` | plan counts per target |
| `.ConfigLink` | link to the config file |
| `.Cost` | token usage and estimated cost |
| `.Meta` | review time and commit |

The approving review also has `.CheckCount` and `.Changes` (for example
`3 to add, 1 to change`).

tfreview closes the rendered comment between its `<!-- tfreview:begin -->` and
`<!-- tfreview:end -->` markers itself, which is how it finds the comment again
on the next push, and it escapes any HTML comment the template writes. A short
comment that keeps only the summary:

```gotemplate
{{.Heading}}{{.Badges}}{{.CategoryTable}}{{.Meta -}}
```

Use `llm.light_check.provider: mock` only for tests. It requires `TFREVIEW_ALLOW_MOCK=1`
as an additional safeguard.
