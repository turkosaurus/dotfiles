# Issue stubs Implementation Plan (spec step 3)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the `~/w/t/` task files with issue stubs at `~/w/<repo>/<num>/`, make sprint sync create stubs, show issues and every PR in the picker, and let a stub grow a worktree with `work .`.

**Architecture:** A stub is a plain directory `~/w/<repo>/<num>/` holding `.work/meta.toml` (step 2's format) with one `[[issue]]` whose number equals the directory name. `listWorktrees` already globs `~/w/*/*`; it learns to mark stubs (no git, numeric name, matching issue). The inventory stops reading `~/w/t/`. Everything that created or moved task files is replaced: sprint sync creates stubs, `work new <url>` creates stubs or PR worktrees, and removing a worktree with pending `tasks[]` folds them into the issue's stub or backs `.work/` up to `~/w/.trash/`. Existing task files are converted by `work migrate --tasks` and otherwise left untouched on disk.

**Tech Stack:** Go 1.25, go-arg, pterm, `gh` CLI for PR head lookup. No new dependencies.

**Spec:** `docs/superpowers/specs/2026-12-22-work-dotwork-design.md`, sections "Directory layout", "Stubs, sprint sync, and the picker", and "Steps" item 3. Depends on step 2 (`docs/superpowers/plans/2026-12-22-work-meta.md`): `metaPath`, `planPathFor`, `ensurePlanFile(dir, …)`, `planGlob`, the checklist types, and `work migrate`.

## Global Constraints

- Claude never commits or pushes.
- Nothing under `~/w` is deleted. Task files in `~/w/t/` stay on disk; `work` simply stops reading them after migration. Removed worktrees' `.work/` is folded into a stub or copied to `~/w/.trash/` before the worktree goes.
- Tests and manual checks use temp dirs and `WORK_CONFIG` only, never the real `~/w`.
- `[sprint]` config (`project_url`, `status_fields`, `assignees`) keeps selecting exactly the same board items.
- The picker keeps its four columns, truncation, coloring, and pterm filter.
- Go style per dotfiles `CLAUDE.md`. Tests: `cd cmd/work && go test -count=1 ./... && go vet ./...`.

## Review Focus

- A leftover non-git directory under `~/w/<repo>/` whose name is not an issue number (a removed worktree kept alive by `.claude/`) must not be shown as a stub. Test in Task 1.
- Sprint sync on a board item already tracked by a legacy task file must update that file, not create a duplicate stub, until `work migrate --tasks` runs. Test in Task 3.
- `work migrate --tasks` on a task whose issue already has a stub must merge `tasks[]` into the stub without duplicating entries, and must leave the task file byte-identical. Test in Task 5.
- Removing a worktree with pending `tasks[]` and no issue must leave a restorable copy under `~/w/.trash/` before `git worktree remove` runs. Test in Task 5.
- `~/w/.trash/` and any other dot-directory under `~/w` never appear in the picker. Test in Task 1.

---

### Task 1: Stub model and `work new <issue-url>`

**Files:**
- Create: `cmd/work/stub.go`
- Modify: `cmd/work/worktree.go` (`worktree` struct, `listWorktrees`)
- Modify: `cmd/work/new.go` (`runNew` dispatch)
- Test: `cmd/work/stub_test.go`

**Interfaces:**
- Produces: `worktree.Stub bool`, set in `listWorktrees` when the dir is not a git worktree, its base name is all digits, and `planPathFor(dir)` reads to a plan with an `[[issue]]` whose URL number equals that name. `listWorktrees` skips any `~/w/<x>/<y>` where `x` or `y` starts with `.`.
- Produces: `func stubDir(issueURL string) (string, error)`: `parseGHURL`, then `path.Join(defaultWorkDir, repo, strconv.Itoa(num))`. Errors on a URL that is not an issue.
- Produces: `func newStub(iss Issue, status statusKind, due time.Time) (plan, error)`: creates the dir, writes `metaPath(dir)` with `Title = iss.Title`, the given status and due, and `Issues = []Issue{iss}`. Returns `os.ErrExist` wrapped when the stub already exists, leaving it untouched.
- `runNew`: an `Arg` matching `https://github.com/<o>/<r>/issues/<n>` fetches the issue with the existing `issue(url)` for its title, creates the stub with status `open`, prints `stub <repo>:<num> <title>`, and `emitPath`s it. An existing stub just `emitPath`s it.

- [ ] **Step 1: Failing tests:** `stubDir` for an issue URL and an error for a PR URL; `newStub` writes the expected meta and refuses to overwrite; `listWorktrees` over a temp `defaultWorkDir` containing a git worktree, a valid stub `repo/4400`, a non-git leftover `repo/old-branch`, a non-git `repo/99` whose meta has issue 98, and `.trash/repo/x`: only the stub is `Stub: true`, `.trash` is absent.
- [ ] **Step 2: Run, see fail. Step 3: Implement. Step 4: Full suite passes.**

### Task 2: Picker and list rows

**Files:**
- Modify: `cmd/work/list.go` (`inventoryItem`, `loadInventory`, `row`, `worktreeRow`, `filterSpec` help text, `runList`)
- Modify: `cmd/work/wt.go` (`runPick`)
- Test: `cmd/work/list_test.go`

**Interfaces:**
- `loadInventory(showWT, showStubs bool)` no longer reads `~/w/t/`. Worktrees and stubs both come from `listWorktrees`; `showStubs` keeps `Stub` entries, `showWT` keeps the rest.
- A worktree with N `[[pr]]` entries yields N items, each carrying `PRIndex int` on `inventoryItem`; a worktree with no PR yields one item with `PRIndex = -1`. Stubs yield one item.
- Rows (name column): stub `<repo>:<num>  <slug>  <issue title>` (slug omitted when empty); worktree with PR `<repo>:<branch>  #<issue num>  <PR title>` (issue number from the first `[[issue]]`, omitted when none); worktree without PR `<repo>:<branch>  #<issue num>  <plan title>`. Icon column: a new `iconStub` for stubs, existing `iconWorktree` otherwise.
- `filterSpec`: `-t,--task` becomes help `only issue stubs`; `-b,--branch` stays `only worktree branches`. Flag letters unchanged.
- `runPick`: picking any item `emitPath`s its directory. The "open task in editor" branch is removed.

- [ ] **Step 1: Failing tests** on row rendering: a stub with slug, a worktree with two PRs (two rows, each with its own PR title, same path), a worktree with no PR.
- [ ] **Step 2: Run, see fail. Step 3: Implement. Step 4: Full suite passes**, and `inventoryItem.Task` is gone or unused by the picker path.

### Task 3: Sprint sync creates stubs

**Files:**
- Modify: `cmd/work/sprint.go` (`planSprint` create action, `trackedPlans`, `isTaskPath`)
- Test: `cmd/work/sprint_test.go`

**Interfaces:**
- The create action calls `newStub(Issue{URL, Title, Project{URL, Status}}, target, sprintEnd)` instead of `newTask`.
- `trackedPlans` scans `planGlob()` (worktrees and stubs) and, until migrated, the legacy task files, keyed by issue URL. When both a stub and a task file track a URL, the stub wins.
- Everything else in `planSprint` (status mapping, due drift, closed handling, blocked-by-tasks) is unchanged.

- [ ] **Step 1: Failing tests:** an untracked board item creates `~/w/<repo>/<num>/.work/meta.toml` with the project stamp and due; an item tracked only by a legacy task file updates that file and creates no stub; an item tracked by both updates the stub.
- [ ] **Step 2: Run, see fail. Step 3: Implement. Step 4: Full suite passes.**

### Task 4: `work new <pr-url>` and `work .` from a stub

**Files:**
- Modify: `cmd/work/new.go`, `cmd/work/config.go` (new key), `cmd/work/stub.go`
- Test: `cmd/work/stub_test.go`

**Interfaces:**
- Config: `[path] branch_prefix = ""` added to the struct and to `defaultConfigTemplate` with a comment (`prefix for branches made from a stub's slug, e.g. "jay-"; empty for none`). Existing configs without it keep working.
- `work new https://github.com/<o>/<r>/pull/<n>`: `gh pr view <url> --json headRefName,headRepositoryOwner,isCrossRepository`; refuse cross-repo PRs with a clear message; otherwise `git -C <repos>/<r> fetch origin <head>` and `git worktree add <defaultWorkDir>/<r>/<branchSlug(head)> <head>` (tracking `origin/<head>`), seed meta with the PR (`url`, `title`) via `ensurePlanFile`, `emitPath`. An existing worktree just `emitPath`s.
- `work .` (`newFromCurrent`) when cwd is a stub (no git, `Stub` rules from Task 1): pick the repo from `-r` if given, else the stub's recorded `meta.repo`, else a picker over repo names under `defaultWorkDir` that contain at least one git worktree. Require a slug: use `meta.slug`, else prompt `slug: ` on a terminal, else fail with `set a slug: work meta get | jq '.slug="x"' | work meta put`. Branch is `branch_prefix + slug`. Create it with the existing `newFromBranch(repo, branch)`, then add the stub's `[[issue]]` to the new worktree's meta and record `repo` and `slug` back in the stub's meta.
- Produces: `plan.Repo string` (`repo`, omitempty), recorded only on stubs.

- [ ] **Step 1: Failing tests** for the pure parts: branch naming from prefix and slug; the stub-detection guard on cwd; the meta updates on both sides after a successful branch (call the write helper directly with a fake worktree dir). The git and gh calls stay out of unit tests.
- [ ] **Step 2: Implement. Step 3: Full suite passes.**

### Task 5: Retire task files

**Files:**
- Modify: `cmd/work/migrate.go` (`--tasks`), `cmd/work/wt_ops.go` (rm and clean), `cmd/work/new.go` (title form), `cmd/work/set.go`, `cmd/work/merge.go`, `cmd/work/task.go` (`setupDirs`), `cmd/work/main.go`
- Delete: `cmd/work/promote.go` and its subcommand wiring
- Test: `cmd/work/migrate_test.go`, `cmd/work/wtops_test.go`

**Interfaces:**
- `work migrate --tasks [-n]`: for every task file under the configured tasks dir with status other than `closed` and at least one `[[issue]]`: create the stub for the first issue if missing (`newStub`), then merge the task's `tasks[]` (deduplicated by exact string), `slug`, and checklists into the stub's meta, and append the task's other issues. Print one line per task: `stub <repo>:<num> ← t/<status>/<n>.toml`, `skipped (closed)`, or `skipped (no issue): <title>`. Task files are not modified or removed.
- `work new "<title>"` (non-URL, non-`.`) prints `tasks are gone: open an issue, then work new <issue-url>` and exits 1.
- `setupDirs` stops creating the tasks dir tree and `.counter`. `promote` is removed. `set` and `merge` drop their task-file branches.
- Removing a worktree (`decideWorktreeRm` and `closeMergedWorktree`) with pending `tasks[]`: default option becomes `keep tasks in issue stub` when the plan has an `[[issue]]` (create stub if missing, merge `tasks[]` as above), else `back up to ~/w/.trash`, which copies the worktree's `.work/` to `~/w/.trash/<repo>/<branch>-<YYYYMMDD-HHMMSS>/` before removal. `close with tasks` and `cancel` stay.

- [ ] **Step 1: Failing tests:** migrate creates a stub from a task, merges into an existing stub without duplicating, skips closed and issue-less tasks, and leaves every task file byte-identical; worktree removal with tasks and an issue merges into the stub; without an issue the trash copy exists before removal (call the preserve helper directly).
- [ ] **Step 2: Implement. Step 3: Full suite passes**; `grep -n 'newTask\|nextTaskNum\|moveTask\|promote' cmd/work/*.go` shows only migrate's read of legacy task files.
- [ ] **Step 4: Manual check on scratch data** under `$TMPDIR` with `WORK_CONFIG`: a legacy task with an issue, a worktree-free stub, `work migrate --tasks -n`, `work migrate --tasks`, `work list`, `work list -t`.
