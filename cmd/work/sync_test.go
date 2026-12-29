package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pterm/pterm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/footersync"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/gh"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plantest"
)

const (
	fsIssue = "https://github.com/o/engineering/issues/4400"
	fsPR    = "https://github.com/o/cloud/pull/12"
)

// bodies is an in-memory footersync.BodyStore of issue and PR bodies.
type bodies map[string]string

func (b bodies) Body(url string) (string, error) { return b[url], nil }

func (b bodies) SetBody(url, body string) error {
	b[url] = body
	return nil
}

// noGitHub swaps the issue and PR lookups for fakes that report no linked
// PRs and fail the test on any PR lookup not listed in prs.
func noGitHub(t *testing.T, prs map[string]plan.PR) {
	t.Helper()
	plantest.Swap(t, &issueLookup, plantest.IssueLookup)
	plantest.Swap(t, &prLookup, plantest.PRLookup(t, prs))
	plantest.Swap(t, &openPRsLookup, func() ([]gh.PRRef, error) { return nil, nil })
}

func TestRefreshIssueKeepsChecklists(t *testing.T) {
	old := plan.Issue{
		URL:         "https://github.com/o/engineering/issues/4400",
		Deliverable: []plan.Deliverable{{Text: "runbook", Done: true}},
		Deploy:      []plan.Item{{Action: "announce in #ops", Confirmation: "thread posted"}},
		Project:     plan.IssueProject{URL: "https://github.com/orgs/o/projects/1", Status: "Todo"},
	}
	got := refreshIssue(old, plan.Issue{URL: old.URL, Title: "new title", Closed: true})
	assert.Equal(t, "new title", got.Title)
	assert.True(t, got.Closed)
	assert.Equal(t, old.Deliverable, got.Deliverable)
	assert.Equal(t, old.Deploy, got.Deploy)
	assert.Equal(t, old.Project, got.Project)
}

func TestFooterConfirmIgnoresYes(t *testing.T) {
	saved := confirmYes
	t.Cleanup(func() { confirmYes = saved })
	confirmYes = true
	// Test stdin is not a terminal and carries no "y".
	assert.False(t, footerSyncer(io.Discard).Confirm("push?"),
		"footer confirm approved under --yes without an answer")
}

func TestAutoCloseGate(t *testing.T) {
	cands := []autoCloseCandidate{
		{wt: worktree{Repo: "a", Branch: "one"}, reason: "merged"},
		{wt: worktree{Repo: "a", Branch: "two"}, reason: "closed"},
	}
	run := func(terminal, yes bool, fail error) (autoCloseResult, []string, string, string) {
		var removed []string
		var asked string
		remove := func(wt worktree, reason string) error {
			removed = append(removed, wt.String()+" "+reason)
			return fail
		}
		ask := func(msg string) bool { asked = msg; return yes }
		var out bytes.Buffer
		res := autoCloseWorktrees(&out, cands, func() bool { return terminal }, ask, remove)
		return res, removed, asked, out.String()
	}
	t.Run("no terminal", func(t *testing.T) {
		res, removed, asked, _ := run(false, true, nil)
		assert.Empty(t, removed)
		assert.Empty(t, asked, "asked without a terminal")
		assert.Equal(t, autoCloseResult{held: cands}, res)
	})
	t.Run("yes", func(t *testing.T) {
		res, removed, asked, out := run(true, true, nil)
		assert.Equal(t, "rm 2 worktrees?", asked)
		assert.Contains(t, out, "a:one  PR merged")
		assert.Contains(t, out, "a:two  PR closed")
		assert.Equal(t, []string{"a:one merged", "a:two closed"}, removed)
		assert.Equal(t, autoCloseResult{}, res)
	})
	t.Run("no", func(t *testing.T) {
		res, removed, _, _ := run(true, false, nil)
		assert.Empty(t, removed)
		assert.Equal(t, autoCloseResult{declined: cands}, res)
	})
	t.Run("removal fails", func(t *testing.T) {
		boom := errors.New("dirty")
		res, removed, _, _ := run(true, true, boom)
		assert.Len(t, removed, 2, "stopped after a failure")
		if assert.Len(t, res.failed, 2) {
			assert.ErrorIs(t, res.failed[0], boom)
		}
	})
}

func TestPrintAutoClose(t *testing.T) {
	held := []autoCloseCandidate{{reason: "merged"}, {reason: "merged"}, {reason: "closed"}}
	var out bytes.Buffer
	printAutoClose(&out, autoCloseResult{held: held})
	assert.Contains(t, out.String(),
		"kept 3 worktrees whose PRs closed (2 merged, 1 unmerged): no terminal to confirm rm")
	out.Reset()
	printAutoClose(&out, autoCloseResult{declined: held[:1]})
	assert.Contains(t, out.String(), "kept 1 worktree")
}

func TestSyncAllLeavesStubs(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	p, err := plan.NewStub(plan.Issue{URL: "https://github.com/o/lab/issues/7"}, plan.StatusOpen, time.Time{})
	require.NoError(t, err)
	p.Slug = "keep-me"
	require.NoError(t, plan.Write(p))
	before, err := os.ReadFile(p.Path)
	require.NoError(t, err)
	var pushes []footersync.Push
	require.NoError(t, fetchAll(false, &pushes), "fetchAll")
	after, err := os.ReadFile(p.Path)
	require.NoError(t, err, "stub meta gone")
	assert.Equal(t, string(before), string(after), "stub meta changed")
	assert.NoDirExists(t, filepath.Join(defaultWorkDir, plan.LegacyTaskDir), "task dir created from stub")
}

// TestFetchFoldsThenAutoClose checks that the fetch step moves a
// worktree's issue checklist into its stub, which leaves nothing in the
// way of auto-closing the merged worktree.
func TestFetchFoldsThenAutoClose(t *testing.T) {
	tempWorkDir(t)
	fixedTrashTime(t)
	noGitHub(t, nil)
	wt := removalFixture(t, "done", false)
	plantest.WriteMeta(t, wt.Path, plan.Plan{Title: "done", Status: plan.StatusClosed,
		Issues: []plan.Issue{{URL: fsIssue, Deliverable: []plan.Deliverable{{Text: "runbook"}}}},
		PRs:    []plan.PR{{URL: fsPR, State: "MERGED"}}})
	saved := removeWorktree
	t.Cleanup(func() { removeWorktree = saved })
	removed := 0
	removeWorktree = func(worktree) error { removed++; return nil }

	s := footerSyncer(io.Discard)
	s.Store = bodies{fsIssue: ""}
	_, rep, err := s.Fetch([]string{wt.Path}, nil)
	require.NoError(t, err, "Fetch")
	assert.Equal(t, []footersync.Outcome{{Kind: footersync.Folded, URL: fsIssue, Reason: "cloud/done"}},
		rep.Of(footersync.Folded), "not folded")
	sd, _ := plan.StubDir(fsIssue)
	assert.FileExists(t, plan.MetaPath(sd), "stub not created")
	require.NoError(t, closeMergedWorktree(wt, "merged"), "closeMergedWorktree after fold")
	assert.Equal(t, 1, removed)
}

// TestSyncRootPutDuringFetch checks that syncRoot holds no lock while it
// fetches, and that a put made meanwhile survives its write.
func TestSyncRootPutDuringFetch(t *testing.T) {
	tempWorkDir(t)
	plantest.ShortLock(t)
	noGitHub(t, map[string]plan.PR{fsPR: {URL: fsPR, Title: "probe", Mergeable: "clean"}})
	dir := filepath.Join(defaultWorkDir, "cloud", "probe")
	for _, args := range [][]string{
		{"init", "-q", "-b", "probe", dir},
		{"-C", dir, "remote", "add", "origin", "https://github.com/o/cloud"},
	} {
		out, err := exec.Command("git", args...).CombinedOutput()
		require.NoError(t, err, "git %v\n%s", args, out)
	}
	plantest.WriteMeta(t, dir, plan.Plan{Title: "probe", Status: plan.StatusOpen})

	saved := prBranchLookup
	t.Cleanup(func() { prBranchLookup = saved })
	fetching, release := make(chan struct{}), make(chan struct{})
	prBranchLookup = func(_, _, _ string) (*gh.BranchPR, error) {
		close(fetching)
		<-release
		return &gh.BranchPR{URL: fsPR, State: "OPEN"}, nil
	}
	done := make(chan syncOutcome, 1)
	go func() { done <- syncRoot(dir, false) }()
	<-fetching
	err := plan.Update(plan.MetaPath(dir), func(p *plan.Plan) { p.Title = "renamed" })
	close(release)
	require.NoError(t, err, "put during fetch")
	out := <-done
	require.NoError(t, out.err, "syncRoot")
	require.True(t, out.changed, "syncRoot = %+v", out)
	back, err := plan.Read(plan.MetaPath(dir))
	require.NoError(t, err)
	assert.Equal(t, "renamed", back.Title, "put lost")
	pr := plan.PRByURL(back, fsPR)
	assert.Equal(t, "probe", pr.Title, "sync not applied")
	assert.Equal(t, plan.StatusWorking, back.Status, "sync not applied")
}

func TestPrintFooterReportLevels(t *testing.T) {
	t.Cleanup(func() { syncErrors = 0 })
	tests := []struct {
		kind  footersync.Kind
		level pterm.PrefixPrinter
		err   bool
	}{
		{footersync.Pushed, pterm.Success, false},
		{footersync.Pulled, pterm.Success, false},
		{footersync.Drift, pterm.Warning, false},
		{footersync.MergedOpen, pterm.Warning, false},
		{footersync.Closable, pterm.Info, false},
		{footersync.Unlinked, pterm.Warning, false},
		{footersync.Conflict, pterm.Error, true},
		{footersync.Aborted, pterm.Error, true},
		{footersync.Failed, pterm.Error, true},
	}
	for _, tt := range tests {
		syncErrors = 0
		var out bytes.Buffer
		printFooterReport(&out, footersync.Report{Outcomes: []footersync.Outcome{
			{Kind: tt.kind, URL: "https://github.com/o/r/pull/1", Reason: "why"}}})
		label := strings.TrimSpace(tt.level.Prefix.Text)
		assert.Contains(t, out.String(), label, "kind %d", tt.kind)
		assert.Equal(t, tt.err, syncErrors == 1, "kind %d counted", tt.kind)
	}
}

func TestFooterLineNamesLostJob(t *testing.T) {
	got := footerLine(footersync.Outcome{Kind: footersync.Unlinked,
		URL: "https://github.com/o/r/issues/1", Reason: "roll-prod (deploy: roll)"})
	assert.Equal(t, "footer: import of https://github.com/o/r/issues/1 "+
		"dropped job link roll-prod (deploy: roll)", got)
}

func TestTransition(t *testing.T) {
	assert.Equal(t, "mergeable: draft", transition("mergeable", "", "draft"))
	assert.Equal(t, "mergeable: draft → clean", transition("mergeable", "draft", "clean"))
	assert.Equal(t, "mergeable: clean → [none]", transition("mergeable", "clean", ""))
}

// TestSyncAllDryRunSeedsNothing checks that a dry run reports a worktree
// with no plan instead of writing one.
func TestSyncAllDryRunSeedsNothing(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	dir := filepath.Join(defaultWorkDir, "cloud", "fresh")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput()
	require.NoError(t, err, string(out))
	var pushes []footersync.Push
	require.NoError(t, fetchAll(true, &pushes), "fetchAll")
	assert.NoFileExists(t, plan.PathFor(dir), "dry run seeded a plan")
	// The real run seeds before it fetches; the fetch itself fails here
	// because the repo has no remote, which this test doesn't need.
	_ = fetchAll(false, &pushes)
	assert.FileExists(t, plan.PathFor(dir), "real run did not seed")
}
