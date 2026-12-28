package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plantest"
)

func TestReviewEditPath(t *testing.T) {
	dir := t.TempDir()
	got, err := reviewEditPath(plan.MetaPath(dir))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, plan.DirName, plan.ReviewFile), got)
}

func TestFindBrokenPlansNamesReview(t *testing.T) {
	tempWorkDir(t)

	dir := filepath.Join(defaultWorkDir, "repo", "branch")
	plantest.WriteMeta(t, dir, plan.Plan{Title: "t", Status: plan.StatusOpen})
	review := filepath.Join(dir, plan.DirName, plan.ReviewFile)
	require.NoError(t, os.WriteFile(review, []byte("[[pr]\n"), 0o644))
	broken, err := findBrokenPlans()
	require.NoError(t, err, "findBrokenPlans")
	require.Len(t, broken, 1, "broken = %+v", broken)
	require.Equal(t, review, broken[0].path)
	assert.ErrorContains(t, broken[0].err, review, "message does not name the review file")
}

func TestStatusOf(t *testing.T) {
	tempWorkDir(t)
	plantest.Stub(t, fsIssue, plan.Deliverable{Text: "runbook", Done: true},
		plan.Deliverable{Text: "closes " + fsPR, Done: true})
	wt := filepath.Join(defaultWorkDir, "cloud", "probe")
	plantest.WriteMeta(t, wt, plan.Plan{Title: "probe", Status: plan.StatusWorking,
		Issues: []plan.Issue{{URL: fsIssue, Title: "probe"}},
		PRs:    []plan.PR{{URL: fsPR, State: "MERGED", Change: []plan.Item{{Action: "retry"}}}}})
	v, err := statusOf(wt)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{fsIssue: "engineering:4400"}, v.stubs)
	want := []plan.Deliverable{{Text: "runbook", Done: true}, {Text: "closes " + fsPR, Done: true}}
	if assert.Len(t, v.plan.Issues, 1) {
		assert.Equal(t, want, v.plan.Issues[0].Deliverable, "checklist not read from the stub")
	}
	if assert.Len(t, v.plan.PRs, 1) {
		assert.Equal(t, []plan.Item{{Action: "retry", Jobs: []string{}}}, v.plan.PRs[0].Change)
	}
	assert.Equal(t, []string{fsIssue}, v.ready, "ready")

	// The stub itself shows its own checklist, with no stub label.
	stub, _ := plan.StubDir(fsIssue)
	v, err = statusOf(stub)
	require.NoError(t, err)
	assert.Empty(t, v.stubs)
	if assert.Len(t, v.plan.Issues, 1) {
		assert.Equal(t, want, v.plan.Issues[0].Deliverable)
	}
}

func TestIssueStubPath(t *testing.T) {
	tempWorkDir(t)
	stub, _ := plantest.Stub(t, fsIssue)
	wt := filepath.Join(defaultWorkDir, "cloud", "probe")
	plantest.WriteMeta(t, wt, plan.Plan{Title: "probe", Status: plan.StatusWorking, Issues: []plan.Issue{{URL: fsIssue}}})

	got, err := issueStubPath(wt)
	if assert.NoError(t, err, "issueStubPath(worktree)") {
		assert.Equal(t, plan.MetaPath(stub), got, "issueStubPath(worktree)")
	}
	got, err = issueStubPath(stub)
	if assert.NoError(t, err, "issueStubPath(stub)") {
		assert.Equal(t, plan.MetaPath(stub), got, "issueStubPath(stub)")
	}

	bare := filepath.Join(defaultWorkDir, "cloud", "bare")
	plantest.WriteMeta(t, bare, plan.Plan{Title: "bare", Status: plan.StatusOpen})
	_, err = issueStubPath(bare)
	assert.ErrorContains(t, err, "no issue")

	other := "https://github.com/o/cloud/issues/9"
	nostub := filepath.Join(defaultWorkDir, "cloud", "nostub")
	plantest.WriteMeta(t, nostub, plan.Plan{Title: "x", Status: plan.StatusOpen, Issues: []plan.Issue{{URL: other}}})
	_, err = issueStubPath(nostub)
	assert.ErrorContains(t, err, "work new "+other)
}

func TestStatusEscapesPlanText(t *testing.T) {
	p := plan.Plan{Title: "t\x1b]0;x\x07", Status: plan.StatusOpen,
		Issues: []plan.Issue{{URL: fsIssue + "\x1b", Title: "i\r\u202eb",
			Deliverable: []plan.Deliverable{{Text: "d\x1b"}},
			Deploy:      []plan.Item{{Action: "a\x07", Confirmation: "c\r", Jobs: []string{"j\x1b"}}}}},
		PRs: []plan.PR{{URL: fsPR, Title: "p\u202e", State: "OPEN\x1b"}}}
	got := escapePlanText(p)
	want := plan.Plan{Title: `t\x{1b}]0;x\x{07}`, Status: plan.StatusOpen,
		Issues: []plan.Issue{{URL: fsIssue + `\x{1b}`, Title: `i\x{0d}\u{202e}b`,
			Deliverable: []plan.Deliverable{{Text: `d\x{1b}`}},
			Change:      []plan.Item{},
			Deploy: []plan.Item{{Action: `a\x{07}`, Confirmation: `c\x{0d}`,
				Jobs: []string{`j\x{1b}`}}}}},
		PRs: []plan.PR{{URL: fsPR, Title: `p\u{202e}`, State: `OPEN\x{1b}`,
			Change: []plan.Item{}, Deploy: []plan.Item{}}}}
	assert.Equal(t, want, got)
	assert.Equal(t, "t\x1b]0;x\x07", p.Title, "input changed")
}
