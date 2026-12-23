package main

import (
	"bytes"
	"io"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// footerOf renders an issue with deliverables a and b ticked as given,
// plus any extra deliverables.
func footerOf(t *testing.T, a, b bool, extra ...string) string {
	t.Helper()
	iss := Issue{Deliverable: []deliverable{{Text: "a", Done: a}, {Text: "b", Done: b}}}
	for _, e := range extra {
		iss.Deliverable = append(iss.Deliverable, deliverable{Text: e})
	}
	return renderIssueFooter(iss, t.TempDir())
}

func TestMergeChecks(t *testing.T) {
	keyA, keyB := "Deliverables\x00a", "Deliverables\x00b"
	base := footerOf(t, false, false)
	cases := []struct {
		name             string
		base, local, rem string
		push             bool
		pulled           []string
		conflict         bool
		wantA, wantB     bool
	}{
		{"first sync pushes", "", base, "", true, nil, false, false, false},
		{"remote tick pulled", base, base, footerOf(t, true, false), false, []string{keyA}, false, true, false},
		{"local tick pushed", base, footerOf(t, false, true), base, true, nil, false, false, true},
		{"both ticked same item", base, footerOf(t, true, false), footerOf(t, true, false), false, nil, false, true, false},
		{"both changed, different items", base, footerOf(t, true, false), footerOf(t, false, true), true, []string{keyB}, false, true, true},
		{"opposite values without a base", "", footerOf(t, false, false), footerOf(t, true, false), false, nil, true, false, false},
		{"remote added an item", base, base, footerOf(t, false, false, "c"), false, nil, false, false, false},
		{"local added an item", base, footerOf(t, false, false, "c"), base, true, nil, false, false, false},
		{"remote reworded an item", base, base, renderIssueFooter(Issue{Deliverable: []deliverable{{Text: "a2"}, {Text: "b"}}}, t.TempDir()), false, nil, false, false, false},
		{"remote added, local ticked", base, footerOf(t, true, false), footerOf(t, false, true, "c"), true, []string{keyB}, false, true, true},
		{"both added items", base, footerOf(t, false, false, "c"), footerOf(t, false, false, "d"), false, nil, true, false, false},
		{"no base, nothing local", "", "", footerOf(t, true, false), false, nil, false, true, false},
		{"remote footer removed", base, base, "", false, nil, true, false, false},
		{"local confirmation changed", confirmed(t, "", false), confirmed(t, "seen", false), confirmed(t, "", false), true, nil, false, false, false},
		{"remote confirmation changed", confirmed(t, "", false), confirmed(t, "", false), confirmed(t, "seen", false), false, nil, false, false, false},
		{"in sync", base, base, base, false, nil, false, false, false},
	}
	imports := map[string]bool{
		"remote added an item": true, "remote reworded an item": true, "remote added, local ticked": true,
		"no base, nothing local": true, "remote confirmation changed": true,
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := mergeChecks(tc.base, tc.local, tc.rem)
			if (r.Conflict != "") != tc.conflict {
				t.Fatalf("conflict = %q, want conflict=%v", r.Conflict, tc.conflict)
			}
			if tc.conflict {
				return
			}
			if r.Import != imports[tc.name] {
				t.Errorf("import = %v, want %v", r.Import, imports[tc.name])
			}
			if r.PushFooter != tc.push {
				t.Errorf("push = %v, want %v", r.PushFooter, tc.push)
			}
			if !reflect.DeepEqual(r.PullChanges, tc.pulled) {
				t.Errorf("pulled = %q, want %q", r.PullChanges, tc.pulled)
			}
			if r.Local[keyA] != tc.wantA || r.Local[keyB] != tc.wantB {
				t.Errorf("local = %v", r.Local)
			}
		})
	}
}

// confirmed renders a PR whose one change item has confirmation c.
func confirmed(t *testing.T, c string, done bool) string {
	t.Helper()
	return renderPRFooter(PR{Change: []item{{Action: "a", Confirmation: c, Done: done}}}, nil, t.TempDir())
}

func TestMergeConflictNamesItems(t *testing.T) {
	base := footerOf(t, false, false)
	r := mergeChecks(base, footerOf(t, false, false, "added here"), footerOf(t, false, false, "added on github"))
	if !strings.Contains(r.Conflict, "added on github") {
		t.Errorf("conflict %q does not name the item", r.Conflict)
	}
}

func TestApplyChecks(t *testing.T) {
	iss := exampleIssue()
	cs := checkState{
		"Deliverables\x00runbook page for the new probe":                        false,
		"Deliverables\x00https://github.com/getlantern/lantern-cloud/pull/4412": true,
		"Deploy\x00announce in #ops":                                            true,
		"Change\x00not an item":                                                 true,
	}
	applyIssueChecks(&iss, cs)
	if iss.Deliverable[0].Done || !iss.Deliverable[1].Done || !iss.Change[0].Done || !iss.Deploy[0].Done {
		t.Errorf("issue after apply = %+v", iss)
	}
	pr := examplePR()
	applyPRChecks(&pr, checkState{"Change\x00retry probe three times before failing": true})
	if !pr.Change[0].Done || pr.Deploy[0].Done {
		t.Errorf("pr after apply = %+v", pr)
	}
}

// --- Task 4 ---

// fakeStore is an in-memory bodyStore, safe for the pass's concurrent
// reads. changed, when set for a URL, is the body returned on every read
// after the first. onRead, when set, runs on every read.
type fakeStore struct {
	mu      sync.Mutex
	bodies  map[string]string
	changed map[string]string
	reads   map[string]int
	sets    []string
	onRead  func(url string)
}

func newFakeStore(bodies map[string]string) *fakeStore {
	return &fakeStore{bodies: bodies, changed: map[string]string{}, reads: map[string]int{}}
}

func (f *fakeStore) Body(url string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.onRead != nil {
		f.onRead(url)
	}
	f.reads[url]++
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
func syncFooters(dir string, p *plan, store bodyStore, canPush bool, confirm func(string) bool) (footerReport, error) {
	p.Path = metaPath(dir)
	if err := writePlan(*p); err != nil {
		return footerReport{}, err
	}
	var rep footerReport
	pushes, err := collectFooters([]string{dir}, store, nil, &rep)
	switch {
	case err != nil:
	case !canPush || len(pushes) > 0 && !confirm(pushSummary(pushes)):
		rep.Pending = len(pushes)
	default:
		err = pushFooters(pushes, store, &rep)
	}
	back, rerr := readPlan(p.Path)
	if rerr != nil {
		return rep, rerr
	}
	*p = back
	return rep, err
}

const (
	fsIssue = "https://github.com/o/engineering/issues/4400"
	fsPR    = "https://github.com/o/cloud/pull/12"
)

// noGitHub swaps the issue and PR lookups for fakes that report no linked
// PRs and fail the test on any PR lookup not listed in prs.
func noGitHub(t *testing.T, prs map[string]PR) {
	t.Helper()
	savedIssue, savedPR, savedOpen := issueLookup, prLookup, openPRsLookup
	t.Cleanup(func() { issueLookup, prLookup, openPRsLookup = savedIssue, savedPR, savedOpen })
	issueLookup = func(url string) (Issue, []ghPR, error) { return Issue{URL: url}, nil, nil }
	openPRsLookup = func() ([]ghPR, error) { return nil, nil }
	prLookup = func(url string) (PR, []ghIssue, error) {
		p, ok := prs[url]
		if !ok {
			t.Errorf("unexpected PR lookup %s", url)
		}
		return p, nil, nil
	}
}

// stubWith creates the engineering/4400 stub with the given deliverables.
func stubWith(t *testing.T, ds ...deliverable) (string, plan) {
	t.Helper()
	p, err := newStub(Issue{URL: fsIssue, Title: "probe"}, statusWorking, timeZero)
	if err != nil {
		t.Fatal(err)
	}
	p.Issues[0].Deliverable = ds
	if err := writePlan(p); err != nil {
		t.Fatal(err)
	}
	return filepath.Dir(filepath.Dir(p.Path)), p
}

func yes(string) bool { return true }
func no(string) bool  { return false }

func TestSyncFootersFirstPush(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	dir, p := stubWith(t, deliverable{Text: "runbook"})
	store := newFakeStore(map[string]string{fsIssue: "Issue text"})
	var summary string
	rep, err := syncFooters(dir, &p, store, true, func(s string) bool { summary = s; return true })
	if err != nil {
		t.Fatalf("syncFooters: %v", err)
	}
	want := "Issue text\n\n" + renderIssueFooter(p.Issues[0], dir)
	if store.bodies[fsIssue] != want || len(rep.Pushed) != 1 {
		t.Errorf("body = %q, report %+v", store.bodies[fsIssue], rep)
	}
	if !strings.Contains(summary, fsIssue) || !strings.Contains(summary, "+- [ ] runbook") {
		t.Errorf("summary lacks url or diff:\n%s", summary)
	}
	if base := readBase(dir, fsIssue); base != renderIssueFooter(p.Issues[0], dir) {
		t.Errorf("base = %q", base)
	}
}

func TestSyncFootersDeclined(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	dir, p := stubWith(t, deliverable{Text: "runbook"})
	store := newFakeStore(map[string]string{fsIssue: "Issue text"})
	rep, err := syncFooters(dir, &p, store, true, no)
	if err != nil {
		t.Fatal(err)
	}
	if len(store.sets) != 0 || readBase(dir, fsIssue) != "" || rep.Pending != 1 {
		t.Errorf("declined push wrote: sets=%v report=%+v", store.sets, rep)
	}
}

func TestSyncFootersNoTerminalPullsOnly(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	dir, p := stubWith(t, deliverable{Text: "a"}, deliverable{Text: "b"})
	base := renderIssueFooter(p.Issues[0], dir)
	if err := writeBase(dir, fsIssue, base); err != nil {
		t.Fatal(err)
	}
	// Remote ticked a; locally b was ticked.
	remote := renderIssueFooter(Issue{Deliverable: []deliverable{{Text: "a", Done: true}, {Text: "b"}}}, dir)
	p.Issues[0].Deliverable[1].Done = true
	store := newFakeStore(map[string]string{fsIssue: "x\n\n" + remote})
	called := false
	rep, err := syncFooters(dir, &p, store, false, func(string) bool { called = true; return true })
	if err != nil {
		t.Fatal(err)
	}
	if len(store.sets) != 0 || called {
		t.Errorf("no-terminal sync pushed: sets=%v confirm=%v", store.sets, called)
	}
	if !p.Issues[0].Deliverable[0].Done || !p.Issues[0].Deliverable[1].Done {
		t.Errorf("tick not pulled or local tick lost: %+v", p.Issues[0].Deliverable)
	}
	if rep.Pending != 1 || len(rep.Pulled) != 1 {
		t.Errorf("report = %+v", rep)
	}
}

func TestSyncFootersBodyChangedMidSync(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	dir, p := stubWith(t, deliverable{Text: "runbook"})
	store := newFakeStore(map[string]string{fsIssue: "v1"})
	store.changed[fsIssue] = "v2 edited on github"
	rep, err := syncFooters(dir, &p, store, true, yes)
	if err != nil {
		t.Fatal(err)
	}
	if len(store.sets) != 0 || len(rep.Aborted) != 1 || !strings.Contains(rep.Aborted[0], "changed on GitHub while syncing") {
		t.Errorf("sets=%v report=%+v", store.sets, rep)
	}
	if readBase(dir, fsIssue) != "" {
		t.Errorf("base written for an aborted push")
	}
}

func TestSyncFootersConflict(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	dir, p := stubWith(t, deliverable{Text: "a"})
	base := renderIssueFooter(p.Issues[0], dir)
	if err := writeBase(dir, fsIssue, base); err != nil {
		t.Fatal(err)
	}
	remote := renderIssueFooter(Issue{Deliverable: []deliverable{{Text: "a"}, {Text: "added on github"}}}, dir)
	store := newFakeStore(map[string]string{fsIssue: remote})
	p.Issues[0].Deliverable[0].Done = true
	p.Issues[0].Deliverable = append(p.Issues[0].Deliverable, deliverable{Text: "added here"})
	before := p.Issues
	rep, err := syncFooters(dir, &p, store, true, yes)
	if err != nil {
		t.Fatal(err)
	}
	if len(store.sets) != 0 || len(rep.Conflicts) != 1 || !strings.Contains(rep.Conflicts[0], "added on github") {
		t.Errorf("sets=%v report=%+v", store.sets, rep)
	}
	if !reflect.DeepEqual(p.Issues, before) || readBase(dir, fsIssue) != base {
		t.Errorf("conflict changed local state or base")
	}
}

func TestSyncFootersMalformedIsConflict(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	dir, p := stubWith(t, deliverable{Text: "a"})
	f := renderIssueFooter(p.Issues[0], dir)
	store := newFakeStore(map[string]string{fsIssue: f + "\n" + f})
	rep, err := syncFooters(dir, &p, store, true, yes)
	if err != nil {
		t.Fatal(err)
	}
	if len(store.sets) != 0 || len(rep.Conflicts) != 1 || !strings.Contains(rep.Conflicts[0], "malformed footer") {
		t.Errorf("sets=%v report=%+v", store.sets, rep)
	}
}

func TestSyncFootersPreservesOutsideText(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	dir, p := stubWith(t, deliverable{Text: "a"})
	old := renderIssueFooter(p.Issues[0], dir)
	if err := writeBase(dir, fsIssue, old); err != nil {
		t.Fatal(err)
	}
	before, after := "## Context\r\nsee *notes*  \n\n", "\n\n> quoted tail"
	store := newFakeStore(map[string]string{fsIssue: before + old + after})
	p.Issues[0].Deliverable[0].Done = true
	if _, err := syncFooters(dir, &p, store, true, yes); err != nil {
		t.Fatal(err)
	}
	want := before + renderIssueFooter(p.Issues[0], dir) + after
	if store.bodies[fsIssue] != want {
		t.Errorf("body = %q\nwant %q", store.bodies[fsIssue], want)
	}
}

func TestSyncFootersMergedClosesTicksAndReady(t *testing.T) {
	tempWorkDir(t)
	// The PR lives in a worktree whose deploy items are done.
	wt := filepath.Join(defaultWorkDir, "cloud", "probe")
	writeMeta(t, wt, plan{Title: "probe", Status: statusWorking, PRs: []PR{{
		URL:    fsPR,
		State:  "MERGED",
		Deploy: []item{{Action: "roll", Done: true}},
	}}})
	noGitHub(t, map[string]PR{fsPR: {URL: fsPR, State: "MERGED"}})
	dir, p := stubWith(t, deliverable{Text: "closes " + fsPR}, deliverable{Text: "runbook", Done: true})
	store := newFakeStore(map[string]string{fsIssue: ""})
	rep, err := syncFooters(dir, &p, store, true, yes)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Issues[0].Deliverable[0].Done {
		t.Errorf("merged closes PR not ticked")
	}
	if !slicesContains(rep.Ready, fsIssue) {
		t.Errorf("ready to close not reported: %+v", rep)
	}
	if !strings.Contains(store.bodies[fsIssue], "- [x] closes "+fsPR) {
		t.Errorf("tick not pushed:\n%s", store.bodies[fsIssue])
	}
	if got := readyIssues(p); !reflect.DeepEqual(got, []string{fsIssue}) {
		t.Errorf("readyIssues = %v", got)
	}
}

func TestSyncFootersNotReadyWithOpenDeploy(t *testing.T) {
	tempWorkDir(t)
	wt := filepath.Join(defaultWorkDir, "cloud", "probe")
	writeMeta(t, wt, plan{Title: "probe", Status: statusWorking, PRs: []PR{{
		URL: fsPR, State: "MERGED", Deploy: []item{{Action: "roll"}},
	}}})
	noGitHub(t, map[string]PR{fsPR: {URL: fsPR, State: "MERGED"}})
	dir, p := stubWith(t, deliverable{Text: "closes " + fsPR})
	rep, err := syncFooters(dir, &p, newFakeStore(map[string]string{fsIssue: ""}), false, no)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Ready) != 0 {
		t.Errorf("ready reported with an open deploy item: %+v", rep)
	}
}

func TestSyncFootersIssueOnlyFromStub(t *testing.T) {
	tempWorkDir(t)
	stubWith(t, deliverable{Text: "runbook"})
	noGitHub(t, nil)
	wt := filepath.Join(defaultWorkDir, "cloud", "probe")
	// A stale worktree copy of the checklist must never be rendered.
	p := plan{Title: "probe", Status: statusWorking,
		Issues: []Issue{{URL: fsIssue, Title: "probe", Deliverable: []deliverable{{Text: "worktree copy"}}}},
		PRs:    []PR{{URL: fsPR, Change: []item{{Action: "retry"}}}},
	}
	writeMeta(t, wt, p)
	store := newFakeStore(map[string]string{fsIssue: "keep me", fsPR: "pr body"})
	if _, err := syncFooters(wt, &p, store, true, yes); err != nil {
		t.Fatal(err)
	}
	if store.reads[fsIssue] != 2 || !strings.Contains(store.bodies[fsIssue], "- [ ] runbook") ||
		strings.Contains(store.bodies[fsIssue], "worktree copy") {
		t.Errorf("issue footer not from the stub: reads=%d body=%q", store.reads[fsIssue], store.bodies[fsIssue])
	}
	if !strings.Contains(store.bodies[fsPR], "- [ ] retry") {
		t.Errorf("PR footer not pushed:\n%s", store.bodies[fsPR])
	}
}

func TestSyncFootersClosesLine(t *testing.T) {
	tempWorkDir(t)
	stubWith(t, deliverable{Text: "closes " + fsPR})
	noGitHub(t, nil)
	wt := filepath.Join(defaultWorkDir, "cloud", "probe")
	p := plan{Title: "probe", Status: statusWorking,
		Issues: []Issue{{URL: fsIssue}},
		PRs:    []PR{{URL: fsPR, State: "OPEN"}},
	}
	writeMeta(t, wt, p)
	store := newFakeStore(map[string]string{fsPR: "pr body"})
	if _, err := syncFooters(wt, &p, store, true, yes); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(store.bodies[fsPR], "Closes o/engineering#4400") {
		t.Errorf("Closes line missing:\n%s", store.bodies[fsPR])
	}
}

func TestSyncFootersDrift(t *testing.T) {
	tempWorkDir(t)
	other := "https://github.com/o/cloud/pull/99"
	noGitHub(t, map[string]PR{other: {URL: other, State: "OPEN"}})
	issueLookup = func(url string) (Issue, []ghPR, error) {
		return Issue{URL: url}, []ghPR{{URL: other}}, nil
	}
	dir, p := stubWith(t, deliverable{Text: "runbook"})
	rep, err := syncFooters(dir, &p, newFakeStore(map[string]string{fsIssue: ""}), false, no)
	if err != nil {
		t.Fatal(err)
	}
	ds := p.Issues[0].Deliverable
	if len(ds) != 2 || ds[1].Text != "closes "+other {
		t.Errorf("drift not appended: %+v", ds)
	}
	if len(rep.Notes) == 0 || !strings.Contains(strings.Join(rep.Notes, "\n"), other) {
		t.Errorf("drift not reported: %+v", rep)
	}
}

func TestSyncFootersMergedButIssueOpen(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, map[string]PR{fsPR: {URL: fsPR, State: "MERGED"}})
	dir, p := stubWith(t, deliverable{Text: "closes " + fsPR})
	rep, err := syncFooters(dir, &p, newFakeStore(map[string]string{fsIssue: ""}), false, no)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(rep.Notes, "\n"), "merged but") {
		t.Errorf("merged-but-open not reported: %+v", rep)
	}
}

func TestRefreshIssueKeepsChecklists(t *testing.T) {
	old := exampleIssue()
	old.Project = IssueProject{URL: "https://github.com/orgs/o/projects/1", Status: "Todo"}
	got := refreshIssue(old, Issue{URL: old.URL, Title: "new title", Closed: true})
	if got.Title != "new title" || !got.Closed || !reflect.DeepEqual(got.Deliverable, old.Deliverable) ||
		!reflect.DeepEqual(got.Deploy, old.Deploy) || got.Project != old.Project {
		t.Errorf("refreshIssue = %+v", got)
	}
}

func slicesContains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

var timeZero time.Time

func TestFooterSyncPullsOnly(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	dir, p := stubWith(t, deliverable{Text: "a"}, deliverable{Text: "b"})
	if err := writeBase(dir, fsIssue, renderIssueFooter(p.Issues[0], dir)); err != nil {
		t.Fatal(err)
	}
	remote := renderIssueFooter(Issue{Deliverable: []deliverable{{Text: "a", Done: true}, {Text: "b"}}}, dir)
	// A local tick on b waits to be pushed.
	p.Issues[0].Deliverable[1].Done = true
	if err := writePlan(p); err != nil {
		t.Fatal(err)
	}
	store := newFakeStore(map[string]string{fsIssue: remote})
	var out bytes.Buffer
	pushes, err := footerFetch(&out, []string{dir}, store, nil)
	if err != nil {
		t.Fatalf("footerFetch: %v", err)
	}
	if len(store.sets) != 0 {
		t.Errorf("fetch wrote to GitHub: %v", store.sets)
	}
	if len(pushes) != 1 {
		t.Errorf("output = %q", out.String())
	}
	back, err := readPlan(metaPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if !back.Issues[0].Deliverable[0].Done {
		t.Errorf("pulled tick not written to the plan")
	}
}

func TestFooterConfirmIgnoresYes(t *testing.T) {
	saved := confirmYes
	t.Cleanup(func() { confirmYes = saved })
	confirmYes = true
	// Test stdin is not a terminal and carries no "y".
	if footerConfirm(io.Discard)("summary") {
		t.Errorf("footerConfirm approved under --yes without an answer")
	}
}

func TestSyncFootersBadInputIsConflict(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	dir, p := stubWith(t, deliverable{Text: "two\nlines"})
	p.PRs = []PR{{URL: fsPR, State: "OPEN", Change: []item{{Action: "fine"}}}}
	store := newFakeStore(map[string]string{fsIssue: "", fsPR: ""})
	rep, err := syncFooters(dir, &p, store, true, yes)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Conflicts) != 1 || !strings.Contains(rep.Conflicts[0], fsIssue) {
		t.Errorf("conflicts = %v", rep.Conflicts)
	}
	if !reflect.DeepEqual(store.sets, []string{fsPR}) {
		t.Errorf("sets = %v, want only the PR", store.sets)
	}
}

func TestSyncFootersCRLFRemoteInSync(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	dir, p := stubWith(t, deliverable{Text: "a", Done: true})
	f := renderIssueFooter(p.Issues[0], dir)
	if err := writeBase(dir, fsIssue, f); err != nil {
		t.Fatal(err)
	}
	store := newFakeStore(map[string]string{fsIssue: "web edit\r\n\r\n" + strings.ReplaceAll(f, "\n", "\r\n")})
	rep, err := syncFooters(dir, &p, store, true, func(string) bool {
		t.Errorf("asked to push a footer that only differs in line endings")
		return false
	})
	if err != nil || len(store.sets) != 0 || len(rep.Conflicts) != 0 {
		t.Errorf("err=%v sets=%v report=%+v", err, store.sets, rep)
	}
}

func TestFooterFetchThenUpdate(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	stub, _ := stubWith(t, deliverable{Text: "runbook"})
	wt := filepath.Join(defaultWorkDir, "cloud", "probe")
	writeMeta(t, wt, plan{Title: "probe", Status: statusWorking,
		Issues: []Issue{{URL: fsIssue}},
		PRs:    []PR{{URL: fsPR, State: "OPEN", Change: []item{{Action: "retry"}}}},
	})

	// Fetch: nothing written, both pending.
	store := newFakeStore(map[string]string{fsIssue: "", fsPR: ""})
	var out bytes.Buffer
	pushes, err := footerFetch(&out, []string{stub, wt}, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(store.sets) != 0 || len(pushes) != 2 {
		t.Errorf("sets=%v pending=%d", store.sets, len(pushes))
	}

	// Update step: one combined confirmation, then both written.
	calls := 0
	var summary string
	out.Reset()
	if err := updateAll(t, &out, []string{stub, wt}, store, func(s string) bool {
		calls++
		summary = s
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || !strings.Contains(summary, fsIssue) || !strings.Contains(summary, fsPR) {
		t.Errorf("confirm calls=%d summary=%q", calls, summary)
	}
	if len(store.sets) != 2 {
		t.Errorf("sets = %v", store.sets)
	}
}

func TestFooterSyncPullsAndWrites(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	stub, p := stubWith(t, deliverable{Text: "a"})
	if err := writeBase(stub, fsIssue, renderIssueFooter(p.Issues[0], stub)); err != nil {
		t.Fatal(err)
	}
	remote := renderIssueFooter(Issue{Deliverable: []deliverable{{Text: "a", Done: true}}}, stub)
	store := newFakeStore(map[string]string{fsIssue: remote})
	var out bytes.Buffer
	if _, err := footerFetch(&out, []string{stub}, store, nil); err != nil {
		t.Fatal(err)
	}
	back, err := readPlan(metaPath(stub))
	if err != nil || !back.Issues[0].Deliverable[0].Done {
		t.Errorf("pulled tick not written: %+v, %v", back, err)
	}
}

func TestFooterSyncSharedStubOnce(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	stubWith(t, deliverable{Text: "runbook"})
	var dirs []string
	for _, b := range []string{"one", "two"} {
		d := filepath.Join(defaultWorkDir, "cloud", b)
		writeMeta(t, d, plan{Title: b, Status: statusWorking, Issues: []Issue{{URL: fsIssue}}})
		dirs = append(dirs, d)
	}
	store := newFakeStore(map[string]string{fsIssue: ""})
	var out bytes.Buffer
	if err := updateAll(t, &out, dirs, store, yes); err != nil {
		t.Fatal(err)
	}
	if store.reads[fsIssue] != 2 || !reflect.DeepEqual(store.sets, []string{fsIssue}) {
		t.Errorf("reads=%d sets=%v out=%q", store.reads[fsIssue], store.sets, out.String())
	}
}

// updateAll collects the pending updates for dirs and offers them as
// work sync does on a terminal without --yes.
func updateAll(t *testing.T, w io.Writer, dirs []string, store bodyStore, confirm func(string) bool) error {
	t.Helper()
	var rep footerReport
	pushes, err := collectFooters(dirs, store, nil, &rep)
	if err != nil {
		return err
	}
	return offerUpdates(w, pushes, store, true, false, confirm)
}
