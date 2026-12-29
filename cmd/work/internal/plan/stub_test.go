package plan_test

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plantest"
)

func TestIssueRef(t *testing.T) {
	repo, num, err := plan.IssueRef("https://github.com/o/engineering/issues/4400/")
	require.NoError(t, err)
	assert.Equal(t, "engineering", repo)
	assert.Equal(t, 4400, num)
	for _, bad := range []string{
		"%zz",
		"https://github.com/o/engineering/pull/4400",
		"https://github.com/o/engineering/issues/x",
		"https://github.com/o/../issues/7",
		"https://github.com/o/./issues/7",
		"https://github.com/o/r~/issues/7",
		"http://github.com/o/r/issues/7",
		"https://evil.com/o/r/issues/7",
		"https://github.com/o/r/issues/0",
	} {
		_, _, err := plan.IssueRef(bad)
		assert.Error(t, err, "IssueRef(%q)", bad)
	}
}

func TestStubDir(t *testing.T) {
	w := plantest.WorkDir(t)
	got, err := plan.StubDir("https://github.com/example-org/engineering/issues/4400")
	if assert.NoError(t, err, "StubDir(issue)") {
		assert.Equal(t, filepath.Join(w, "engineering", "4400"), got)
	}
	for _, bad := range []string{
		"https://github.com/example-org/engineering/pull/4400",
		"https://github.com/o/../issues/7",
		"https://github.com/o/./issues/7",
		"http://github.com/o/r/issues/7",
		"https://evil.com/o/r/issues/7",
		"https://github.com/o/r/issues/0",
	} {
		got, err := plan.StubDir(bad)
		assert.Error(t, err, "StubDir(%q) = %q", bad, got)
	}
}

func TestStubPath(t *testing.T) {
	w := plantest.WorkDir(t)
	got, err := plan.StubPath("r", "7")
	if assert.NoError(t, err) {
		assert.Equal(t, filepath.Join(w, "r", "7"), got)
	}
	for _, repo := range []string{"..", ".", "a/b", "../.."} {
		got, err := plan.StubPath(repo, "7")
		assert.Error(t, err, "stubPath(%q) = %q", repo, got)
	}
}

func TestNewStub(t *testing.T) {
	w := plantest.WorkDir(t)
	due := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	iss := plan.Issue{
		URL:     "https://github.com/example-org/engineering/issues/4400",
		Title:   "Staging returns 419",
		Project: plan.IssueProject{URL: "https://github.com/orgs/o/projects/1", Status: "Todo"},
	}
	p, err := plan.NewStub(iss, plan.StatusOpen, due)
	require.NoError(t, err, "NewStub")
	dir := filepath.Join(w, "engineering", "4400")
	assert.Equal(t, plan.MetaPath(dir), p.Path)
	got, err := plan.Read(plan.MetaPath(dir))
	require.NoError(t, err, "read stub")
	assert.Equal(t, iss.Title, got.Title)
	assert.Equal(t, plan.StatusOpen, got.Status)
	assert.True(t, got.Due.Equal(due), "due = %v, want %v", got.Due, due)
	assert.Equal(t, []plan.Issue{iss}, got.Issues)

	before, err := os.ReadFile(plan.MetaPath(dir))
	require.NoError(t, err)
	_, err = plan.NewStub(plan.Issue{URL: iss.URL, Title: "other"}, plan.StatusWorking, time.Time{})
	require.ErrorIs(t, err, os.ErrExist, "second NewStub")
	after, _ := os.ReadFile(plan.MetaPath(dir))
	assert.Equal(t, string(before), string(after), "existing stub changed")

	_, err = plan.NewStub(plan.Issue{URL: "https://github.com/o/r/pull/1"}, plan.StatusOpen, time.Time{})
	assert.Error(t, err, "NewStub for a PR url")
}

func TestNewStubWriteFailureCleansUp(t *testing.T) {
	w := plantest.WorkDir(t)
	plantest.Swap(t, plan.WriteStub, func(p plan.Plan) error {
		if err := os.MkdirAll(filepath.Dir(p.Path), 0o755); err != nil {
			return err
		}
		return errors.New("disk full")
	})
	_, err := plan.NewStub(plan.Issue{URL: "https://github.com/o/lab/issues/7"}, plan.StatusOpen, time.Time{})
	require.Error(t, err, "NewStub succeeded despite write failure")
	assert.NoDirExists(t, filepath.Join(w, "lab", "7"), "stub dir left behind")
}

func TestIsStub(t *testing.T) {
	w := plantest.WorkDir(t)
	p, err := plan.NewStub(plan.Issue{URL: "https://github.com/o/lab/issues/7"}, plan.StatusOpen, time.Time{})
	require.NoError(t, err)
	stub := filepath.Dir(filepath.Dir(p.Path))
	assert.True(t, plan.IsStub(stub), "stub")

	write := func(dir, url string) string {
		t.Helper()
		q := plan.New("x")
		q.Issues = []plan.Issue{{URL: url}}
		q.Path = plan.MetaPath(dir)
		require.NoError(t, plan.Write(q))
		return dir
	}
	git := write(filepath.Join(w, "lab", "8"), "https://github.com/o/lab/issues/8")
	require.NoError(t, os.Mkdir(filepath.Join(git, ".git"), 0o755))
	for name, dir := range map[string]string{
		"branch name":   write(filepath.Join(w, "lab", "feature"), "https://github.com/o/lab/issues/7"),
		"signed number": write(filepath.Join(w, "lab", "+9"), "https://github.com/o/lab/issues/9"),
		"git checkout":  git,
		"no plan":       filepath.Join(w, "lab", "10"),
		"other issue":   write(filepath.Join(w, "lab", "11"), "https://github.com/o/lab/issues/12"),
	} {
		assert.False(t, plan.IsStub(dir), "%s: %s", name, dir)
	}
}

func TestIsHome(t *testing.T) {
	w := plantest.WorkDir(t)
	url := "https://github.com/o/lab/issues/7"
	assert.True(t, plan.IsHome(filepath.Join(w, "lab", "7"), url), "stub dir")
	assert.True(t, plan.IsHome(filepath.Join(w, "lab", "x", "..", "7"), url), "unclean stub dir")
	assert.False(t, plan.IsHome(filepath.Join(w, "lab", "feature"), url), "worktree")
	assert.False(t, plan.IsHome(filepath.Join(w, "lab", "7"), "https://github.com/o/lab/pull/7"),
		"PR url")
}

func TestCheckHome(t *testing.T) {
	w := plantest.WorkDir(t)
	url := "https://github.com/o/engineering/issues/4400"
	stub := filepath.Join(w, "engineering", "4400")
	wt := filepath.Join(w, "cloud", "probe")
	withList := plan.Issue{URL: url, Deliverable: []plan.Deliverable{{Text: "runbook"}}}
	want := "issue " + url + " checklist lives in its stub: work meta put -C " + stub
	assert.EqualError(t, plan.CheckHome(wt, withList), want, "worktree checklist")
	assert.NoError(t, plan.CheckHome(stub, withList), "stub checklist refused")
	assert.NoError(t, plan.CheckHome(wt, withList.Bare()), "bare issue refused")
	pr := plan.Issue{URL: "https://github.com/o/r/pull/2", Change: []plan.Item{{Action: "x"}}}
	assert.ErrorContains(t, plan.CheckHome(wt, pr), "needs a stub", "checklist without a stub")
}

func TestIssueChecklist(t *testing.T) {
	iss := plan.Issue{URL: "u", Title: "t", Closed: true,
		Deliverable: []plan.Deliverable{{Text: "d"}}}
	assert.True(t, iss.HasChecklist())
	bare := iss.Bare()
	assert.False(t, bare.HasChecklist())
	assert.Equal(t, plan.Issue{URL: "u", Title: "t", Closed: true}, bare)
	assert.True(t, plan.Issue{Change: []plan.Item{{Action: "c"}}}.HasChecklist(), "change")
	assert.True(t, plan.Issue{Deploy: []plan.Item{{Action: "d"}}}.HasChecklist(), "deploy")
}

func TestEnsureStub(t *testing.T) {
	w := plantest.WorkDir(t)
	iss := plan.Issue{URL: "https://github.com/o/lab/issues/7", Title: "probe",
		Deliverable: []plan.Deliverable{{Text: "runbook"}}}
	dir, err := plan.EnsureStub(iss)
	require.NoError(t, err, "create")
	assert.Equal(t, filepath.Join(w, "lab", "7"), dir)
	p, err := plan.Read(plan.MetaPath(dir))
	require.NoError(t, err)
	assert.Equal(t, []plan.Issue{iss.Bare()}, p.Issues, "stub made from the bare issue")

	again, err := plan.EnsureStub(iss)
	require.NoError(t, err, "existing")
	assert.Equal(t, dir, again)

	husk := filepath.Join(w, "lab", "8")
	require.NoError(t, os.MkdirAll(filepath.Join(husk, ".claude"), 0o755))
	_, err = plan.EnsureStub(plan.Issue{URL: "https://github.com/o/lab/issues/8"})
	assert.ErrorContains(t, err, "not a stub", "non-stub dir")

	_, err = plan.EnsureStub(plan.Issue{URL: "https://github.com/o/lab/pull/9"})
	assert.Error(t, err, "PR url")
}

func TestStubIssue(t *testing.T) {
	plantest.WorkDir(t)
	url := "https://github.com/o/lab/issues/7"
	bare := plan.Issue{URL: url, Title: "linked"}
	assert.Equal(t, bare, plan.StubIssue(bare), "no stub")
	pr := plan.Issue{URL: "https://github.com/o/lab/pull/7"}
	assert.Equal(t, pr, plan.StubIssue(pr), "PR url")

	p, err := plan.NewStub(plan.Issue{URL: url, Title: "stub"}, plan.StatusOpen, time.Time{})
	require.NoError(t, err)
	p.Issues[0].Deliverable = []plan.Deliverable{{Text: "runbook"}}
	require.NoError(t, plan.Write(p))
	assert.Equal(t, p.Issues[0], plan.StubIssue(bare), "from the stub")

	p.Issues[0].URL = "https://github.com/o/lab/issues/8"
	require.NoError(t, plan.Write(p))
	assert.Equal(t, bare, plan.StubIssue(bare), "stub without the issue")
}

func TestRelPath(t *testing.T) {
	w := plantest.WorkDir(t)
	assert.Equal(t, "cloud/probe", plan.RelPath(filepath.Join(w, "cloud", "probe")))
	assert.Equal(t, "/elsewhere/probe", plan.RelPath("/elsewhere/probe"))
}

func TestNewStubCleanupFailureReturned(t *testing.T) {
	w := plantest.WorkDir(t)
	full := errors.New("disk full")
	// A file left in .work keeps the cleanup from removing it.
	plantest.Swap(t, plan.WriteStub, func(p plan.Plan) error {
		if err := os.MkdirAll(filepath.Dir(p.Path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p.Path+".tmp", nil, 0o644); err != nil {
			return err
		}
		return full
	})
	_, err := plan.NewStub(plan.Issue{URL: "https://github.com/o/lab/issues/7"}, plan.StatusOpen, time.Time{})
	require.ErrorIs(t, err, full)
	assert.ErrorIs(t, err, syscall.ENOTEMPTY, "cleanup failure not returned")
	assert.DirExists(t, filepath.Join(w, "lab", "7", plan.DirName))
}
