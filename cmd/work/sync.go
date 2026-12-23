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
)

// runSprintOnly is the fallback for `work sync` invoked from a directory
// outside any managed worktree. It skips the worktree sync leg (there's
// nothing to sync) and just runs the sprint fetch + reconcile, so a
// resync works without having to cd back to a branch.
func runSprintOnly(dryRun bool) error {
	spinner, _ := pterm.DefaultSpinner.WithText("syncing sprint").Start()
	sprintRes := fetchSprint(nil)
	sprintOut, sprintActions, serr := planSprint(sprintRes, dryRun)
	switch {
	case sprintRes.err != nil:
		spinner.Fail("sprint fetch failed")
	case serr != nil:
		spinner.Fail("sprint plan failed")
	case sprintRes.disabled:
		if sErr := spinner.Stop(); sErr != nil {
			log.Debug("spinner.Stop", log.Args("err", sErr))
		}
	default:
		spinner.Info(fmt.Sprintf("sprint: %d project items fetched", len(sprintRes.items)))
	}
	sprintOut.flushLines()
	if serr != nil {
		return serr
	}
	sprintFailed := 0
	if !sprintRes.disabled {
		loud := countUserFacingActions(sprintActions)
		if loud > 0 {
			sprintOut.renderTable()
		}
		if !dryRun {
			sprintFailed += applySilentSprint(sprintActions, &sprintOut)
			switch {
			case loud == 0:
				// silent stamps already applied above
			case !confirm(fmt.Sprintf("apply %d sprint change(s)?", loud)):
				pterm.Info.Println("sprint sync cancelled")
			default:
				preApply := len(sprintOut.lines)
				sprintFailed += applySprint(loudSprintActions(sprintActions), &sprintOut)
				for _, l := range sprintOut.lines[preApply:] {
					fmt.Print(l)
				}
				if sprintFailed == 0 {
					pterm.Success.Printfln("applied %d sprint change(s)", loud)
				}
			}
		}
	}
	warnIfBroken()
	if sprintFailed > 0 {
		return fmt.Errorf("sprint: %d apply(s) failed", sprintFailed)
	}
	return nil
}

// runSync is `work sync`: fetch from GitHub, then offer the pending
// footer updates (see offerUpdates). When it cannot ask (no terminal, or
// --yes) it warns, writes nothing to GitHub, and still succeeds.
func runSync(c *syncCmd) error {
	pushes, err := fetch(c.All, c.DryRun)
	if uerr := offerUpdates(os.Stdout, livePushes(pushes), ghBodyStore{}, stdinIsTerminal(), confirmYes,
		footerConfirm(os.Stdout)); uerr != nil {
		pterm.Warning.Printfln("%v", uerr)
	}
	return err
}

// fetch refreshes the current worktree or stub, or with all every one,
// from GitHub, and returns the GitHub updates its footer pass left
// pending. dryRun writes nothing.
func fetch(all, dryRun bool) ([]pendingPush, error) {
	var pushes []pendingPush
	var err error
	if all {
		err = fetchAll(dryRun, &pushes)
	} else {
		err = fetchOne(dryRun, &pushes)
	}
	return pushes, err
}

// fetchOne is fetch for the worktree or stub holding cwd.
func fetchOne(dryRun bool, pushes *[]pendingPush) error {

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
			ps, err := footerFetch(os.Stdout, []string{wt.Path}, ghBodyStore{}, nil)
			if err != nil {
				pterm.Warning.Printfln("footers %s: %v", wt, err)
			}
			*pushes = append(*pushes, ps...)
		}
		return runSprintOnly(dryRun)
	}

	created, err := ensurePlanFile(wt.Path, wt.String(), wt.Branch)
	planPath := planPathFor(wt.Path)
	switch {
	case err != nil:
		return fmt.Errorf("sync: %w", err)
	case created:
		pterm.Success.Printfln("seeded %s", wt)
		fallthrough
	default:
		if _, err := readPlan(planPath); err != nil {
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
		wtSpinner.Info(fmt.Sprintf("%s: PR details fetched (no-op)", wt))
	case dryRun:
		// Proposed change → INFO. The verb already carries the tense.
		wtSpinner.Info(fmt.Sprintf("%s %s (%s)", verb, wt, orNote(res.note)))
	default:
		wtSpinner.Success(fmt.Sprintf("%s %s (%s)", verb, wt, orNote(res.note)))
	}

	sprintRes := <-sprintCh
	switch {
	case sprintRes.err != nil:
		sprintSpinner.Fail("sprint fetch failed")
	case sprintRes.disabled:
		if sErr := sprintSpinner.Stop(); sErr != nil {
			log.Debug("sprintSpinner.Stop", log.Args("err", sErr))
		}
	default:
		sprintSpinner.Info(fmt.Sprintf("sprint: %d project items fetched", len(sprintRes.items)))
	}
	if _, err := multi.Stop(); err != nil {
		log.Debug("multi.Stop", log.Args("err", err))
	}

	// Footers fetch after the PR/issue refresh and before auto-close,
	// with the spinners stopped. Ticks are pulled; GitHub updates are
	// offered once the fetch is done.
	if !dryRun && res.err == nil {
		ps, err := footerFetch(os.Stdout, []string{wt.Path}, ghBodyStore{}, res.issues)
		if err != nil {
			pterm.Warning.Printfln("footers %s: %v", wt, err)
		}
		*pushes = append(*pushes, ps...)
	}

	// Auto-close the worktree when its PR reached a terminal state.
	// Skipped in dry-run so `-d` is genuinely read-only. Done before
	// planSprint so trackedPlans sees a consistent view.
	if res.autoClose && !dryRun {
		autoCloseWorktrees(os.Stdout, []autoCloseCandidate{{wt, res.closeReason}},
			autoCloseAllowed, closeMergedWorktree)
	}

	sprintOut, sprintActions, serr := planSprint(sprintRes, dryRun)
	if serr != nil {
		pterm.Error.Println("sprint plan failed")
	}
	sprintOut.flushLines()
	if serr != nil {
		return serr
	}

	sprintFailed := 0
	if !sprintRes.disabled {
		loud := countUserFacingActions(sprintActions)
		if loud > 0 {
			sprintOut.renderTable()
		}
		if !dryRun {
			sprintFailed += applySilentSprint(sprintActions, &sprintOut)
			switch {
			case loud == 0:
				// silent stamps already applied above
			case !confirm(fmt.Sprintf("apply %d sprint change(s)?", loud)):
				pterm.Info.Println("sprint sync cancelled")
			default:
				preApply := len(sprintOut.lines)
				sprintFailed += applySprint(loudSprintActions(sprintActions), &sprintOut)
				for _, l := range sprintOut.lines[preApply:] {
					fmt.Print(l)
				}
				if sprintFailed == 0 {
					pterm.Success.Printfln("applied %d sprint change(s)", loud)
				}
			}
		}
	}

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

// reportWorktreeSync prints a single line describing what happened to one
// worktree's plan.toml — but only when there's something worth surfacing.
// No-ops go to the debug log so `-v` still shows them; the default view
// stays focused on real (or would-be) mutations and errors.
//
// Shape matches sprint reconcile lines:
//   {would update|updated} <name> (<detail>)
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

// handleBrokenPlan prompts [e]dit / [s]kip / [q]uit when plan.toml at
// planPath fails to parse. Returns (skip, err): skip=true means the caller
// should return nil (don't touch this plan); err != nil is a fatal abort.
func handleBrokenPlan(planPath, displayName string, parseErr error) (bool, error) {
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
			if err := openInEditor(failedPlanFile(parseErr, planPath)); err != nil {
				return false, err
			}
			if _, err := readPlan(planPath); err == nil {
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
func fetchAll(dryRun bool, pushes *[]pendingPush) error {
	// Scan every worktree, not just those with an existing plan.toml.
	wts, err := listWorktrees()
	if err != nil {
		return fmt.Errorf("list worktrees: %w", err)
	}
	if len(wts) == 0 {
		pterm.Info.Printfln("no worktrees under %s", defaultWorkDir)
		return nil
	}

	// Stale dirs (checkout removed; leftover plan.toml or .claude kept
	// the dir alive) can't be seeded or synced — report and skip so one
	// husk doesn't fail every run.
	live := wts[:0]
	var stubs []string
	for _, wt := range wts {
		// Issue stubs have no git by design: not husks, no PR to refresh.
		// Their footers sync below with everyone else's.
		if wt.Stub {
			stubs = append(stubs, wt.Path)
			continue
		}
		if wt.Unmigrated {
			pterm.Warning.Printfln("skipping %s: %v", wt, errUnmigrated)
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
			} else if trashed != "" {
				pterm.Info.Printfln("backed up plan files → %s", relPath(trashed))
			}
			pterm.Warning.Printfln("skipping %s: not a git worktree (stale dir? rm -rf %s)",
				wt, wt.Path)
			continue
		}
		live = append(live, wt)
	}
	wts = live
	if len(wts) == 0 {
		pterm.Info.Printfln("no live worktrees under %s", defaultWorkDir)
		return nil
	}

	// Bucket: which need seeding?
	var missing []worktree
	for _, wt := range wts {
		if _, err := os.Stat(planPathFor(wt.Path)); os.IsNotExist(err) {
			missing = append(missing, wt)
		}
	}

	for _, wt := range missing {
		if err := seedPlan(wt.Path, wt.Branch); err != nil {
			pterm.Warning.Printfln("seed %s: %v", wt, err)
			continue
		}
		pterm.Info.Printfln("seeded .work/meta.toml in %s", wt)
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
		wt          worktree
		name        string
		changed     bool
		note        string
		autoClose   bool
		closeReason string
		issues      map[string]issueInfo
		err         error
	}
	results := make([]result, len(wts))
	var wg sync.WaitGroup
	for i, wt := range wts {
		wg.Add(1)
		go func(i int, wt worktree) {
			defer wg.Done()
			defer wtBar.Increment()
			out := syncRoot(wt.Path, dryRun)
			results[i] = result{
				wt:          wt,
				name:        wt.String(),
				changed:     out.changed,
				note:        out.note,
				autoClose:   out.autoClose,
				closeReason: out.closeReason,
				issues:      out.issues,
				err:         out.err,
			}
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
	switch {
	case sprintRes.err != nil:
		sprintSpinner.Fail("sprint fetch failed")
	case serr != nil:
		sprintSpinner.Fail("sprint plan failed")
	case sprintRes.disabled:
		if sErr := sprintSpinner.Stop(); sErr != nil {
			log.Debug("sprintSpinner.Stop", log.Args("err", sErr))
		}
	default:
		sprintSpinner.Info(fmt.Sprintf("sprint: %d project items fetched", len(sprintRes.items)))
	}
	if _, err := multi.Stop(); err != nil {
		log.Debug("multi.Stop", log.Args("err", err))
	}

	// Now bars are down; flush all buffered output.
	failed := 0
	for _, r := range results {
		reportWorktreeSync(r.name, r.changed, r.note, r.err, dryRun)
		if r.err != nil {
			failed++
		}
	}
	// Footers for every refreshed plan and every stub: ticks are pulled;
	// GitHub updates are offered once the fetch is done. Before auto-close so
	// merged PRs' ticks land first.
	if !dryRun {
		dirs := slices.Clone(stubs)
		fetched := map[string]issueInfo{}
		for _, r := range results {
			if r.err == nil {
				dirs = append(dirs, r.wt.Path)
				maps.Copy(fetched, r.issues)
			}
		}
		ps, err := footerFetch(os.Stdout, dirs, ghBodyStore{}, fetched)
		if err != nil {
			pterm.Warning.Printfln("%v", err)
		}
		*pushes = append(*pushes, ps...)
	}

	// Sequential auto-close pass: git worktree operations don't parallel
	// well and the tool's cwd may live in one of the removed dirs.
	if !dryRun {
		var cands []autoCloseCandidate
		for _, r := range results {
			if r.autoClose {
				cands = append(cands, autoCloseCandidate{r.wt, r.closeReason})
			}
		}
		autoCloseWorktrees(os.Stdout, cands, autoCloseAllowed, closeMergedWorktree)
	}
	sprintOut.flushLines()
	if serr != nil {
		return serr
	}
	// Confirm + apply the sprint actions (skipped in dry-run). Silent
	// stamp writes are auto-applied without contributing to the confirm
	// count — the user only decides about real status changes / creates.
	// Table only shown when there's something to apply.
	sprintFailed := 0
	if !sprintRes.disabled {
		loud := countUserFacingActions(sprintActions)
		if loud > 0 {
			sprintOut.renderTable()
		}
		if !dryRun {
			sprintFailed += applySilentSprint(sprintActions, &sprintOut)
			switch {
			case loud == 0:
				// silent stamps already applied above
			case !confirm(fmt.Sprintf("apply %d sprint change(s)?", loud)):
				pterm.Info.Println("sprint sync cancelled")
			default:
				preApply := len(sprintOut.lines)
				sprintFailed += applySprint(loudSprintActions(sprintActions), &sprintOut)
				for _, l := range sprintOut.lines[preApply:] {
					fmt.Print(l)
				}
				if sprintFailed == 0 {
					pterm.Success.Printfln("applied %d sprint change(s)", loud)
				}
			}
		}
	}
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
	review := reviewPathFor(metaPath(dir))
	if _, err := os.Stat(review); err == nil {
		return fmt.Errorf("%s exists without %s; restore meta.toml or move review.toml aside",
			review, metaFileName)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("stat %s: %w", review, err)
	}
	p := defaultPlan(branch)
	p.Path = metaPath(dir)
	return writePlan(p)
}

// ensurePlanFile seeds a .work/meta.toml in worktree dir when it has none.
// Returns (created=true) when a new file was seeded, (created=false) when
// one already existed. A dir with only a legacy plan.toml is refused with
// errUnmigrated, so an empty meta.toml never shadows its data. label is
// retained for callers that log context; branch is passed to seedPlan.
func ensurePlanFile(dir, label, branch string) (bool, error) {
	if isUnmigrated(dir) {
		return false, fmt.Errorf("%s: %w", dir, errUnmigrated)
	}
	planPath := planPathFor(dir)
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
	issues      map[string]issueInfo // fetched issues, for the footer pass
	err         error
}

// syncRoot performs the sync for a single worktree root. Caller must ensure
// plan.toml exists. `changed` reflects whether content would differ so the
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

	planPath := planPathFor(root)
	p, err := readPlan(planPath)
	if err != nil {
		return syncOutcome{err: fmt.Errorf("read plan: %w", err)}
	}
	beforeBytes, err := toml.Marshal(p)
	if err != nil {
		return syncOutcome{err: fmt.Errorf("marshal before: %w", err)}
	}
	var before plan
	if err := toml.Unmarshal(beforeBytes, &before); err != nil {
		return syncOutcome{err: fmt.Errorf("clone plan: %w", err)}
	}

	prInfo, err := prForBranch(owner, repo, branch)
	if err != nil {
		return syncOutcome{err: fmt.Errorf("find pr: %w", err)}
	}

	if prInfo != nil {
		log.Debug("found pr", log.Args("url", prInfo.URL, "state", prInfo.State))
		prData, closes, err := prLookup(prInfo.URL)
		if err != nil {
			return syncOutcome{err: fmt.Errorf("fetch pr: %w", err)}
		}
		prData.State = prInfo.State
		// GitHub returns "unknown" for mergeable when it hasn't computed
		// the value yet (lazy). Preserve the previous non-empty value —
		// but only while the PR is still OPEN, because a merged or
		// closed PR intentionally reports "unknown" and we want the
		// transition to be visible.
		prevMergeable := firstPR(p).Mergeable
		if prInfo.State == "OPEN" && prData.Mergeable == "unknown" && prevMergeable != "" && prevMergeable != "unknown" {
			prData.Mergeable = prevMergeable
		}
		p.PRs = upsertPR(p.PRs, prData)
		for _, ref := range closes {
			if !hasIssueURL(p.Issues, ref.URL) {
				p.Issues = append(p.Issues, Issue{URL: ref.URL})
			}
		}
	} else {
		log.Debug("no PR for branch", log.Args("branch", branch))
	}

	fetched := map[string]issueInfo{}
	for i := range p.Issues {
		if p.Issues[i].URL == "" {
			continue
		}
		fresh, linked, err := issueLookup(p.Issues[i].URL)
		if err != nil {
			pterm.Warning.Printfln("issue %s: %v", p.Issues[i].URL, err)
			continue
		}
		fetched[p.Issues[i].URL] = issueInfo{issue: fresh, linked: linked}
		p.Issues[i] = refreshIssue(p.Issues[i], fresh)
	}

	// Non-draft OPEN PR → flip open to working.
	if p.Status == statusOpen {
		if bPR := firstPR(p); bPR.State == "OPEN" && bPR.Mergeable != "draft" {
			p.Status = statusWorking
		}
	}

	// Working + no due + no commit in config.stale_after → demote to open.
	// Signals abandonment without deleting the worktree.
	if p.Status == statusWorking && p.Due.IsZero() {
		cfg, _ := loadConfig()
		if t, err := headCommitTime(root); err == nil && time.Since(t) > parseStale(cfg.StaleAfter) {
			p.Status = statusOpen
		}
	}

	// PR reached a terminal state (MERGED or CLOSED) → flag for cleanup.
	// We deliberately don't gate on `p.Status != statusClosed`: the
	// worktree existing on disk is the invariant, and if it's here we
	// want it gone. Removal is effectively idempotent because after
	// cleanup the worktree is off the list and won't be synced again.
	autoClose := false
	closeReason := ""
	if bPR := firstPR(p); bPR.State == "MERGED" || bPR.State == "CLOSED" {
		p.Status = statusClosed
		autoClose = true
		closeReason = strings.ToLower(bPR.State) // "merged" / "closed"
	}

	afterBytes, err := toml.Marshal(p)
	if err != nil {
		return syncOutcome{err: fmt.Errorf("marshal after: %w", err)}
	}
	if bytes.Equal(beforeBytes, afterBytes) {
		return syncOutcome{issues: fetched} // no-op
	}
	if dryRun {
		return syncOutcome{changed: true, note: diffPlans(before, p), autoClose: autoClose,
			closeReason: closeReason, issues: fetched}
	}
	if err := writePlan(p); err != nil {
		return syncOutcome{err: fmt.Errorf("write plan: %w", err)}
	}
	return syncOutcome{changed: true, note: diffPlans(before, p), autoClose: autoClose, issues: fetched}
}

// diffPlans produces a short human-readable summary of what changed between
// two plans. Used for the sync summary "note" column.
func diffPlans(a, b plan) string {
	var parts []string

	if a.Status != b.Status {
		parts = append(parts, fmt.Sprintf("status: %s → %s", nonEmpty(string(a.Status)), nonEmpty(string(b.Status))))
	}

	aPR, bPR := firstPR(a), firstPR(b)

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
		parts = append(parts, fmt.Sprintf("pr: %s → %s", nonEmpty(aPR.State), nonEmpty(bPR.State)))
	}
	// PR: mergeability (only interesting while OPEN — merged/closed PRs
	// intentionally report "unknown", already covered by the state line).
	if aPR.URL != "" && bPR.URL != "" && bPR.State == "OPEN" && aPR.Mergeable != bPR.Mergeable {
		parts = append(parts, fmt.Sprintf("pr: %s→%s", nonEmpty(aPR.Mergeable), nonEmpty(bPR.Mergeable)))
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
	byURL := make(map[string]Issue, len(a.Issues))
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

func nonEmpty(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

func hasIssueURL(issues []Issue, url string) bool {
	for _, i := range issues {
		if i.URL == url {
			return true
		}
	}
	return false
}

// autoCloseAllowed reports whether sync may remove worktrees whose PR
// merged or closed. Removal acts on the user's checkout, so it needs a
// person at a terminal: agents run sync without one and are refused.
// It is a var so tests can stand in for the terminal check.
var autoCloseAllowed = stdinIsTerminal

// autoCloseCandidate is a worktree whose PR merged or closed.
type autoCloseCandidate struct {
	wt     worktree
	reason string
}

// autoCloseWorktrees removes each candidate with remove when allowed
// reports a terminal. Otherwise it removes none and warns once with the
// count left in place.
func autoCloseWorktrees(w io.Writer, cands []autoCloseCandidate, allowed func() bool,
	remove func(worktree, string) error) {
	if len(cands) == 0 {
		return
	}
	warn := pterm.Warning.WithWriter(w)
	if !allowed() {
		warn.Printfln("non-tty prohibited from removing worktrees (%d merged left in place)", len(cands))
		return
	}
	for _, c := range cands {
		if err := remove(c.wt, c.reason); err != nil {
			warn.Printfln("auto-close %s: %v", c.wt, err)
		}
	}
}
