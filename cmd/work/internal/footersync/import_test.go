package footersync

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plantest"
)

func TestSyncFootersImportsGitHubList(t *testing.T) {
	plantest.WorkDir(t)
	noGitHub(t, nil)
	dir, p := plantest.Stub(t, fsIssue, plan.Deliverable{Text: "a"})
	require.NoError(t, writeBase(dir, fsIssue, renderIssue(p.Issues[0])))
	remote := renderIssue(plan.Issue{
		Deliverable: []plan.Deliverable{{Text: "a"}, {Text: "added on github", Done: true}},
		Deploy:      []plan.Item{{Action: "announce", Confirmation: "thread posted"}},
	})

	store := newFakeStore(map[string]string{fsIssue: "text\n\n" + remote})
	p.Issues[0].Deliverable[0].Done = true
	rep, err := syncFooters(dir, &p, store, true, yes)
	require.NoError(t, err)
	want := plan.Issue{URL: fsIssue, Title: "probe",
		Deliverable: []plan.Deliverable{{Text: "a", Done: true}, {Text: "added on github", Done: true}},
		Deploy:      []plan.Item{{Action: "announce", Confirmation: "thread posted"}},
	}
	got := p.Issues[0]
	assert.Equal(t, renderIssue(want), renderIssue(got), "issue = %+v\nwant %+v", got, want)
	assert.Len(t, rep.Of(Imported), 1, "report = %+v", rep)
	assert.Len(t, rep.Of(Pushed), 1, "report = %+v", rep)
	assert.Empty(t, rep.Of(Conflict), "report = %+v", rep)
	assert.Equal(t, renderIssue(p.Issues[0]), storedBase(dir, fsIssue), "base")
}

func TestSyncFootersImportKeepsLocalJobs(t *testing.T) {
	plantest.WorkDir(t)
	noGitHub(t, nil)
	dir, p := plantest.Stub(t, fsIssue)
	p.Issues[0].Deploy = []plan.Item{{Action: "roll", Jobs: []string{"roll-prod"}}}
	require.NoError(t, writeBase(dir, fsIssue, renderIssue(p.Issues[0])))
	remote := renderIssue(plan.Issue{Deploy: []plan.Item{
		{Action: "roll", Done: true},
		{Action: "added on github"},
	}})
	store := newFakeStore(map[string]string{fsIssue: remote})
	rep, err := syncFooters(dir, &p, store, true, yes)
	require.NoError(t, err)
	// A plan read back holds an empty jobs list, not nil.
	d := p.Issues[0].Deploy
	assert.Len(t, rep.Of(Imported), 1, "report = %+v", rep)
	require.Len(t, d, 2, "deploy = %+v", d)
	assert.True(t, d[0].Done, "deploy = %+v", d)
	assert.Equal(t, []string{"roll-prod"}, d[0].Jobs)
	assert.Equal(t, "added on github", d[1].Action)
	assert.Empty(t, d[1].Jobs)
}

// TestSyncFootersImportReportsLostJobs checks that an import renaming or
// removing an item names every local job link it drops.
func TestSyncFootersImportReportsLostJobs(t *testing.T) {
	plantest.WorkDir(t)
	noGitHub(t, nil)
	dir, p := plantest.Stub(t, fsIssue)
	p.Issues[0].Change = []plan.Item{{Action: "retry", Jobs: []string{"retry-test"}}}
	p.Issues[0].Deploy = []plan.Item{
		{Action: "roll", Jobs: []string{"roll-plan", "roll-prod"}},
		{Action: "announce", Jobs: []string{"post-ops"}},
		{Action: "keep", Jobs: []string{"kept-job"}},
	}
	require.NoError(t, writeBase(dir, fsIssue, renderIssue(p.Issues[0])))
	// GitHub renamed roll, removed retry and announce, and kept keep.
	remote := renderIssue(plan.Issue{Deploy: []plan.Item{
		{Action: "roll out"},
		{Action: "keep"},
	}})
	store := newFakeStore(map[string]string{fsIssue: remote})
	rep, err := syncFooters(dir, &p, store, true, yes)
	require.NoError(t, err)
	require.Len(t, rep.Of(Imported), 1, "report = %+v", rep)
	assert.Equal(t, []Outcome{
		{Kind: Unlinked, URL: fsIssue, Reason: "retry-test (changes: retry)"},
		{Kind: Unlinked, URL: fsIssue, Reason: "roll-plan (deploy: roll)"},
		{Kind: Unlinked, URL: fsIssue, Reason: "roll-prod (deploy: roll)"},
		{Kind: Unlinked, URL: fsIssue, Reason: "post-ops (deploy: announce)"},
	}, rep.Of(Unlinked))
	d := p.Issues[0].Deploy
	require.Len(t, d, 2, "deploy = %+v", d)
	assert.Equal(t, []string{"kept-job"}, d[1].Jobs)
}

func TestSyncFootersRewritesLegacyFooter(t *testing.T) {
	plantest.WorkDir(t)
	noGitHub(t, nil)
	dir, p := plantest.Stub(t, fsIssue)
	p.Issues[0].Change = []plan.Item{{Action: "retry", Done: true, Jobs: []string{"retry-test"}}}
	p.Issues[0].Deploy = []plan.Item{
		{Action: "apply", Confirmation: "health is green", Jobs: []string{"staging-apply"}},
		{Action: "announce"},
	}
	// A footer as older versions rendered it: a job line under one item
	// and a job script under another.
	legacyFooter := footerOpen + `
## changes
- [x] retry
  job: ` + "`work exec retry-test`" + `

## deploy
- [ ] apply[^work-1]

  ` + "```sh" + `
  # staging-apply
  ## not a section
  - [ ] not an item

  echo apply
  ` + "```" + `
- [ ] announce

[^work-1]: health is green
` + footerClose
	require.NoError(t, writeBase(dir, fsIssue, legacyFooter))
	store := newFakeStore(map[string]string{fsIssue: "text\n\n" + legacyFooter})
	rep, err := syncFooters(dir, &p, store, true, yes)
	require.NoError(t, err)
	assert.Empty(t, rep.Of(Conflict), "report = %+v", rep)
	assert.Empty(t, rep.Of(Imported), "report = %+v", rep)
	assert.Len(t, rep.Of(Pushed), 1, "report = %+v", rep)
	assert.Equal(t, "text\n\n"+renderIssue(p.Issues[0]), store.bodies[fsIssue], "body")
	assert.Equal(t, []string{"staging-apply"}, p.Issues[0].Deploy[0].Jobs, "jobs")
}

func TestFooterPassImportsIntoFreshStub(t *testing.T) {
	plantest.WorkDir(t)
	noGitHub(t, nil)
	stub, err := plan.NewStub(plan.Issue{URL: fsIssue, Title: "probe"}, plan.StatusOpen, time.Time{})
	require.NoError(t, err)
	dir := filepath.Dir(filepath.Dir(stub.Path))
	remote := renderIssue(plan.Issue{
		Deliverable: []plan.Deliverable{{Text: "runbook", Done: true}},
		Deploy:      []plan.Item{{Action: "announce", Confirmation: "thread posted"}},
	})

	store := newFakeStore(map[string]string{fsIssue: "body\n\n" + remote})
	pushes, rep, err := syncer(store).Fetch([]string{dir}, nil)
	require.NoError(t, err)
	assert.Equal(t, []Outcome{{Kind: Imported, URL: fsIssue, Reason: "2 items"}},
		rep.Of(Imported))
	assert.Empty(t, pushes, "import pushed")
	assert.Empty(t, store.sets, "import pushed")
	back, err := plan.Read(plan.MetaPath(dir))
	require.NoError(t, err)
	iss := back.Issues[0]
	if assert.Len(t, iss.Deliverable, 1, "imported issue = %+v", iss) {
		assert.True(t, iss.Deliverable[0].Done, "imported issue = %+v", iss)
	}
	if assert.Len(t, iss.Deploy, 1, "imported issue = %+v", iss) {
		assert.Equal(t, "thread posted", iss.Deploy[0].Confirmation)
		assert.Empty(t, iss.Deploy[0].Jobs)
	}
	assert.Equal(t, remote, storedBase(dir, fsIssue), "base should be the imported footer")
	// In sync now: a second pass changes nothing and pushes nothing.
	pushes, rep, err = syncer(store).Fetch([]string{dir}, nil)
	require.NoError(t, err, "second pass")
	assert.Empty(t, pushes, "second pass pushes")
	assert.Empty(t, rep.Outcomes, "second pass report")
}

func TestFooterPassImportsPR(t *testing.T) {
	plantest.WorkDir(t)
	noGitHub(t, nil)
	wt := filepath.Join(plan.WorkDir, "cloud", "probe")
	plantest.WriteMeta(t, wt, plan.Plan{Title: "probe", Status: plan.StatusWorking, PRs: []plan.PR{{URL: fsPR, State: "OPEN"}}})
	pr := plan.PR{Change: []plan.Item{{Action: "retry", Done: true}}, Deploy: []plan.Item{{Action: "apply"}}}
	store := newFakeStore(map[string]string{fsPR: renderPR(pr, []string{"#1"})})
	_, _, err := syncer(store).Fetch([]string{wt}, nil)
	require.NoError(t, err)
	back, err := plan.Read(plan.MetaPath(wt))
	require.NoError(t, err)
	assert.Equal(t, renderPR(pr, nil), renderPR(back.PRs[0], nil), "pr = %+v", back.PRs[0])
}

func TestFooterPassImportRefused(t *testing.T) {
	plantest.WorkDir(t)
	noGitHub(t, nil)
	dir, p := plantest.Stub(t, fsIssue)
	remote := footerOpen + "\n## Notes\n- [ ] x\n" + footerClose
	store := newFakeStore(map[string]string{fsIssue: remote})
	rep, err := syncFooters(dir, &p, store, true, yes)
	require.NoError(t, err)
	if c := rep.Of(Conflict); assert.Len(t, c, 1, "report = %+v", rep) {
		assert.Contains(t, c[0].Reason, "cannot import")
	}
	assert.False(t, p.Issues[0].HasChecklist(), "issue = %+v", p.Issues[0])
	_, ok := readBase(dir, fsIssue)
	assert.False(t, ok, "base written")
}
