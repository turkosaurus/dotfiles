package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plantest"
)

const (
	homeIssueA = "https://github.com/o/engineering/issues/4400"
	homeIssueB = "https://github.com/o/engineering/issues/4401"
)

func TestMetaPutRefusesWorktreeChecklist(t *testing.T) {
	tempWorkDir(t)
	wt := filepath.Join(defaultWorkDir, "cloud", "probe")
	plantest.WriteMeta(t, wt, plan.Plan{Title: "probe", Status: plan.StatusWorking,
		Issues: []plan.Issue{{URL: homeIssueA}}})
	before, err := os.ReadFile(plan.MetaPath(wt))
	require.NoError(t, err)
	payload := `{"title":"probe","status":"working","issue":[{"url":"` + homeIssueA +
		`","deliverable":[{"text":"runbook"}]}]}`
	_, err = applyMetaPut(wt, strings.NewReader(payload))
	assert.ErrorContains(t, err, "checklist lives in its stub")
	after, _ := os.ReadFile(plan.MetaPath(wt))
	assert.Equal(t, string(before), string(after), "meta.toml written on refusal")
}

func TestFoldChecklists(t *testing.T) {
	tempWorkDir(t)
	stamp := fixedTrashTime(t)
	// B already has a stub with one item ticked and one only there.
	sb, err := plan.NewStub(plan.Issue{URL: homeIssueB, Title: "b"}, plan.StatusWorking, time.Time{})
	require.NoError(t, err)
	sb.Issues[0].Deliverable = []plan.Deliverable{{Text: "shared"}, {Text: "stub only"}}
	require.NoError(t, plan.Write(sb))
	wt := filepath.Join(defaultWorkDir, "cloud", "probe")
	plantest.WriteMeta(t, wt, plan.Plan{Title: "probe", Status: plan.StatusWorking, Slug: "keep",
		Issues: []plan.Issue{
			{URL: homeIssueA, Title: "a", Deliverable: []plan.Deliverable{{Text: "runbook", Done: true}},
				Change: []plan.Item{{Action: "retry"}}},
			{URL: homeIssueB, Title: "b", Deliverable: []plan.Deliverable{{Text: "shared", Done: true}}},
		}})
	orig, err := os.ReadFile(plan.MetaPath(wt))
	require.NoError(t, err)

	folded, err := foldChecklists(wt)
	require.NoError(t, err)
	assert.Len(t, folded, 2)
	sa, err := plan.StubDir(homeIssueA)
	require.NoError(t, err)
	pa, err := plan.Read(plan.MetaPath(sa))
	require.NoError(t, err, "stub A not created")
	if assert.Len(t, pa.Issues[0].Deliverable, 1, "stub A") {
		assert.True(t, pa.Issues[0].Deliverable[0].Done, "stub A deliverable not done")
	}
	assert.Len(t, pa.Issues[0].Change, 1, "stub A")

	pb, err := plan.Read(sb.Path)
	require.NoError(t, err)
	if d := pb.Issues[0].Deliverable; assert.Len(t, d, 2, "stub B not unioned") {
		assert.True(t, d[0].Done, "stub B shared not done")
		assert.False(t, d[1].Done, "stub B stub-only done")
		assert.Equal(t, "stub only", d[1].Text)
	}

	wp, err := plan.Read(plan.MetaPath(wt))
	require.NoError(t, err)
	for _, iss := range wp.Issues {
		assert.False(t, iss.HasChecklist(), "worktree still holds %s's checklist: %+v", iss.URL, iss)
	}
	if assert.Len(t, wp.Issues, 2, "worktree lost data") {
		assert.Equal(t, "a", wp.Issues[0].Title, "worktree lost data")
	}
	assert.Equal(t, "keep", wp.Slug, "worktree lost data")
	trash := filepath.Join(defaultWorkDir, trashDirName, "cloud", "probe-"+stamp, plan.DirName, plan.MetaFile)
	got, err := os.ReadFile(trash)
	if assert.NoError(t, err, "trash copy missing") {
		assert.Equal(t, string(orig), string(got), "trash copy different")
	}

	// Run again: nothing to fold, no second trash copy.
	folded, err = foldChecklists(wt)
	require.NoError(t, err, "second fold")
	assert.Empty(t, folded, "second fold")
}

func TestFoldChecklistsSkipsStub(t *testing.T) {
	tempWorkDir(t)
	dir, _ := plantest.Stub(t, fsIssue, plan.Deliverable{Text: "runbook"})
	folded, err := foldChecklists(dir)
	require.NoError(t, err)
	assert.Empty(t, folded, "stub folded")
	assert.NoDirExists(t, filepath.Join(defaultWorkDir, trashDirName), "stub fold made a trash copy")
}

func TestHomeChecklistsForMerge(t *testing.T) {
	tempWorkDir(t)
	p := plan.Plan{Title: "probe", Status: plan.StatusWorking, Issues: []plan.Issue{
		{URL: homeIssueA, Change: []plan.Item{{Action: "retry", Done: true}}},
	}}
	require.NoError(t, homeChecklists(&p))
	assert.False(t, p.Issues[0].HasChecklist(), "checklist left on the merged plan: %+v", p.Issues[0])
	sa, _ := plan.StubDir(homeIssueA)
	sp, err := plan.Read(plan.MetaPath(sa))
	require.NoError(t, err)
	if assert.Len(t, sp.Issues[0].Change, 1, "stub = %+v", sp) {
		assert.True(t, sp.Issues[0].Change[0].Done, "stub = %+v", sp)
	}
}

func TestFoldHomesContentAddedDuringFold(t *testing.T) {
	tempWorkDir(t)
	wt := filepath.Join(defaultWorkDir, "cloud", "probe")
	plantest.WriteMeta(t, wt, plan.Plan{Title: "probe", Status: plan.StatusWorking,
		Issues: []plan.Issue{{URL: homeIssueA, Deliverable: []plan.Deliverable{{Text: "first"}}}}})
	// The trash copy runs between the first read and the fold's re-read;
	// the user adds a deliverable then.
	saved := trashNow
	t.Cleanup(func() { trashNow = saved })
	trashNow = func() time.Time {
		p, err := plan.Read(plan.MetaPath(wt))
		if assert.NoError(t, err) {
			p.Issues[0].Deliverable = append(p.Issues[0].Deliverable, plan.Deliverable{Text: "late"})
			assert.NoError(t, plan.Write(p))
		}
		return time.Date(2026, 12, 22, 9, 30, 5, 0, time.UTC)
	}
	_, err := foldChecklists(wt)
	require.NoError(t, err)
	sd, _ := plan.StubDir(homeIssueA)
	sp, err := plan.Read(plan.MetaPath(sd))
	require.NoError(t, err)
	var texts []string
	for _, d := range sp.Issues[0].Deliverable {
		texts = append(texts, d.Text)
	}
	assert.Equal(t, []string{"first", "late"}, texts, "late content lost")
	wp, err := plan.Read(plan.MetaPath(wt))
	require.NoError(t, err)
	assert.False(t, wp.Issues[0].HasChecklist(), "worktree = %+v", wp.Issues)
}

func TestHomeChecklistsKeepsStubOwn(t *testing.T) {
	tempWorkDir(t)
	_, p := plantest.Stub(t, fsIssue, plan.Deliverable{Text: "runbook"})
	require.NoError(t, homeChecklists(&p))
	assert.Len(t, p.Issues[0].Deliverable, 1, "stub's own checklist stripped")
}

func TestHomeWarnings(t *testing.T) {
	tempWorkDir(t)
	stub, _ := plantest.Stub(t, fsIssue, plan.Deliverable{Text: "runbook"})
	wt := filepath.Join(defaultWorkDir, "cloud", "probe")
	plantest.WriteMeta(t, wt, plan.Plan{Title: "probe", Status: plan.StatusWorking,
		Issues: []plan.Issue{{URL: fsIssue, Deliverable: []plan.Deliverable{{Text: "hand edit"}}}}})
	warns := homeWarnings(plan.MetaPath(wt))
	if assert.Len(t, warns, 1) {
		assert.ErrorContains(t, warns[0], "work meta put -C "+stub)
	}
	assert.Empty(t, homeWarnings(plan.MetaPath(stub)), "stub warned")
}

func TestFoldChecklistsSkipsLinkedNotes(t *testing.T) {
	tempWorkDir(t)
	fixedTrashTime(t)
	victim, untouched := plantest.Planted(t)
	wt := filepath.Join(defaultWorkDir, "cloud", "probe")
	plantest.WriteMeta(t, wt, plan.Plan{Title: "probe", Status: plan.StatusWorking,
		Issues: []plan.Issue{{URL: homeIssueA, Deliverable: []plan.Deliverable{{Text: "runbook"}}}}})
	require.NoError(t, os.Symlink(victim, filepath.Join(wt, planNotesFileName)))
	folded, err := foldChecklists(wt)
	require.NoError(t, err)
	assert.Equal(t, []string{homeIssueA}, folded)
	untouched()
}
