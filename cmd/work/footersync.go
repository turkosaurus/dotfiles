package main

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/pterm/pterm"
)

// mergeResult is the outcome of a three-way merge of checked state.
// Local is the merged state to apply locally; Import reports that the
// local list must be replaced by GitHub's (see mergeChecks); PushFooter
// reports that the merged footer differs from GitHub's; PullChanges lists
// keys taken from GitHub; Conflict, when set, means nothing may be
// written for this URL.
type mergeResult struct {
	Local       checkState
	Import      bool
	PushFooter  bool
	PullChanges []string
	Conflict    string
}

// mergeChecks merges checked state between base (the last footer sync
// agreed on with GitHub, "" when never synced), local (rendered from the
// plan), and remote (the footer on GitHub, "" when absent).
//
// Structure (items, confirmations, and job names): when remote and local
// differ, a change on one side only wins. Local changed: it is pushed.
// GitHub changed: its list is imported. Both changed, or GitHub's footer
// removed: a conflict. Checks: per item, a change on one side wins;
// differing values with no base to tell which side changed are a
// conflict. An imported item new to the list takes GitHub's value.
func mergeChecks(base, local, remote string) mergeResult {
	lc, rc, bc := parseChecks(local), parseChecks(remote), parseChecks(base)
	ls, rs := footerShape(local), footerShape(remote)
	if remote == "" && base == "" {
		return mergeResult{Local: lc, PushFooter: local != ""}
	}
	ll, rl, bl := parseFooter(local).layout(), parseFooter(remote).layout(), parseFooter(base).layout()
	structural, importing := ll != rl, false
	switch {
	case !structural, rl == bl:
	case ll == bl && remote == "":
		return mergeResult{Conflict: "footer removed on GitHub"}
	case ll == bl:
		importing = true
	default:
		return mergeResult{Conflict: shapeConflict(ls, rs)}
	}
	keys := ls
	if importing {
		keys = rs
	}
	merged := checkState{}
	var pulled, clashes []string
	for _, k := range keys {
		l, inLocal := lc[k]
		r, inRemote := rc[k]
		b, inBase := bc[k]
		switch {
		case !inRemote || inLocal && l == r:
			merged[k] = l
		case !inLocal:
			merged[k] = r
		case !inBase:
			clashes = append(clashes, fmt.Sprintf("%s (local %s, GitHub %s, no earlier sync)",
				keyLabel(k), checkbox(l), checkbox(r)))
		case l == b:
			merged[k] = r
			pulled = append(pulled, k)
		default:
			merged[k] = l
		}
	}
	if len(clashes) > 0 {
		return mergeResult{Conflict: "checked state differs: " + strings.Join(clashes, "; ")}
	}
	push := structural && !importing
	for _, k := range keys {
		if merged[k] != rc[k] {
			push = true
		}
	}
	return mergeResult{Local: merged, Import: importing, PushFooter: push, PullChanges: pulled}
}

// shapeConflict describes items present on only one side.
func shapeConflict(local, remote []string) string {
	var parts []string
	for _, k := range remote {
		if !slices.Contains(local, k) {
			parts = append(parts, "only on GitHub: "+keyLabel(k))
		}
	}
	for _, k := range local {
		if !slices.Contains(remote, k) {
			parts = append(parts, "only local: "+keyLabel(k))
		}
	}
	if len(parts) == 0 {
		parts = append(parts, "items reordered, or confirmations or jobs changed")
	}
	return "footer items changed on both sides: " + strings.Join(parts, "; ")
}

// keyLabel renders a checkState key as "Section: text".
func keyLabel(k string) string {
	return strings.Replace(k, "\x00", ": ", 1)
}

// applyIssueChecks sets Done on the issue's deliverables and items whose
// key is in cs.
func applyIssueChecks(iss *Issue, cs checkState) {
	for i := range iss.Deliverable {
		if v, ok := cs[sectionDeliverables+"\x00"+iss.Deliverable[i].Text]; ok {
			iss.Deliverable[i].Done = v
		}
	}
	applyItemChecks(iss.Change, sectionChange, cs)
	applyItemChecks(iss.Deploy, sectionDeploy, cs)
}

// applyPRChecks sets Done on the PR's items whose key is in cs.
func applyPRChecks(pr *PR, cs checkState) {
	applyItemChecks(pr.Change, sectionChange, cs)
	applyItemChecks(pr.Deploy, sectionDeploy, cs)
}

func applyItemChecks(items []item, section string, cs checkState) {
	for i := range items {
		if v, ok := cs[section+"\x00"+items[i].Action]; ok {
			items[i].Done = v
		}
	}
}

// bodyStore reads and writes issue and PR bodies on GitHub.
type bodyStore interface {
	Body(url string) (string, error)
	SetBody(url, body string) error
}

// ghBodyStore is the bodyStore backed by the gh CLI.
type ghBodyStore struct{}

// ghKind returns "pr" or "issue" for a GitHub URL.
func ghKind(url string) (string, error) {
	switch {
	case prURLRe.MatchString(url):
		return "pr", nil
	case issueURLRe.MatchString(url):
		return "issue", nil
	}
	return "", fmt.Errorf("not an issue or PR url: %q", url)
}

func (ghBodyStore) Body(url string) (string, error) {
	kind, err := ghKind(url)
	if err != nil {
		return "", err
	}
	out, err := exec.Command("gh", kind, "view", url, "--json", "body", "--jq", ".body").Output()
	if err != nil {
		return "", fmt.Errorf("gh %s view %s: %w", kind, url, err)
	}
	// --jq adds one newline after the value.
	return strings.TrimSuffix(string(out), "\n"), nil
}

func (ghBodyStore) SetBody(url, body string) error {
	kind, err := ghKind(url)
	if err != nil {
		return err
	}
	cmd := exec.Command("gh", kind, "edit", url, "--body-file", "-")
	cmd.Stdin = strings.NewReader(body)
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("gh %s edit %s: %w", kind, url, err)
	}
	return nil
}

// issueLookup and prLookup fetch an issue or PR from GitHub. Tests swap
// them for fakes.
var (
	issueLookup = issue
	prLookup    = pr
)

// basePath is where the last footer agreed with GitHub for url is kept.
func basePath(dir, url string) string {
	sum := sha1.Sum([]byte(url))
	return filepath.Join(dir, workDirName, "sync", hex.EncodeToString(sum[:])[:12]+".md")
}

// readBase returns the stored base footer for url, or "" when none.
func readBase(dir, url string) string {
	data, err := os.ReadFile(basePath(dir, url))
	if err != nil {
		return ""
	}
	return string(data)
}

// baseState returns the stored base footer for url and whether one is
// stored. An empty stored base records that neither side had a footer.
func baseState(dir, url string) (string, bool) {
	data, err := os.ReadFile(basePath(dir, url))
	if err != nil {
		return "", false
	}
	return string(data), true
}

// writeBase stores footer as the base for url.
func writeBase(dir, url, footer string) error {
	p := basePath(dir, url)
	if err := os.MkdirAll(filepath.Dir(p), workDirMode); err != nil {
		return fmt.Errorf("write base: %w", err)
	}
	if err := os.WriteFile(p, []byte(footer), planFileMode); err != nil {
		return fmt.Errorf("write base: %w", err)
	}
	return nil
}

// footerReport is what a footer pass did, for the caller to print.
type footerReport struct {
	Pulled    []string // "<url>: <item>" taken from GitHub
	Imported  []string // "<url> (<n> items)" whose list came from GitHub
	Restored  []string // job scripts recreated from a footer
	Pushed    []string // URLs whose footer was written
	Pending   int      // pushes not made
	Conflicts []string // "<url>: <why>" plus the footer diff
	Aborted   []string // "<url>: <why>"
	Notes     []string // drift, folds, and merged-but-open reports
	Ready     []string // issue URLs ready to close

	restores []pendingRestore // job scripts waiting for approval
}

// issueInfo is an issue as fetched from GitHub, with the PRs GitHub links
// as closing it. The sync refresh pass collects these so the footer pass
// does not fetch the same issue twice.
type issueInfo struct {
	issue  Issue
	linked []ghPR
}

// footerWorkers bounds the concurrent GitHub reads of a footer pass.
var footerWorkers = 8

// pendingPush is a footer write waiting for confirmation.
type pendingPush struct {
	dir, url, firstBody, remote, footer string
}

// footerHome is one plan in a footer pass: a stub, which holds its issue's
// checklist, or a worktree, which holds PRs. edits and bases are what the
// pass writes back.
type footerHome struct {
	dir   string
	plan  plan
	edits planEdits
	bases map[string]string // url → footer agreed with GitHub
	// loaded is the layout of each entry's checklist as read, before the
	// pass changed it.
	loaded map[string]string
	// restores holds, per URL, the footer scripts for jobs to restore
	// once the plan is saved.
	restores map[string]map[string]string
	// links holds, per URL, how to undo an import that newly linked jobs
	// whose scripts are not restored yet.
	links map[string]*linkUndo
}

// linkUndo puts back an entry's checklist and base from before an import
// that newly linked jobs, for when their scripts are not restored: the
// link must not outlive a missing script, and with the old list and base
// back the next sync imports and offers the restore again.
type linkUndo struct {
	dir, url string
	jobs     []string  // newly linked, script missing
	pre      checklist // the entry's checklist before the import
	imported string    // layout of the imported checklist
	base     string    // base before the import
	hadBase  bool
}

// planEdits are the only changes a footer pass makes to a plan: ticks
// pulled from GitHub or set by a merged PR, drift deliverables, and lists
// imported from GitHub. They are applied to a fresh read of the plan, so edits made while the pass
// ran are kept.
type planEdits struct {
	ticks   map[string]checkState    // issue or PR URL → key → done
	appends map[string][]deliverable // issue URL → drift deliverables
	imports map[string]checklist     // issue or PR URL → list from GitHub
	// importFrom is the layout each imported list replaces.
	importFrom map[string]string
}

// checklist is the checklist of one issue or PR entry. A PR has no
// deliverables.
type checklist struct {
	deliverable    []deliverable
	change, deploy []item
}

// layout is the checklist's structure: every item but not its done.
func (c checklist) layout() string {
	var b strings.Builder
	for _, d := range c.deliverable {
		fmt.Fprintf(&b, "d\x00%s\n", d.Text)
	}
	for _, list := range [][]item{c.change, c.deploy} {
		for _, it := range list {
			fmt.Fprintf(&b, "i\x00%s\x00%s\x00%q\n", it.Action, it.Confirmation, it.Jobs)
		}
		b.WriteString("--\n")
	}
	return b.String()
}

// clone copies the checklist so later edits to the original leave it be.
func (c checklist) clone() checklist {
	return checklist{slices.Clone(c.deliverable), slices.Clone(c.change), slices.Clone(c.deploy)}
}

// checks returns the checked state of every item in the checklist.
func (c checklist) checks() checkState {
	cs := checkState{}
	for _, d := range c.deliverable {
		cs[sectionDeliverables+"\x00"+d.Text] = d.Done
	}
	for _, it := range c.change {
		cs[sectionChange+"\x00"+it.Action] = it.Done
	}
	for _, it := range c.deploy {
		cs[sectionDeploy+"\x00"+it.Action] = it.Done
	}
	return cs
}

// unpulled returns the entries of cs that ticks does not set.
func unpulled(cs, ticks checkState) checkState {
	out := checkState{}
	for k, v := range cs {
		if _, ok := ticks[k]; !ok {
			out[k] = v
		}
	}
	return out
}

func issueChecklist(iss Issue) checklist { return checklist{iss.Deliverable, iss.Change, iss.Deploy} }
func prChecklist(pr PR) checklist        { return checklist{nil, pr.Change, pr.Deploy} }

func (e *planEdits) tick(url, key string, done bool) {
	if e.ticks == nil {
		e.ticks = map[string]checkState{}
	}
	if e.ticks[url] == nil {
		e.ticks[url] = checkState{}
	}
	e.ticks[url][key] = done
}

func (e *planEdits) add(url string, d deliverable) {
	if e.appends == nil {
		e.appends = map[string][]deliverable{}
	}
	e.appends[url] = append(e.appends[url], d)
}

func (e *planEdits) importList(url, from string, list checklist) {
	if e.imports == nil {
		e.imports = map[string]checklist{}
	}
	e.imports[url] = list
	if e.importFrom == nil {
		e.importFrom = map[string]string{}
	}
	e.importFrom[url] = from
}

func (e planEdits) empty() bool {
	return len(e.ticks) == 0 && len(e.appends) == 0 && len(e.imports) == 0
}

// apply replaces each imported list whose structure is still the one the
// pass read, keeping the fresh copy's done for every item not pulled from
// GitHub (the user may have ticked it while the pass ran), adds the drift
// deliverables an issue lacks, then sets the ticks. It returns the URLs whose import was skipped because the list
// was edited while the pass ran.
func (e planEdits) apply(p *plan) []string {
	var skipped []string
	for i := range p.Issues {
		iss := &p.Issues[i]
		if list, ok := e.imports[iss.URL]; ok {
			if issueChecklist(*iss).layout() != e.importFrom[iss.URL] {
				skipped = append(skipped, iss.URL)
			} else {
				kept := unpulled(issueChecklist(*iss).checks(), e.ticks[iss.URL])
				iss.Deliverable, iss.Change, iss.Deploy = list.deliverable, list.change, list.deploy
				applyIssueChecks(iss, kept)
			}
		}
		for _, d := range e.appends[iss.URL] {
			if !slices.ContainsFunc(iss.Deliverable, func(x deliverable) bool { return x.Text == d.Text }) {
				iss.Deliverable = append(iss.Deliverable, d)
			}
		}
		applyIssueChecks(iss, e.ticks[iss.URL])
	}
	for i := range p.PRs {
		pr := &p.PRs[i]
		if list, ok := e.imports[pr.URL]; ok {
			if prChecklist(*pr).layout() != e.importFrom[pr.URL] {
				skipped = append(skipped, pr.URL)
			} else {
				kept := unpulled(prChecklist(*pr).checks(), e.ticks[pr.URL])
				pr.Change, pr.Deploy = list.change, list.deploy
				applyPRChecks(pr, kept)
			}
		}
		applyPRChecks(pr, e.ticks[pr.URL])
	}
	return skipped
}

// footerTarget is one issue or PR whose footer is synced. info, body, and
// their errors are filled by the concurrent read.
type footerTarget struct {
	home   *footerHome
	url    string
	issue  int  // index into home.plan.Issues, or -1
	pr     int  // index into home.plan.PRs, or -1
	cached bool // info came from the refresh pass
	lookup bool // the issue still has to be fetched

	info    issueInfo
	infoErr error
	body    string
	bodyErr error
}

// footerPass syncs the footers of a set of plans. Issues are synced only
// from their stubs and PRs only from the plan holding them.
type footerPass struct {
	store   bodyStore
	fetched map[string]issueInfo
	homes   []*footerHome
	states  map[string]string // PR URL → state, from plans and lookups
	rep     *footerReport
}

// collectFooters is the read side of a footer pass over dirs: it pulls
// ticks and drift into each plan (re-read before writing) and returns the
// pushes that would bring GitHub up to date. fetched holds issues the
// caller already fetched; may be nil.
func collectFooters(dirs []string, store bodyStore, fetched map[string]issueInfo, rep *footerReport) ([]pendingPush, error) {
	ps := &footerPass{store: store, fetched: fetched, states: map[string]string{}, rep: rep}
	ps.loadHomes(dirs)
	targets := ps.targets()
	ps.read(targets)
	var pushes []pendingPush
	for _, t := range targets {
		if push, ok := ps.sync(t); ok {
			pushes = append(pushes, push)
		}
	}
	for _, h := range ps.homes {
		skipped, err := h.save()
		if err != nil {
			return nil, err
		}
		for _, url := range skipped {
			rep.Aborted = append(rep.Aborted, url+": checklist edited while syncing; footer not imported")
			rep.Imported = slices.DeleteFunc(rep.Imported, func(s string) bool { return strings.HasPrefix(s, url+" ") })
			pushes = slices.DeleteFunc(pushes, func(p pendingPush) bool { return p.url == url })
		}
		rep.restores = append(rep.restores, h.pendingRestores(rep)...)
	}
	for _, h := range ps.homes {
		for _, iss := range h.plan.Issues {
			if isHome(h.dir, iss.URL) && readyIssue(iss, ps.findPR) && !slices.Contains(rep.Ready, iss.URL) {
				rep.Ready = append(rep.Ready, iss.URL)
			}
		}
	}
	return pushes, nil
}

// loadHomes reads each dir's plan plus the stub of every issue those plans
// link. An issue with no stub gets one only when the refresh pass saw
// drift for it, since the drift deliverable needs a home.
func (ps *footerPass) loadHomes(dirs []string) {
	seen := map[string]bool{}
	add := func(dir string) *footerHome {
		dir = filepath.Clean(dir)
		if seen[dir] {
			return nil
		}
		seen[dir] = true
		p, err := readPlan(metaPath(dir))
		if err != nil {
			ps.rep.Aborted = append(ps.rep.Aborted, fmt.Sprintf("%s: %v", dir, err))
			return nil
		}
		h := &footerHome{dir: dir, plan: p, bases: map[string]string{}, loaded: map[string]string{},
			restores: map[string]map[string]string{}, links: map[string]*linkUndo{}}
		for _, iss := range p.Issues {
			h.loaded[iss.URL] = issueChecklist(iss).layout()
		}
		for _, pr := range p.PRs {
			h.loaded[pr.URL] = prChecklist(pr).layout()
		}
		ps.homes = append(ps.homes, h)
		for _, pr := range p.PRs {
			if pr.URL != "" && pr.State != "" {
				ps.states[pr.URL] = pr.State
			}
		}
		return h
	}
	for _, dir := range dirs {
		h := add(dir)
		if h == nil {
			continue
		}
		for _, iss := range h.plan.Issues {
			sd, err := stubDir(iss.URL)
			if err != nil || isHome(h.dir, iss.URL) {
				continue
			}
			if !isStub(sd) {
				info, ok := ps.fetched[iss.URL]
				if !ok || len(info.linked) == 0 {
					continue
				}
				if _, err := ensureStub(iss); err != nil {
					ps.rep.Notes = append(ps.rep.Notes, fmt.Sprintf("%s: %v", iss.URL, err))
					continue
				}
				repo, num, _ := issueRef(iss.URL)
				ps.rep.Notes = append(ps.rep.Notes, fmt.Sprintf("stub %s:%d created for %s", repo, num, iss.URL))
			}
			add(sd)
		}
	}
}

// targets lists every issue in its stub and every PR, issues first so a
// drift deliverable or an imported list reaches its PR's Closes line in
// the same pass. A settled target is skipped. A PR in more than one plan
// is synced from the first.
func (ps *footerPass) targets() []*footerTarget {
	var issues, prs []*footerTarget
	seen := map[string]bool{}
	for _, h := range ps.homes {
		for i := range h.plan.Issues {
			url := h.plan.Issues[i].URL
			if !isHome(h.dir, url) || seen[url] {
				continue
			}
			seen[url] = true
			info, cached := ps.fetched[url]
			if cached {
				ps.drift(h, i, info)
			}
			t := &footerTarget{home: h, url: url, issue: i, pr: -1,
				cached: cached, lookup: !cached && issueURLRe.MatchString(url), info: info}
			if ps.settled(t) {
				continue
			}
			issues = append(issues, t)
		}
	}
	for _, h := range ps.homes {
		for i, pr := range h.plan.PRs {
			if pr.URL == "" || seen[pr.URL] {
				continue
			}
			seen[pr.URL] = true
			t := &footerTarget{home: h, url: pr.URL, issue: -1, pr: i}
			if ps.settled(t) {
				continue
			}
			prs = append(prs, t)
		}
	}
	return append(issues, prs...)
}

// settled reports a target with nothing to render whose stored base is
// empty: an earlier sync saw no footer on either side, so it needs no
// GitHub call. A target never synced is read once, so a fresh plan
// imports the footer GitHub has.
func (ps *footerPass) settled(t *footerTarget) bool {
	base, ok := baseState(t.home.dir, t.url)
	return ok && base == "" && ps.render(t) == ""
}

// read fetches every target's body, and its issue when needed, with at
// most footerWorkers requests in flight.
func (ps *footerPass) read(targets []*footerTarget) {
	sem := make(chan struct{}, max(footerWorkers, 1))
	var wg sync.WaitGroup
	for _, t := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if t.lookup {
				iss, linked, err := issueLookup(t.url)
				t.info, t.infoErr = issueInfo{issue: iss, linked: linked}, err
			}
			t.body, t.bodyErr = ps.store.Body(t.url)
		}()
	}
	wg.Wait()
}

// sync merges one target's footer with GitHub's, recording pulled ticks,
// and returns the push it needs, if any. Conflicts, malformed footers, and
// text that cannot be rendered safely write nothing for the URL.
func (ps *footerPass) sync(t *footerTarget) (pendingPush, bool) {
	h, rep := t.home, ps.rep
	if t.issue >= 0 {
		haveInfo := t.cached || t.lookup && t.infoErr == nil
		if t.lookup && t.infoErr != nil {
			rep.Notes = append(rep.Notes, fmt.Sprintf("%s: %v", t.url, t.infoErr))
		} else if t.lookup {
			ps.drift(h, t.issue, t.info)
		}
		ps.tickMerged(h, t.issue, t.info, haveInfo)
	}
	if err := ps.targetError(t); err != nil {
		rep.Conflicts = append(rep.Conflicts, fmt.Sprintf("%s: cannot render footer: %v", t.url, err))
		return pendingPush{}, false
	}
	if t.bodyErr != nil {
		rep.Aborted = append(rep.Aborted, fmt.Sprintf("%s: %v", t.url, t.bodyErr))
		return pendingPush{}, false
	}
	remote, _, err := extractFooter(t.body)
	if err != nil {
		rep.Conflicts = append(rep.Conflicts, fmt.Sprintf("%s: %v", t.url, err))
		return pendingPush{}, false
	}
	local := ps.render(t)
	base := normalizeEOL(readBase(h.dir, t.url))
	r := mergeChecks(base, local, remote)
	if r.Conflict != "" {
		rep.Conflicts = append(rep.Conflicts, fmt.Sprintf("%s: %s\n%s",
			t.url, r.Conflict, lineDiff(remote, local)))
		return pendingPush{}, false
	}
	parsed := parseFooter(remote)
	var fresh []string
	pre := ps.checklist(t).clone()
	if r.Import {
		if fresh, err = ps.importFooter(t, parsed, base); err != nil {
			rep.Conflicts = append(rep.Conflicts, fmt.Sprintf("%s: cannot import footer: %v", t.url, err))
			return pendingPush{}, false
		}
	}
	if t.issue >= 0 {
		applyIssueChecks(&h.plan.Issues[t.issue], r.Local)
	} else {
		applyPRChecks(&h.plan.PRs[t.pr], r.Local)
	}
	if r.Import {
		list := ps.checklist(t)
		h.edits.importList(t.url, h.loaded[t.url], list)
		if len(fresh) > 0 {
			prev, had := baseState(h.dir, t.url)
			h.links[t.url] = &linkUndo{dir: h.dir, url: t.url, jobs: fresh, pre: pre,
				imported: list.layout(), base: prev, hadBase: had}
		}
		rep.Imported = append(rep.Imported, fmt.Sprintf("%s (%d items)", t.url,
			len(list.deliverable)+len(list.change)+len(list.deploy)))
	}
	restoring := ps.queueRestores(t, parsed.scripts)
	for _, k := range r.PullChanges {
		h.edits.tick(t.url, k, r.Local[k])
		rep.Pulled = append(rep.Pulled, t.url+": "+keyLabel(k))
	}
	merged := ps.render(t)
	if r.PushFooter && merged != remote && restoring {
		// The render shows the jobs as missing; push once they are back.
		rep.Notes = append(rep.Notes, t.url+": push waits for restored jobs; run work sync again")
		return pendingPush{}, false
	}
	if r.PushFooter && merged != remote {
		if err := splicedFooterError(t.body, merged); err != nil {
			rep.Conflicts = append(rep.Conflicts, fmt.Sprintf("%s: cannot render footer: %v", t.url, err))
			return pendingPush{}, false
		}
		return pendingPush{dir: h.dir, url: t.url, firstBody: t.body, remote: remote, footer: merged}, true
	}
	h.bases[t.url] = remote
	return pendingPush{}, false
}

// checklist returns t's checklist as it stands in the pass.
func (ps *footerPass) checklist(t *footerTarget) checklist {
	if t.issue >= 0 {
		return issueChecklist(t.home.plan.Issues[t.issue])
	}
	return prChecklist(t.home.plan.PRs[t.pr])
}

// importFooter replaces t's checklist with the one parsed from GitHub,
// or changes nothing and returns why it cannot.
// It returns the jobs newly linked whose scripts must still be restored.
func (ps *footerPass) importFooter(t *footerTarget, parsed parsedFooter, base string) ([]string, error) {
	h := t.home
	fresh, err := ps.jobLinks(t, parsed, base)
	if err != nil {
		return nil, err
	}
	if t.issue >= 0 {
		iss := h.plan.Issues[t.issue]
		if err := parsed.applyIssue(&iss); err != nil {
			return nil, err
		}
		h.plan.Issues[t.issue] = iss
		return fresh, nil
	}
	pr := h.plan.PRs[t.pr]
	if err := parsed.applyPR(&pr); err != nil {
		return nil, err
	}
	h.plan.PRs[t.pr] = pr
	return fresh, nil
}

// jobLinks refuses a footer that attaches a job to t which neither
// t's local list nor the base attaches, unless the footer shows the job's
// script and, when .work/<job>.sh exists here, exactly its contents.
// Otherwise anyone who can edit the body could link a local script and
// have the next update publish it.
//
// It returns the jobs it newly links whose script is missing here: each
// script passed restoreCheck, and the link holds only once it is restored.
func (ps *footerPass) jobLinks(t *footerTarget, parsed parsedFooter, base string) ([]string, error) {
	attached := map[string]bool{}
	local := ps.checklist(t)
	for _, items := range [][]item{local.change, local.deploy} {
		for _, it := range items {
			for _, job := range it.Jobs {
				attached[job] = true
			}
		}
	}
	for _, s := range parseFooter(base).sections {
		for _, it := range s.items {
			for _, job := range it.jobs {
				attached[job] = true
			}
		}
	}
	var fresh []string
	for _, s := range parsed.sections {
		for _, it := range s.items {
			for _, job := range it.jobs {
				if attached[job] || validJobName(job) != nil {
					continue // applyIssue and applyPR refuse a bad name
				}
				script, ok := parsed.scripts[job]
				if !ok {
					return nil, fmt.Errorf("job %s linked on GitHub without its script; not imported", job)
				}
				data, err := readJob(t.home.dir, job)
				if errors.Is(err, fs.ErrNotExist) {
					if err := restoreCheck(t.home.dir, job, script); err != nil {
						return nil, fmt.Errorf("job %s: footer script cannot be restored: %w", job, err)
					}
					if !slices.Contains(fresh, job) {
						fresh = append(fresh, job)
					}
					continue
				}
				if err != nil || script != string(data) {
					return nil, fmt.Errorf("job %s exists locally; not linking it from GitHub", job)
				}
			}
		}
	}
	return fresh, nil
}

// queueRestores records, for after the pass saves, the scripts GitHub's
// footer shows for jobs t's items name whose script is missing. It
// reports whether any was queued.
func (ps *footerPass) queueRestores(t *footerTarget, scripts map[string]string) bool {
	queued := false
	for _, job := range missingJobs(t.home.dir, ps.checklist(t)) {
		if _, ok := scripts[job]; ok {
			queued = true
		}
	}
	if queued {
		t.home.restores[t.url] = scripts
	}
	return queued
}

// missingJobs lists the jobs list names whose .work/<job>.sh is missing.
func missingJobs(dir string, list checklist) []string {
	var out []string
	for _, items := range [][]item{list.change, list.deploy} {
		for _, it := range items {
			for _, job := range it.Jobs {
				if _, err := readJob(dir, job); errors.Is(err, fs.ErrNotExist) && !slices.Contains(out, job) {
					out = append(out, job)
				}
			}
		}
	}
	return out
}

// pendingRestore is a missing job script a footer shows, waiting for
// the user's approval.
type pendingRestore struct {
	dir, url, job, script string
	undo                  *linkUndo // set when the import newly linked job
}

// pendingRestores lists, from the queued footer scripts, each missing job
// named by the list as saved: an import save skipped restores nothing.
func (h *footerHome) pendingRestores(rep *footerReport) []pendingRestore {
	if len(h.restores) == 0 {
		return nil
	}
	p, err := readPlan(metaPath(h.dir))
	if err != nil {
		rep.Notes = append(rep.Notes, fmt.Sprintf("%s: jobs not restored: %v", h.dir, err))
		return nil
	}
	lists := map[string]checklist{}
	for _, iss := range p.Issues {
		lists[iss.URL] = issueChecklist(iss)
	}
	for _, pr := range p.PRs {
		lists[pr.URL] = prChecklist(pr)
	}
	var out []pendingRestore
	for _, url := range slices.Sorted(maps.Keys(h.restores)) {
		list, ok := lists[url]
		if !ok {
			continue
		}
		for _, job := range missingJobs(h.dir, list) {
			if script, ok := h.restores[url][job]; ok {
				var undo *linkUndo
				if u := h.links[url]; u != nil && slices.Contains(u.jobs, job) {
					undo = u
				}
				out = append(out, pendingRestore{dir: h.dir, url: url, job: job, script: script, undo: undo})
			}
		}
	}
	return out
}

// restoreTerminal and restoreConfirm are the terminal check and the
// [y/N] question for restoring job scripts. Tests swap them.
var (
	restoreTerminal = stdinIsTerminal
	restoreConfirm  = confirmAlways
)

// offerRestores writes the job scripts in rs that the user approves. A
// footer's script is text anyone who can edit the body wrote, so each is
// shown in full with its path and asked about on its own. Without a
// terminal, or under --yes, it warns and writes nothing. A script that
// fails a check is reported and never offered.
// It returns the restores left undone, for undoLinks.
func offerRestores(w io.Writer, rs []pendingRestore, terminal, yes bool, confirm func(string) bool) []pendingRestore {
	var rep footerReport
	var ok, left []pendingRestore
	for _, r := range rs {
		if err := restoreCheck(r.dir, r.job, r.script); err != nil {
			rep.Notes = append(rep.Notes, fmt.Sprintf("%s: job %s not restored: %v", r.url, r.job, err))
			left = append(left, r)
			continue
		}
		ok = append(ok, r)
	}
	warn := pterm.Warning.WithWriter(w)
	switch {
	case len(ok) == 0:
	case !terminal:
		warn.Printfln("non-tty prohibited from restoring job scripts (%d pending)", len(ok))
		left = append(left, ok...)
	case yes:
		warn.Printfln("--yes cannot restore job scripts (%d pending)", len(ok))
		left = append(left, ok...)
	default:
		for _, r := range ok {
			path := filepath.Join(relPath(r.dir), workDirName, r.job+".sh")
			fmt.Fprint(w, escapeUnsafe(fmt.Sprintf("%s, from the footer of %s:\n%s", path, r.url, r.script)))
			if !confirm("restore " + escapeUnsafe(path) + "?") {
				rep.Notes = append(rep.Notes, fmt.Sprintf("%s: job %s not restored: declined", r.url, r.job))
				left = append(left, r)
				continue
			}
			if err := restoreJob(r.dir, r.job, r.script); err != nil {
				rep.Notes = append(rep.Notes, fmt.Sprintf("%s: job %s not restored: %v", r.url, r.job, err))
				left = append(left, r)
				continue
			}
			rep.Restored = append(rep.Restored, fmt.Sprintf(
				"restored .work/%s.sh in %s from the footer; review with work run -n %s",
				r.job, relPath(r.dir), r.job))
		}
	}
	printFooterReport(w, rep)
	return left
}

// undoLinks undoes each import that newly linked a job left unrestored:
// the entry gets back its checklist from before the import and the URL
// its earlier base. An entry edited since the pass saved it is left as
// is and reported.
func undoLinks(w io.Writer, left []pendingRestore) error {
	var rep footerReport
	done := map[*linkUndo]bool{}
	for _, r := range left {
		u := r.undo
		if u == nil || done[u] {
			continue
		}
		done[u] = true
		p, err := readPlan(metaPath(u.dir))
		if err != nil {
			return fmt.Errorf("undo import %s: %w", u.url, err)
		}
		if !u.revert(&p) {
			rep.Aborted = append(rep.Aborted, u.url+": checklist edited since import; job links kept")
			continue
		}
		if err := writePlan(p); err != nil {
			return fmt.Errorf("undo import %s: %w", u.url, err)
		}
		if u.hadBase {
			err = writeBase(u.dir, u.url, u.base)
		} else if err = os.Remove(basePath(u.dir, u.url)); errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		if err != nil {
			return fmt.Errorf("undo import %s: %w", u.url, err)
		}
		rep.Notes = append(rep.Notes, fmt.Sprintf("%s: import undone until job %s is restored; run work sync on a terminal",
			u.url, strings.Join(u.jobs, ", ")))
	}
	printFooterReport(w, rep)
	return nil
}

// revert puts u's pre-import checklist back into p when the entry still
// holds the imported list, and reports whether it did.
func (u *linkUndo) revert(p *plan) bool {
	for i := range p.Issues {
		iss := &p.Issues[i]
		if iss.URL != u.url {
			continue
		}
		if issueChecklist(*iss).layout() != u.imported {
			return false
		}
		iss.Deliverable, iss.Change, iss.Deploy = u.pre.deliverable, u.pre.change, u.pre.deploy
		return true
	}
	for i := range p.PRs {
		pr := &p.PRs[i]
		if pr.URL != u.url {
			continue
		}
		if prChecklist(*pr).layout() != u.imported {
			return false
		}
		pr.Change, pr.Deploy = u.pre.change, u.pre.deploy
		return true
	}
	return false
}

// restoreCheck reports why script may not be restored as job: the name
// must be valid, and the script must pass checkSource and hold no footer
// delimiter.
func restoreCheck(dir, job, script string) error {
	if err := validJobName(job); err != nil {
		return err
	}
	if err := checkSource(filepath.Join(dir, workDirName, job+".sh"), []byte(script)); err != nil {
		return err
	}
	if strings.Contains(script, footerOpen) || strings.Contains(script, footerClose) {
		return errors.New("script contains a footer delimiter")
	}
	return nil
}

// restoreJob writes script as dir/.work/<job>.sh with mode 0755. The name
// must be valid, the script must pass checkSource and hold no footer
// delimiter, .work must be a real directory, and the file must not exist
// in any form, symlinks included.
func restoreJob(dir, job, script string) error {
	if err := restoreCheck(dir, job, script); err != nil {
		return err
	}
	work := filepath.Join(dir, workDirName)
	p := filepath.Join(work, job+".sh")
	fi, err := os.Lstat(work)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a directory", work)
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o755)
	if err != nil {
		return fmt.Errorf("create %s: %w", p, err)
	}
	_, werr := f.WriteString(script)
	if werr == nil {
		werr = f.Chmod(0o755)
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(p)
		return fmt.Errorf("write %s: %w", p, werr)
	}
	return nil
}

// drift appends `closes <url>` for each PR GitHub reports as closing the
// issue that its deliverables miss.
func (ps *footerPass) drift(h *footerHome, i int, info issueInfo) {
	iss := &h.plan.Issues[i]
	for _, l := range info.linked {
		if l.URL == "" || slices.ContainsFunc(iss.Deliverable, func(d deliverable) bool {
			u, ok := deliverablePR(d.Text)
			return ok && u == l.URL
		}) {
			continue
		}
		d := deliverable{Text: "closes " + l.URL}
		iss.Deliverable = append(iss.Deliverable, d)
		h.edits.add(iss.URL, d)
		ps.rep.Notes = append(ps.rep.Notes, fmt.Sprintf("drift: %s closes %s on GitHub; added closes %s",
			l.URL, iss.URL, l.URL))
	}
}

// tickMerged ticks PR and `closes` deliverables whose PR merged, and notes
// `closes` PRs that merged while the issue is still open.
func (ps *footerPass) tickMerged(h *footerHome, i int, info issueInfo, haveInfo bool) {
	iss := &h.plan.Issues[i]
	for j := range iss.Deliverable {
		d := &iss.Deliverable[j]
		url, ok := deliverablePR(d.Text)
		if !ok {
			continue
		}
		state, err := ps.prState(url)
		if err != nil {
			ps.rep.Notes = append(ps.rep.Notes, fmt.Sprintf("%s: %v", url, err))
			continue
		}
		if state != "MERGED" {
			continue
		}
		if !d.Done {
			d.Done = true
			h.edits.tick(iss.URL, sectionDeliverables+"\x00"+d.Text, true)
		}
		if _, closes := closesTarget(d.Text); closes && haveInfo && !info.issue.Closed {
			ps.rep.Notes = append(ps.rep.Notes, fmt.Sprintf("%s merged but %s is still open", url, iss.URL))
		}
	}
}

// prState returns a PR's state (OPEN, MERGED, CLOSED) from the pass's
// plans, else from GitHub, caching lookups.
func (ps *footerPass) prState(url string) (string, error) {
	if s, ok := ps.states[url]; ok {
		return s, nil
	}
	pr, _, err := prLookup(url)
	if err != nil {
		return "", err
	}
	ps.states[url] = pr.State
	return pr.State, nil
}

// issueFor returns the entry holding url's checklist: from the pass when
// its stub is loaded, else from the stub on disk, else iss.
func (ps *footerPass) issueFor(iss Issue) Issue {
	for _, h := range ps.homes {
		if !isHome(h.dir, iss.URL) {
			continue
		}
		for _, x := range h.plan.Issues {
			if x.URL == iss.URL {
				return x
			}
		}
	}
	return stubIssueFor(iss)
}

// closesRefs returns the issue references a PR's footer must carry as
// Closes lines: every issue in p whose stub lists `closes <prURL>`.
func (ps *footerPass) closesRefs(p plan, prURL string) []string {
	var refs []string
	for _, iss := range p.Issues {
		for _, d := range ps.issueFor(iss).Deliverable {
			if target, ok := closesTarget(d.Text); ok && target == prURL {
				refs = append(refs, issueRefFrom(iss.URL, prURL))
			}
		}
	}
	return refs
}

// render renders t's footer as it stands in the pass.
func (ps *footerPass) render(t *footerTarget) string {
	h := t.home
	if t.issue >= 0 {
		return renderIssueFooter(h.plan.Issues[t.issue], h.dir)
	}
	pr := h.plan.PRs[t.pr]
	return renderPRFooter(pr, ps.closesRefs(h.plan, pr.URL), h.dir)
}

// targetError reports text in t that render cannot render safely.
func (ps *footerPass) targetError(t *footerTarget) error {
	h := t.home
	if t.issue >= 0 {
		iss := h.plan.Issues[t.issue]
		if err := issueFooterError(iss); err != nil {
			return err
		}
		return footerJobsError(h.dir, iss.Change, iss.Deploy)
	}
	pr := h.plan.PRs[t.pr]
	if err := prFooterError(pr, ps.closesRefs(h.plan, pr.URL)); err != nil {
		return err
	}
	return footerJobsError(h.dir, pr.Change, pr.Deploy)
}

// findPR returns the [[pr]] entry for url from the pass, else from any
// plan under ~/w.
func (ps *footerPass) findPR(url string) (PR, bool) {
	for _, h := range ps.homes {
		for _, pr := range h.plan.PRs {
			if pr.URL == url {
				return pr, true
			}
		}
	}
	return findPR(plan{}, url)
}

// save applies h's edits to a fresh read of its plan, writes it when that
// changed anything, and only then stores the agreed bases.
// An import skipped because its list changed meanwhile keeps the old
// base, so the next sync sees both sides changed; it is returned.
func (h *footerHome) save() ([]string, error) {
	var skipped []string
	if !h.edits.empty() {
		fresh, err := readPlan(metaPath(h.dir))
		if err != nil {
			return nil, fmt.Errorf("footers %s: %w", h.dir, err)
		}
		before := jsonTree(fresh)
		skipped = h.edits.apply(&fresh)
		if !reflect.DeepEqual(jsonTree(fresh), before) {
			if err := writePlan(fresh); err != nil {
				return nil, fmt.Errorf("footers %s: %w", h.dir, err)
			}
		}
	}
	for _, url := range skipped {
		delete(h.bases, url)
		delete(h.restores, url)
		delete(h.links, url)
	}
	for url, footer := range h.bases {
		if err := writeBase(h.dir, url, footer); err != nil {
			return nil, err
		}
	}
	return skipped, nil
}

// pushFooters writes each push: it re-reads the body and aborts that URL
// if it changed since it was first read, else splices in the footer and
// stores the base.
func pushFooters(pushes []pendingPush, store bodyStore, rep *footerReport) error {
	for _, ps := range pushes {
		now, err := store.Body(ps.url)
		if err != nil {
			rep.Aborted = append(rep.Aborted, fmt.Sprintf("%s: %v", ps.url, err))
			continue
		}
		if now != ps.firstBody {
			rep.Aborted = append(rep.Aborted, ps.url+": changed on GitHub while syncing")
			continue
		}
		body, err := spliceFooter(now, ps.footer)
		if err != nil {
			rep.Conflicts = append(rep.Conflicts, fmt.Sprintf("%s: %v", ps.url, err))
			continue
		}
		if err := store.SetBody(ps.url, body); err != nil {
			rep.Aborted = append(rep.Aborted, fmt.Sprintf("%s: %v", ps.url, err))
			continue
		}
		if err := writeBase(ps.dir, ps.url, ps.footer); err != nil {
			return err
		}
		rep.Pushed = append(rep.Pushed, ps.url)
	}
	return nil
}

// pushSummary is the URL and footer diff of every push, shown before the
// one confirmation.
func pushSummary(pushes []pendingPush) string {
	var b strings.Builder
	for _, ps := range pushes {
		fmt.Fprintf(&b, "%s\n%s\n", ps.url, lineDiff(ps.remote, ps.footer))
	}
	return escapeUnsafe(b.String())
}

// stubIssueFor returns iss as its stub holds it, checklist included, or
// iss itself when there is no stub.
func stubIssueFor(iss Issue) Issue {
	sd, err := stubDir(iss.URL)
	if err != nil {
		return iss
	}
	sp, err := readPlan(metaPath(sd))
	if err != nil {
		return iss
	}
	for _, x := range sp.Issues {
		if x.URL == iss.URL {
			return x
		}
	}
	return iss
}

// readyIssues lists the open issues in p, read from their stubs, whose
// `closes` PRs are all ticked (merged) with every deploy item done. PRs
// are found in p, then in any plan under ~/w. Uses local state only.
func readyIssues(p plan) []string {
	var out []string
	for _, iss := range p.Issues {
		if readyIssue(stubIssueFor(iss), func(url string) (PR, bool) { return findPR(p, url) }) &&
			!slices.Contains(out, iss.URL) {
			out = append(out, iss.URL)
		}
	}
	return out
}

// readyIssue reports whether iss is open with at least one `closes`
// deliverable, all ticked, and their PRs' deploy items all done.
func readyIssue(iss Issue, find func(url string) (PR, bool)) bool {
	if iss.Closed {
		return false
	}
	closing := 0
	for _, d := range iss.Deliverable {
		url, ok := closesTarget(d.Text)
		if !ok {
			continue
		}
		closing++
		pr, found := find(url)
		if !d.Done || !found || slices.ContainsFunc(pr.Deploy, func(it item) bool { return !it.Done }) {
			return false
		}
	}
	return closing > 0
}

// closesTarget returns the PR URL of a `closes <url>` deliverable.
func closesTarget(text string) (string, bool) {
	rest, ok := strings.CutPrefix(text, "closes ")
	if !ok || !prURLRe.MatchString(strings.TrimSpace(rest)) {
		return "", false
	}
	return strings.TrimSpace(rest), true
}

// deliverablePR returns the PR a deliverable names: a bare PR URL or a
// `closes <url>` line.
func deliverablePR(text string) (string, bool) {
	if prURLRe.MatchString(strings.TrimSpace(text)) {
		return strings.TrimSpace(text), true
	}
	return closesTarget(text)
}

// issueRefFrom formats issueURL for a Closes line in prURL's repo: `#N`
// in the same repo, else `owner/repo#N`.
func issueRefFrom(issueURL, prURL string) string {
	io, ir, n, err := parseGHURL(issueURL)
	if err != nil {
		return issueURL
	}
	po, pr, _, err := parseGHURL(prURL)
	if err == nil && io == po && ir == pr {
		return "#" + strconv.Itoa(n)
	}
	return fmt.Sprintf("%s/%s#%d", io, ir, n)
}

// findPR returns the [[pr]] entry for url from p, else from any plan under
// ~/w.
func findPR(p plan, url string) (PR, bool) {
	for _, pr := range p.PRs {
		if pr.URL == url {
			return pr, true
		}
	}
	paths, err := planGlob()
	if err != nil {
		return PR{}, false
	}
	for _, path := range paths {
		other, err := readPlan(path)
		if err != nil {
			continue
		}
		for _, pr := range other.PRs {
			if pr.URL == url {
				return pr, true
			}
		}
	}
	return PR{}, false
}

// lineDiff is a minimal unified-style diff of two footers: unchanged lines
// prefixed with a space, removed with -, added with +.
func lineDiff(a, b string) string {
	al, bl := splitLines(a), splitLines(b)
	// Longest common subsequence table.
	lcs := make([][]int, len(al)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(bl)+1)
	}
	for i := len(al) - 1; i >= 0; i-- {
		for j := len(bl) - 1; j >= 0; j-- {
			if al[i] == bl[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var out bytes.Buffer
	i, j := 0, 0
	for i < len(al) || j < len(bl) {
		switch {
		case i < len(al) && j < len(bl) && al[i] == bl[j]:
			out.WriteString(" " + al[i] + "\n")
			i++
			j++
		case j < len(bl) && (i == len(al) || lcs[i][j+1] >= lcs[i+1][j]):
			out.WriteString("+" + bl[j] + "\n")
			j++
		default:
			out.WriteString("-" + al[i] + "\n")
			i++
		}
	}
	return out.String()
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// refreshIssue updates an issue entry from a fresh GitHub fetch without
// losing what only lives locally: checklists and the project stamp.
func refreshIssue(old, fresh Issue) Issue {
	old.Title = fresh.Title
	if fresh.URL != "" {
		old.URL = fresh.URL
	}
	old.Closed = fresh.Closed
	return old
}

// footerConfirm returns the confirm step for footer pushes: it prints the
// summary to w and asks [y/N] on the terminal. --yes never answers it.
func footerConfirm(w io.Writer) func(summary string) bool {
	return func(summary string) bool {
		fmt.Fprint(w, summary)
		return confirmAlways("push these footers to GitHub?")
	}
}

// footerFetch is the read side of the footer pass in `work sync`.
// It folds worktree issue checklists into their stubs,
// pulls ticks and drift into every plan,
// and returns the GitHub updates still pending.
// It never writes to GitHub and never prompts.
func footerFetch(w io.Writer, dirs []string, store bodyStore, fetched map[string]issueInfo) ([]pendingPush, error) {
	var rep footerReport
	for _, dir := range dirs {
		if isStub(dir) {
			continue
		}
		folded, err := foldChecklists(dir)
		if err != nil {
			rep.Aborted = append(rep.Aborted, fmt.Sprintf("%s: %v", dir, err))
			continue
		}
		for _, url := range folded {
			rep.Notes = append(rep.Notes, fmt.Sprintf("folded %s checklist from %s into its stub",
				url, relPath(dir)))
		}
	}
	pushes, err := collectFooters(dirs, store, fetched, &rep)
	printFooterReport(w, rep)
	left := offerRestores(w, rep.restores, restoreTerminal(), confirmYes, restoreConfirm)
	if uerr := undoLinks(w, left); uerr != nil && err == nil {
		err = uerr
	}
	if err != nil {
		return nil, fmt.Errorf("footers: %w", err)
	}
	return pushes, nil
}

// offerUpdates shows one summary of pushes (URL plus footer diff), asks
// [y/N], and writes each approved update with the re-read guard. Without
// a terminal, or under --yes, it warns and writes nothing.
func offerUpdates(w io.Writer, pushes []pendingPush, store bodyStore, terminal, yes bool, confirm func(summary string) bool) error {
	n := len(pushes)
	if n == 0 {
		return nil
	}
	warn := pterm.Warning.WithWriter(w)
	switch {
	case !terminal:
		warn.Printfln("non-tty prohibited from updating github (%d pending)", n)
	case yes:
		warn.Printfln("--yes cannot approve github updates (%d pending)", n)
	default:
		var rep footerReport
		var err error
		if confirm(pushSummary(pushes)) {
			err = pushFooters(pushes, store, &rep)
		} else {
			rep.Pending = n
		}
		printFooterReport(w, rep)
		if rep.Pending > 0 {
			fmt.Fprintf(w, "update declined (%d pending)\n", rep.Pending)
		}
		if err != nil {
			return fmt.Errorf("update: %w", err)
		}
		return nil
	}
	return nil
}

// livePushes drops pushes whose plan is gone, such as a worktree removed
// by auto-close, so a base is never written into a removed dir.
func livePushes(pushes []pendingPush) []pendingPush {
	var out []pendingPush
	for _, ps := range pushes {
		if _, err := os.Stat(metaPath(ps.dir)); err == nil {
			out = append(out, ps)
		}
	}
	return out
}

// printFooterReport writes one line per footer outcome. Every line holds
// text from GitHub or a plan, so it is escaped (see escapeUnsafe).
func printFooterReport(w io.Writer, rep footerReport) {
	groups := []struct {
		prefix string
		lines  []string
	}{
		{"footer: pulled ", rep.Pulled},
		{"footer: imported ", rep.Imported},
		{"", rep.Restored},
		{"footer: pushed ", rep.Pushed},
		{"footer conflict: ", rep.Conflicts},
		{"footer not pushed: ", rep.Aborted},
		{"footer: ", rep.Notes},
		{"ready to close: ", rep.Ready},
	}
	for _, g := range groups {
		for _, s := range g.lines {
			fmt.Fprintln(w, escapeUnsafe(g.prefix+s))
		}
	}
}
