# work: instructions for agents

`work` tracks org work: GitHub issues and the worktrees and PRs that deliver them. Everything lives under `~/w`. Read this before touching a plan or a job. `work agents` prints it again at any time.

## Layout

- **Issue stub** `~/w/<repo>/<num>/`: a plain directory for one issue. Created by `work sync` for assigned sprint issues, or by `work new <issue-url>`.
- **Worktree** `~/w/<repo>/<branch>/`: a git worktree. Created by `work new <pr-url>`, by `work new -b <branch>`, or by `work .` inside a stub, which branches from the stub's `slug`.

Each has a `.work/` directory:

- `meta.toml`: the plan. Title, status, due, slug, `[[issue]]`, `[[pr]]`, and their checklists.
- `review.toml`: incoming review comments, `[[pr.comment]]`, written by `work sync`.
- `<job>.sh`, `<job>.log`, `lib.sh`, `template.sh`: jobs (see Jobs).

`plan.md` next to `.work/` is a human scratchpad. `work` never touches it; neither do you unless asked.

`work agents --permissions` prints the Claude Code permission rules that match these instructions.

## Checklists

There is no private to-do list. The only to-dos are checklists, and each one renders as a footer on its GitHub issue or PR, so write them for the team to read.

- `[[issue]].deliverable`: what the issue promises. Plain text (ticked by hand), a PR URL (ticked when it merges), or `closes <PR URL>` (the final PR; adds `Closes #N` to that PR).
- `change`: steps that make the change. On a PR, or on an issue with no PR.
- `deploy`: steps after merge. Same placement.

`change` and `deploy` items have `action`, `confirmation` (how a human verifies it), `jobs` (names of `.work/<job>.sh` scripts), and `done`.

Rules, enforced by `work meta put`:

- An issue's checklist lives only in its stub. A worktree's `[[issue]]` is a reference (url, title, closed); put checklist edits in the stub with `-C <stub-dir>`.
- Item text is one line, unique within its section, with no trailing `[^...]` and no `<!-- work:footer -->` markers. Put detail in the issue or PR body.
- Job names match `^[A-Za-z0-9][A-Za-z0-9._-]*$`.

## Reading and editing plans

```bash
work status                  # the plan here, with the stub's checklist
work list                    # every stub and worktree, one row per PR
work meta get                # the plan here as JSON
work meta get -C <dir>       # another plan
work meta schema             # JSON schema of a plan
work validate -a             # parse-check every plan
```

Edit only through `work meta get | jq '<edit>' | work meta put`. `put` validates the whole plan, rejects unknown fields, writes nothing on error, keeps review comments the payload omits, and refuses to drop a PR that has comments. It prints receipts:

```
target=issue[0].deliverable[1]
action=add
status=ok
```

On error it prints `status=error` and `reason=`; fix the payload and retry. Never edit `.work/*.toml` with an editor, `sed`, or `yq`.

```bash
# a deliverable on an issue
work meta get -C ~/w/engineering/4400 \
  | jq '.issue[0].deliverable += [{"text": "runbook page"}]' \
  | work meta put -C ~/w/engineering/4400

# a deploy step with a job, on the PR here
work meta get | jq '.pr[0].deploy += [{
    "action": "apply terraform to staging",
    "confirmation": "curl staging/health returns 419",
    "jobs": ["staging-apply"]}]' | work meta put

# reply to a review comment by thread ID
work meta get | jq --arg t T_ABC1 --arg r 'added nil check' '
    (.pr[].comment[]? | select(.thread == $t)) |= (.reply = $r | .status = "pending")' \
  | work meta put
```

Multi-line values exist only in review comments (`comment`, `plan`, `reply`) and `slack.body`. Hand-wrap them at 70 characters, first line at most 40, with the newlines in the JSON string.

Review comment status: `open` (synced, no plan yet), `pending` (plan and reply drafted, the user may dissent), `done` (fixed or confirmed, reply final).

## Syncing with GitHub

`work sync -ay` fetches everything from GitHub: PRs, issues, review comments, sprint stubs, and ticks made on GitHub. It never writes to GitHub. When local checklist changes are waiting it prints a warning such as `--yes cannot approve github updates (2 pending)`; tell the user to run `work sync` on their terminal, which shows the diff and asks before writing. Never try to answer that prompt. Worktrees whose PR merged are removed only when the user syncs on a terminal; from your shell they are left in place with a `non-tty prohibited from removing worktrees` warning, which is expected.

GitHub's footer is the record. When a footer was changed on GitHub and the local checklist was not, sync imports GitHub's list (items, confirmations, and job names); a plan with no checklist that was never synced takes the footer GitHub has. A change on both sides is a conflict, reported with the diff, and nothing is written for that URL. A footer that newly links a job without showing its script, or whose script differs from `.work/<job>.sh` here, is refused as a conflict. When an item names a job whose script is missing, only the user can restore it from the footer: `work sync` on a terminal shows each script and asks. From your shell sync warns `non-tty prohibited from restoring job scripts` and writes nothing; tell the user to run `work sync`. An import that newly links a job is undone until its script is restored, so the plan never names a job it does not have. After a restore, read the script with `work run -n <job>` before handing it off.

`work sync -a` ends by listing your open PRs that no plan holds, as `work new <pr-url>` lines. It never creates them; mention them to the user rather than running them.

## Jobs

Anything that changes state outside the repo (deploys, migrations, bulk API calls, posting replies) is a job you write and the user runs. You never run it.

1. Run `work run` once in the plan's directory to create `.work/` with `lib.sh` and `template.sh`.
2. Copy `.work/template.sh` to `.work/<job>.sh` and keep its shape: `#!/usr/bin/env bash` first, then the `source "${WORK_LIB:?...}"` line, which supplies `info`, `warn`, `err`, `debug`, and `fail`. Do not redefine them.
3. One job does one thing and is self-contained: it does not source or run other files in `.work/`. Use `info`/`warn` for progress and `cmd || fail "why"` for failures. No `set -e`, no `set -o pipefail`. Write escapes as `$'\e'` text, never raw control bytes. No secrets in the script: read them from the environment or vault at run time, because job scripts are shown in public footers.
4. Narrate as it happens, so the user can follow along live:
   - Announce each step before it runs (`info "rotating the db password"`), then report how it went.
   - Give every wait its bound up front (`info "waiting up to 15 min for superset to be stable"`) and report progress inside the loop, at least once a minute (`info "waiting for superset: 180s of 900s"`). A silent poll looks like a hang.
   - Silence a command's own output (`>/dev/null`, `2>/dev/null`) only when it would show a secret; otherwise let its progress through.
   - The template shows each of these.
5. Check it with `work run -n <job>` (syntax, shellcheck, and the exact text the user will see), then hand off: tell the user `work run <job>`.
6. Afterwards read `.work/<job>.log`. A last line `reject: <reason>` means fix and hand off again; otherwise the log holds the output.

The `Run? [y/N]` prompt is the consent. Do not add `LIVE`, `DRY_RUN`, or `--yes` gates that make `y` a no-op; to preview a payload, print it with `info` and send in the same run, or write a separate preview job.

## Never

Plan files change only through work, by these instructions; `work agents --permissions` does not enforce it. Footers are re-validated before any GitHub update, so a bad plan edit is refused there rather than published.

- Run `work run <job>` without `-n`, or answer any `work` prompt.
- Fake a terminal (`script`, `expect`, `unbuffer`, or typing into another pane or agent with `tmux` or `herdr`) to get past a prompt.
- Edit `.work/*.toml` except through `work meta put`, or edit the footer block in a GitHub body.
- Create issues, PRs, or stubs unless the user asked; suggest the command instead.
