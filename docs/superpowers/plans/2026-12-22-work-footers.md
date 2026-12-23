# Footer sync Implementation Plan (spec step 4)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Render each issue's and PR's checklist as a footer on its GitHub body, keep checked state in sync both ways with a three-way merge, tick PR deliverables on merge, enforce `Closes` lines, and report issues that are ready to close.

**Architecture:** A pure renderer turns one `Issue` or `PR` entry into a delimited markdown block. A pure parser reads a block back into checked states keyed by item text. Sync stores the last footer it agreed on with GitHub under `.work/sync/`, and per URL does a three-way merge of checked states between that base, the local meta, and the remote body. GitHub access goes through a small `bodyStore` interface backed by `gh`, so every decision is unit-tested against a fake. Pushing body edits needs a terminal and a `[y/N]` confirmation; without a terminal, sync pulls only.

**Tech Stack:** Go 1.25, `gh` CLI (`issue view/edit`, `pr view/edit`), existing GraphQL queries. No new dependencies.

**Spec:** `docs/superpowers/specs/2026-12-22-work-dotwork-design.md`, sections "Deliverable tick rules", "Footer rendering and sync", "Agent-safe by construction", and "Steps" item 4. Depends on steps 2 and 3 (`2026-12-22-work-meta.md`, `2026-12-22-work-stubs.md`).

## Global Constraints

- Claude never commits or pushes git. Separately, no test or manual check may write to a real GitHub issue or PR. The first real push is the user's, through `work sync` on their terminal.
- GitHub is canonical. Sync owns only the text between its delimiters; everything else in a body is never modified.
- A conflict writes nothing in either direction and shows the diff.
- Without a terminal on stdin, sync never writes to GitHub. The global `-y` does not bypass the push confirmation.
- `tasks[]` is unaffected and is not rendered into footers.
- Go style per dotfiles `CLAUDE.md`. Tests: `cd cmd/work && go test -count=1 ./... && go vet ./...`.

## Review Focus

- A body edited on GitHub between sync's read and its write must not be overwritten: re-read immediately before writing and abort that URL if it changed. Test in Task 4.
- A footer hand-edited on GitHub to add or reword an item (structure change) must be reported as a conflict, never silently dropped or merged. Test in Task 3.
- A body containing two footer blocks, or an opening delimiter with no closing one, must be treated as a conflict for that URL, not rewritten. Test in Task 2.
- A job listed in `jobs` whose `.work/<job>.sh` is missing renders a visible `missing: .work/<job>.sh` line rather than failing the whole sync. Test in Task 1.
- Running `work sync` without a terminal must pull checked state and report pending pushes, and must make zero `edit` calls. Test in Task 4.
- A worktree linked to an issue stub must never push that issue's footer; only the stub does. Otherwise the worktree's checklist-less copy would erase the issue footer. Test in Task 4.

---

### Task 1: Render footers

**Files:**
- Create: `cmd/work/footer.go`
- Test: `cmd/work/footer_test.go`

**Interfaces:**
- Produces constants `footerOpen = "<!-- work:footer -->"` and `footerClose = "<!-- /work:footer -->"`.
- Produces: `func renderIssueFooter(iss Issue, dir string) string` and `func renderPRFooter(pr PR, closes []string, dir string) string`. `dir` is where `.work/<job>.sh` files are read from. `closes` holds issue references (`#4400`, or `owner/repo#4400` when cross-repo) for `Closes` lines. Both return `""` when there is nothing to render.
- Layout, exactly:

```
<!-- work:footer -->
### Deliverables
- [x] runbook page for the new probe
- [ ] https://github.com/getlantern/lantern-cloud/pull/4412

### Change
- [ ] retry probe three times before failing[^1]

### Deploy
- [ ] apply terraform to staging[^2]

  ```sh
  # staging-plan
  <contents of .work/staging-plan.sh, each line indented two spaces>
  ```

Closes #4400

[^1]: unit test covers the retry path
[^2]: curl staging/health returns 419
<!-- /work:footer -->
```

  Sections appear only when non-empty, in the order Deliverables, Change, Deploy. `closes <url>` deliverables render as `closes <url>` text. Footnotes number from 1 in render order. A missing job file renders `  missing: .work/<job>.sh` in place of its code block. `Closes` lines appear only in PR footers.

- [ ] **Step 1: Failing tests:** a golden string for the example above (write the two job files into a temp dir); an issue with only deliverables; a PR with nothing renders `""`; a missing job renders the `missing:` line.
- [ ] **Step 2: Run, see fail. Step 3: Implement. Step 4: Pass.**

### Task 2: Parse and splice footers

**Files:**
- Modify: `cmd/work/footer.go`
- Test: `cmd/work/footer_test.go`

**Interfaces:**
- Produces: `func extractFooter(body string) (footer string, found bool, err error)`: the text from `footerOpen` through `footerClose` inclusive. Two opening delimiters, or an opening without a closing one, is an error `malformed footer`.
- Produces: `func spliceFooter(body, footer string) (string, error)`: replaces the existing block, or appends `\n\n` plus the footer when none exists, or removes the block (and the blank lines before it) when `footer` is `""`. Text outside the block is byte-identical.
- Produces: `type checkState map[string]bool` keyed by `section + "\x00" + itemText` (item text with any `[^n]` marker stripped), and `func parseChecks(footer string) checkState`.
- Produces: `func footerShape(footer string) []string`: the ordered keys, used to detect structure changes.

- [ ] **Step 1: Failing tests:** round trip `parseChecks(render(x))` matches x's done flags; splice into a body with text before and after leaves that text unchanged; append to an empty body; remove a footer; malformed inputs return errors.
- [ ] **Step 2–4: Fail, implement, pass.**

### Task 3: Three-way merge of checked state

**Files:**
- Create: `cmd/work/footersync.go`
- Test: `cmd/work/footersync_test.go`

**Interfaces:**
- Produces: `type mergeResult struct { Local checkState; PushFooter bool; PullChanges []string; Conflict string }`.
- Produces: `func mergeChecks(base, local, remote string) mergeResult` over three rendered footers (base may be `""` for never-synced):
  - Remote absent and base empty: push local.
  - `footerShape(remote) != footerShape(local)`: if `footerShape(remote) == footerShape(base)` the structure change is local, so push; otherwise `Conflict` describes the differing items.
  - Same shape: per key, if only remote changed versus base, take remote; if only local changed, keep local; if both changed to different values, conflict on that key. `PushFooter` is true when the merged state differs from remote; `PullChanges` lists keys taken from remote.
- Produces: `func applyChecks(e *Issue or *PR, cs checkState)` as two functions, `applyIssueChecks(*Issue, checkState)` and `applyPRChecks(*PR, checkState)`, setting `Done` on matching items and deliverables.

- [ ] **Step 1: Failing table test** covering: first sync push; remote tick pulled; local tick pushed; both ticked same item (no conflict); opposite changes (conflict); remote added an item (conflict); local added an item (push).
- [ ] **Step 2–4: Fail, implement, pass.**

### Task 4: GitHub plumbing and `work sync` integration

**Files:**
- Modify: `cmd/work/footersync.go`, `cmd/work/github.go`, `cmd/work/sync.go`, `cmd/work/queries/pr-threads.graphql`
- Test: `cmd/work/footersync_test.go`

**Interfaces:**
- Produces: `type bodyStore interface { Body(url string) (string, error); SetBody(url, body string) error }` and `ghBodyStore` using `gh issue view|edit` or `gh pr view|edit` (`--json body`, `--body-file -`) chosen by URL shape.
- Base storage: `.work/sync/<sha1(url)[:12]>.md` holds the last agreed footer; written after a successful push or a clean pull.
- Ownership: an issue's footer is synced only from the dir that owns its checklist, which is the issue's stub when `stubDir(url)` holds a valid stub, else any plan holding that issue. A worktree whose `[[issue]]` entry points at an existing stub skips that issue entirely, because step 3's `linkStub` copies the issue without its checklists and syncing it would push an empty footer over the real one. PR footers are synced from the plan holding the PR.
- Produces: `func syncFooters(dir string, p *plan, store bodyStore, canPush bool, confirm func(summary string) bool) (footerReport, error)`. For each owned issue and each PR in `p` (PRs with a URL only): read body, extract footer, `mergeChecks`, apply pulled checks to `p`, collect pushes. If any pushes and `canPush`, show one summary (URL plus a unified diff of each footer) and call `confirm`; on yes, for each push re-read the body, abort that URL with a `changed on GitHub while syncing` note if it differs from the first read, else `SetBody(spliceFooter(…))` and write the base. Conflicts write nothing for that URL and are reported with the diff.
- Deliverable ticks: PR-URL and `closes` deliverables are set `Done` when the PR's state is `MERGED`. Add `state` to `pr-threads.graphql` and to `pr()`'s result so this needs no extra call per PR when the PR is already in the plan; otherwise one `pr()` lookup.
- `Closes` enforcement: for each `closes <pr>` deliverable whose PR is in this plan's `[[pr]]`, pass the issue reference into `renderPRFooter`'s `closes`.
- Drift: a PR reported by `closedByPullRequestsReferences` for an issue but absent from its deliverables is appended as `closes <url>` and reported. A listed `closes` PR that merged while the issue is still open is reported.
- Ready to close: when every `closes` PR is merged and all of that PR's `deploy` items are done, report `ready to close: <issue url>`; `work status` shows the same line.
- `runSync` calls `syncFooters` after the existing PR/issue refresh, with `canPush = stdinIsTerminal()` and `confirm` reading `[y/N]` via `confirmAlways`. Without a terminal it prints `footer push skipped: needs a terminal (N pending)`.

- [ ] **Step 1: Failing tests with a fake `bodyStore`:** first sync pushes after confirm; declined confirm writes nothing; `canPush=false` pulls ticks and makes zero `SetBody` calls; a body changed between read and write aborts that URL; a conflict writes nothing and reports; text outside the footer is preserved; a merged `closes` PR ticks its deliverable; ready-to-close is reported.
- [ ] **Step 2–4: Fail, implement, pass.**
- [ ] **Step 5: Manual check with the fake only.** Do not run against GitHub. Leave the first real `work sync` with footers to the user.

### Task 5: Docs and skills (orchestrator)

**Files:**
- Modify: `home/AGENTS.md`, `home/.claude/skills/work/SKILL.md`

- [ ] **Step 1:** Document the footer: what it renders, that GitHub is canonical, that ticks sync both ways, that pushes need a terminal, and that PR body drafts keep the footer block intact when rewritten with write-tech.
- [ ] **Step 2:** In the `work` skill, describe adding `change`/`deploy`/`deliverable` items through `work meta get | jq | work meta put`, then `work sync` for the user to push.

### Task 6: Single home per issue, `work push`, fast sync, and dropping legacy formats

Decided with the user after Tasks 1–5. Supersedes the ownership rule in Task 4.

**Single home.** An issue's checklist (`deliverable`, and issue-level `change`/`deploy`) lives only in its stub at `stubDir(url)`. A worktree's `[[issue]]` holds `url`, `title`, `closed`, `project` and nothing else.
- `validatePlan` (and so `work meta put`) refuses checklist content on an `[[issue]]` in any plan that is not that issue's stub, with `issue <url> checklist lives in its stub: work meta put -C <stubDir>`.
- When an issue needs a home and has no stub (a worktree's sync drift wants to append a `closes` deliverable, or a merge moves checklist content), create the stub with `newStub` and write there.
- A one-time fold, run by `work sync`: any worktree `[[issue]]` still carrying checklist content has it merged into the stub (created if missing; union by text, `Done` ORed) and removed from the worktree, after a `.trash` copy of the worktree's `.work/`.
- Footer sync handles issues only in stubs and PRs only in the plan holding the PR. Delete `ownsIssue` and the "pending from more than one plan" refusal. `Closes` refs and readiness read issues from their stubs.
- `work status` in a worktree prints each linked issue's checklist read from the stub, labelled `(stub <repo>:<num>)`.
- `work edit . --issue` opens the stub `meta.toml` of the current plan's first issue; error if none.

**Lost edits.** Every footer-pass write of a plan re-reads it first and applies only the pulled ticks and new drift entries onto the fresh copy, never writing the earlier in-memory plan.

**`work push`.** `work sync` (with or without `-a`, `-y`) never writes to GitHub and never prompts for it: it pulls ticks, records pending pushes, and ends with `N footer pushes pending: work push` when N > 0. New subcommand `work push [-a]` collects the same pushes, prints the combined summary (URL plus diff), requires a terminal (refuses with exit 1 otherwise; `-y` has no effect), asks `[y/N]`, and pushes with the re-read guard.

**Fast.** A footer target is skipped with zero GitHub calls when it has no checklist content locally and no stored base under `.work/sync/`. Remaining targets are collected concurrently (bounded, 8 at a time). The issue data needed for drift and open state reuses what the sync refresh pass already fetched for that URL instead of a second lookup; only issues not refreshed in this run are looked up.

**Drop legacy formats** (the user runs a one-shot binary built before this task for worktree `plan.toml` migration; task files in `~/w/t/` are abandoned):
- Delete `work migrate` (`migrate.go`, `migrate_test.go`, wiring), `legacyPlanFileName` reading in `planPathFor`/`planGlob`, the legacy single-file branch in `readPlan`/`writePlan` except where a test needs a non-meta path, and every read of task files (`trackedPlans` task scanning and ranking, `updatePlanStatus` legacy branch, `taskDir`, `defaultTaskDir`, the `[path] tasks` config key handling; leave the key parseable so old configs load).
- A worktree that still has only a `plan.toml` is reported by `work list`/`work validate` as `unmigrated: run the one-shot migrate` and is otherwise ignored, never read or written.

Tests: worktree issue checklist refused by `meta put`; the one-time fold (stub created, union, worktree cleared, trash copy); footer sync never reads an issue from a worktree; `work status` shows stub checklist; `edit --issue` path; lost-edit (plan modified between read and write keeps the modification); `work sync` makes zero `SetBody` calls and never calls confirm even on a terminal; `work push` refuses without a terminal and ignores `-y`; zero GitHub calls for a plan with no checklists and no base; concurrent collection produces the same report as sequential; legacy `plan.toml` worktree reported and untouched; no code path opens anything under the tasks dir.

### Task 7: Rebuild from GitHub, structure import, and remaining gaps

Approved by the user after Task 6.

**Structure import.** Parse a footer back into checklist items: per section, item text, done, confirmation (from its `[^work-N]` footnote), and job names (from each code block's `# <job>` first line). `mergeChecks` gains structure handling:
- No base, local list empty, remote footer present: import the remote list in full (pull), then write the base.
- Base present, remote shape changed, local shape equals the base shape: import the remote list (new items, rewording, removals, confirmations, job names), keeping local `done` only where the remote has no opinion; then write the base.
- Base present, local shape changed, remote shape equals the base: push local (as now).
- Both changed: conflict (as now).
Imports go into stubs for issues and into the plan holding the PR for PRs, through the same re-read-before-write path as pulled ticks.

**First read and fast path.** A target with no base is read once, even with an empty local list, so a fresh stub imports its footer. When GitHub has no footer either, write an empty base marker so the next sync can skip it with zero calls. The fast path becomes: skip when the local list is empty and the base exists and is empty.

**Restore jobs.** When an imported or existing item names a job whose `.work/<job>.sh` is missing, recreate it from the footer's code block: valid job name, content passes `checkSource` and has no footer markers, starts with `#!/usr/bin/env bash`, written with `O_EXCL` as a regular file with mode 0755, never over an existing path or symlink. Print `restored .work/<job>.sh from the footer; review with work run -n <job>`. A block that fails any check is reported and not written.

**Open PRs without worktrees.** `work sync -a` ends by listing the user's open authored PRs (one GraphQL call through a swappable function) whose URL is in no plan, as ready-to-run `work new <pr-url>` lines. It never creates them.

**Terminal typing in emitted rules.** `work agents --permissions` adds ask rules for `herdr pane run`, `herdr pane send-text`, `herdr pane send-keys`, `herdr agent prompt`, `herdr agent send-keys`, and `tmux send-keys`.

**Auto-close gate test.** Extract the auto-close loop so a test can drive it with fake results and a fake terminal check: without a terminal no worktree is removed and the warning names the count; with one, removal runs.

**`work run` reads jobs without following symlinks.** `runRun` reads the script through `readJob` (or the same `O_NOFOLLOW` plus regular-file check), so a symlinked job is refused before display.
