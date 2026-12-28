---
name: work
description: Route intent into a work plan's checklists or review comments through `work meta put`, and return machine receipts. Callable by other skills (`/work update ...`).
user-invocable: true
disable-model-invocation: false
allowed-tools: Bash(work *), Bash(jq *), Read
argument-hint: update <intent> [--to <target>] [flags]
---

# /work update

Record something in a `work` plan. Before the first write in a
session, run `work agents` and follow it; this skill only adds the
routing judgment and the receipt contract on top.

The first positional argument is `update`; anything else is treated
as freeform intent for `update`.

## Input

- Positional `<intent>`: a natural-language description of the thing
  to record. Required.
- `--to <target>`: optional hint. One of:
  - `deliverable`: add to the issue's deliverables, in its stub.
  - `change` or `deploy`: add a step to the plan's PR, or to its
    issue when there is no PR.
  - `pr-comment=<thread-id>`: write to the review comment with that
    thread ID.
  - `issue`: the work needs its own issue. Do not create one; return
    `status=ambiguous` with `suggest=` naming `gh issue create` and
    `work new <issue-url>` for the user.
- `--status <status>`: review comment status (`open`, `pending`,
  `done`).
- `--fix-ref <ref>`: set `fix_ref` on a pr-comment target.
- `--reply <text>`: set `reply` on a pr-comment target.

## Routing (freeform, no `--to`)

| Signal | Target |
|---|---|
| Something the issue promises | the issue's `deliverable`, in its stub |
| A step to make the change ("fix X here", "add tests") | the PR's `change`, else the issue's |
| A step after merge (deploy, rollout, verify in prod) | the PR's `deploy`, else the issue's |
| A review-comment thread ID is present | the matching `pr[].comment[]` |
| Not tied to any issue or PR in a plan | `issue` (suggest, never create) |

Every item lands in a public GitHub footer, so keep it one line and
fit for the team to read. When the target is unclear, return
`status=ambiguous` rather than guessing.

## Writing

Use `work meta get | jq '<edit>' | work meta put`, with `-C <dir>`
for a plan other than the current directory's (issue checklists live
in the stub). `work agents` has worked examples. Never edit
`.work/*.toml` any other way.

## Receipts

Pass `work meta put`'s machine receipt through unchanged:

```
target=pr[0].comment[2].plan
action=set
status=ok
```

On a `put` error, pass through its `status=error` and `reason=`. On
ambiguity, print:

```
status=ambiguous
reason=intent mentions PR #4412 but this plan has no matching pr
suggest=/work update "..." --to issue
```

The caller re-emits the receipt as a compact human table, never as
prose:

```
wrote:
  pr[0].comment[2].plan   ← 42 chars
  pr[0].comment[2].status ← done
  pr[0].change[+]         ← 'add nil check on Fetch caller'
```

## Examples

```
/work update "fix rustfmt in src/lib.rs"
/work update "runbook page for the probe" --to deliverable
/work update "add nil-check to Fetch caller" --to pr-comment=T_ABC1
/work update --to pr-comment=T_ABC1 --status done --fix-ref abc1234
```

## Notes

- Never write `plan.md`.
- Checklist order is the user's curated intent; append, don't
  reorder, unless asked.
- After adding checklist items, tell the user that `work sync` on
  their terminal will show the footer diff and ask before updating
  GitHub. Never answer that prompt.
- Commit only on work branches, never on `main`. Push and merge
  only after the user approves.
