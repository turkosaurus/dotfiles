package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestFooterPassNoChecklistReadOnce(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	// A bare stub, and a worktree linking it and another issue with no
	// stub, holding a PR without checklists.
	stub, err := newStub(Issue{URL: fsIssue, Title: "probe"}, statusOpen, timeZero)
	if err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(defaultWorkDir, "cloud", "probe")
	writeMeta(t, wt, plan{Title: "probe", Status: statusWorking,
		Issues: []Issue{{URL: fsIssue}, {URL: "https://github.com/o/cloud/issues/9"}},
		PRs:    []PR{{URL: fsPR, State: "OPEN"}},
	})
	store := newFakeStore(map[string]string{fsIssue: "no footer", fsPR: ""})
	var out bytes.Buffer
	dir := filepath.Dir(filepath.Dir(stub.Path))
	// Never synced: each target is read once, and with no footer on
	// either side an empty base is stored.
	if _, err := footerFetch(&out, []string{dir, wt}, store, nil); err != nil {
		t.Fatal(err)
	}
	if want := map[string]int{fsIssue: 1, fsPR: 1}; !reflect.DeepEqual(store.reads, want) {
		t.Errorf("first pass reads = %v, want %v", store.reads, want)
	}
	for _, c := range []struct{ dir, url string }{{dir, fsIssue}, {wt, fsPR}} {
		if base, ok := baseState(c.dir, c.url); !ok || base != "" {
			t.Errorf("%s base = %q, %v; want empty marker", c.url, base, ok)
		}
	}
	if out.Len() != 0 || len(store.sets) != 0 {
		t.Errorf("out = %q sets = %v", out.String(), store.sets)
	}

	// Settled: no GitHub call of any kind.
	savedIssue, savedPR := issueLookup, prLookup
	t.Cleanup(func() { issueLookup, prLookup = savedIssue, savedPR })
	issueLookup = func(url string) (Issue, []ghPR, error) {
		t.Errorf("issue lookup %s", url)
		return Issue{}, nil, nil
	}
	prLookup = func(url string) (PR, []ghIssue, error) {
		t.Errorf("pr lookup %s", url)
		return PR{}, nil, nil
	}
	store.reads = map[string]int{}
	if _, err := footerFetch(&out, []string{dir, wt}, store, nil); err != nil {
		t.Fatal(err)
	}
	if len(store.reads) != 0 {
		t.Errorf("second pass read bodies: %v", store.reads)
	}
	if out.Len() != 0 {
		t.Errorf("out = %q", out.String())
	}
}

func TestFooterPassReusesFetched(t *testing.T) {
	tempWorkDir(t)
	savedIssue := issueLookup
	t.Cleanup(func() { issueLookup = savedIssue })
	noGitHub(t, nil)
	issueLookup = func(url string) (Issue, []ghPR, error) {
		t.Errorf("issue %s looked up again", url)
		return Issue{}, nil, nil
	}
	// The refresh pass saw the worktree's PR closing an issue with no stub:
	// the drift deliverable needs a home, so the stub is created.
	wt := filepath.Join(defaultWorkDir, "cloud", "probe")
	writeMeta(t, wt, plan{Title: "probe", Status: statusWorking,
		Issues: []Issue{{URL: fsIssue, Title: "probe"}},
		PRs:    []PR{{URL: fsPR, State: "OPEN"}},
	})
	fetched := map[string]issueInfo{fsIssue: {issue: Issue{URL: fsIssue}, linked: []ghPR{{URL: fsPR}}}}
	store := newFakeStore(map[string]string{fsIssue: "", fsPR: ""})
	var out bytes.Buffer
	if _, err := footerFetch(&out, []string{wt}, store, fetched); err != nil {
		t.Fatal(err)
	}
	sd, _ := stubDir(fsIssue)
	sp, err := readPlan(metaPath(sd))
	if err != nil {
		t.Fatalf("stub not created: %v", err)
	}
	if ds := sp.Issues[0].Deliverable; len(ds) != 1 || ds[0].Text != "closes "+fsPR {
		t.Errorf("stub deliverables = %+v", ds)
	}
	wp, err := readPlan(metaPath(wt))
	if err != nil || hasChecklist(wp.Issues[0]) {
		t.Errorf("drift written to the worktree: %+v, %v", wp.Issues, err)
	}
	if len(store.sets) != 0 {
		t.Errorf("fetch wrote to GitHub: %v", store.sets)
	}
}

func TestFooterPassKeepsConcurrentEdit(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	dir, p := stubWith(t, deliverable{Text: "a"})
	if err := writeBase(dir, fsIssue, renderIssueFooter(p.Issues[0], dir)); err != nil {
		t.Fatal(err)
	}
	remote := renderIssueFooter(Issue{Deliverable: []deliverable{{Text: "a", Done: true}}}, dir)
	store := newFakeStore(map[string]string{fsIssue: remote})
	// The user edits the plan while the pass is reading GitHub.
	store.onRead = func(string) {
		q, err := readPlan(metaPath(dir))
		if err != nil {
			t.Error(err)
			return
		}
		q.Slug = "added-mid-sync"
		if err := writePlan(q); err != nil {
			t.Error(err)
		}
	}
	var out bytes.Buffer
	if _, err := footerFetch(&out, []string{dir}, store, nil); err != nil {
		t.Fatal(err)
	}
	back, err := readPlan(metaPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if back.Slug != "added-mid-sync" || !back.Issues[0].Deliverable[0].Done {
		t.Errorf("slug=%q deliverables=%+v", back.Slug, back.Issues[0].Deliverable)
	}
}

func TestFooterPassConcurrentMatchesSequential(t *testing.T) {
	saved := footerWorkers
	t.Cleanup(func() { footerWorkers = saved })
	run := func(workers int) footerReport {
		tempWorkDir(t)
		noGitHub(t, nil)
		footerWorkers = workers
		var dirs []string
		bodies := map[string]string{}
		for n := 1; n <= 12; n++ {
			url := "https://github.com/o/engineering/issues/" + strconv.Itoa(n)
			sp, err := newStub(Issue{URL: url}, statusOpen, timeZero)
			if err != nil {
				t.Fatal(err)
			}
			sp.Issues[0].Deliverable = []deliverable{{Text: "item " + strconv.Itoa(n)}}
			if err := writePlan(sp); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Dir(filepath.Dir(sp.Path))
			dirs = append(dirs, dir)
			switch n % 3 {
			case 0: // ticked on GitHub since the last sync
				if err := writeBase(dir, url, renderIssueFooter(sp.Issues[0], dir)); err != nil {
					t.Fatal(err)
				}
				sp.Issues[0].Deliverable[0].Done = true
				bodies[url] = renderIssueFooter(sp.Issues[0], dir)
			case 1: // hand-edited on GitHub and locally: conflict
				if err := writeBase(dir, url, renderIssueFooter(sp.Issues[0], dir)); err != nil {
					t.Fatal(err)
				}
				bodies[url] = renderIssueFooter(Issue{Deliverable: []deliverable{{Text: "other"}}}, dir)
				sp.Issues[0].Deliverable[0].Text = "mine"
				if err := writePlan(sp); err != nil {
					t.Fatal(err)
				}
			default: // never synced
				bodies[url] = "text"
			}
		}
		var rep footerReport
		pushes, err := collectFooters(dirs, newFakeStore(bodies), nil, &rep)
		if err != nil {
			t.Fatal(err)
		}
		rep.Pending = len(pushes)
		return rep
	}
	seq, conc := run(1), run(8)
	if !reflect.DeepEqual(seq, conc) {
		t.Errorf("reports differ:\nseq  %+v\nconc %+v", seq, conc)
	}
	if len(seq.Pulled) != 4 || len(seq.Conflicts) != 4 || seq.Pending != 4 {
		t.Errorf("unexpected report %+v", seq)
	}
}

func TestFooterSyncFolds(t *testing.T) {
	tempWorkDir(t)
	fixedTrashTime(t)
	noGitHub(t, nil)
	wt := filepath.Join(defaultWorkDir, "cloud", "probe")
	writeMeta(t, wt, plan{Title: "probe", Status: statusWorking,
		Issues: []Issue{{URL: fsIssue, Deliverable: []deliverable{{Text: "runbook"}}}}})
	store := newFakeStore(map[string]string{fsIssue: ""})
	var out bytes.Buffer
	if _, err := footerFetch(&out, []string{wt}, store, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "folded "+fsIssue) {
		t.Errorf("out = %q", out.String())
	}
	sd, _ := stubDir(fsIssue)
	if _, err := os.Stat(metaPath(sd)); err != nil {
		t.Errorf("stub not created: %v", err)
	}
}
