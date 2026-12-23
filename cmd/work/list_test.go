package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeMeta writes p as dir's meta.toml.
func writeMeta(t *testing.T, dir string, p plan) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p.Path = metaPath(dir)
	if err := writePlan(p); err != nil {
		t.Fatalf("write meta: %v", err)
	}
}

func TestInventoryRows(t *testing.T) {
	w := tempWorkDir(t)

	stub, err := newStub(Issue{
		URL:   "https://github.com/o/engineering/issues/4400",
		Title: "Staging returns 419",
	}, statusOpen, time.Time{})
	if err != nil {
		t.Fatalf("newStub: %v", err)
	}
	sp, err := readPlan(stub.Path)
	if err != nil {
		t.Fatal(err)
	}
	sp.Slug = "probe"
	if err := writePlan(sp); err != nil {
		t.Fatal(err)
	}

	twoPRs := filepath.Join(w, "cloud", "probe")
	writeMeta(t, twoPRs, plan{
		Title:  "probe",
		Status: statusWorking,
		Issues: []Issue{{URL: "https://github.com/o/engineering/issues/4400"}},
		PRs: []PR{
			{URL: "https://github.com/o/cloud/pull/1", Title: "Add probe"},
			{URL: "https://github.com/o/cloud/pull/2", Title: "Retry probe"},
		},
	})
	noPR := filepath.Join(w, "cloud", "chore")
	writeMeta(t, noPR, plan{Title: "chore title", Status: statusOpen})

	items := expandPRs([]inventoryItem{
		{Worktree: &worktree{Path: filepath.Join(w, "engineering", "4400"),
			Repo: "engineering", Branch: "4400", Stub: true}, PRIndex: -1},
		{Worktree: &worktree{Path: twoPRs, Repo: "cloud", Branch: "probe"}, PRIndex: -1},
		{Worktree: &worktree{Path: noPR, Repo: "cloud", Branch: "chore"}, PRIndex: -1},
	})
	want := []struct {
		icon, name, path string
	}{
		{iconStub, "engineering:4400  probe  Staging returns 419", filepath.Join(w, "engineering", "4400")},
		{iconWorktree, "cloud:probe  #4400  Add probe", twoPRs},
		{iconWorktree, "cloud:probe  #4400  Retry probe", twoPRs},
		{iconWorktree, "cloud:chore  chore title", noPR},
	}
	if len(items) != len(want) {
		t.Fatalf("got %d items, want %d", len(items), len(want))
	}
	for i, wt := range want {
		r := items[i].row()
		if r[0] != wt.icon || r[2] != wt.name || items[i].Worktree.Path != wt.path {
			t.Errorf("item %d: icon %q name %q path %s; want %q %q %s",
				i, r[0], r[2], items[i].Worktree.Path, wt.icon, wt.name, wt.path)
		}
	}
}

func TestStubRowNoSlug(t *testing.T) {
	tempWorkDir(t)
	stub, err := newStub(Issue{
		URL:   "https://github.com/o/lab/issues/7",
		Title: "lab issue",
	}, statusOpen, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	it := inventoryItem{
		Worktree: &worktree{Path: filepath.Dir(filepath.Dir(stub.Path)),
			Repo: "lab", Branch: "7", Stub: true},
		PRIndex: -1,
	}
	if got := it.row()[2]; got != "lab:7  lab issue" {
		t.Errorf("name = %q", got)
	}
}

func TestLoadInventoryKinds(t *testing.T) {
	w := tempWorkDir(t)
	if _, err := newStub(Issue{URL: "https://github.com/o/lab/issues/7"}, statusOpen, time.Time{}); err != nil {
		t.Fatal(err)
	}
	writeMeta(t, filepath.Join(w, "lab", "branch"), plan{Title: "b", Status: statusOpen})
	// A legacy task file must no longer be listed.
	writeMeta(t, filepath.Join(w, "t", "open"), plan{Title: "task", Status: statusOpen})

	count := func(showWT, showStubs bool) (wts, stubs int) {
		items, err := loadInventory(showWT, showStubs)
		if err != nil {
			t.Fatalf("loadInventory: %v", err)
		}
		for _, it := range items {
			if it.Worktree != nil && it.Worktree.Stub {
				stubs++
			} else if it.Worktree != nil {
				wts++
			}
		}
		return
	}
	if wts, stubs := count(true, true); wts != 1 || stubs != 1 {
		t.Errorf("both: %d worktrees, %d stubs", wts, stubs)
	}
	if wts, stubs := count(true, false); wts != 1 || stubs != 0 {
		t.Errorf("worktrees only: %d worktrees, %d stubs", wts, stubs)
	}
	if wts, stubs := count(false, true); wts != 0 || stubs != 1 {
		t.Errorf("stubs only: %d worktrees, %d stubs", wts, stubs)
	}
}
