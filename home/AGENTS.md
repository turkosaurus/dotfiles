# Style Guilde

## plans

Always read the plan in the cwd as a first step: `work meta get` (JSON), or `work status` for a readable view.

Every unit of work is a directory under `~/w`, each with a gitignored `.work/` dir:

- **Worktree** `~/w/<repo>/<branch>/` — a git worktree for a branch.
- **Issue stub** `~/w/<repo>/<num>/` — a plain directory for an issue with no worktree yet. Sprint sync creates these for assigned sprint issues, and `work new <issue-url>` creates one by hand. Running `work .` inside a stub branches a worktree from its `slug`. Ops-only issues keep their jobs in the stub.

Inside `.work/`:

- `meta.toml` — structured, tool-managed. Canonical schema: `dotfiles/cmd/work/plan.go`. Fields: `title`, `status`, `due`, `slug`, `tasks[]`, `slack`, `[[issue]]` (with `deliverable`, `change`, `deploy` checklists), and `[[pr]]` (with `change`, `deploy`).
- `review.toml` — incoming `[[pr.comment]]` review threads, written by `work sync`.
- `<job>.sh` and `<job>.log` — jobs run through `work run` (see "run jobs").

A worktree that still has only a legacy `plan.toml` is reported as unmigrated and otherwise ignored. `plan.md` stays a freeform scratchpad that `work` never touches; top of the doc is for humans, bottom is for LLMs.

Use `work list` for the cross-worktree view: one row per issue stub and one row per PR.

There are no free-floating tasks. Work either belongs to an existing plan or gets an issue (`gh issue create`, then `work new <issue-url>`).

### what goes where

Several lists look similar but hold different things. Keep them straight:

- **`tasks[]`** — the ordered backlog of things **I** need to do to resolve what this plan represents: outgoing review comments to author, fixes to make, follow-ups on other PRs, decisions I owe someone. Position matters; the top of the list is what's next. Not shown on GitHub.
- **`[[issue]].deliverable`** — what the issue promises, as shown in the issue's footer on GitHub. Each is plain text (ticked by hand), a PR URL (ticked when it merges), or `closes <PR URL>` (the final PR).
- **`change` and `deploy`** on an issue or PR — the checklist to finish it: `change` makes the change, `deploy` makes it real after merge. Each item has `action`, `confirmation`, and `jobs` (names of `.work/<job>.sh` scripts). Shown in that issue's or PR's footer on GitHub.
- **`[[pr]].comment`** (in `review.toml`) — incoming review comments on **code I own** that I need to respond to. Each entry has `status`, `reply`, `fix_ref`, etc. to track my response.

**Rule of thumb**: a thing I need to *do* goes in `tasks[]`, unless it is a step that finishes or ships the issue or PR, which goes in `change` or `deploy`. A review comment someone left on my code goes in the matching `[[pr]].comment`. When in doubt (e.g. "author a comment on someone else's PR"), it's a task; the destination is outbound.

### editing plans

Prefer, in order:

1. **`/work update`** — the skill that owns plan mutations. Callable directly (`/work update "..."`) or from another skill. Handles routing and receipts.
2. **`work` CLI verbs** for things with a verb:

| Change | Command |
|---|---|
| issue stub | `work new <issue-url>` |
| worktree for a PR | `work new <pr-url>` |
| worktree from a stub | `work .` inside the stub |
| set status or due | `work set` |
| refresh from GitHub | `work sync` |
| open in $EDITOR | `work edit .` (`--review` for comments) |
| parse-check | `work validate [-a]` |
| push footer changes to GitHub | `work push [-a]` (user only, needs a terminal) |
| open the linked issue's stub | `work edit . --issue` |

3. **`work meta get | jq '<edit>' | work meta put`** for everything else. `put` validates the whole plan, rejects unknown fields, writes nothing on error, never drops review comments a payload omits, and prints machine receipts. Never use `yq`, `sed`, or hand edits on plan files.

```bash
work meta get | jq '.tasks += ["follow up on #4412"]' | work meta put
work meta get | jq --arg t T_ABC1 '(.pr[].comment[]? | select(.thread == $t)).status = "done"' | work meta put
```

### footers

Each issue's and PR's checklist (`deliverable`, `change`, `deploy`) is rendered as a footer at the end of its GitHub body, between `<!-- work:footer -->` and `<!-- /work:footer -->`. `work` owns only the text between those markers and never touches the rest of the body.

- **GitHub is canonical.** Ticks sync both ways: a box ticked on GitHub lands in `meta.toml` on the next sync, and a local tick is pushed. If both sides changed the same item, or the list itself was edited on GitHub, sync reports a conflict and writes nothing.
- **`work sync` only pulls.** It never writes to GitHub and never prompts for it; it ends with `N footer pushes pending: work push` when local changes are waiting.
- **`work push` is the only thing that writes footers.** It shows the diff, needs a terminal, and asks `[y/N]`; `-y` has no effect. Agents never run it: tell the user to.
- **An issue's checklist lives only in its stub.** A worktree's `[[issue]]` is just a reference (url, title, closed); `work meta put` refuses checklist content there and names the stub to use with `-C`. `work status` in a worktree shows the stub's checklist, and `work edit . --issue` opens it.
- **Deliverables tick themselves** when their PR merges. A `closes <PR URL>` deliverable also puts a `Closes #N` line in that PR's footer. Sync reports an issue as ready to close once every closing PR is merged and its deploy items are done.
- **Each job named in `jobs` is shown in the footer as an `sh` block**, read from `.work/<job>.sh` at sync time. Bodies may be public: never put secrets in a job script; read them from the environment or vault at run time.
- **Item text is one line**, with no footer markers and no trailing `[^…]`, and is unique within its section. `work meta put` rejects anything else.
- When rewriting a PR body (for example with `/write-tech`), keep the footer block byte-for-byte, or leave it out entirely and let the next `work sync` append it again.

## editing toml (non-plan)
For other TOML files (e.g. `mise.toml`, config files), use `yq -p toml -o toml -i` — never `sed`, `awk`, or hand-editing when doing bulk changes.

## usage rules
- Never commit or push.
- Permissions should allow extensive read, very limited write.
- Add tool permissions to `~/dotfiles/home/.claude/settings.base.json` and run `dotsync -lv` to sync.
- If the same permission needs to be requested repeatedly, write a script with narrow permissions that I can review and approve for the session.
- All config or learned behavior should be exclusively in ~/dotfiles

## prose & text blocks

- Wrap comments, docstrings, and skill-instruction prose at ~80
  characters. Longer lines are hard to diff and hard to read
  side-by-side.
- **Never hard-wrap markdown** (READMEs, docs, `.md` prose). One
  paragraph is one line; let the editor soft-wrap.
- Prefer one topic per paragraph. Break lists onto their own lines
  rather than packing bullets into a single line.

### breaking code comments

Break at a natural boundary, not at the margin. Prefer, in order: a
sentence end, then a clause boundary (before a conjunction, a colon, or
a parenthetical). A short line that ends a thought beats a full one
that splits a noun phrase.

```go
// geteuid reports the process effective uid.
// Tests override it to simulate running as root.
var geteuid = os.Geteuid
```

Never break between a name and its backticks or parens, inside an
identifier path, or across an `->` arrow.

### TOML multi-line strings

For any TOML string field long enough to warrant a multi-line literal
(`tasks[]`, `[[pr.comment]].plan`, `.reply`, `.comment`, etc.):

- Triple single quotes on their own lines.
- Every content line ≤ 70 characters, hand-wrapped. Never rely on
  terminal soft-wrap — a `cat plan.toml` on a 70-char terminal must
  render every line without breaking.
- First content line ≤ 40 characters. It acts as a dense heading; no
  mandatory blank line after it.

```toml
tasks = [
    '''
    rename x -> count
    Update Store.Add so the loop counter is named
    clearly and matches the rest of the file's
    conventions.
    ''',
]
```

`work meta put` writes any value containing a newline as a TOML multi-line string, so these rules govern the content you send it: put the line breaks in the JSON string yourself.

## structured output

Mechanical actions — proposing a fix, adding a task, updating a PR
comment's status — must land in the plan (`.work/meta.toml` or
`.work/review.toml`, via `work meta put`), not in chat prose. Chat is
a **receipt**, not a re-statement.
`/work update` is the composition surface: every skill that mutates
plan state should route writes through it.

Two receipt formats:

**Human receipt.** Any skill after a mutation shows a compact table
in chat naming the target paths and what landed. No prose describing
the change — the write *is* the description.

```
wrote:
  pr[0].comment[2].plan   ← 42 chars
  pr[0].comment[2].status ← done
  tasks[+]                ← 'follow up on #4412'
```

**Machine receipt.** `/work update` returns `key=value` lines other
skills can parse without regex tricks.

```
target=pr[0].comment[2].plan
action=set
status=ok
```

On ambiguity `/work update` returns `status=ambiguous`, plus `reason=`
and `suggest=` fields. The caller decides whether to prompt or fall
back.

## run jobs

Anything that mutates state outside the repo (deploys, migrations, bulk API calls, posting replies) is not executed by the agent. Run bare `work run` once to create `.work/` with `lib.sh` and `template.sh`, copy `.work/template.sh` to `.work/<job>.sh`, keep its shape, and hand me `work run <job>`. Do not run it yourself.

Jobs start with exactly `#!/usr/bin/env bash` and keep the template's `source "${WORK_LIB:?...}"` line, which is how `work run` supplies `info`, `warn`, `err`, `debug`, and `fail`. Do not redefine those helpers. A job is self-contained: it does not source or execute other files in `.work/`, since only the job itself is shown for review.

Use `info`/`warn` for progress and `cmd || fail "what went wrong"` for failures. No `set -e` and no `set -o pipefail`: every failure point stays visible in the script. Write escapes as `$'\e'` or `printf '\033'` text, never raw control bytes, which `work run` refuses. `work run` also checks the script with `bash -n` and shellcheck before showing it, so fix findings before handing off.

The `Run? [y/N]` prompt is the consent. Scripts carry no `LIVE`, `DRY_RUN`, or `--yes` gates that would turn `y` into a no-op. If I need to see a rendered payload before it goes out, print it with `info` and send in the same run, or write a separate preview job.

After I run it, read `.work/<job>.log`. A trailing `reject: <reason>` line means fix and hand off again; otherwise the log holds the job's output.

## tool use
Prefer classic unix workflows like piping and writing to files.
Preferred tools in `~/.mise.toml`.

## go

### errors & formatting
- Errors should _always_ be handled idomatically, using wrapping.
- Aim for 80 characters per line, but 100 or 120 can be okay sometimes.
- Keep key/value pairs aligned.
```go
if err != nil {
    slog.Error(ctx, "doing thing", 
        "key1", value1,
        "key2", value2,
    )
    return fmt.Errorf("doing thing: %w", err)
}
```

- Variable length should be inversely proportional to it's scope and life.
- Function names should be just `func Noun()` when returning data (not `func GetNoun()`), using `func NounVerb()` for other cases, or just `func Verb()` for purely functional functions.

## bash
- Always use `#!/usr/bin/env bash`
- Handle errors robustly, the `if !` pattern is nice

