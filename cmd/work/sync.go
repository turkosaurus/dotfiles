package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/pterm/pterm"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/footersync"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/gh"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/tty"
)

// runSprintOnly is the fallback for `work sync` invoked from a directory
// outside any managed worktree. It skips the worktree sync leg (there's
// nothing to sync) and just runs the sprint fetch + reconcile, so a
// resync works without having to cd back to a branch.
func runSprintOnly(dryRun bool) error {
	spinner, _ := pterm.DefaultSpinner.WithText("syncing sprint").Start()
	sprintRes := fetchSprint(nil)
	sprintOut, sprintActions, serr := planSprint(sprintRes, dryRun)
	stopSprintSpinner(spinner, sprintRes, serr)
	sprintOut.flushLines()
	if serr != nil {
		return serr
	}
	sprintFailed := applySprintChanges(sprintRes, &sprintOut, sprintActions, dryRun)
	warnIfBroken()
	if sprintFailed > 0 {
		return fmt.Errorf("sprint: %d apply(s) failed", sprintFailed)
	}
	return nil
}

// runSync is `work sync`: fetch from GitHub, then offer the pending
// footer updates (see footersync.Syncer.Offer). When it cannot ask (no terminal, or
// --yes) it warns, writes nothing to GitHub, and still succeeds.
func runSync(c *syncCmd) error {
	syncErrors = 0
	pushes, err := fetch(c.All, c.DryRun)
	rep, uerr := footerSyncer(os.Stdout).Offer(footersync.Live(pushes), tty.Stdin(), confirmYes)
	printFooterReport(os.Stdout, rep)
	if uerr != nil {
		printSyncError(os.Stdout, "%v", uerr)
	}
	if err == nil && syncErrors > 0 {
		return errPrinted
	}
	return err
}

// syncErrors counts the per-item failures a sync printed as ERROR while
// carrying on with the rest, so runSync can still exit non-zero.
var syncErrors int

// printSyncError prints one per-item failure as ERROR and counts it.
func printSyncError(w io.Writer, format string, args ...any) {
	syncErrors++
	pterm.Error.WithWriter(w).Printfln(format, args...)
}

// fetch refreshes the current worktree or stub, or with all every one,
// from GitHub, and returns the GitHub updates its footer pass left
// pending. dryRun writes nothing.
func fetch(all, dryRun bool) ([]footersync.Push, error) {
	var pushes []footersync.Push
	var err error
	if all {
		err = fetchAll(dryRun, &pushes)
	} else {
		err = fetchOne(dryRun, &pushes)
	}
	return pushes, err
}

// fetchOne is fetch for the worktree or stub holding cwd.
func fetchOne(dryRun bool, pushes *[]footersync.Push) error {

	// Single-sync uses the managed worktree containing cwd (~/w/<repo>/<branch>),
	// not `git rev-parse --show-toplevel` (which would land at an arbitrary
	// git root outside ~/w). When cwd isn't inside a managed worktree we
	// still want sprint sync to run, so degrade to
	// "sprint-only" instead of erroring out.
	wt, wtErr := currentWorktree()
	if wtErr != nil {
		log.Debug("not inside a worktree; skipping worktree sync", log.Args("err", wtErr))
		return runSprintOnly(dryRun)
	}
	// An issue stub has no git to sync; it holds its issue's footer.
	if wt.Stub {
		if !dryRun {
			ps, rep, err := footerSyncer(os.Stdout).Fetch([]string{wt.Path}, nil)
			printFooterReport(os.Stdout, rep)
			if err != nil {
				printSyncError(os.Stdout, "footers %s: %v", wt, err)
			}
			*pushes = append(*pushes, ps...)
		}
		return runSprintOnly(dryRun)
	}

	planPath := plan.PathFor(wt.Path)
	if _, err := os.Stat(planPath); dryRun && os.IsNotExist(err) &&
		!plan.IsUnmigrated(wt.Path) {
		pterm.Info.Printfln("would seed .work/meta.toml in %s", wt)
		return runSprintOnly(dryRun)
	}
	created, err := ensurePlanFile(wt.Path, wt.Branch)
	switch {
	case err != nil:
		return fmt.Errorf("sync: %w", err)
	case created:
		pterm.Success.Printfln("seeded %s", wt)
		fallthrough
	default:
		if _, err := plan.Read(planPath); err != nil {
			skip, herr := handleBrokenPlan(planPath, wt.String(), err)
			if herr != nil {
				return herr
			}
			if skip {
				return nil
			}
		}
	}

	// Both the worktree sync and the sprint fetch share one MultiPrinter
	// so their spinners render in distinct rows (no cursor collisions).
	// Sprint fetch runs concurrently with syncRoot; reconcile still waits
	// for syncRoot + auto-close so trackedPlans reads a consistent view.
	multi := pterm.DefaultMultiPrinter
	if _, err := multi.Start(); err != nil {
		log.Debug("multi.Start", log.Args("err", err))
	}
	sprintSpinner, _ := pterm.DefaultSpinner.
		WithText("syncing sprint").
		WithWriter(multi.NewWriter()).
		Start()
	wtSpinner, _ := pterm.DefaultSpinner.
		WithText(fmt.Sprintf("syncing %s", wt)).
		WithWriter(multi.NewWriter()).
		Start()

	sprintCh := make(chan sprintFetchResult, 1)
	go func() { sprintCh <- fetchSprint(nil) }()

	res := syncRoot(wt.Path, dryRun)
	verb := "updated"
	if dryRun {
		verb = "would update"
	}
	switch {
	case res.err != nil:
		wtSpinner.Fail(fmt.Sprintf("error %s: %v", wt, res.err))
	case !res.changed:
		wtSpinner.Info(fmt.Sprintf("%s up to date", wt))
	case dryRun:
		// Proposed change → INFO. The verb already carries the tense.
		wtSpinner.Info(fmt.Sprintf("%s %s (%s)", verb, wt, orNote(res.note)))
	default:
		wtSpinner.Success(fmt.Sprintf("%s %s (%s)", verb, wt, orNote(res.note)))
	}

	sprintRes := <-sprintCh
	// The sprint plan runs after footers and auto-close, so no plan error
	// is known yet.
	stopSprintSpinner(sprintSpinner, sprintRes, nil)
	if _, err := multi.Stop(); err != nil {
		log.Debug("multi.Stop", log.Args("err", err))
	}

	// Footers fetch after the PR/issue refresh and before auto-close,
	// with the spinners stopped. Ticks are pulled; GitHub updates are
	// offered once the fetch is done.
	if !dryRun && res.err == nil {
		ps, rep, err := footerSyncer(os.Stdout).Fetch([]string{wt.Path}, res.issues)
		printFooterReport(os.Stdout, rep)
		if err != nil {
			printSyncError(os.Stdout, "footers %s: %v", wt, err)
		}
		*pushes = append(*pushes, ps...)
	}

	// Auto-close the worktree when its PR reached a terminal state.
	// Skipped in dry-run so `-n` is genuinely read-only. Done before
	// planSprint so trackedPlans sees a consistent view.
	if res.autoClose && !dryRun {
		printAutoClose(os.Stdout, autoCloseWorktrees(os.Stdout,
			[]autoCloseCandidate{{wt, res.closeReason}},
			autoCloseAllowed, autoCloseConfirm, closeMergedWorktree))
	}

	sprintOut, sprintActions, serr := planSprint(sprintRes, dryRun)
	if serr != nil {
		pterm.Error.Println("sprint plan failed")
	}
	sprintOut.flushLines()
	if serr != nil {
		return serr
	}

	sprintFailed := applySprintChanges(sprintRes, &sprintOut, sprintActions, dryRun)

	warnIfBroken()
	switch {
	case res.err != nil && sprintFailed > 0:
		return fmt.Errorf("worktree error + %d sprint apply(s) failed", sprintFailed)
	case res.err != nil:
		return errPrinted
	case sprintFailed > 0:
		return fmt.Errorf("sprint: %d apply(s) failed", sprintFailed)
	}
	return nil
}

// stopSprintSpinner ends the sprint spinner with the outcome of the fetch
// and, when serr is set, of the sprint plan. A disabled sprint just stops.
func stopSprintSpinner(sp *pterm.SpinnerPrinter, res sprintFetchResult, serr error) {
	switch {
	case res.err != nil:
		sp.Fail("sprint fetch failed")
	case serr != nil:
		sp.Fail("sprint plan failed")
	case res.disabled:
		if err := sp.Stop(); err != nil {
			log.Debug("sprintSpinner.Stop", log.Args("err", err))
		}
	default:
		sp.Info(fmt.Sprintf("sprint: %d project items fetched", len(res.items)))
	}
}

// applySprintChanges shows the sprint table when there are user-facing
// actions and, unless dryRun, applies them. Silent stamp writes are
// auto-applied without counting toward the confirm, so the user only
// decides about real status changes and creates. It returns the number
// of failed applies.
func applySprintChanges(res sprintFetchResult, out *sprintOutput, actions []sprintAction,
	dryRun bool) int {
	if res.disabled {
		return 0
	}
	loud := countUserFacingActions(actions)
	if loud > 0 {
		out.renderTable()
	}
	if dryRun {
		return 0
	}
	failed := applySilentSprint(actions, out)
	switch {
	case loud == 0:
		// silent stamps already applied above
	case !confirm(fmt.Sprintf("apply %d sprint change(s)?", loud)):
		pterm.Info.Println("sprint sync cancelled")
	default:
		preApply := len(out.lines)
		failed += applySprint(loudSprintActions(actions), out)
		for _, l := range out.lines[preApply:] {
			fmt.Print(l)
		}
		if failed == 0 {
			pterm.Success.Printfln("applied %d sprint change(s)", loud)
		}
	}
	return failed
}

// reportWorktreeSync prints a single line describing what happened to one
// worktree's .work/meta.toml — but only when there's something worth surfacing.
// No-ops go to the debug log so `-v` still shows them; the default view
// stays focused on real (or would-be) mutations and errors.
//
// Shape matches sprint reconcile lines:
//
//	{would update|updated} <name> (<detail>)
func reportWorktreeSync(name string, changed bool, note string, err error, dryRun bool) {
	verb := "updated"
	if dryRun {
		verb = "would update"
	}
	switch {
	case err != nil:
		pterm.Error.Printfln("%s %s (error: %v)", verb, name, err)
	case !changed:
		log.Debug("worktree sync no-op", log.Args("name", name))
	case dryRun:
		// Proposed change (dry-run) → INFO. The verb ("would update")
		// already conveys the tense; WARN would misfile as an anomaly.
		pterm.Info.Printfln("%s %s (%s)", verb, name, orNote(note))
	default:
		// Actualized change (write happened) → OK / SUCCESS.
		pterm.Success.Printfln("%s %s (%s)", verb, name, orNote(note))
	}
}

// orNote returns note when non-empty, else "updated" as a fallback detail
// (rare: change was structural but diffPlans couldn't summarize).
func orNote(note string) string {
	if note == "" {
		return "updated"
	}
	return note
}

// handleBrokenPlan prompts [e]dit / [s]kip / [q]uit when the plan at
// planPath fails to parse. Returns (skip, err): skip=true means the caller
// should return nil (don't touch this plan); err != nil is a fatal abort.
func handleBrokenPlan(planPath, displayName string, parseErr error) (bool, error) {
	if !tty.Stdin() {
		return false, parseErr
	}
	rdr := bufio.NewReader(os.Stdin)
	for {
		pterm.Error.Printfln("plan for %s won't parse: %v", displayName, parseErr)
		fmt.Fprint(os.Stderr, "[e]dit / [s]kip / [q]uit: ")
		line, err := rdr.ReadString('\n')
		if err != nil {
			return false, fmt.Errorf("read prompt: %w", err)
		}
		switch strings.TrimSpace(strings.ToLower(line)) {
		case "e":
			// Open the file that failed: review.toml when it broke.
			if err := openInEditor(plan.FailedFile(parseErr, planPath)); err != nil {
				return false, err
			}
			if _, err := plan.Read(planPath); err == nil {
				return false, nil // fixed
			} else {
				parseErr = err // loop with fresh error
			}
		case "s":
			return true, nil
		case "q":
			return false, fmt.Errorf("aborted: %w", parseErr)
		default:
			pterm.Warning.Println("please answer e, s, or q")
		}
	}
}

// fetchAll is fetch for every worktree and stub under ~/w.
func fetchAll(dryRun bool, pushes *[]footersync.Push) error {
	// Scan every worktree, not just those with an existing .work/meta.toml.
	wts, err := listWorktrees()
	if err != nil {
		return fmt.Errorf("list worktrees: %w", err)
	}
	if len(wts) == 0 {
		pterm.Info.Printfln("no worktrees under %s", defaultWorkDir)
		return nil
	}

	// Stale dirs (checkout removed; leftover plan files or .claude kept
	// the dir alive) can't be seeded or synced — report and skip so one
	// husk doesn't fail every run.
	live := wts[:0]
	var stubs []string
	var unmigrated int
	for _, wt := range wts {
		// Issue stubs have no git by design: not husks, no PR to refresh.
		// Their footers sync below with everyone else's.
		if wt.Stub {
			stubs = append(stubs, wt.Path)
			continue
		}
		if wt.Unmigrated {
			unmigrated++
			continue
		}
		if !isGitWorktree(wt.Path) {
			// Checklist items in the husk's plan must survive the rm -rf
			// the warning below suggests.
			if dryRun {
				if staleNeedsBackup(wt) {
					pterm.Info.Printfln("would back up plan files from %s", wt)
				}
			} else if trashed, err := preserveStale(wt); err != nil {
				pterm.Warning.Printfln("back up %s: %v", wt, err)
			} else {
				reportPreserved(trashed)
			}
			pterm.Warning.Printfln("skipping %s: not a git worktree (stale dir? rm -rf %s)",
				wt, wt.Path)
			continue
		}
		live = append(live, wt)
	}
	if unmigrated > 0 {
		pterm.Warning.Printfln("skipping %s: %v (work validate -a lists them)",
			plural(unmigrated, "worktree"), plan.ErrUnmigrated)
	}
	wts = live
	if len(wts) == 0 {
		pterm.Info.Printfln("no live worktrees under %s", defaultWorkDir)
		return nil
	}

	// Bucket: which need seeding?
	var missing []worktree
	for _, wt := range wts {
		if _, err := os.Stat(plan.PathFor(wt.Path)); os.IsNotExist(err) {
			missing = append(missing, wt)
		}
	}

	// A dry run reports the plans it would seed and leaves those worktrees
	// out of the fetch, since there is no plan to refresh.
	unseeded := map[string]bool{}
	for _, wt := range missing {
		if dryRun {
			pterm.Info.Printfln("would seed .work/meta.toml in %s", wt)
			unseeded[wt.Path] = true
			continue
		}
		if err := seedPlan(wt.Path, wt.Branch); err != nil {
			pterm.Warning.Printfln("seed %s: %v", wt, err)
			continue
		}
		pterm.Success.Printfln("seeded .work/meta.toml in %s", wt)
	}
	if len(unseeded) > 0 {
		wts = slices.DeleteFunc(wts, func(wt worktree) bool { return unseeded[wt.Path] })
	}

	// Two-bar layout via MultiPrinter so the worktree fetch and the sprint
	// fetch progress side-by-side without stepping on each other. Sprint is
	// a 2-tick bar: 1/2 after fetch completes (network), 2/2 after
	// reconcile completes (disk writes). All per-item output is buffered
	// and printed after both bars stop.
	multi := pterm.DefaultMultiPrinter
	if _, err := multi.Start(); err != nil {
		log.Debug("multi.Start", log.Args("err", err))
	}

	// Sprint spinner first (top of the stacked MultiPrinter area), then the
	// worktree progress bar below. WithRemoveWhenDone drops the bar frame
	// on Stop so we can print an OK line in its place.
	sprintSpinner, _ := pterm.DefaultSpinner.
		WithText("syncing sprint").
		WithWriter(multi.NewWriter()).
		Start()
	wtWriter := multi.NewWriter()
	wtBar, _ := pterm.DefaultProgressbar.
		WithTotal(len(wts)).
		WithTitle("worktrees").
		WithWriter(wtWriter).
		WithRemoveWhenDone(true).
		Start()

	sprintCh := make(chan sprintFetchResult, 1)
	go func() { sprintCh <- fetchSprint(nil) }()

	type result struct {
		wt  worktree
		out syncOutcome
	}
	results := make([]result, len(wts))
	var wg sync.WaitGroup
	for i, wt := range wts {
		wg.Add(1)
		go func(i int, wt worktree) {
			defer wg.Done()
			defer wtBar.Increment()
			results[i] = result{wt, syncRoot(wt.Path, dryRun)}
		}(i, wt)
	}
	wg.Wait()
	if _, err := wtBar.Stop(); err != nil {
		log.Debug("wtBar.Stop", log.Args("err", err))
	}
	// Bar removed itself (WithRemoveWhenDone); print an OK line into the
	// same MultiPrinter area so the "worktrees: N synced" line appears in
	// the row the bar previously occupied.
	pterm.Info.WithWriter(wtWriter).Printfln("worktrees: %d fetched", len(wts))

	// Plan-only pass — no side effects. Actions are queued for later.
	sprintRes := <-sprintCh
	sprintOut, sprintActions, serr := planSprint(sprintRes, dryRun)
	stopSprintSpinner(sprintSpinner, sprintRes, serr)
	if _, err := multi.Stop(); err != nil {
		log.Debug("multi.Stop", log.Args("err", err))
	}

	// Now bars are down; flush all buffered output.
	failed := 0
	for _, r := range results {
		reportWorktreeSync(r.wt.String(), r.out.changed, r.out.note, r.out.err, dryRun)
		if r.out.err != nil {
			failed++
		}
	}
	// Footers for every refreshed plan and every stub: ticks are pulled;
	// GitHub updates are offered once the fetch is done. Before auto-close so
	// merged PRs' ticks land first.
	if !dryRun {
		dirs := slices.Clone(stubs)
		fetched := map[string]footersync.Fetched{}
		for _, r := range results {
			if r.out.err == nil {
				dirs = append(dirs, r.wt.Path)
				maps.Copy(fetched, r.out.issues)
			}
		}
		ps, rep, err := footerSyncer(os.Stdout).Fetch(dirs, fetched)
		printFooterReport(os.Stdout, rep)
		if err != nil {
			printSyncError(os.Stdout, "%v", err)
		}
		*pushes = append(*pushes, ps...)
	}

	// Sequential auto-close pass: git worktree operations don't parallel
	// well and the tool's cwd may live in one of the removed dirs.
	if !dryRun {
		var cands []autoCloseCandidate
		for _, r := range results {
			if r.out.autoClose {
				cands = append(cands, autoCloseCandidate{r.wt, r.out.closeReason})
			}
		}
		printAutoClose(os.Stdout, autoCloseWorktrees(os.Stdout, cands,
			autoCloseAllowed, autoCloseConfirm, closeMergedWorktree))
	}
	sprintOut.flushLines()
	if serr != nil {
		return serr
	}
	sprintFailed := applySprintChanges(sprintRes, &sprintOut, sprintActions, dryRun)
	warnIfBroken()
	reportUntrackedPRs(os.Stdout)
	switch {
	case failed > 0 && sprintFailed > 0:
		return fmt.Errorf("%d worktree(s) + %d sprint apply(s) failed", failed, sprintFailed)
	case failed > 0:
		return fmt.Errorf("%d of %d plans failed", failed, len(wts))
	case sprintFailed > 0:
		return fmt.Errorf("sprint: %d apply(s) failed", sprintFailed)
	}
	return nil
}

// seedPlan creates a minimal .work/meta.toml in worktree dir with
// title = branch. It refuses when review.toml exists without meta.toml,
// since writing the seed would delete review.toml and its comments.
func seedPlan(dir, branch string) error {
	review := plan.ReviewPath(plan.MetaPath(dir))
	if _, err := os.Stat(review); err == nil {
		return fmt.Errorf("%s exists without %s; restore meta.toml or move review.toml aside",
			review, plan.MetaFile)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("stat %s: %w", review, err)
	}
	p := plan.New(branch)
	p.Path = plan.MetaPath(dir)
	return plan.Write(p)
}

// ensurePlanFile seeds a .work/meta.toml in worktree dir when it has none.
// Returns (created=true) when a new file was seeded, (created=false) when
// one already existed. A dir with only a legacy plan.toml is refused with
// plan.ErrUnmigrated, so an empty meta.toml never shadows its data. branch is
// passed to seedPlan.
func ensurePlanFile(dir, branch string) (bool, error) {
	if plan.IsUnmigrated(dir) {
		return false, fmt.Errorf("%s: %w", dir, plan.ErrUnmigrated)
	}
	planPath := plan.PathFor(dir)
	if _, err := os.Stat(planPath); err == nil {
		return false, nil
	} else if !os.IsNotExist(err) {
		return false, fmt.Errorf("stat %s: %w", planPath, err)
	}
	if err := seedPlan(dir, branch); err != nil {
		return false, err
	}
	return true, nil
}

// syncOutcome carries syncRoot's result. autoClose is set when the fresh
// fetch shows a PR that just reached a terminal state (MERGED or CLOSED)
// and the local plan wasn't already closed. closeReason carries the
// terminal state ("merged" / "closed") for the cleanup log line.
type syncOutcome struct {
	changed     bool
	note        string
	autoClose   bool
	closeReason string
	issues      map[string]footersync.Fetched // fetched issues, for the footer pass
	err         error
}

// syncRoot performs the sync for a single worktree root. Caller must ensure
// .work/meta.toml exists. `changed` reflects whether content would differ so the
// caller can label the line "would update". `autoClose` reports the merged-
// PR transition; the caller handles the worktree removal and backup.
//
// dryRun=true suppresses the actual write. autoClose still reports true so
// the caller can preview the intended cleanup.
func syncRoot(root string, dryRun bool) syncOutcome {
	branch, err := currentBranch(root)
	if err != nil {
		return syncOutcome{err: fmt.Errorf("branch: %w", err)}
	}
	owner, repo, err := originOwnerRepo(root)
	if err != nil {
		return syncOutcome{err: fmt.Errorf("remote: %w", err)}
	}
	log.Debug("repo state", log.Args(
		"owner", owner,
		"repo", repo,
		"branch", branch,
		"root", root,
	))

	// Read without the lock: it only names the issues to fetch. The
	// GitHub calls can be slow, and a put meanwhile must not time out.
	planPath := plan.PathFor(root)
	p, err := plan.Read(planPath)
	if err != nil {
		return syncOutcome{err: fmt.Errorf("read plan: %w", err)}
	}
	f, err := fetchRoot(root, owner, repo, branch, p)
	if err != nil {
		return syncOutcome{err: err}
	}
	if !dryRun {
		unlock, err := plan.Lock(root)
		if err != nil {
			return syncOutcome{err: err}
		}
		defer func() {
			if err := unlock(); err != nil {
				pterm.Warning.Printfln("%v", err)
			}
		}()
	}
	// Re-read so edits made during the fetch survive the write.
	p, err = plan.Read(planPath)
	if err != nil {
		return syncOutcome{err: fmt.Errorf("read plan: %w", err)}
	}
	beforeBytes, err := toml.Marshal(p)
	if err != nil {
		return syncOutcome{err: fmt.Errorf("marshal before: %w", err)}
	}
	var before plan.Plan
	if err := toml.Unmarshal(beforeBytes, &before); err != nil {
		return syncOutcome{err: fmt.Errorf("clone plan: %w", err)}
	}
	closeReason := f.apply(&p)
	afterBytes, err := toml.Marshal(p)
	if err != nil {
		return syncOutcome{err: fmt.Errorf("marshal after: %w", err)}
	}
	if bytes.Equal(beforeBytes, afterBytes) {
		return syncOutcome{issues: f.issues} // no-op
	}
	out := syncOutcome{changed: true, note: diffPlans(before, p, f.prURL()),
		autoClose: closeReason != "", closeReason: closeReason, issues: f.issues}
	if dryRun {
		return out
	}
	if err := plan.Write(p); err != nil {
		return syncOutcome{err: fmt.Errorf("write plan: %w", err)}
	}
	return out
}

// issueLookup and prLookup fetch an issue or PR from GitHub. Tests swap
// them for fakes.
var (
	issueLookup = gh.Issue
	prLookup    = gh.PR
)

// footerSyncer wires the footer pass of `work sync` to GitHub, the
// terminal, and the checklist fold. Pending pushes are summarized on w.
func footerSyncer(w io.Writer) footersync.Syncer {
	return footersync.Syncer{
		Issue: issueLookup,
		PR:    prLookup,
		Fold:  foldChecklists,
		Confirm: func(summary string) bool {
			fmt.Fprint(w, summary)
			return confirmAlways("push these footers to GitHub?")
		},
	}
}

// printFooterReport writes one line per footer outcome, then why any
// pushes were held back. Every line holds text from GitHub or a plan,
// so it is escaped (see tty.Escape).
func printFooterReport(w io.Writer, rep footersync.Report) {
	for _, o := range rep.Outcomes {
		line := tty.Escape(footerLine(o))
		switch o.Kind {
		case footersync.Conflict, footersync.Aborted, footersync.Failed:
			printSyncError(w, "%s", line)
		case footersync.Drift, footersync.MergedOpen:
			pterm.Warning.WithWriter(w).Println(line)
		case footersync.Closable:
			pterm.Info.WithWriter(w).Println(line)
		default:
			pterm.Success.WithWriter(w).Println(line)
		}
	}
	warn := pterm.Warning.WithWriter(w)
	switch rep.Held {
	case footersync.NoTerminal:
		warn.Printfln("non-tty prohibited from updating github (%d pending)", rep.Pending)
	case footersync.YesFlag:
		warn.Printfln("--yes cannot approve github updates (%d pending)", rep.Pending)
	case footersync.Declined:
		pterm.Info.WithWriter(w).Printfln("update declined (%d pending)", rep.Pending)
	}
}

// footerLine renders one footer outcome, unescaped.
func footerLine(o footersync.Outcome) string {
	switch o.Kind {
	case footersync.Pulled:
		return fmt.Sprintf("footer: pulled %s: %s", o.URL, o.Reason)
	case footersync.Imported:
		return fmt.Sprintf("footer: imported %s (%s)", o.URL, o.Reason)
	case footersync.Pushed:
		return "footer: pushed " + o.URL
	case footersync.Conflict:
		line := fmt.Sprintf("footer conflict: %s: %s", o.URL, o.Reason)
		if o.Diff != "" {
			line += "\n" + o.Diff
		}
		return line
	case footersync.Aborted:
		return fmt.Sprintf("footer not pushed: %s: %s", o.URL, o.Reason)
	case footersync.Drift:
		return fmt.Sprintf("footer: drift: %s closes %s on GitHub; added closes %s",
			o.Reason, o.URL, o.Reason)
	case footersync.Folded:
		return fmt.Sprintf("footer: folded %s checklist from %s into its stub", o.URL, o.Reason)
	case footersync.StubCreated:
		return fmt.Sprintf("footer: stub %s created for %s", o.Reason, o.URL)
	case footersync.MergedOpen:
		return fmt.Sprintf("footer: %s merged but %s is still open", o.Reason, o.URL)
	case footersync.Closable:
		return "ready to close: " + o.URL
	}
	return fmt.Sprintf("footer: %s: %s", o.URL, o.Reason)
}

// prBranchLookup finds a branch's PR on GitHub. Tests swap it for a fake.
var prBranchLookup = gh.PRForBranch

// rootFetch is what syncRoot learned from GitHub and git, kept apart from
// the plan so it can be applied to a fresh read under the plan's lock.
type rootFetch struct {
	pr     *gh.BranchPR // nil when the branch has no PR
	prData plan.PR
	closes []gh.IssueRef
	issues map[string]footersync.Fetched // fetched issues by URL
	stale  bool                          // no commit within config.stale_after
}

// fetchRoot fetches root's PR and the issues p and the PR name. It holds
// no lock; see syncRoot.
func fetchRoot(root, owner, repo, branch string, p plan.Plan) (rootFetch, error) {
	f := rootFetch{issues: map[string]footersync.Fetched{}}
	prInfo, err := prBranchLookup(owner, repo, branch)
	if err != nil {
		return f, fmt.Errorf("find pr: %w", err)
	}
	var urls []string
	for _, iss := range p.Issues {
		urls = append(urls, iss.URL)
	}
	if prInfo != nil {
		log.Debug("found pr", log.Args("url", prInfo.URL, "state", prInfo.State))
		f.pr = prInfo
		f.prData, f.closes, err = prLookup(prInfo.URL)
		if err != nil {
			return f, fmt.Errorf("fetch pr: %w", err)
		}
		f.prData.State = prInfo.State
		for _, ref := range f.closes {
			urls = append(urls, ref.URL)
		}
	} else {
		log.Debug("no PR for branch", log.Args("branch", branch))
	}
	for _, url := range urls {
		if _, done := f.issues[url]; done || url == "" {
			continue
		}
		fresh, linked, err := issueLookup(url)
		if err != nil {
			pterm.Warning.Printfln("issue %s: %v", url, err)
			continue
		}
		f.issues[url] = footersync.Fetched{Issue: fresh, Linked: linked}
	}
	cfg, _ := loadConfig()
	if t, err := headCommitTime(root); err == nil {
		f.stale = time.Since(t) > parseStale(cfg.StaleAfter)
	}
	return f, nil
}

// prURL is the branch's PR URL, "" when it has none.
func (f rootFetch) prURL() string {
	if f.pr == nil {
		return ""
	}
	return f.pr.URL
}

// apply folds f into p and returns "merged" or "closed" when the
// branch's PR reached that terminal state, else "".
func (f rootFetch) apply(p *plan.Plan) string {
	if f.pr != nil {
		prData := f.prData
		// GitHub returns "unknown" for mergeable when it hasn't computed
		// the value yet (lazy). Preserve the previous non-empty value —
		// but only while the PR is still OPEN, because a merged or
		// closed PR intentionally reports "unknown" and we want the
		// transition to be visible.
		prevMergeable := plan.PRByURL(*p, f.pr.URL).Mergeable
		if f.pr.State == "OPEN" && prData.Mergeable == "unknown" && prevMergeable != "" && prevMergeable != "unknown" {
			prData.Mergeable = prevMergeable
		}
		p.PRs = plan.UpsertPR(p.PRs, prData)
		for _, ref := range f.closes {
			if !hasIssueURL(p.Issues, ref.URL) {
				p.Issues = append(p.Issues, plan.Issue{URL: ref.URL})
			}
		}
	}
	// The branch's PR, fresh from the upsert above; zero when it has none.
	branchPR := plan.PRByURL(*p, f.prURL())

	for i := range p.Issues {
		if info, ok := f.issues[p.Issues[i].URL]; ok {
			p.Issues[i] = refreshIssue(p.Issues[i], info.Issue)
		}
	}

	// Non-draft OPEN PR → flip open to working.
	if p.Status == plan.StatusOpen {
		if branchPR.State == "OPEN" && branchPR.Mergeable != "draft" {
			p.Status = plan.StatusWorking
		}
	}

	// Working + no due + no commit in config.stale_after → demote to open.
	// Signals abandonment without deleting the worktree.
	if p.Status == plan.StatusWorking && p.Due.IsZero() && f.stale {
		p.Status = plan.StatusOpen
	}

	// PR reached a terminal state (MERGED or CLOSED) → flag for cleanup.
	// We deliberately don't gate on `p.Status != plan.StatusClosed`: the
	// worktree existing on disk is the invariant, and if it's here we
	// want it gone. Removal is effectively idempotent because after
	// cleanup the worktree is off the list and won't be synced again.
	if branchPR.State == "MERGED" || branchPR.State == "CLOSED" {
		p.Status = plan.StatusClosed
		return strings.ToLower(branchPR.State) // "merged" / "closed"
	}
	return ""
}

// refreshIssue updates an issue entry from a fresh GitHub fetch without
// losing what only lives locally: checklists and the project stamp.
func refreshIssue(old, fresh plan.Issue) plan.Issue {
	old.Title = fresh.Title
	if fresh.URL != "" {
		old.URL = fresh.URL
	}
	old.Closed = fresh.Closed
	old.Reason = fresh.Reason
	return old
}

// diffPlans produces a short human-readable summary of what changed between
// two plans, comparing the PR with prURL. Used for the sync summary "note"
// column.
func diffPlans(a, b plan.Plan, prURL string) string {
	var parts []string

	if a.Status != b.Status {
		parts = append(parts, transition("status", string(a.Status), string(b.Status)))
	}

	aPR, bPR := plan.PRByURL(a, prURL), plan.PRByURL(b, prURL)

	// PR: appearance
	switch {
	case aPR.URL == "" && bPR.URL != "":
		parts = append(parts, "new pr")
	case aPR.URL != "" && bPR.URL == "":
		parts = append(parts, "pr removed")
	}
	// PR: lifecycle transition (OPEN → MERGED / CLOSED). Reported before
	// mergeability so a merge shows up as "pr: OPEN → MERGED" rather than
	// the noisier "pr: clean → unknown".
	if aPR.URL != "" && bPR.URL != "" && aPR.State != bPR.State {
		parts = append(parts, transition("pr", aPR.State, bPR.State))
	}
	// PR: mergeability (only interesting while OPEN — merged/closed PRs
	// intentionally report "unknown", already covered by the state line).
	if aPR.URL != "" && bPR.URL != "" && bPR.State == "OPEN" && aPR.Mergeable != bPR.Mergeable {
		parts = append(parts, transition("mergeable", aPR.Mergeable, bPR.Mergeable))
	}
	// PR: title
	if aPR.URL != "" && bPR.URL != "" && aPR.Title != bPR.Title {
		parts = append(parts, "pr title changed")
	}
	// PR: comments (count delta + body edits on matching entries)
	if d := len(bPR.Comments) - len(aPR.Comments); d != 0 {
		parts = append(parts, fmt.Sprintf("%+d comments", d))
	}
	// Detect edits: match by (thread, author, source); if body changed → edit.
	beforeBodies := make(map[string]string, len(aPR.Comments))
	for _, c := range aPR.Comments {
		beforeBodies[c.Thread+"|"+c.Author+"|"+c.Source] = c.Comment
	}
	edited := 0
	for _, c := range bPR.Comments {
		if prev, ok := beforeBodies[c.Thread+"|"+c.Author+"|"+c.Source]; ok && prev != c.Comment {
			edited++
		}
	}
	if edited > 0 {
		parts = append(parts, fmt.Sprintf("%d comment edited", edited))
	}

	// Issues: count delta
	if d := len(b.Issues) - len(a.Issues); d != 0 {
		parts = append(parts, fmt.Sprintf("%+d issues", d))
	}
	// Issues: closed transitions (only for issues present in both)
	byURL := make(map[string]plan.Issue, len(a.Issues))
	for _, i := range a.Issues {
		byURL[i.URL] = i
	}
	closedNow, openedNow := 0, 0
	for _, bi := range b.Issues {
		if ai, ok := byURL[bi.URL]; ok {
			if !ai.Closed && bi.Closed {
				closedNow++
			}
			if ai.Closed && !bi.Closed {
				openedNow++
			}
		}
	}
	if closedNow > 0 {
		parts = append(parts, fmt.Sprintf("%d issue closed", closedNow))
	}
	if openedNow > 0 {
		parts = append(parts, fmt.Sprintf("%d issue reopened", openedNow))
	}

	if len(parts) == 0 {
		return "updated" // fields differed but nothing we surface
	}
	return strings.Join(parts, ", ")
}

// transition describes a field changing from old to new for a sync note.
// A first value has no arrow ("status: open"); a cleared one ends in
// "[none]" ("mergeable: clean → [none]").
func transition(label, old, new string) string {
	switch {
	case old == "":
		return fmt.Sprintf("%s: %s", label, new)
	case new == "":
		return fmt.Sprintf("%s: %s → [none]", label, old)
	}
	return fmt.Sprintf("%s: %s → %s", label, old, new)
}

func hasIssueURL(issues []plan.Issue, url string) bool {
	return slices.ContainsFunc(issues, func(i plan.Issue) bool { return i.URL == url })
}

// autoCloseAllowed reports whether sync may remove worktrees whose PR
// merged or closed. Removal acts on the user's checkout, so it needs a
// person at a terminal: agents run sync without one and are refused.
// It is a var so tests can stand in for the terminal check.
var autoCloseAllowed = tty.Stdin

// autoCloseConfirm asks before removing worktrees. It is a var so tests
// can answer without a terminal.
var autoCloseConfirm = confirm

// autoCloseCandidate is a worktree whose PR merged or closed.
type autoCloseCandidate struct {
	wt     worktree
	reason string // "merged" or "closed"
}

// autoCloseResult is what autoCloseWorktrees did.
type autoCloseResult struct {
	held     []autoCloseCandidate // left in place: no terminal to ask
	declined []autoCloseCandidate // left in place: the user said no
	failed   []error              // removals that failed, one per candidate
}

// autoCloseWorktrees lists cands on w, asks once, and removes each with
// remove on a yes. Without a terminal it asks nothing and removes none.
func autoCloseWorktrees(w io.Writer, cands []autoCloseCandidate,
	allowed func() bool, ask func(string) bool,
	remove func(worktree, string) error) autoCloseResult {
	var res autoCloseResult
	if len(cands) == 0 {
		return res
	}
	if !allowed() {
		res.held = cands
		return res
	}
	for _, c := range cands {
		fmt.Fprintf(w, "  %s  PR %s\n", c.wt, c.reason)
	}
	if !ask(fmt.Sprintf("rm %s?", plural(len(cands), "worktree"))) {
		res.declined = cands
		return res
	}
	for _, c := range cands {
		if err := remove(c.wt, c.reason); err != nil {
			res.failed = append(res.failed, fmt.Errorf("auto-close %s: %w", c.wt, err))
		}
	}
	return res
}

// printAutoClose reports the worktrees auto-close left in place,
// and any removal that failed.
func printAutoClose(w io.Writer, res autoCloseResult) {
	warn := pterm.Warning.WithWriter(w)
	if len(res.held) > 0 {
		warn.Printfln("kept %s whose PRs closed (%s): no terminal to confirm rm",
			plural(len(res.held), "worktree"), closeReasons(res.held))
	}
	if len(res.declined) > 0 {
		pterm.Info.WithWriter(w).Printfln("kept %s",
			plural(len(res.declined), "worktree"))
	}
	for _, err := range res.failed {
		printSyncError(w, "%v", err)
	}
}

// closeReasons counts cands by reason, e.g. "2 merged, 1 unmerged".
func closeReasons(cands []autoCloseCandidate) string {
	var merged, unmerged int
	for _, c := range cands {
		if c.reason == "merged" {
			merged++
		} else {
			unmerged++
		}
	}
	var parts []string
	if merged > 0 {
		parts = append(parts, fmt.Sprintf("%d merged", merged))
	}
	if unmerged > 0 {
		parts = append(parts, fmt.Sprintf("%d unmerged", unmerged))
	}
	return strings.Join(parts, ", ")
}

// plural returns n and noun, adding an "s" unless n is 1.
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
