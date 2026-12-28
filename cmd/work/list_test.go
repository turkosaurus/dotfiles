package main

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plantest"
)

func TestInventoryRows(t *testing.T) {
	w := tempWorkDir(t)

	stub, err := plan.NewStub(plan.Issue{
		URL:   "https://github.com/o/engineering/issues/4400",
		Title: "Staging returns 419",
	}, plan.StatusOpen, time.Time{})
	require.NoError(t, err, "NewStub")
	sp, err := plan.Read(stub.Path)
	require.NoError(t, err)
	sp.Slug = "probe"
	require.NoError(t, plan.Write(sp))

	twoPRs := filepath.Join(w, "cloud", "probe")
	plantest.WriteMeta(t, twoPRs, plan.Plan{
		Title:  "probe",
		Status: plan.StatusWorking,
		Issues: []plan.Issue{{URL: "https://github.com/o/engineering/issues/4400"}},
		PRs: []plan.PR{
			{URL: "https://github.com/o/cloud/pull/1", Title: "Add probe"},
			{URL: "https://github.com/o/cloud/pull/2", Title: "Retry probe"},
		},
	})
	noPR := filepath.Join(w, "cloud", "chore")
	plantest.WriteMeta(t, noPR, plan.Plan{Title: "chore title", Status: plan.StatusOpen})
	seeded := filepath.Join(w, "cloud", "seeded")
	plantest.WriteMeta(t, seeded, plan.Plan{Title: "seeded", Status: plan.StatusOpen})

	items := expandPRs([]inventoryItem{
		{Worktree: &worktree{Path: filepath.Join(w, "engineering", "4400"),
			Repo: "engineering", Branch: "4400", Stub: true}, PRIndex: -1},
		{Worktree: &worktree{Path: twoPRs, Repo: "cloud", Branch: "probe"}, PRIndex: -1},
		{Worktree: &worktree{Path: noPR, Repo: "cloud", Branch: "chore"}, PRIndex: -1},
		{Worktree: &worktree{Path: seeded, Repo: "cloud", Branch: "seeded"}, PRIndex: -1},
	})
	want := []struct {
		icon, name, path string
	}{
		{iconStub, "engineering:4400  probe  Staging returns 419", filepath.Join(w, "engineering", "4400")},
		{iconWorktree, "cloud:probe  #4400  [#1] Add probe", twoPRs},
		{iconWorktree, "cloud:probe  #4400  [#2] Retry probe", twoPRs},
		{iconWorktree, "cloud:chore  chore title", noPR},
		// A plan titled after its branch shows the branch once.
		{iconWorktree, "cloud:seeded", seeded},
	}
	require.Len(t, items, len(want))
	for i, wt := range want {
		t.Run(wt.name, func(t *testing.T) {
			r := items[i].row()
			assert.Equal(t, wt.icon, r[0], "icon")
			assert.Equal(t, wt.name, r[2], "name")
			assert.Equal(t, wt.path, items[i].Worktree.Path, "path")
		})
	}
}

func TestStubRowNoSlug(t *testing.T) {
	tempWorkDir(t)
	stub, err := plan.NewStub(plan.Issue{
		URL:   "https://github.com/o/lab/issues/7",
		Title: "lab issue",
	}, plan.StatusOpen, time.Time{})
	require.NoError(t, err)
	it := inventoryItem{
		Worktree: &worktree{Path: filepath.Dir(filepath.Dir(stub.Path)),
			Repo: "lab", Branch: "7", Stub: true},
		PRIndex: -1,
	}
	assert.Equal(t, "lab:7  lab issue", it.row()[2])
}

func TestLoadInventoryKinds(t *testing.T) {
	w := tempWorkDir(t)
	_, err := plan.NewStub(plan.Issue{URL: "https://github.com/o/lab/issues/7"}, plan.StatusOpen, time.Time{})
	require.NoError(t, err)
	plantest.WriteMeta(t, filepath.Join(w, "lab", "branch"), plan.Plan{Title: "b", Status: plan.StatusOpen})
	// A legacy task file must no longer be listed.
	plantest.WriteMeta(t, filepath.Join(w, "t", "open"), plan.Plan{Title: "task", Status: plan.StatusOpen})

	cases := []struct {
		name               string
		showWT, showStubs  bool
		wantWTs, wantStubs int
	}{
		{"both", true, true, 1, 1},
		{"worktrees only", true, false, 1, 0},
		{"stubs only", false, true, 0, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			items, err := loadInventory(tc.showWT, tc.showStubs)
			require.NoError(t, err, "loadInventory")
			var wts, stubs int
			for _, it := range items {
				if it.Worktree != nil && it.Worktree.Stub {
					stubs++
				} else if it.Worktree != nil {
					wts++
				}
			}
			assert.Equal(t, tc.wantWTs, wts, "worktrees")
			assert.Equal(t, tc.wantStubs, stubs, "stubs")
		})
	}
}
