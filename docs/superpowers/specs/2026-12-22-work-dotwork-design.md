# work: `.work/` directories, `work run`, and footer-synced checklists

Status: draft for approval. Not committed (dotfiles rule: Claude never commits).

## Intent

Replace the parts of `work` that have become a graveyard with a model that puts the checklist where the people who care about it already look: the sprint board for issues, the PR body for reviewers. Fold the bash `run` script into `work` as `work run`, give every unit of work a `.work/` directory, and derive the issue-to-PR graph from GitHub instead of maintaining it by hand.

The review flow, the PR-to-worktree sync, and the sprint issue sync are the parts that work today and are kept. The standalone task files under `~/w/t/` are dropped: they form a second queue that nobody else sees, and maintaining them makes coordination worse, not better.

## Goals

- One `.work/` directory per unit of work, whether that unit is a git worktree or an issue with no code.
- Checklists live as a footer on the GitHub issue or PR body, rendered from local TOML and synced both ways. The footer on GitHub is canonical.
- Jobs (shell scripts an agent drafts and a human reviews and runs) live next to the checklist that needs them, with a review gate before anything executes.
- The picker (`work pick`, the fzf list) keeps its feel and gets richer rows: issues show number, slug, and title; worktrees show branch, linked issue, and PR title.
- Shippable in four steps, each usable on its own.

## Non-goals

- Reviewing other people's PRs. Those have no `.work/` and show up only via GitHub's review-requested list.
- Tasks with no issue and no branch. If it matters, it gets an issue.
- Tracking anything in `plan.md`. It is believed unused and is removed unless the audit in step 2 finds a consumer.
- A new UI. The picker, `work list`, and `work status` are extended, not replaced.

## Anti-goals

- A second queue. If a thing is tracked locally but not visible on the issue or PR, the design has failed.
- Silent divergence between the local file and the GitHub footer. Conflicts stop and show a diff. Nothing is overwritten quietly in either direction.
- A job that runs without a human having read it. The `Run? [y/<reason>]` prompt is the consent; scripts carry no `LIVE=yes` or `DRY_RUN` gates that turn `y` into a no-op.

## Agent-safe by construction

Agents are expected to drive `work` directly, with a blanket shell permission, instead of editing TOML through `yq`. That is safe only if the tool itself enforces the boundary, so:

- Any command that executes code or writes to GitHub (`work run`, the push half of `work sync`, anything that posts a footer or a body edit) requires a terminal on stdin and asks before acting. Without a terminal it refuses with exit 1. The global `-y` never bypasses these.
- Any command that only reads, or only edits files under `.work/`, is agent-safe and needs no prompt.
- Step 2 adds a `work meta` subcommand as the programmatic edit surface for `meta.toml`: JSON on stdin or flags in, `key=value` receipt lines out, in the format the `/work update` skill already documents. Agents use it instead of `yq`; its exact verbs are the builder's call within that format.

## Constraints

- Go, in `cmd/work`, using what is there: go-arg for flags, pterm for output, go-toml v2 for files, the existing GraphQL queries under `cmd/work/queries/`. One new dependency, `github.com/alecthomas/chroma/v2`, for rendering scripts.
- `lib.sh` and every job script must run under macOS `/bin/bash` 3.2. No `|&`, no associative arrays, no `mapfile`.
- `.work/` is gitignored in every repo it appears in. `work` warns when it is not.
- Dotfiles style rules apply: wrapped Go comments, no hard-wrapped markdown, `if !` error handling in bash, errors wrapped in Go.
- Claude never commits or pushes. Each step is left as working-tree changes for the user to commit.
- The sprint sync depends on the getlantern "Engineering" project board (#127) and its Sprint field, unchanged.
- The existing `~/.config/work/config.toml` keeps working as is. In particular `[sprint]` with `project_url`, `status_fields`, and `assignees` continues to drive which board items are pulled and how their columns map to local status. Step 3 changes what sync creates (stubs instead of task files), not what it selects.

## Approaches considered

1. **Incremental, four shippable steps.** Chosen. `work run` first (useful alone, touches nothing else), then the file split with migration, then issue stubs replacing `~/w/t/`, then footer sync last because it is the part most likely to need redesign after contact with real issues and PRs.
2. **One cut.** Everything at once. Less churn, but a long stretch with `work` half-working, and the footer sync would hold up the rest.
3. **A clean `work2`, switched at the end.** Rejected: loses picker continuity and doubles the maintenance surface during the switch.

## Decided

### Directory layout

```
~/w/<repo>/<branch>/           git worktree (as today)
  .work/
    meta.toml                  title, status, due, slug, [[issue]], [[pr]] and their checklists
    review.toml                [[pr]] url + [[pr.comment]] threads (sync-written)
    lib.sh                     log helpers, written by work run on every invocation
    <job>.sh                   a job: bash, sources lib.sh
    <job>.log                  that job's output, ANSI stripped, appended per run

~/w/<issue-repo>/<num>/        issue stub: a plain directory, no git
  .work/                       same layout; this is where an ops-only issue keeps its jobs
```

A stub lives under the repo the issue is in. In practice that is almost always `getlantern/engineering`, so stubs are usually `~/w/engineering/<num>/`, but the path is derived from the issue URL, not assumed, because the sprint board is org-wide and a tracked issue has already appeared from `getlantern/lab`. A stub for a code repo's own issue sits beside that repo's worktrees and is told apart by its numeric name and the absence of `.git`.

When a fix needs code, `work .` run inside a stub creates `~/w/<repo>/<slug>/` on branch `<prefix>/<slug>` with an `[[issue]]` entry pointing back. A stub has no git remote to read, so `work .` offers the repos already present under `~/w` through the same fzf picker; `-r <repo>` skips the question. The chosen repo is recorded in the stub's `meta.toml` so the next `work .` does not ask again. The stub remains; a started issue has both directories because they are visited for different reasons.

If a fix turns out to belong in a different repo, a second worktree is created there. Nothing about the issue's home depends on where the code lands.

### `meta.toml`

```toml
title  = "Staging returns 419 when probed"
status = "working"
due    = 2026-12-30
slug   = "probe"                     # a word or two; becomes <prefix>/<slug> when a branch is made

[[issue]]
url   = "https://github.com/getlantern/engineering/issues/4400"
title = "Staging returns 419 when probed"
deliverable = [
  "runbook page for the new probe",                                  # hand: human tick
  "https://github.com/getlantern/lantern-cloud/pull/4412",           # part-way PR: ticked on merge
  "closes https://github.com/getlantern/lantern-cloud/pull/4418",    # final PR: ticked on merge, Closes line enforced
]

[[issue.deploy]]
action       = "apply terraform to staging"
confirmation = "curl staging/health returns 419"
jobs         = ["staging-plan", "staging-apply"]

[[pr]]
url    = "https://github.com/getlantern/lantern-cloud/pull/4418"
title  = "Add 419 probe to health check"
branch = "turk/probe"

[[pr.change]]
action       = "retry probe three times before failing"
confirmation = "unit test covers the retry path"
jobs         = []

[[pr.deploy]]
action       = "roll to prod"
confirmation = "prod/health returns 419 for 10 minutes"
jobs         = ["prod-apply"]
```

- `deliverable` is a list of strings and exists only on issues. Three kinds: plain text, a bare PR URL, or `closes <PR URL>`.
- `change` and `deploy` are arrays of tables and may appear on both issues and PRs. Items have `action`, `confirmation`, `jobs`. `change` is work that makes the change; `deploy` is work that makes it real after merge.
- `[[issue]]` and `[[pr]]` are both arrays. One worktree may hold one issue, one PR, one PR closing several issues, or several PRs serving one issue.
- The issue-to-PR association is derived from GitHub closing references on sync, never hand-maintained. The existing queries already fetch `closedByPullRequestsReferences` and `closingIssuesReferences`.
- Checked state is stored per item (field name left to the builder) and flows down from GitHub.

### `review.toml`

Today's `[[pr]]` with `[[pr.comment]]` (status, title, source, author, thread, fix_ref, comment, plan, reply) moved to its own file unchanged. It is written by sync on every run and is separated so the hand-edited file stays short and diffs cleanly.

### Deliverable tick rules

- Plain text: human tick.
- Bare PR URL: ticked by sync when that PR merges. Never auto-closes the issue.
- `closes <PR URL>`: ticked when merged. Sync ensures that PR's body carries the matching `Closes #<num>` line so GitHub's auto-close agrees with the local draft.
- Drift is flagged both ways: a PR GitHub reports as closing the issue but absent from the list is added as a `closes` line and reported; a listed `closes` PR that merged without the issue closing is reported.
- When every closing PR is merged and all its `deploy` items are checked, sync marks the issue "ready to close". PR deliverables are already ticked by then; the plain-text ones are the checklist a human walks before closing.

### Footer rendering and sync

- The footer is a delimited block at the end of the issue or PR body. Sync owns everything inside the delimiters and nothing outside.
- One checkbox per deliverable, `change` item, and `deploy` item. Deliverable PR URLs render as links. A `confirmation` renders as the box's criterion with a footnote. Each job in `jobs` renders as an indented `sh` block containing the script's contents at sync time.
- GitHub is canonical. Sync pulls before it pushes. If the local list and the footer both changed since the last sync, sync stops and shows the diff; nothing is written in either direction.
- Checked state flows down: a box ticked on GitHub lands in the local file. Ticking locally pushes up.
- Several worktrees may reference the same issue; each holds a synced copy of its deliverables. The pull-before-push rule and the conflict stop handle the multi-copy case without electing a home worktree.
- PR footers go through write-tech when a PR body is drafted, as today's PR drafting does.

### Stubs, sprint sync, and the picker

- `work new <issue-url>` creates the stub directory and `.work/meta.toml` seeded from the issue (title, url, existing footer if any). `work new <pr-url>` runs `gh pr checkout` into a worktree and seeds from the PR.
- Sprint sync creates stubs for assigned sprint items instead of task files. The `~/w/t/` tree, the status subdirectories, the counter, and `work promote` are removed. Any existing task files are migrated by a one-shot command or dropped, as the user decides at step 3.
- The picker keeps its four columns (icon, status, name, due), truncation, and coloring. Issue rows: `<repo>:<num>  <slug>  <issue title>`. Worktree rows: `<repo>:<branch>  #<num>  <PR title>`, one row per `[[pr]]` entry so every PR is visible and searchable; a worktree with no PR shows one row with the branch title. Every row for a worktree resolves to the same directory, so picking any of them changes into it. The `firstPR` shortcut is retired from display code. All of it is filterable. The `-w`/`-t` filters become worktrees versus issues. Picking an issue row changes directory into the stub.
- `work list` reads `.work/meta.toml` and shows stubs with a "not started" marker. `listWorktrees` already tolerates directories that are not git worktrees by falling back to the directory name and filesystem mtime.

### `work run`

A port of the bash `run` in `home/bin/run`, whose behaviour is the reference:

- `work run [-n|--dry-run] <job>` shows `.work/<job>.sh` syntax-highlighted with line numbers, rendered in-process with chroma (no `bat` dependency; plain text under `NO_COLOR` or when stdout is not a terminal), then prompts in two steps on stderr. First `Run? [y/N] `; `y` or `Y` runs, anything else is a rejection. On rejection a second prompt, `Reason (optional): `, takes free text. `reject: <reason or "no reason given">` is appended to the log and the exit code is 125. Dry run exits 0 after showing the script.
- When stdin is not a terminal, `work run` refuses with an error and exit 1 rather than running. There is no `--yes` bypass: the prompt is the consent, and a non-interactive caller is exactly who must not have it. This is stricter than the bash reference, which runs silently without a tty.
- Jobs get `lib.sh` from `work run` itself, on a pipe from the copy embedded in the binary, exposed as `WORK_LIB`; the template sources `"${WORK_LIB:?run with: work run <job>}"`. The on-disk `.work/lib.sh` exists for shellcheck and for reading. A job must start with exactly `#!/usr/bin/env bash` and must be self-contained: it does not source or execute other files from `.work/`, since those are not covered by the review.
- `work run` reads the script once. The bytes it checks, lints, and shows are the bytes it executes, fed to `bash` on a pipe with the script path as `$0`, so editing the file after approval cannot change what runs.
- Output goes to the terminal in color and to `.work/<job>.log` with ANSI stripped, in order, with no background writer racing the exit. The job's exit code is the command's exit code. Missing or non-executable job: exit 1 with an error.
- Color follows `NO_COLOR` and `CLICOLOR_FORCE`. When `work run`'s stdout is a terminal, it sets `CLICOLOR_FORCE=1` for the job so helpers color through the pipe.
- `work run` writes `.work/lib.sh` before every run so helpers are versioned with `work`. The shipped bash files live as real files under `cmd/work/scripts/` and are embedded with `embed.FS`, so they are edited and shellchecked as they ship. `lib.sh` provides `err`, `warn`, `info`, `debug`, `fail` (error then exit 1), and `color`, with padded colored labels on stderr exactly as the bash version prints them. Jobs start with `source .work/lib.sh` (the exact relative form is the builder's call) and are not exported functions.
- Bare `work run` with no job is the bootstrap: it creates `.work/` if missing, writes `lib.sh` and `template.sh`, and lists existing jobs. It is the only path that creates the directory; naming a job in a directory with no `.work/` is an error.
- `work run` also writes `.work/template.sh`, a skeleton job showing the expected idioms (shebang, sourcing `lib.sh`, a header comment stating what the job does and how to confirm it, `|| fail` error handling, `info` progress lines, no `set -e`). Agents copy it to start a job.
- Before showing the script, `work run` refuses it outright if it contains raw control characters other than newline and tab, or Unicode format characters such as bidi overrides. Those could make the displayed script differ from what runs, which would defeat the review gate.
- Before showing the script, `work run` checks it with `bash -n`; a syntax error is fatal (exit 1) since there is nothing worth reviewing. If `shellcheck` is on `PATH`, `shellcheck -s bash` runs next and its findings are printed before the script, non-fatal. A missing shellcheck is noted only at debug level.
- `work run` warns when `.work/` is not gitignored in the enclosing repo.

### Agent contract (goes in AGENTS.md at step 1)

- Anything that mutates state outside the repo is written as `.work/<job>.sh`, executable, `#!/usr/bin/env bash`, sourcing `lib.sh`, and handed to the user as `work run <job>`. The agent does not run it.
- Use `info`/`warn` for progress and `|| fail "what went wrong"` for failures. No `set -e`, no `set -o pipefail`: every failure point is visible in the source.
- The run prompt is the consent. No `LIVE`, `DRY_RUN`, or `--yes` gates. If a reviewer needs to see a rendered payload before it goes out, print it with `info` and send in the same run, or write a separate preview job.
- After the user runs it, read `.work/<job>.log`. A trailing `reject: <reason>` line means fix and re-hand-off.

### Steps

1. **`work run`** plus `lib.sh`, the gitignore warning, and the AGENTS.md contract. Works against today's plan.toml, which it does not read.
2. **File split.** `meta.toml` and `review.toml` replace `plan.toml`, with the new tables, a one-shot migration, and `work status`, `work edit`, `work validate`, `work sync`, the picker, and `work list` reading the new files. Audit and remove `plan.md` references.
3. **Issue stubs.** `~/w/engineering/<num>/`, `work new <url>`, `work .` from a stub, sprint sync targeting stubs, removal of `~/w/t/` and everything that served it, picker rows as specified.
4. **Footer sync.** Rendering, delimiters, pull-before-push, checked state down, conflict stop, deliverable tick rules, `Closes` enforcement, "ready to close".

Execution: this Claude session orchestrates; each step is dispatched to a herdr pane running an agent, reviewed, and handed to the user to commit before the next step starts.

## Left to the builder

- Exact TOML field for checked state on items and deliverables, and how a deliverable string carries it.
- Footer delimiter markers and the footnote syntax within GitHub-flavored markdown.
- Conflict diff presentation.
- Config key for the branch prefix (today's branches are `turk/<slug>`), and where `slug` defaults from when unset.
- How `work edit` and `work status` present two files.
- Migration mechanics for existing `plan.toml` files and for any `~/w/t/` files the user wants kept.
- The exact `lib.sh` text, which should be a faithful port of the helpers in `home/bin/run` as of this document's date, kept at `cmd/work/scripts/lib.sh`.

## Amendments (decided during implementation)

- **Single home per issue.** An issue's checklist lives only in its stub. Worktree `[[issue]]` entries are references (url, title, closed, project). This replaces "each worktree holds a synced copy", which made every issue a set of replicas that conflicted by construction.
- **One `work sync`.** It fetches from GitHub, then offers any pending footer updates with a diff and a `[y/N]`. Without a terminal it warns `non-tty prohibited from updating github`; with `-y` it warns `--yes cannot approve github updates`. Neither case writes to GitHub, and sync still exits 0. There is no separate push or pull command: those words stay git's.
- **Fast sync.** Plans with no checklist content and no sync history make no footer calls; the rest are collected concurrently.
- **No legacy formats.** Worktree `plan.toml` files are converted once by a throwaway binary outside the repo; `work` then ignores any remaining `plan.toml` except to report it. Task files in `~/w/t/` are abandoned, not migrated.
- **Every removal is backed up.** Removing a worktree copies its `.work/` and `plan.md` to `~/w/.trash/` first and aborts if the copy fails.
- **Multi-line values** are written as TOML multi-line strings; `tasks[]` entries as `'''` literals.
- **Footer text rules.** Item text is one line, unique within its section, with no footer markers or trailing footnote marker. Footnotes use `[^work-N]` labels.
- **No `tasks[]`.** `work` is for org work only. The only to-dos are the checklists: issue deliverables (in the stub) and `change`/`deploy` items on issues and PRs, all visible in GitHub footers. A plan still holding `tasks[]` is refused until converted; the uncommitted `~/w/.work-migrate.sh` converts each task's first line into a deliverable or PR change item and keeps the original in `.work/plan.toml.bak`.
- **Job names** match `^[A-Za-z0-9][A-Za-z0-9._-]*$`; job scripts may not contain the footer markers, and every spliced body is re-parsed before an update is offered.
