// Package footersync syncs the footer of each issue and PR a set of
// plans tracks with GitHub: it fetches bodies, merges footers with their
// stored bases, pulls ticks into plans, and pushes the footers GitHub
// lacks once the user confirms.
package footersync

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/footer"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/gh"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/tty"
)

// BodyStore reads and writes issue and PR bodies on GitHub.
type BodyStore interface {
	Body(url string) (string, error)
	SetBody(url, body string) error
}

// GitHub is the BodyStore backed by the gh CLI.
type GitHub struct{}

// Body reads the body of the issue or PR at url.
func (GitHub) Body(url string) (string, error) { return gh.Body(url) }

// SetBody replaces the body of the issue or PR at url.
func (GitHub) SetBody(url, body string) error { return gh.SetBody(url, body) }

// Syncer runs footer passes. Its fields are what a pass reaches beyond
// the plans; a zero field takes its default.
type Syncer struct {
	Store BodyStore // default GitHub
	// Issue and PR fetch an issue or PR from GitHub; default gh.Issue
	// and gh.PR.
	Issue func(url string) (plan.Issue, []gh.PRRef, error)
	PR    func(url string) (plan.PR, []gh.IssueRef, error)
	// Fold moves the issue checklists of the worktree plan in dir into
	// their stubs and returns the folded issue URLs; default none.
	Fold func(dir string) ([]string, error)
	// Confirm shows the summary of pending pushes and asks whether to
	// make them. --yes never answers it. Default no.
	Confirm func(summary string) bool
}

// withDefaults fills s's zero fields.
func (s Syncer) withDefaults() Syncer {
	if s.Store == nil {
		s.Store = GitHub{}
	}
	if s.Issue == nil {
		s.Issue = gh.Issue
	}
	if s.PR == nil {
		s.PR = gh.PR
	}
	if s.Fold == nil {
		s.Fold = func(string) ([]string, error) { return nil, nil }
	}
	if s.Confirm == nil {
		s.Confirm = func(string) bool { return false }
	}
	return s
}

// basePath is where the last footer agreed with GitHub for url is kept.
func basePath(dir, url string) string {
	sum := sha1.Sum([]byte(url))
	return filepath.Join(dir, plan.DirName, "sync", hex.EncodeToString(sum[:])[:12]+".md")
}

// readBase returns the stored base footer for url and whether one is
// stored. An empty stored base records that neither side had a footer.
func readBase(dir, url string) (string, bool) {
	data, err := plan.ReadUnder(dir, basePath(dir, url))
	if err != nil {
		return "", false
	}
	return string(data), true
}

// writeBase stores footer as the base for url.
func writeBase(dir, url, footer string) error {
	if err := plan.WriteUnder(dir, basePath(dir, url), []byte(footer)); err != nil {
		return fmt.Errorf("write base: %w", err)
	}
	return nil
}

// Kind is what a footer pass did with one issue or PR.
type Kind int

// The outcomes of a footer pass. Reason holds what the comment names.
const (
	Pulled      Kind = iota // a tick was taken from GitHub; the item
	Imported                // the checklist came from GitHub; its size
	Pushed                  // the footer was written to GitHub
	Conflict                // nothing was written; why, with Diff
	Aborted                 // not pushed; why
	Drift                   // GitHub links a PR as closing the issue; the PR
	Folded                  // a worktree checklist moved to the stub; the dir
	StubCreated             // a stub was made for the issue; its label
	MergedOpen              // a closing PR merged, the issue is open; the PR
	Failed                  // a GitHub lookup failed; the error
	Closable                // the issue is ready to close
	Unlinked                // an import dropped a local job link; job (item)
)

// Outcome is one thing a footer pass did. URL is the issue or PR, or a
// plan dir when the plan itself could not be synced. Every field may
// hold text from GitHub or a plan, so printers must escape it.
type Outcome struct {
	Kind   Kind
	URL    string
	Reason string
	Diff   string // Conflict: the GitHub footer against the local one
}

// Hold is why Offer made no pushes.
type Hold int

// Reasons Offer holds pushes back.
const (
	NotHeld    Hold = iota
	NoTerminal      // no terminal to ask on
	YesFlag         // --yes cannot approve GitHub writes
	Declined        // the user said no
)

// Report is what a footer pass did, for the caller to print.
type Report struct {
	Outcomes []Outcome
	Pending  int  // pushes not made
	Held     Hold // why, when Pending > 0
}

// Of returns the outcomes of kind k, in order.
func (r Report) Of(k Kind) []Outcome {
	var out []Outcome
	for _, o := range r.Outcomes {
		if o.Kind == k {
			out = append(out, o)
		}
	}
	return out
}

func (r *Report) add(k Kind, url, reason string) {
	r.Outcomes = append(r.Outcomes, Outcome{Kind: k, URL: url, Reason: reason})
}

func (r *Report) has(k Kind, url string) bool {
	return slices.ContainsFunc(r.Outcomes, func(o Outcome) bool {
		return o.Kind == k && o.URL == url
	})
}

// Fetched is an issue as fetched from GitHub, with the PRs GitHub links
// as closing it. The sync refresh pass collects these so the footer pass
// does not fetch the same issue twice.
type Fetched struct {
	Issue  plan.Issue
	Linked []gh.PRRef
}

// workers bounds the concurrent GitHub reads of a footer pass.
var workers = 8

// Push is a footer write waiting for confirmation.
type Push struct {
	dir, url, firstBody, remote, footer string
}

// footerHome is one plan in a footer pass: a stub, which holds its issue's
// checklist, or a worktree, which holds PRs. The pass changes plan in
// memory, setting dirty, and bases is what it agreed with GitHub. read
// is the checklists as first read, to tell at save time whether the
// plan changed underneath the pass.
type footerHome struct {
	dir   string
	plan  plan.Plan
	read  checklists
	dirty bool
	bases map[string]string // url → footer agreed with GitHub
}

// errPlanChanged reports a home whose checklists changed on disk between
// the pass's read and its write, so the merge no longer applies.
var errPlanChanged = errors.New("plan changed during sync; rerun")

// checklists maps each issue and PR URL in a plan to its checklist: the
// only part of a plan the footer pass changes.
type checklists map[string]checklistItems

type checklistItems struct {
	deliverable    []plan.Deliverable
	change, deploy []plan.Item
}

// checklistsOf copies p's checklists, since the pass ticks items in place.
func checklistsOf(p plan.Plan) checklists {
	cs := checklists{}
	for _, iss := range p.Issues {
		cs[iss.URL] = checklistItems{slices.Clone(iss.Deliverable),
			slices.Clone(iss.Change), slices.Clone(iss.Deploy)}
	}
	for _, pr := range p.PRs {
		cs[pr.URL] = checklistItems{nil, slices.Clone(pr.Change), slices.Clone(pr.Deploy)}
	}
	return cs
}

// footerTarget is one issue or PR whose footer is synced. info, body, and
// their errors are filled by the concurrent read.
type footerTarget struct {
	home   *footerHome
	url    string
	list   footer.Checklist // points into home.plan
	issue  *plan.Issue      // the issue entry, nil for a PR
	cached bool             // info came from the refresh pass
	lookup bool             // the issue still has to be fetched

	info    Fetched
	infoErr error
	body    string
	bodyErr error
}

// footerPass syncs the footers of a set of plans. Issues are synced only
// from their stubs and PRs only from the plan holding them.
type footerPass struct {
	s       Syncer
	fetched map[string]Fetched
	homes   []*footerHome
	states  map[string]string // PR URL → state, from plans and lookups
	rep     *Report
}

// collect is the read side of a footer pass over dirs: it pulls
// ticks and drift into each plan and returns the pushes that would bring
// GitHub up to date. fetched holds issues the caller already fetched; may
// be nil. Plans are read and merged without their locks, since the
// GitHub reads can be slow; each is locked only for its save.
func (s Syncer) collect(dirs []string, fetched map[string]Fetched,
	rep *Report) ([]Push, error) {
	ps := &footerPass{s: s, fetched: fetched, states: map[string]string{}, rep: rep}
	ps.loadHomes(dirs)
	targets := ps.targets()
	ps.read(targets)
	for _, t := range targets {
		ps.refresh(t)
	}
	var pushes []Push
	for _, t := range targets {
		if push, ok := ps.sync(t); ok {
			pushes = append(pushes, push)
		}
	}
	for _, h := range ps.homes {
		err := h.save()
		if errors.Is(err, errPlanChanged) {
			// Its pushes were merged from the stale read: drop them.
			rep.add(Aborted, h.dir, err.Error())
			pushes = slices.DeleteFunc(pushes, func(p Push) bool {
				return p.dir == h.dir
			})
			continue
		}
		if err != nil {
			return nil, err
		}
	}
	for _, h := range ps.homes {
		for _, iss := range h.plan.Issues {
			if plan.IsHome(h.dir, iss.URL) && readyIssue(iss, ps.findPR) &&
				!rep.has(Closable, iss.URL) {
				rep.add(Closable, iss.URL, "")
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
		p, err := plan.Read(plan.MetaPath(dir))
		if err != nil {
			ps.rep.add(Aborted, dir, err.Error())
			return nil
		}
		h := &footerHome{dir: dir, plan: p, read: checklistsOf(p),
			bases: map[string]string{}}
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
			sd, err := plan.StubDir(iss.URL)
			if err != nil || plan.IsHome(h.dir, iss.URL) {
				continue
			}
			if !plan.IsStub(sd) {
				info, ok := ps.fetched[iss.URL]
				if !ok || len(info.Linked) == 0 {
					continue
				}
				if _, err := plan.EnsureStub(iss); err != nil {
					ps.rep.add(Failed, iss.URL, err.Error())
					continue
				}
				repo, num, _ := plan.IssueRef(iss.URL)
				ps.rep.add(StubCreated, iss.URL, fmt.Sprintf("%s:%d", repo, num))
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
			iss := &h.plan.Issues[i]
			if !plan.IsHome(h.dir, iss.URL) || seen[iss.URL] {
				continue
			}
			seen[iss.URL] = true
			info, cached := ps.fetched[iss.URL]
			if cached {
				ps.drift(h, iss, info)
			}
			t := &footerTarget{home: h, url: iss.URL, list: footer.IssueChecklist(iss), issue: iss,
				cached: cached, lookup: !cached && gh.IssueURLRe.MatchString(iss.URL), info: info}
			if ps.settled(t) {
				continue
			}
			issues = append(issues, t)
		}
	}
	for _, h := range ps.homes {
		for i := range h.plan.PRs {
			pr := &h.plan.PRs[i]
			if pr.URL == "" || seen[pr.URL] {
				continue
			}
			seen[pr.URL] = true
			t := &footerTarget{home: h, url: pr.URL, list: footer.PRChecklist(pr)}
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
	base, ok := readBase(t.home.dir, t.url)
	return ok && base == "" && ps.render(t) == ""
}

// read fetches every target's body, and its issue when needed, with at
// most workers requests in flight.
func (ps *footerPass) read(targets []*footerTarget) {
	sem := make(chan struct{}, max(workers, 1))
	var wg sync.WaitGroup
	for _, t := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if t.lookup {
				iss, linked, err := ps.s.Issue(t.url)
				t.info, t.infoErr = Fetched{Issue: iss, Linked: linked}, err
			}
			t.body, t.bodyErr = ps.s.Store.Body(t.url)
		}()
	}
	wg.Wait()
}

// refresh brings an issue target up to date with GitHub before its merge:
// drift deliverables from a fresh lookup, and ticks for merged PRs.
func (ps *footerPass) refresh(t *footerTarget) {
	if t.issue == nil {
		return
	}
	if t.lookup && t.infoErr != nil {
		ps.rep.add(Failed, t.url, t.infoErr.Error())
	} else if t.lookup {
		ps.drift(t.home, t.issue, t.info)
	}
	haveInfo := t.cached || t.lookup && t.infoErr == nil
	ps.tickMerged(t.home, t.issue, t.info, haveInfo)
}

// sync merges one target's footer with GitHub's, recording pulled ticks,
// and returns the push it needs, if any. Conflicts, malformed footers, and
// text that cannot be rendered safely write nothing for the URL.
func (ps *footerPass) sync(t *footerTarget) (Push, bool) {
	h, rep := t.home, ps.rep
	if err := t.list.Check(ps.closes(t)); err != nil {
		rep.add(Conflict, t.url, "cannot render footer: "+err.Error())
		return Push{}, false
	}
	if t.bodyErr != nil {
		rep.add(Aborted, t.url, t.bodyErr.Error())
		return Push{}, false
	}
	remote, _, err := footer.Extract(t.body)
	if err != nil {
		rep.add(Conflict, t.url, err.Error())
		return Push{}, false
	}
	local := ps.render(t)
	base, _ := readBase(h.dir, t.url)
	r := footer.Merge(footer.NormalizeEOL(base), local, remote)
	if r.Conflict != "" {
		rep.Outcomes = append(rep.Outcomes, Outcome{Kind: Conflict, URL: t.url,
			Reason: r.Conflict, Diff: footer.LineDiff(remote, local)})
		return Push{}, false
	}
	if r.Import {
		parsed := footer.Parse(remote)
		lost := parsed.LostJobs(t.list)
		if err := parsed.Apply(t.list); err != nil {
			rep.add(Conflict, t.url, "cannot import footer: "+err.Error())
			return Push{}, false
		}
		h.dirty = true
		rep.add(Imported, t.url, fmt.Sprintf("%d items", t.list.Len()))
		for _, l := range lost {
			rep.add(Unlinked, t.url, fmt.Sprintf("%s (%s)", l.Job, l.Item))
		}
	}
	t.list.SetChecks(r.Local)
	for _, k := range r.PullChanges {
		h.dirty = true
		rep.add(Pulled, t.url, footer.KeyLabel(k))
	}
	merged := ps.render(t)
	if r.PushFooter && merged != remote {
		if err := footer.CheckSpliced(t.body, merged); err != nil {
			rep.add(Conflict, t.url, "cannot render footer: "+err.Error())
			return Push{}, false
		}
		return Push{dir: h.dir, url: t.url, firstBody: t.body,
			remote: remote, footer: merged}, true
	}
	h.bases[t.url] = remote
	return Push{}, false
}

// drift appends `closes <url>` for each PR GitHub reports as closing the
// issue that its deliverables miss.
func (ps *footerPass) drift(h *footerHome, iss *plan.Issue, info Fetched) {
	for _, l := range info.Linked {
		if l.URL == "" || slices.ContainsFunc(iss.Deliverable, func(d plan.Deliverable) bool {
			u, ok := deliverablePR(d.Text)
			return ok && u == l.URL
		}) {
			continue
		}
		d := plan.Deliverable{Text: "closes " + l.URL}
		iss.Deliverable = append(iss.Deliverable, d)
		h.dirty = true
		ps.rep.add(Drift, iss.URL, l.URL)
	}
}

// tickMerged ticks PR and `closes` deliverables whose PR merged, and notes
// `closes` PRs that merged while the issue is still open.
func (ps *footerPass) tickMerged(h *footerHome, iss *plan.Issue, info Fetched, haveInfo bool) {
	for j := range iss.Deliverable {
		d := &iss.Deliverable[j]
		url, ok := deliverablePR(d.Text)
		if !ok {
			continue
		}
		state, err := ps.prState(url)
		if err != nil {
			ps.rep.add(Failed, url, err.Error())
			continue
		}
		if state != "MERGED" {
			continue
		}
		if !d.Done {
			d.Done = true
			h.dirty = true
		}
		if _, closes := closesTarget(d.Text); closes && haveInfo && !info.Issue.Closed {
			ps.rep.add(MergedOpen, iss.URL, url)
		}
	}
}

// prState returns a PR's state (OPEN, MERGED, CLOSED) from the pass's
// plans, else from GitHub, caching lookups.
func (ps *footerPass) prState(url string) (string, error) {
	if s, ok := ps.states[url]; ok {
		return s, nil
	}
	pr, _, err := ps.s.PR(url)
	if err != nil {
		return "", fmt.Errorf("pr state: %w", err)
	}
	ps.states[url] = pr.State
	return pr.State, nil
}

// issueFor returns the entry holding url's checklist: from the pass when
// its stub is loaded, else from the stub on disk, else iss.
func (ps *footerPass) issueFor(iss plan.Issue) plan.Issue {
	for _, h := range ps.homes {
		if !plan.IsHome(h.dir, iss.URL) {
			continue
		}
		for _, x := range h.plan.Issues {
			if x.URL == iss.URL {
				return x
			}
		}
	}
	return plan.StubIssue(iss)
}

// closesRefs returns the issue references a PR's footer must carry as
// Closes lines: every issue in p whose stub lists `closes <prURL>`.
func (ps *footerPass) closesRefs(p plan.Plan, prURL string) []string {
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

// closes returns the Closes refs t's footer carries: none for an issue.
func (ps *footerPass) closes(t *footerTarget) []string {
	if t.issue != nil {
		return nil
	}
	return ps.closesRefs(t.home.plan, t.url)
}

// render renders t's footer as it stands in the pass.
func (ps *footerPass) render(t *footerTarget) string {
	return t.list.Render(ps.closes(t))
}

// findPR returns the [[pr]] entry for url from the pass, else from any
// plan under ~/w.
func (ps *footerPass) findPR(url string) (plan.PR, bool) {
	for _, h := range ps.homes {
		for _, pr := range h.plan.PRs {
			if pr.URL == url {
				return pr, true
			}
		}
	}
	return findPR(plan.Plan{}, url)
}

// save writes h's plan when the pass changed it, and only then stores
// the agreed bases. It locks the plan and re-reads it, so edits made
// during the pass survive. It returns errPlanChanged, writing nothing,
// when a checklist the pass changed or agreed on also changed on disk.
func (h *footerHome) save() (err error) {
	if !h.dirty && len(h.bases) == 0 {
		return nil
	}
	unlock, err := plan.Lock(h.dir)
	if err != nil {
		return fmt.Errorf("footers %s: %w", h.dir, err)
	}
	defer func() { err = errors.Join(err, unlock()) }()
	fresh, err := plan.Read(plan.MetaPath(h.dir))
	if err != nil {
		return fmt.Errorf("footers %s: %w", h.dir, err)
	}
	if !h.apply(&fresh) {
		return errPlanChanged
	}
	if h.dirty {
		if err := plan.Write(fresh); err != nil {
			return fmt.Errorf("footers %s: %w", h.dir, err)
		}
	}
	for url, footer := range h.bases {
		if err := writeBase(h.dir, url, footer); err != nil {
			return fmt.Errorf("footers %s: %w", h.dir, err)
		}
	}
	return nil
}

// apply copies each checklist the pass changed into fresh. It reports
// false, leaving fresh partly changed, when fresh's copy of one of them,
// or of one whose base the pass agreed on, is not the one the pass read.
func (h *footerHome) apply(fresh *plan.Plan) bool {
	now := checklistsOf(*fresh)
	for url := range h.bases {
		if !reflect.DeepEqual(now[url], h.read[url]) {
			return false
		}
	}
	for url, want := range checklistsOf(h.plan) {
		was, ok := h.read[url]
		if ok && reflect.DeepEqual(was, want) {
			continue
		}
		if !ok || !reflect.DeepEqual(now[url], was) {
			return false
		}
		for i := range fresh.Issues {
			if iss := &fresh.Issues[i]; iss.URL == url {
				iss.Deliverable, iss.Change, iss.Deploy = want.deliverable, want.change, want.deploy
			}
		}
		for i := range fresh.PRs {
			if pr := &fresh.PRs[i]; pr.URL == url {
				pr.Change, pr.Deploy = want.change, want.deploy
			}
		}
	}
	return true
}

// pushFooters writes each push: it re-reads the body and aborts that URL
// if it changed since it was first read, else splices in the footer and
// stores the base.
func pushFooters(pushes []Push, store BodyStore, rep *Report) error {
	for _, ps := range pushes {
		now, err := store.Body(ps.url)
		if err != nil {
			rep.add(Aborted, ps.url, err.Error())
			continue
		}
		if now != ps.firstBody {
			rep.add(Aborted, ps.url, "changed on GitHub while syncing")
			continue
		}
		body, err := footer.Splice(now, ps.footer)
		if err != nil {
			rep.add(Conflict, ps.url, err.Error())
			continue
		}
		if err := store.SetBody(ps.url, body); err != nil {
			rep.add(Aborted, ps.url, err.Error())
			continue
		}
		if err := writeBase(ps.dir, ps.url, ps.footer); err != nil {
			return fmt.Errorf("push %s: %w", ps.url, err)
		}
		rep.add(Pushed, ps.url, "")
	}
	return nil
}

// pushSummary is the URL and footer diff of every push, shown before the
// one confirmation.
func pushSummary(pushes []Push) string {
	var b strings.Builder
	for _, ps := range pushes {
		fmt.Fprintf(&b, "%s\n%s\n", ps.url, footer.LineDiff(ps.remote, ps.footer))
	}
	return tty.Escape(b.String())
}

// Ready lists the open issues in p, read from their stubs, whose
// `closes` PRs are all ticked (merged) with every deploy item done. PRs
// are found in p, then in any plan under ~/w. Uses local state only.
// An issue whose URL is not a plain GitHub issue URL is never listed,
// since callers print it.
func Ready(p plan.Plan) []string {
	var out []string
	for _, iss := range p.Issues {
		if !gh.IssueURLRe.MatchString(iss.URL) {
			continue
		}
		find := func(url string) (plan.PR, bool) { return findPR(p, url) }
		if readyIssue(plan.StubIssue(iss), find) && !slices.Contains(out, iss.URL) {
			out = append(out, iss.URL)
		}
	}
	return out
}

// readyIssue reports whether iss is open with at least one `closes`
// deliverable, all ticked, and their PRs' deploy items all done.
func readyIssue(iss plan.Issue, find func(url string) (plan.PR, bool)) bool {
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
		undone := func(it plan.Item) bool { return !it.Done }
		if !d.Done || !found || slices.ContainsFunc(pr.Deploy, undone) {
			return false
		}
	}
	return closing > 0
}

// closesTarget returns the PR URL of a `closes <url>` deliverable.
func closesTarget(text string) (string, bool) {
	rest, ok := strings.CutPrefix(text, "closes ")
	if !ok || !gh.PRURLRe.MatchString(strings.TrimSpace(rest)) {
		return "", false
	}
	return strings.TrimSpace(rest), true
}

// deliverablePR returns the PR a deliverable names: a bare PR URL or a
// `closes <url>` line.
func deliverablePR(text string) (string, bool) {
	if gh.PRURLRe.MatchString(strings.TrimSpace(text)) {
		return strings.TrimSpace(text), true
	}
	return closesTarget(text)
}

// issueRefFrom formats issueURL for a Closes line in prURL's repo: `#N`
// in the same repo, else `owner/repo#N`.
func issueRefFrom(issueURL, prURL string) string {
	owner, repo, n, err := gh.ParseURL(issueURL)
	if err != nil {
		return issueURL
	}
	prOwner, prRepo, _, err := gh.ParseURL(prURL)
	if err == nil && owner == prOwner && repo == prRepo {
		return "#" + strconv.Itoa(n)
	}
	return fmt.Sprintf("%s/%s#%d", owner, repo, n)
}

// findPR returns the [[pr]] entry for url from p, else from any plan under
// ~/w.
func findPR(p plan.Plan, url string) (plan.PR, bool) {
	for _, pr := range p.PRs {
		if pr.URL == url {
			return pr, true
		}
	}
	paths, err := plan.Glob()
	if err != nil {
		return plan.PR{}, false
	}
	for _, path := range paths {
		other, err := plan.Read(path)
		if err != nil {
			continue
		}
		for _, pr := range other.PRs {
			if pr.URL == url {
				return pr, true
			}
		}
	}
	return plan.PR{}, false
}

// Fetch is the read side of the footer pass in `work sync`.
// It folds worktree issue checklists into their stubs,
// pulls ticks and drift into every plan,
// and returns the GitHub updates still pending with what it did.
// It never writes to GitHub and never prompts.
// fetched holds issues the caller already fetched; may be nil.
func (s Syncer) Fetch(dirs []string, fetched map[string]Fetched) ([]Push, Report, error) {
	s = s.withDefaults()
	var rep Report
	for _, dir := range dirs {
		if plan.IsStub(dir) {
			continue
		}
		folded, err := s.Fold(dir)
		if err != nil {
			rep.add(Aborted, dir, err.Error())
			continue
		}
		for _, url := range folded {
			rep.add(Folded, url, plan.RelPath(dir))
		}
	}
	pushes, err := s.collect(dirs, fetched, &rep)
	if err != nil {
		return nil, rep, fmt.Errorf("footers: %w", err)
	}
	return pushes, rep, nil
}

// Offer passes one summary of pushes (URL plus footer diff) to Confirm,
// and writes each approved update with the re-read guard. Without a
// terminal, or under --yes, it writes nothing and reports the hold.
func (s Syncer) Offer(pushes []Push, terminal, yes bool) (Report, error) {
	s = s.withDefaults()
	return s.offer(pushes, terminal, yes, s.Confirm)
}

// offer is Offer with the confirm step given.
func (s Syncer) offer(pushes []Push, terminal, yes bool,
	confirm func(summary string) bool) (Report, error) {
	var rep Report
	n := len(pushes)
	switch {
	case n == 0:
		return rep, nil
	case !terminal:
		rep.Pending, rep.Held = n, NoTerminal
	case yes:
		rep.Pending, rep.Held = n, YesFlag
	case !confirm(pushSummary(pushes)):
		rep.Pending, rep.Held = n, Declined
	default:
		if err := pushFooters(pushes, s.Store, &rep); err != nil {
			return rep, fmt.Errorf("update: %w", err)
		}
	}
	return rep, nil
}

// Live drops pushes whose plan is gone, such as a worktree removed
// by auto-close, so a base is never written into a removed dir.
func Live(pushes []Push) []Push {
	var out []Push
	for _, ps := range pushes {
		if _, err := os.Stat(plan.MetaPath(ps.dir)); err == nil {
			out = append(out, ps)
		}
	}
	return out
}
