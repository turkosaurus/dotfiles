# Workflow

## interaction & permissions
- question prompts must answer that question clearly and directly before moving on or taking action
- chained commands or obfuscated permissions should instead be single commands for any command with an `ask` rule, or use the `work exec` job, in worktree, for necessarily complicated and sensitive actions

## plans

Before touching plans or jobs, read `work agents`.

Org work is tracked by the `work` CLI under `~/w`: issue stubs, worktrees, and their `.work/` plans and jobs. `work agents` prints the full instructions, kept with the tool so they match its behavior. `plan.md` is each worktree's private notes: gitignored, never read or written by `work`, and never published to GitHub, so it holds context that shouldn't be public. Top of the doc is for humans, bottom is for LLMs; write there only when asked.

Issue and PR descriptions belong to their authors on GitHub. `work sync` owns only the `<!-- work:footer -->` block at the end; never replace a whole description.

Create worktrees with `work new -r <repo> -b <branch>`, never `git worktree add` directly. `work new` puts the checkout at `~/w/<repo>/<branch>/` and seeds its `.work/` plan; a checkout made any other way is invisible to `work list` and `work sync`.

### herdr

In herdr, every worktree is scoped to a space. The first tab belongs to the orchestrator harness, with an optional split pane for human operator shell operations. Each worker shall be given a subsequent tab, named with a single word: a distinct single verb (e.g. "review", "test", "plan", "implement") or noun (e.g. "db", "migration", "overflow", "rate"); always strive to be as descriptive and direct as possible with that one word.

- This overrides the herdr skill's sibling-pane default.
- Never use `herdr worktree create`: its checkouts land in `~/.herdr/worktrees`, outside `~/w`. Create the worktree with `work new` (see above), then open it as below.
- Open a worktree's space with `herdr worktree open --cwd <repo> --path ~/w/<repo>/<branch> --no-focus`.
- Create a worker tab with `herdr tab create --workspace "$HERDR_WORKSPACE_ID" --cwd "$PWD" --label <word> --no-focus` and start the agent in the returned `root_pane`, giving the agent the same name as its tab.

## editing toml (non-plan)
For other TOML files (e.g. `mise.toml`, config files), use `yq -p toml -o toml -i` — never `sed`, `awk`, or hand-editing when doing bulk changes.

## usage rules
- Commit freely on work branches; never commit to `main`. Push only after I approve the permission prompt. Never merge.
- Permissions should allow extensive read, very limited write, edit permissions at `~/dotfiles/home/.claude/settings.base.json` and run `dotsync -lv` to sync.
- If the same permission needs to be requested repeatedly, write a script with narrow permissions that I can review and approve for the session.
- All config or learned behavior should be exclusively in ~/dotfiles

# Style Guilde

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
  pr[0].change[+]         ← 'follow up on #4412'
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
- Handle errors robustly, the `if !` pattern is  preferred over `set -e`

