package footersync

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/footer"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plantest"
)

// The footer delimiters as GitHub bodies carry them.
const (
	footerOpen  = "<!-- work:footer -->"
	footerClose = "<!-- /work:footer -->"
)

// renderIssue renders an issue's checklist as a footer block.
func renderIssue(iss plan.Issue) string {
	return footer.IssueChecklist(&iss).Render(nil)
}

// renderPR renders a PR's checklist and its Closes lines.
func renderPR(pr plan.PR, closes []string) string {
	return footer.PRChecklist(&pr).Render(closes)
}

func TestSyncerDefaults(t *testing.T) {
	s := Syncer{}.withDefaults()
	assert.Equal(t, GitHub{}, s.Store)
	assert.NotNil(t, s.Issue)
	assert.NotNil(t, s.PR)
	folded, err := s.Fold("dir")
	assert.NoError(t, err)
	assert.Empty(t, folded, "default fold")
	assert.False(t, s.Confirm("push?"), "default confirm")
}

func TestFetchReportsFolds(t *testing.T) {
	plantest.WorkDir(t)
	noGitHub(t, nil)
	stub, _ := plantest.Stub(t, fsIssue)
	ok := filepath.Join(plan.WorkDir, "cloud", "probe")
	bad := filepath.Join(plan.WorkDir, "cloud", "broken")
	for _, d := range []string{ok, bad} {
		plantest.WriteMeta(t, d, plan.Plan{Title: filepath.Base(d), Status: plan.StatusWorking})
	}
	var folds []string
	s := syncer(newFakeStore(map[string]string{fsIssue: ""}))
	s.Fold = func(dir string) ([]string, error) {
		folds = append(folds, dir)
		if dir == bad {
			return nil, errors.New("locked")
		}
		return []string{fsIssue}, nil
	}
	_, rep, err := s.Fetch([]string{stub, ok, bad}, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{ok, bad}, folds, "folded dirs; a stub is never folded")
	assert.Equal(t, []Outcome{{Kind: Folded, URL: fsIssue, Reason: "cloud/probe"}},
		rep.Of(Folded))
	assert.Equal(t, []Outcome{{Kind: Aborted, URL: bad, Reason: "locked"}}, rep.Of(Aborted))
}

func TestFetchUnreadablePlan(t *testing.T) {
	plantest.WorkDir(t)
	noGitHub(t, nil)
	dir := filepath.Join(plan.WorkDir, "cloud", "old")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	pushes, rep, err := syncer(newFakeStore(nil)).Fetch([]string{dir, dir}, nil)
	require.NoError(t, err)
	assert.Empty(t, pushes)
	if aborted := rep.Of(Aborted); assert.Len(t, aborted, 1, "want one report for the dir") {
		assert.Equal(t, dir, aborted[0].URL)
	}
}

func TestOfferAsksOnce(t *testing.T) {
	stub, store := pendingStub(t)
	s := syncer(store)
	pushes, _, err := s.Fetch([]string{stub}, nil)
	require.NoError(t, err)
	var summaries []string
	s.Confirm = func(sum string) bool { summaries = append(summaries, sum); return true }
	rep, err := s.Offer(pushes, true, false)
	require.NoError(t, err)
	if assert.Len(t, summaries, 1, "confirm calls") {
		assert.Equal(t, pushSummary(pushes), summaries[0])
	}
	assert.Equal(t, []Outcome{{Kind: Pushed, URL: fsIssue}}, rep.Outcomes)
	assert.Equal(t, []string{fsIssue}, store.sets)

	// Under --yes it neither asks nor pushes.
	store.sets = nil
	rep, err = Syncer{Store: store}.Offer(pushes, true, true)
	require.NoError(t, err)
	assert.Equal(t, Report{Pending: 1, Held: YesFlag}, rep)
	assert.Empty(t, store.sets)
}

func TestOutsideBaseRefused(t *testing.T) {
	dir := t.TempDir()
	victim, untouched := plantest.Planted(t)
	sync := filepath.Join(dir, plan.DirName, "sync")
	require.NoError(t, os.MkdirAll(filepath.Dir(sync), plan.DirMode))
	require.NoError(t, os.Symlink(filepath.Dir(victim), sync))
	assert.Error(t, writeBase(dir, fsIssue, "x"), "writeBase through a symlinked sync/")
	require.NoError(t, os.Remove(sync))

	// A symlinked base file is never read, and a write replaces it.
	base := basePath(dir, fsIssue)
	require.NoError(t, os.Mkdir(sync, plan.DirMode))
	require.NoError(t, os.Symlink(victim, base))
	got, ok := readBase(dir, fsIssue)
	assert.False(t, ok, "readBase followed a symlink: %q", got)
	require.NoError(t, writeBase(dir, fsIssue, "x"))
	untouched()
	got, ok = readBase(dir, fsIssue)
	assert.True(t, ok, "readBase ok")
	assert.Equal(t, "x", got)
}

func TestOutsideWorkDirBaseRefused(t *testing.T) {
	dir := t.TempDir()
	victim, untouched := plantest.Planted(t)
	require.NoError(t, os.Symlink(filepath.Dir(victim), filepath.Join(dir, plan.DirName)))
	assert.Error(t, writeBase(dir, fsIssue, "x"), "writeBase through a symlinked .work")
	untouched()
}
