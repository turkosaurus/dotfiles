---
name: work
description: Verb-dispatched skill wrapping the `work` CLI. `update` routes intent into a worktree's or issue stub's `.work/meta.toml` and `.work/review.toml` (callable by other skills); `plan` reviews and prioritizes.
user-invocable: true
disable-model-invocation: false
allowed-tools: Bash(work *), Bash(jq *), Bash(gh *), Bash(gh-sprint-fetch), Bash(cat *), Bash(ls *), mcp__slack__*, Read
argument-hint: <update|plan> [args]
---

# /work

One skill, two verbs. First positional argument dispatches.

- `update` — write to a plan. Callable by other skills.
- `plan` — review and prioritize. Read-only.

If no verb is given, fall through to `plan` (the common case: "what's
next in this worktree?"). If the first arg is neither `update` nor
`plan` nor a recognized `plan`-mode focus keyword, treat it as
freeform intent for `update`.

## Where plans live

Every unit of work is a directory under `~/w` with a `.work/` dir:

- **Worktree** `~/w/<repo>/<branch>/`: a git worktree.
- **Issue stub** `~/w/<repo>/<num>/`: a plain dir for an issue that
  has no worktree yet, created by sprint sync or
  `work new <issue-url>`. Ops-only issues keep their jobs here.

Inside `.work/`:

- `meta.toml` — title, status, due, slug, `[slack]`,
  `[[issue]]` (with `deliverable`, `change`, `deploy`), and `[[pr]]`
  (with `change`, `deploy`).
- `review.toml` — incoming `[[pr.comment]]` threads, written by
  `work sync`.

A worktree that still has only a legacy `plan.toml` is reported as
unmigrated and ignored; tell the user rather than editing it. An
issue's checklist (`deliverable`, issue-level `change`/`deploy`) lives
only in its stub; a worktree's `[[issue]]` is a reference, so edit the
checklist with `work meta put -C <stub-dir>`. Never read or edit
these files directly when a `work` verb covers it.

## `/work update`

Route intent into a plan. Always emit a machine receipt on stdout so
callers can parse the result without regex.

### Input

- Positional: `<intent>` — a natural-language description of the
  thing to record. Required.
- `--to <target>` — optional hint. One of:
  - `deliverable` — add to the plan's issue (in its stub).
  - `change` or `deploy` — add a step to the plan's PR (or issue).
  - `issue` — the work needs its own issue. Do not create one; return
    `status=ambiguous` with `suggest=` naming the `gh issue create`
    and `work new <issue-url>` steps for the user.
  - `pr-comment=<thread-id>` — write to the `pr[].comment[]` entry
    with that thread ID.
- `--status <status>` — set status on the target. Valid values differ
  by target type (see [Status semantics](#status-semantics) below).
- `--fix-ref <ref>` — set `fix_ref` on a pr-comment target.
- `--reply <text>` — set `reply` on a pr-comment target.

### Routing (freeform mode, no `--to`)

Decide from context:

| Signal | Target |
|---|---|
| Something the issue promises | that issue's `deliverable`, in its stub |
| A step to make the change ("fix X here", "add tests") | the PR's `change` list, else the issue's |
| A step after merge (deploy, rollout, verify in prod) | the PR's `deploy` list, else the issue's |
| Explicit review-comment thread ID present | matching `pr[].comment[]` |
| Not tied to any issue or PR in a plan | `issue` (suggest, never create) |

There is no private to-do list: every item lands in a footer on
GitHub, so keep item text short, one line, and fit for the team to
read.

When ambiguous, return `status=ambiguous` rather than guessing.

### Write mechanism

Prefer in order:

1. `work` verbs where one exists (`work status`, `work new <url>`,
   `work sync`).
2. `work meta get | jq '<edit>' | work meta put` for everything else.
   `put` validates the whole plan, refuses unknown fields, writes
   nothing on error, keeps review comments a payload omits, and
   prints the machine receipt itself. Pass `-C <dir>` to target a
   plan other than the current directory's.
3. Never use `yq`, `sed`, or hand edits on plan files.

Examples:

```bash
# add a change step to the current worktree's PR
work meta get | jq '.pr[0].change += [{"action": "rename x -> count in Store.Add"}]' | work meta put

# draft a plan and reply on a review comment, by thread ID
work meta get | jq --arg t T_ABC1 \
    --arg plan 'add nil check on Fetch caller' \
    --arg reply 'added nil-check on Fetch caller' '
    (.pr[].comment[]? | select(.thread == $t)) |= (
      .plan = $plan | .reply = $reply | .status = "pending")' \
  | work meta put

# add a deploy step with a job and a confirmation to the first PR
work meta get | jq '.pr[0].deploy += [{
    "action": "apply terraform to staging",
    "confirmation": "curl staging/health returns 419",
    "jobs": ["staging-plan", "staging-apply"]}]' | work meta put
```

Jobs named in `jobs` are `.work/<job>.sh` scripts the user runs with
`work run`; see AGENTS.md "run jobs".

`deliverable`, `change` and `deploy` render as a footer on the issue's
or PR's GitHub body (AGENTS.md "footers"). Item text must be one line,
unique within its section, with no trailing `[^…]`. After editing
them, tell the user to run `work sync` on a terminal, which shows the
diff and asks before writing. `work sync -y` and runs without a
terminal never write to GitHub. Never edit the footer block
in a GitHub body by hand.

### Machine receipt

`work meta put` prints one block per changed field, then the status.
Pass it through unchanged:

```
target=pr[0].comment[2].plan
action=set
status=ok
```

On error `put` prints `status=error` and `reason=`. On ambiguity this
skill prints:

```
status=ambiguous
reason=intent mentions PR #4412 but current worktree has no matching pr
suggest=/work update "..." --to issue
```

### Human receipt (for the calling skill or the user)

The caller re-emits the machine receipt as a compact table:

```
wrote:
  pr[0].comment[2].plan   ← 42 chars
  pr[0].comment[2].status ← done
  pr[0].change[+]         ← 'follow up on #4412'
```

Never write prose describing the change. The write is the
description.

### Examples

Freeform, in a worktree:

```
/work update "fix rustfmt in src/lib.rs"
```

Freeform, ambiguous → returns `status=ambiguous`:

```
/work update "look at whatever Bob is asking about"
```

Hinted, from `/pr-review`:

```
/work update "add nil-check to Fetch caller" --to pr-comment=T_ABC1
/work update --to pr-comment=T_ABC1 --status done --fix-ref abc1234
```

## Status semantics

Two different vocabularies — don't mix them.

**Worktree / issue stub** (`status`):

| Value | Meaning | Handling in `/work plan` |
|---|---|---|
| `open` | Backlog. Not started. | Bulk of items. Surface only if it's the natural next step. |
| `working` | Actively in progress. | Should be a small handful. If overloaded, move overflow back to `open`. |
| `waiting` | In progress but blocked on someone else. | **Review first.** Clear out anything almost-done; ping collaborators on the rest. |
| `closed` | Completed. | Ignore. |

**PR comment** (`pr[].comment[].status`) — mirrors `/pr-review`'s
three phases:

| Value | Meaning | Phase transition |
|---|---|---|
| `open` | Synced from GitHub; no plan yet. | initial (from `work sync`) |
| `pending` | Plan (and usually reply) drafted — proposal, user may dissent. | set at end of Phase 1 (Plan) |
| `done` | Fix in code (or confirmed nothing to fix), reply finalized. | set at end of Phase 2 (Implement); dropped on Phase 3 sync |

The worktree vocabulary (`working`/`waiting`/`closed`) does **not**
apply to PR comments. `pending` does **not** apply to worktrees or
stubs.

## `/work plan`

Review and prioritize. Never writes. Two modes:

- **Focused** (no arg, inside a worktree or stub; or
  `/work plan <focus>` where `<focus>` names a branch, repo, or issue
  number): read that plan with `work meta get`, consult its unchecked
  `change`/`deploy` items and the linked stub's deliverables,
  recommend the top item and flag dependencies. Cross-reference
  `[[pr]]`, `[[issue]]`, `[slack]`.
- **Daily** (`/work plan --daily`, or invoked outside any worktree
  with no arg): full sweep.

### Daily sweep

1. **Refresh inventory** — sync every plan from GitHub:
   ```bash
   work sync -a --yes
   work list
   ```
   Surface any `work validate -a` errors first — broken plan files
   need attention before prioritization is meaningful. `work list`
   shows issue stubs and worktrees, one row per PR.

2. **Slack sweep** — via `mcp__slack__*`. Fetch, diff against the
   plan inventory, and propose captures for anything that slipped
   through. Fall back gracefully if the MCP is unavailable.

   1. **Fetch**:
      - saved items / bookmarks
      - recent DMs and @-mentions
      - threads with new replies for me
   2. **Diff against inventory** — for every plan under `~/w/`
      (`work meta get -C <dir>` for each row of `work list`), collect
      the `slack.url` and any Slack URLs embedded in checklist items
      or PR comments. A Slack item counts as *already tracked* if its
      thread URL matches one of these. Everything else is a
      candidate.
   3. **Filter for actionable** — a candidate is actionable when
      it's addressed to me and I haven't replied yet, or it names
      a deadline. Read the thread (`slack_read_thread`) before
      classifying — search snippets alone over-fire. Batch the
      thread reads to keep the API cost bounded.
   4. **Propose, don't execute** — for each actionable candidate,
      suggest either a checklist item on an existing plan or a new
      issue. See [Capturing new work](#capturing-new-work).

3. **Sprint context** — `gh-sprint-fetch` for active sprint name,
   dates, days remaining. If the invocation includes a GitHub project
   URL, run:
   ```bash
   gh project item-list <number> --owner <owner> --format json
   ```
   and filter for items assigned to me that aren't Done.

4. **Analyze** — bucket every item into **today** or **deprioritized**
   using this order:
   1. Merge-ready PRs (approved, CI green) — ship immediately.
   2. Unblock others — review requests, especially stale ones.
   3. In-progress sprint work.
   4. Not-started sprint commitments (urgent if sprint ends this
      week).
   5. Backlog — deprioritize unless it overlaps a today item.

5. **Present** — cluster **social first** (short reactive work), then
   **focus** (protected long blocks). One item per line with a link.

```markdown
# YYYY-MM-DD

**Sprint:** <name> — ends <date> (<N> days remaining)

## Social (batch)
- [ ] Review: [<PR title>](<url>) — <repo>, <context>
- [ ] Slack: <vague summary>

## Focus (protected)
- [ ] <repo:branch>: <specific next step>
  - [ ] [<PR title>](<url>) — <specific next step>

## Deprioritized
- [ ] <item> — <reason: waiting, blocked, low priority>
```

Be specific about next steps ("fix rustfmt in src/lib.rs",
"rebase on main after #2551 merges", "address review comment on
retry logic") — never vague like "continue work" or "finish PR".

Keep Slack summaries vague enough to avoid leaking sensitive content.

### Capturing new work

When the plan surfaces work that isn't tracked anywhere (a Slack ask,
a sprint item without a stub), don't write it — suggest an invocation
the user can accept. There are no free-floating to-dos: work either
belongs to an existing issue or PR's checklist, or gets an issue.

For work that fits an existing plan:

```
Suggested: /work update "look at X for so-and-so"
```

For new work, suggest the issue and the stub:

```
Slack: alfonso asked for xyz by friday (not tracked)
Suggested: gh issue create -R getlantern/engineering -t "do xyz for alfonso"
Then:      work new <issue-url>
Follow-up: /work update "confirm with @alf that xyz done"
```

After the stub exists, backlink the source Slack thread so the next
sweep won't re-suggest it:

```bash
work meta get -C <stub-dir> \
  | jq '.slack.url = "<thread-url>" | .slack.title = "<short summary>"' \
  | work meta put -C <stub-dir>
```

## Notes

- **Never** write `plan.md`. That's the freeform scratchpad; `/work`
  never touches it.
- `.work/meta.toml` and `.work/review.toml` are the structured,
  tool-managed metadata. Checklist order is the user's curated
  intent — respect it.
- Be opinionated about what belongs on today's list. Make a call.
  Everything gets listed — nothing silently dropped.
- Never commit or push.
