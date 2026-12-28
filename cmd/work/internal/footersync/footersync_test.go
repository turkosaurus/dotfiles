package footersync

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/gh"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plantest"
)

// fakeStore is an in-memory BodyStore, safe for the pass's concurrent
// reads. changed, when set for a URL, is the body returned on every read
// after the first.
type fakeStore struct {
	mu      sync.Mutex
	bodies  map[string]string
	changed map[string]string
	reads   map[string]int
	sets    []string
	onRead  func(url string) // called on each read, when set
}

func newFakeStore(bodies map[string]string) *fakeStore {
	return &fakeStore{bodies: bodies, changed: map[string]string{}, reads: map[string]int{}}
}

func (f *fakeStore) Body(url string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads[url]++
	if f.onRead != nil {
		f.onRead(url)
	}
	if c, ok := f.changed[url]; ok && f.reads[url] > 1 {
		return c, nil
	}
	return f.bodies[url], nil
}

func (f *fakeStore) SetBody(url, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sets = append(f.sets, url)
	f.bodies[url] = body
	return nil
}

// syncFooters writes p, runs one footer pass over dir, pushes through
// confirm when canPush (else counts the pushes pending), and reads p back.
func syncFooters(dir string, p *plan.Plan, store BodyStore, canPush bool,
	confirm func(string) bool) (Report, error) {
	p.Path = plan.MetaPath(dir)
	if err := plan.Write(*p); err != nil {
		return Report{}, err
	}
	var rep Report
	pushes, err := syncer(store).collect([]string{dir}, nil, &rep)
	switch {
	case err != nil:
	case !canPush || len(pushes) > 0 && !confirm(pushSummary(pushes)):
		rep.Pending = len(pushes)
	default:
		err = pushFooters(pushes, store, &rep)
	}
	back, rerr := plan.Read(p.Path)
	if rerr != nil {
		return rep, rerr
	}
	*p = back
	return rep, err
}

// storedBase is the stored base footer for url in dir, "" when none.
func storedBase(dir, url string) string {
	base, _ := readBase(dir, url)
	return base
}

const (
	fsIssue = "https://github.com/o/engineering/issues/4400"
	fsPR    = "https://github.com/o/cloud/pull/12"
)

// issueLookup and prLookup are the GitHub lookups of the Syncer that
// syncer builds. Tests swap them for fakes.
var (
	issueLookup = gh.Issue
	prLookup    = gh.PR
)

// syncer returns a Syncer on store whose lookups are issueLookup and
// prLookup as they stand when it calls them.
func syncer(store BodyStore) Syncer {
	return Syncer{
		Store: store,
		Issue: func(url string) (plan.Issue, []gh.PRRef, error) { return issueLookup(url) },
		PR:    func(url string) (plan.PR, []gh.IssueRef, error) { return prLookup(url) },
	}.withDefaults()
}

// noGitHub swaps the issue and PR lookups for fakes that report no linked
// PRs and fail the test on any PR lookup not listed in prs.
func noGitHub(t *testing.T, prs map[string]plan.PR) {
	t.Helper()
	plantest.Swap(t, &issueLookup, plantest.IssueLookup)
	plantest.Swap(t, &prLookup, plantest.PRLookup(t, prs))
}

func yes(string) bool { return true }
func no(string) bool  { return false }

func TestSyncFootersFirstPush(t *testing.T) {
	plantest.WorkDir(t)
	noGitHub(t, nil)
	dir, p := plantest.Stub(t, fsIssue, plan.Deliverable{Text: "runbook"})
	store := newFakeStore(map[string]string{fsIssue: "Issue text"})
	rep, err := syncFooters(dir, &p, store, true, yes)
	require.NoError(t, err, "syncFooters")
	assert.Equal(t, "Issue text\n\n"+renderIssue(p.Issues[0]), store.bodies[fsIssue], "body")
	assert.Len(t, rep.Of(Pushed), 1, "report %+v", rep)
	assert.Equal(t, renderIssue(p.Issues[0]), storedBase(dir, fsIssue), "base")
}

func TestSyncFootersBodyChangedMidSync(t *testing.T) {
	plantest.WorkDir(t)
	noGitHub(t, nil)
	dir, p := plantest.Stub(t, fsIssue, plan.Deliverable{Text: "runbook"})
	store := newFakeStore(map[string]string{fsIssue: "v1"})
	store.changed[fsIssue] = "v2 edited on github"
	rep, err := syncFooters(dir, &p, store, true, yes)
	require.NoError(t, err)
	assert.Empty(t, store.sets)
	if aborted := rep.Of(Aborted); assert.Len(t, aborted, 1, "report=%+v", rep) {
		assert.Equal(t, Outcome{Kind: Aborted, URL: fsIssue,
			Reason: "changed on GitHub while syncing"}, aborted[0])
	}
	assert.Empty(t, storedBase(dir, fsIssue), "base written for an aborted push")
}

func TestSyncFootersConflict(t *testing.T) {
	plantest.WorkDir(t)
	noGitHub(t, nil)
	dir, p := plantest.Stub(t, fsIssue, plan.Deliverable{Text: "a"})
	base := renderIssue(p.Issues[0])
	require.NoError(t, writeBase(dir, fsIssue, base))
	remote := renderIssue(plan.Issue{Deliverable: []plan.Deliverable{{Text: "a"}, {Text: "added on github"}}})
	store := newFakeStore(map[string]string{fsIssue: remote})
	p.Issues[0].Deliverable[0].Done = true
	p.Issues[0].Deliverable = append(p.Issues[0].Deliverable, plan.Deliverable{Text: "added here"})
	before := p.Issues
	rep, err := syncFooters(dir, &p, store, true, yes)
	require.NoError(t, err)
	assert.Empty(t, store.sets)
	if c := rep.Of(Conflict); assert.Len(t, c, 1, "report=%+v", rep) {
		assert.Equal(t, fsIssue, c[0].URL)
		assert.Contains(t, c[0].Diff, "added on github")
	}
	assert.Equal(t, before, p.Issues, "conflict changed local state")
	assert.Equal(t, base, storedBase(dir, fsIssue), "conflict changed base")
}

func TestSyncFootersMalformedIsConflict(t *testing.T) {
	plantest.WorkDir(t)
	noGitHub(t, nil)
	dir, p := plantest.Stub(t, fsIssue, plan.Deliverable{Text: "a"})
	f := renderIssue(p.Issues[0])
	store := newFakeStore(map[string]string{fsIssue: f + "\n" + f})
	rep, err := syncFooters(dir, &p, store, true, yes)
	require.NoError(t, err)
	assert.Empty(t, store.sets)
	if c := rep.Of(Conflict); assert.Len(t, c, 1, "report=%+v", rep) {
		assert.Contains(t, c[0].Reason, "malformed footer")
	}
}

func TestSyncFootersPreservesOutsideText(t *testing.T) {
	plantest.WorkDir(t)
	noGitHub(t, nil)
	dir, p := plantest.Stub(t, fsIssue, plan.Deliverable{Text: "a"})
	old := renderIssue(p.Issues[0])
	require.NoError(t, writeBase(dir, fsIssue, old))
	before, after := "## Context\r\nsee *notes*  \n\n", "\n\n> quoted tail"
	store := newFakeStore(map[string]string{fsIssue: before + old + after})
	p.Issues[0].Deliverable[0].Done = true
	_, err := syncFooters(dir, &p, store, true, yes)
	require.NoError(t, err)
	assert.Equal(t, before+renderIssue(p.Issues[0])+after, store.bodies[fsIssue], "body")
}

func TestSyncFootersMergedClosesTicksAndReady(t *testing.T) {
	plantest.WorkDir(t)
	// The PR lives in a worktree whose deploy items are done.
	wt := filepath.Join(plan.WorkDir, "cloud", "probe")
	plantest.WriteMeta(t, wt, plan.Plan{Title: "probe", Status: plan.StatusWorking, PRs: []plan.PR{{
		URL:    fsPR,
		State:  "MERGED",
		Deploy: []plan.Item{{Action: "roll", Done: true}},
	}}})
	noGitHub(t, map[string]plan.PR{fsPR: {URL: fsPR, State: "MERGED"}})
	dir, p := plantest.Stub(t, fsIssue, plan.Deliverable{Text: "closes " + fsPR}, plan.Deliverable{Text: "runbook", Done: true})
	store := newFakeStore(map[string]string{fsIssue: ""})
	rep, err := syncFooters(dir, &p, store, true, yes)
	require.NoError(t, err)
	assert.True(t, p.Issues[0].Deliverable[0].Done, "merged closes PR not ticked")
	assert.Equal(t, []Outcome{{Kind: Closable, URL: fsIssue}}, rep.Of(Closable),
		"ready to close not reported")
	assert.Contains(t, store.bodies[fsIssue], "- [x] closes "+fsPR, "tick not pushed")
	assert.Equal(t, []string{fsIssue}, Ready(p), "Ready")
}

func TestSyncFootersNotReadyWithOpenDeploy(t *testing.T) {
	plantest.WorkDir(t)
	wt := filepath.Join(plan.WorkDir, "cloud", "probe")
	plantest.WriteMeta(t, wt, plan.Plan{Title: "probe", Status: plan.StatusWorking, PRs: []plan.PR{{
		URL: fsPR, State: "MERGED", Deploy: []plan.Item{{Action: "roll"}},
	}}})
	noGitHub(t, map[string]plan.PR{fsPR: {URL: fsPR, State: "MERGED"}})
	dir, p := plantest.Stub(t, fsIssue, plan.Deliverable{Text: "closes " + fsPR})
	rep, err := syncFooters(dir, &p, newFakeStore(map[string]string{fsIssue: ""}), false, no)
	require.NoError(t, err)
	assert.Empty(t, rep.Of(Closable), "ready reported with an open deploy item")
}

func TestSyncFootersIssueOnlyFromStub(t *testing.T) {
	plantest.WorkDir(t)
	plantest.Stub(t, fsIssue, plan.Deliverable{Text: "runbook"})
	noGitHub(t, nil)
	wt := filepath.Join(plan.WorkDir, "cloud", "probe")
	// A stale worktree copy of the checklist must never be rendered.
	p := plan.Plan{Title: "probe", Status: plan.StatusWorking,
		Issues: []plan.Issue{{URL: fsIssue, Title: "probe", Deliverable: []plan.Deliverable{{Text: "worktree copy"}}}},
		PRs:    []plan.PR{{URL: fsPR, Change: []plan.Item{{Action: "retry"}}}},
	}
	plantest.WriteMeta(t, wt, p)
	store := newFakeStore(map[string]string{fsIssue: "keep me", fsPR: "pr body"})
	_, err := syncFooters(wt, &p, store, true, yes)
	require.NoError(t, err)
	assert.Equal(t, 2, store.reads[fsIssue], "issue reads")
	assert.Contains(t, store.bodies[fsIssue], "- [ ] runbook", "issue footer not from the stub")
	assert.NotContains(t, store.bodies[fsIssue], "worktree copy", "issue footer not from the stub")
	assert.Contains(t, store.bodies[fsPR], "- [ ] retry", "PR footer not pushed")
}

func TestSyncFootersClosesLine(t *testing.T) {
	plantest.WorkDir(t)
	plantest.Stub(t, fsIssue, plan.Deliverable{Text: "closes " + fsPR})
	noGitHub(t, nil)
	wt := filepath.Join(plan.WorkDir, "cloud", "probe")
	p := plan.Plan{Title: "probe", Status: plan.StatusWorking,
		Issues: []plan.Issue{{URL: fsIssue}},
		PRs:    []plan.PR{{URL: fsPR, State: "OPEN"}},
	}
	plantest.WriteMeta(t, wt, p)
	store := newFakeStore(map[string]string{fsPR: "pr body"})
	_, err := syncFooters(wt, &p, store, true, yes)
	require.NoError(t, err)
	assert.Contains(t, store.bodies[fsPR], "Closes o/engineering#4400", "Closes line missing")
}

func TestSyncFootersDrift(t *testing.T) {
	plantest.WorkDir(t)
	other := "https://github.com/o/cloud/pull/99"
	noGitHub(t, map[string]plan.PR{other: {URL: other, State: "OPEN"}})
	issueLookup = func(url string) (plan.Issue, []gh.PRRef, error) {
		return plan.Issue{URL: url}, []gh.PRRef{{URL: other}}, nil
	}
	dir, p := plantest.Stub(t, fsIssue, plan.Deliverable{Text: "runbook"})
	rep, err := syncFooters(dir, &p, newFakeStore(map[string]string{fsIssue: ""}), false, no)
	require.NoError(t, err)
	ds := p.Issues[0].Deliverable
	if assert.Len(t, ds, 2, "drift not appended: %+v", ds) {
		assert.Equal(t, "closes "+other, ds[1].Text, "drift not appended")
	}
	assert.Equal(t, []Outcome{{Kind: Drift, URL: fsIssue, Reason: other}}, rep.Of(Drift),
		"drift not reported")
}

func TestSyncFootersMergedButIssueOpen(t *testing.T) {
	plantest.WorkDir(t)
	noGitHub(t, map[string]plan.PR{fsPR: {URL: fsPR, State: "MERGED"}})
	dir, p := plantest.Stub(t, fsIssue, plan.Deliverable{Text: "closes " + fsPR})
	rep, err := syncFooters(dir, &p, newFakeStore(map[string]string{fsIssue: ""}), false, no)
	require.NoError(t, err)
	assert.Equal(t, []Outcome{{Kind: MergedOpen, URL: fsIssue, Reason: fsPR}},
		rep.Of(MergedOpen), "merged-but-open not reported")
}

func TestFooterSyncPullsOnly(t *testing.T) {
	plantest.WorkDir(t)
	noGitHub(t, nil)
	dir, p := plantest.Stub(t, fsIssue, plan.Deliverable{Text: "a"}, plan.Deliverable{Text: "b"})
	require.NoError(t, writeBase(dir, fsIssue, renderIssue(p.Issues[0])))
	remote := renderIssue(plan.Issue{Deliverable: []plan.Deliverable{{Text: "a", Done: true}, {Text: "b"}}})
	// A local tick on b waits to be pushed.
	p.Issues[0].Deliverable[1].Done = true
	require.NoError(t, plan.Write(p))
	store := newFakeStore(map[string]string{fsIssue: remote})
	pushes, rep, err := syncer(store).Fetch([]string{dir}, nil)
	require.NoError(t, err, "Fetch")
	assert.Empty(t, store.sets, "fetch wrote to GitHub")
	assert.Len(t, pushes, 1, "report %+v", rep)
	assert.Len(t, rep.Of(Pulled), 1, "report %+v", rep)
	back, err := plan.Read(plan.MetaPath(dir))
	require.NoError(t, err)
	d := back.Issues[0].Deliverable
	assert.True(t, d[0].Done, "tick not pulled: %+v", d)
	assert.True(t, d[1].Done, "local tick lost: %+v", d)
}

func TestSyncFootersBadInputIsConflict(t *testing.T) {
	plantest.WorkDir(t)
	noGitHub(t, nil)
	dir, p := plantest.Stub(t, fsIssue, plan.Deliverable{Text: "two\nlines"})
	p.PRs = []plan.PR{{URL: fsPR, State: "OPEN", Change: []plan.Item{{Action: "fine"}}}}
	store := newFakeStore(map[string]string{fsIssue: "", fsPR: ""})
	rep, err := syncFooters(dir, &p, store, true, yes)
	require.NoError(t, err)
	if c := rep.Of(Conflict); assert.Len(t, c, 1) {
		assert.Equal(t, fsIssue, c[0].URL)
		assert.Contains(t, c[0].Reason, "cannot render footer")
	}
	assert.Equal(t, []string{fsPR}, store.sets, "want only the PR set")
}

func TestSyncFootersCRLFRemoteInSync(t *testing.T) {
	plantest.WorkDir(t)
	noGitHub(t, nil)
	dir, p := plantest.Stub(t, fsIssue, plan.Deliverable{Text: "a", Done: true})
	f := renderIssue(p.Issues[0])
	require.NoError(t, writeBase(dir, fsIssue, f))
	store := newFakeStore(map[string]string{fsIssue: "web edit\r\n\r\n" + strings.ReplaceAll(f, "\n", "\r\n")})
	rep, err := syncFooters(dir, &p, store, true, func(string) bool {
		assert.Fail(t, "asked to push a footer that only differs in line endings")
		return false
	})
	require.NoError(t, err)
	assert.Empty(t, store.sets)
	assert.Empty(t, rep.Of(Conflict), "report=%+v", rep)
}

func TestFooterFetchThenUpdate(t *testing.T) {
	plantest.WorkDir(t)
	noGitHub(t, nil)
	stub, _ := plantest.Stub(t, fsIssue, plan.Deliverable{Text: "runbook"})
	wt := filepath.Join(plan.WorkDir, "cloud", "probe")
	plantest.WriteMeta(t, wt, plan.Plan{Title: "probe", Status: plan.StatusWorking,
		Issues: []plan.Issue{{URL: fsIssue}},
		PRs:    []plan.PR{{URL: fsPR, State: "OPEN", Change: []plan.Item{{Action: "retry"}}}},
	})

	// Fetch: nothing written, both pending.
	store := newFakeStore(map[string]string{fsIssue: "", fsPR: ""})
	pushes, _, err := syncer(store).Fetch([]string{stub, wt}, nil)
	require.NoError(t, err)
	assert.Empty(t, store.sets)
	assert.Len(t, pushes, 2, "pending")

	// Update step: one combined confirmation, then both written.
	calls := 0
	rep, err := updateAll(t, []string{stub, wt}, store, func(string) bool {
		calls++
		return true
	})
	require.NoError(t, err)
	assert.Equal(t, 1, calls, "confirm calls")
	assert.Len(t, store.sets, 2)
	assert.Len(t, rep.Of(Pushed), 2, "report %+v", rep)
}

func TestFooterSyncSharedStubOnce(t *testing.T) {
	plantest.WorkDir(t)
	noGitHub(t, nil)
	plantest.Stub(t, fsIssue, plan.Deliverable{Text: "runbook"})
	var dirs []string
	for _, b := range []string{"one", "two"} {
		d := filepath.Join(plan.WorkDir, "cloud", b)
		plantest.WriteMeta(t, d, plan.Plan{Title: b, Status: plan.StatusWorking, Issues: []plan.Issue{{URL: fsIssue}}})
		dirs = append(dirs, d)
	}
	store := newFakeStore(map[string]string{fsIssue: ""})
	rep, err := updateAll(t, dirs, store, yes)
	require.NoError(t, err)
	assert.Equal(t, 2, store.reads[fsIssue], "reads; report %+v", rep)
	assert.Equal(t, []string{fsIssue}, store.sets, "sets; report %+v", rep)
}

// updateAll collects the pending updates for dirs and offers them as
// work sync does on a terminal without --yes.
func updateAll(t *testing.T, dirs []string, store BodyStore,
	confirm func(string) bool) (Report, error) {
	t.Helper()
	var rep Report
	s := syncer(store)
	pushes, err := s.collect(dirs, nil, &rep)
	if err != nil {
		return rep, err
	}
	return s.offer(pushes, true, false, confirm)
}

func TestPushSummaryEscapesRemote(t *testing.T) {
	remote := footerOpen + "\n### Deliverables\n- [ ] a\x1b[2J\r\u202eevil\n" + footerClose
	s := pushSummary([]Push{{url: fsIssue, remote: remote, footer: footerOpen + "\n" + footerClose}})
	for _, raw := range []string{"\x1b", "\r", "\u202e"} {
		assert.NotContains(t, s, raw, "summary holds raw %q", raw)
	}
	for _, esc := range []string{`\x{1b}`, `\x{0d}`, `\u{202e}`} {
		assert.Contains(t, s, esc)
	}
}

func TestFooterPassNoChecklistReadOnce(t *testing.T) {
	plantest.WorkDir(t)
	noGitHub(t, nil)
	// A bare stub, and a worktree linking it and another issue with no
	// stub, holding a PR without checklists.
	stub, err := plan.NewStub(plan.Issue{URL: fsIssue, Title: "probe"}, plan.StatusOpen, time.Time{})
	require.NoError(t, err)
	wt := filepath.Join(plan.WorkDir, "cloud", "probe")
	plantest.WriteMeta(t, wt, plan.Plan{Title: "probe", Status: plan.StatusWorking,
		Issues: []plan.Issue{{URL: fsIssue}, {URL: "https://github.com/o/cloud/issues/9"}},
		PRs:    []plan.PR{{URL: fsPR, State: "OPEN"}},
	})
	store := newFakeStore(map[string]string{fsIssue: "no footer", fsPR: ""})
	dir := filepath.Dir(filepath.Dir(stub.Path))
	// Never synced: each target is read once, and with no footer on
	// either side an empty base is stored.
	_, rep, err := syncer(store).Fetch([]string{dir, wt}, nil)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{fsIssue: 1, fsPR: 1}, store.reads, "first pass reads")
	for _, c := range []struct{ dir, url string }{{dir, fsIssue}, {wt, fsPR}} {
		base, ok := readBase(c.dir, c.url)
		assert.True(t, ok, "%s base missing; want empty marker", c.url)
		assert.Empty(t, base, "%s base; want empty marker", c.url)
	}
	assert.Empty(t, rep.Outcomes)
	assert.Empty(t, store.sets)

	// Settled: no GitHub call of any kind.
	savedIssue, savedPR := issueLookup, prLookup
	t.Cleanup(func() { issueLookup, prLookup = savedIssue, savedPR })
	issueLookup = func(url string) (plan.Issue, []gh.PRRef, error) {
		assert.Fail(t, "issue lookup", url)
		return plan.Issue{}, nil, nil
	}
	prLookup = func(url string) (plan.PR, []gh.IssueRef, error) {
		assert.Fail(t, "pr lookup", url)
		return plan.PR{}, nil, nil
	}
	store.reads = map[string]int{}
	_, rep, err = syncer(store).Fetch([]string{dir, wt}, nil)
	require.NoError(t, err)
	assert.Empty(t, store.reads, "second pass read bodies")
	assert.Empty(t, rep.Outcomes)
}

func TestFooterPassReusesFetched(t *testing.T) {
	plantest.WorkDir(t)
	savedIssue := issueLookup
	t.Cleanup(func() { issueLookup = savedIssue })
	noGitHub(t, nil)
	issueLookup = func(url string) (plan.Issue, []gh.PRRef, error) {
		assert.Fail(t, "issue looked up again", url)
		return plan.Issue{}, nil, nil
	}
	// The refresh pass saw the worktree's PR closing an issue with no stub:
	// the drift deliverable needs a home, so the stub is created.
	wt := filepath.Join(plan.WorkDir, "cloud", "probe")
	plantest.WriteMeta(t, wt, plan.Plan{Title: "probe", Status: plan.StatusWorking,
		Issues: []plan.Issue{{URL: fsIssue, Title: "probe"}},
		PRs:    []plan.PR{{URL: fsPR, State: "OPEN"}},
	})
	fetched := map[string]Fetched{fsIssue: {Issue: plan.Issue{URL: fsIssue}, Linked: []gh.PRRef{{URL: fsPR}}}}
	store := newFakeStore(map[string]string{fsIssue: "", fsPR: ""})
	_, rep, err := syncer(store).Fetch([]string{wt}, fetched)
	require.NoError(t, err)
	assert.Equal(t, []Outcome{{Kind: StubCreated, URL: fsIssue, Reason: "engineering:4400"}},
		rep.Of(StubCreated))
	sd, _ := plan.StubDir(fsIssue)
	sp, err := plan.Read(plan.MetaPath(sd))
	require.NoError(t, err, "stub not created")
	ds := sp.Issues[0].Deliverable
	if assert.Len(t, ds, 1, "stub deliverables = %+v", ds) {
		assert.Equal(t, "closes "+fsPR, ds[0].Text, "stub deliverables")
	}
	wp, err := plan.Read(plan.MetaPath(wt))
	require.NoError(t, err)
	assert.False(t, wp.Issues[0].HasChecklist(), "drift written to the worktree: %+v", wp.Issues)
	assert.Empty(t, store.sets, "fetch wrote to GitHub")
}

func TestFooterPassConcurrentMatchesSequential(t *testing.T) {
	saved := workers
	t.Cleanup(func() { workers = saved })
	run := func(limit int) Report {
		plantest.WorkDir(t)
		noGitHub(t, nil)
		workers = limit
		var dirs []string
		bodies := map[string]string{}
		for n := 1; n <= 12; n++ {
			url := "https://github.com/o/engineering/issues/" + strconv.Itoa(n)
			sp, err := plan.NewStub(plan.Issue{URL: url}, plan.StatusOpen, time.Time{})
			require.NoError(t, err)
			sp.Issues[0].Deliverable = []plan.Deliverable{{Text: "item " + strconv.Itoa(n)}}
			require.NoError(t, plan.Write(sp))
			dir := filepath.Dir(filepath.Dir(sp.Path))
			dirs = append(dirs, dir)
			switch n % 3 {
			case 0: // ticked on GitHub since the last sync
				require.NoError(t, writeBase(dir, url, renderIssue(sp.Issues[0])))
				sp.Issues[0].Deliverable[0].Done = true
				bodies[url] = renderIssue(sp.Issues[0])
			case 1: // hand-edited on GitHub and locally: conflict
				require.NoError(t, writeBase(dir, url, renderIssue(sp.Issues[0])))
				bodies[url] = renderIssue(plan.Issue{Deliverable: []plan.Deliverable{{Text: "other"}}})
				sp.Issues[0].Deliverable[0].Text = "mine"
				require.NoError(t, plan.Write(sp))
			default: // never synced
				bodies[url] = "text"
			}
		}
		var rep Report
		pushes, err := syncer(newFakeStore(bodies)).collect(dirs, nil, &rep)
		require.NoError(t, err)
		rep.Pending = len(pushes)
		return rep
	}
	seq, conc := run(1), run(8)
	assert.Equal(t, seq, conc, "reports differ")
	assert.Len(t, seq.Of(Pulled), 4, "report %+v", seq)
	assert.Len(t, seq.Of(Conflict), 4, "report %+v", seq)
	assert.Equal(t, 4, seq.Pending, "report %+v", seq)
}

func pendingStub(t *testing.T) (string, *fakeStore) {
	t.Helper()
	plantest.WorkDir(t)
	noGitHub(t, nil)
	stub, _ := plantest.Stub(t, fsIssue, plan.Deliverable{Text: "runbook"})
	return stub, newFakeStore(map[string]string{fsIssue: "body"})
}

func noConfirm(t *testing.T) func(string) bool {
	return func(string) bool {
		assert.Fail(t, "confirm called")
		return true
	}
}

func TestSyncUpdateStepWarns(t *testing.T) {
	for _, tc := range []struct {
		name          string
		terminal, yes bool
		want          Hold
	}{
		{"non-tty", false, false, NoTerminal},
		{"non-tty and yes", false, true, NoTerminal},
		{"yes", true, true, YesFlag},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub, store := pendingStub(t)
			pushes, _, err := syncer(store).Fetch([]string{stub}, nil)
			require.NoError(t, err)
			rep, err := syncer(store).offer(pushes, tc.terminal, tc.yes, noConfirm(t))
			require.NoError(t, err, "update step failed")
			assert.Equal(t, Report{Pending: 1, Held: tc.want}, rep)
			assert.Empty(t, store.sets)
		})
	}
}

func TestSyncUpdateStepDeclined(t *testing.T) {
	stub, store := pendingStub(t)
	pushes, _, err := syncer(store).Fetch([]string{stub}, nil)
	require.NoError(t, err)
	rep, err := syncer(store).offer(pushes, true, false, no)
	require.NoError(t, err)
	assert.Equal(t, Report{Pending: 1, Held: Declined}, rep)
	assert.Empty(t, store.sets)
}

func TestSyncUpdateStepNothing(t *testing.T) {
	rep, err := syncer(newFakeStore(nil)).offer(nil, false, true, noConfirm(t))
	require.NoError(t, err)
	assert.Equal(t, Report{}, rep)
}

func TestLivePushesDropsRemovedDirs(t *testing.T) {
	plantest.WorkDir(t)
	kept := filepath.Join(plan.WorkDir, "cloud", "kept")
	plantest.WriteMeta(t, kept, plan.Plan{Title: "k", Status: plan.StatusOpen})
	gone := filepath.Join(plan.WorkDir, "cloud", "gone")
	got := Live([]Push{{dir: kept, url: "a"}, {dir: gone, url: "b"}})
	if assert.Len(t, got, 1, "Live = %+v", got) {
		assert.Equal(t, "a", got[0].url)
	}
	assert.NoDirExists(t, gone, "removed dir recreated")
}

// TestFooterPassPlanChangedDuringRead checks that a checklist edited while
// the pass reads GitHub is neither overwritten nor pushed over: the home
// is skipped and reported.
func TestFooterPassPlanChangedDuringRead(t *testing.T) {
	plantest.WorkDir(t)
	plantest.ShortLock(t)
	noGitHub(t, nil)
	dir, p := plantest.Stub(t, fsIssue, plan.Deliverable{Text: "a"}, plan.Deliverable{Text: "b"})
	base := renderIssue(p.Issues[0])
	require.NoError(t, writeBase(dir, fsIssue, base))
	// A local tick on b to push, and a GitHub tick on a to pull.
	p.Issues[0].Deliverable[1].Done = true
	require.NoError(t, plan.Write(p))
	remote := renderIssue(plan.Issue{Deliverable: []plan.Deliverable{{Text: "a", Done: true}, {Text: "b"}}})
	store := newFakeStore(map[string]string{fsIssue: remote})
	store.onRead = func(string) {
		// Runs inside the read: a pass holding the lock would time it out.
		err := plan.Update(p.Path, func(q *plan.Plan) {
			q.Issues[0].Deliverable = append(q.Issues[0].Deliverable, plan.Deliverable{Text: "c"})
		})
		assert.NoError(t, err, "put during read")
	}
	var rep Report
	pushes, err := syncer(store).collect([]string{dir}, nil, &rep)
	require.NoError(t, err, "collect")
	assert.Empty(t, pushes, "want no pushes for a changed plan")
	assert.Equal(t, []Outcome{{Kind: Aborted, URL: dir, Reason: errPlanChanged.Error()}},
		rep.Of(Aborted), "not reported")
	back, err := plan.Read(p.Path)
	require.NoError(t, err)
	want := []plan.Deliverable{{Text: "a"}, {Text: "b", Done: true}, {Text: "c"}}
	assert.Equal(t, want, back.Issues[0].Deliverable, "deliverables")
	assert.Equal(t, base, storedBase(dir, fsIssue), "base updated for a skipped home")
}

func TestReadySkipsOddURLs(t *testing.T) {
	plantest.WorkDir(t)
	closes := []plan.Deliverable{{Text: "closes " + fsPR, Done: true}}
	odd := fsIssue + "\x1b]0;x\x07"
	p := plan.Plan{
		Issues: []plan.Issue{
			{URL: odd, Deliverable: closes},
			{URL: "https://github.com/o/engineering/pull/7", Deliverable: closes},
			{URL: fsIssue, Deliverable: closes},
		},
		PRs: []plan.PR{{URL: fsPR, State: "MERGED"}},
	}
	assert.Equal(t, []string{fsIssue}, Ready(p))
}

// linkSync points dir's .work/sync at a dir outside it, so every
// writeBase there fails.
func linkSync(t *testing.T, dir string) {
	t.Helper()
	sync := filepath.Join(dir, plan.DirName, "sync")
	require.NoError(t, os.RemoveAll(sync))
	require.NoError(t, os.Symlink(t.TempDir(), sync))
}

func TestOfferBaseWriteFails(t *testing.T) {
	stub, store := pendingStub(t)
	pushes, _, err := syncer(store).Fetch([]string{stub}, nil)
	require.NoError(t, err)
	linkSync(t, stub)
	_, err = syncer(store).offer(pushes, true, false, yes)
	assert.Error(t, err, "base written through a symlink")
}

func TestFetchSaveFails(t *testing.T) {
	plantest.WorkDir(t)
	noGitHub(t, nil)
	stub, p := plantest.Stub(t, fsIssue, plan.Deliverable{Text: "a"})
	// In sync with GitHub but never synced: the pass stores a base.
	store := newFakeStore(map[string]string{fsIssue: renderIssue(p.Issues[0])})
	require.NoError(t, os.MkdirAll(filepath.Join(stub, plan.DirName), plan.DirMode))
	linkSync(t, stub)
	_, _, err := syncer(store).Fetch([]string{stub}, nil)
	assert.Error(t, err, "base written through a symlink")
}
