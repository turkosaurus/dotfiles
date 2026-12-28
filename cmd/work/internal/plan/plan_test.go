package plan_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plantest"
)

func TestUpsertPR(t *testing.T) {
	base := []plan.PR{
		{URL: "https://github.com/a/1", Title: "one",
			Change: []plan.Item{{Action: "retry", Done: true}}},
		{URL: "https://github.com/a/2", Title: "two"},
	}

	t.Run("replaces on url match, keeps checklists", func(t *testing.T) {
		got := plan.UpsertPR(base, plan.PR{URL: "https://github.com/a/1", Title: "updated"})
		require.Len(t, got, 2)
		assert.Equal(t, "updated", got[0].Title)
		require.Len(t, got[0].Change, 1)
		assert.True(t, got[0].Change[0].Done, "checklist not kept: %+v", got)
	})

	t.Run("appends on no match", func(t *testing.T) {
		got := plan.UpsertPR(base, plan.PR{URL: "https://github.com/a/3", Title: "three"})
		require.Len(t, got, 3)
		assert.Equal(t, "three", got[2].Title)
	})

	t.Run("empty slice appends", func(t *testing.T) {
		got := plan.UpsertPR(nil, plan.PR{URL: "https://x", Title: "x"})
		require.Len(t, got, 1)
		assert.Equal(t, "https://x", got[0].URL)
	})
}

func TestMergeComments(t *testing.T) {
	t.Run("preserves local fields on matched thread", func(t *testing.T) {
		existing := []plan.Comment{{
			Thread: "T1", Author: "rev", Source: "a.go:10",
			Status: plan.StatusWorking, Title: "rename x",
			FixRef: "abc123", Plan: "the plan", Reply: "the reply",
			Comment: "old body",
		}}
		fresh := []plan.Comment{{
			Thread: "T1", Author: "rev", Source: "a.go:12",
			Status: plan.StatusOpen, Comment: "edited body",
		}}
		got := plan.MergeComments(existing, fresh)
		require.Len(t, got, 1)
		want := plan.Comment{
			Thread: "T1", Author: "rev", Source: "a.go:12",
			Status: plan.StatusWorking, Title: "rename x",
			FixRef: "abc123", Plan: "the plan", Reply: "the reply",
			Comment: "edited body",
		}
		assert.Equal(t, want, got[0])
	})

	t.Run("empty existing status yields fresh open", func(t *testing.T) {
		existing := []plan.Comment{{Thread: "T1", Author: "rev", Plan: "p"}}
		fresh := []plan.Comment{{Thread: "T1", Author: "rev", Status: plan.StatusOpen}}
		got := plan.MergeComments(existing, fresh)
		require.NotEmpty(t, got)
		assert.Equal(t, plan.StatusOpen, got[0].Status)
	})

	t.Run("same thread same author matches in order", func(t *testing.T) {
		existing := []plan.Comment{
			{Thread: "T1", Author: "rev", Comment: "first", Reply: "r1"},
			{Thread: "T1", Author: "rev", Comment: "second", Reply: "r2"},
		}
		fresh := []plan.Comment{
			{Thread: "T1", Author: "rev", Comment: "first", Status: plan.StatusOpen},
			{Thread: "T1", Author: "rev", Comment: "second", Status: plan.StatusOpen},
		}
		got := plan.MergeComments(existing, fresh)
		require.Len(t, got, 2)
		assert.Equal(t, "r1", got[0].Reply)
		assert.Equal(t, "r2", got[1].Reply)
	})

	t.Run("resolved thread with local work kept closed", func(t *testing.T) {
		existing := []plan.Comment{{
			Thread: "gone", Author: "rev", Status: plan.StatusOpen, Reply: "draft",
		}}
		got := plan.MergeComments(existing, nil)
		require.Len(t, got, 1)
		assert.Equal(t, plan.StatusClosed, got[0].Status)
		assert.Equal(t, "draft", got[0].Reply)
	})

	t.Run("resolved thread without local work dropped", func(t *testing.T) {
		existing := []plan.Comment{{
			Thread: "gone", Author: "rev", Status: plan.StatusOpen, Comment: "nit",
		}}
		assert.Empty(t, plan.MergeComments(existing, nil), "bare comment kept")
	})

	t.Run("new fresh comment appended", func(t *testing.T) {
		fresh := []plan.Comment{{Thread: "T2", Author: "rev", Status: plan.StatusOpen, Comment: "new"}}
		got := plan.MergeComments(nil, fresh)
		require.Len(t, got, 1)
		assert.Equal(t, "new", got[0].Comment)
		assert.Equal(t, plan.StatusOpen, got[0].Status)
	})
}

func TestPRByURL(t *testing.T) {
	assert.Empty(t, plan.PRByURL(plan.Plan{}, "https://x").URL, "empty plan should have no PR")
	assert.False(t, plan.HasPR(plan.Plan{}), "empty plan should have no PR")
	p := plan.Plan{PRs: []plan.PR{{URL: "https://x"}, {URL: "https://y", Title: "y"}}}
	assert.Equal(t, "y", plan.PRByURL(p, "https://y").Title, "PRByURL should find the y PR")
	assert.True(t, plan.HasPR(p), "HasPR missed a PR")
}

func TestCompactPlan(t *testing.T) {
	in := plan.Plan{
		Issues: []plan.Issue{
			{URL: ""},
			{URL: "https://a", Title: "a"},
			{URL: ""},
			{URL: "https://b", Title: "b"},
		},
		PRs: []plan.PR{
			{URL: ""},
			{URL: "https://pr/1"},
			{URL: ""},
		},
	}
	out := plan.Compact(in)
	assert.Equal(t, []plan.Issue{{URL: "https://a", Title: "a"}, {URL: "https://b", Title: "b"}},
		out.Issues, "issues not compacted correctly")
	assert.Equal(t, []plan.PR{{URL: "https://pr/1"}}, out.PRs, "PRs not compacted correctly")
	// The compact should not mutate the caller's slices.
	assert.Len(t, in.Issues, 4, "compact mutated caller's Issues")
}

func TestPlanChecklistRoundTrip(t *testing.T) {
	in := plan.Plan{
		Title:  "t",
		Status: plan.StatusWorking,
		Slug:   "probe",
		Issues: []plan.Issue{{
			URL:   "https://github.com/o/r/issues/1",
			Title: "issue",
			Deliverable: []plan.Deliverable{
				{Text: "runbook page"},
				{Text: "closes https://github.com/o/r/pull/2", Done: true},
			},
			Deploy: []plan.Item{{
				Action:       "apply terraform",
				Confirmation: "health returns 419",
				Jobs:         []string{"plan", "apply"},
			}},
		}},
		PRs: []plan.PR{{
			URL:   "https://github.com/o/r/pull/2",
			Title: "pr",
			Change: []plan.Item{{
				Action: "retry probe",
				Jobs:   []string{},
				Done:   true,
			}},
		}},
	}
	data, err := toml.Marshal(in)
	require.NoError(t, err, "marshal")
	for _, want := range []string{"[[issue.deploy]]", "[[pr.change]]"} {
		assert.Contains(t, string(data), want, "marshalled TOML")
	}
	var out plan.Plan
	require.NoError(t, toml.Unmarshal(data, &out), "unmarshal")
	assert.Equal(t, in, out, "round trip mismatch")

	bare := plan.Plan{
		Title:  "t",
		Issues: []plan.Issue{{URL: "https://github.com/o/r/issues/1"}},
		PRs:    []plan.PR{{URL: "https://github.com/o/r/pull/2"}},
	}
	data, err = toml.Marshal(bare)
	require.NoError(t, err, "marshal bare")
	for _, word := range []string{"deliverable", "change", "deploy"} {
		assert.NotContains(t, string(data), word, "bare plan")
	}
}

// samePlan compares two plans ignoring Path and ModTime.
func samePlan(t *testing.T, got, want plan.Plan) {
	t.Helper()
	got.Path, want.Path = "", ""
	got.ModTime, want.ModTime = time.Time{}, time.Time{}
	assert.Equal(t, want, got, "plan mismatch")
}

func TestSplitRoundTrip(t *testing.T) {
	dir := t.TempDir()
	in := plan.Plan{
		Title:  "t",
		Status: plan.StatusWorking,
		Issues: []plan.Issue{{URL: "https://github.com/o/r/issues/1", Title: "i"}},
		PRs: []plan.PR{
			{URL: "https://github.com/o/r/pull/1", Title: "one"},
			{URL: "https://github.com/o/r/pull/2", Title: "two", Comments: []plan.Comment{
				{Title: "a", Status: plan.StatusOpen, Thread: "T1", Comment: "fix a"},
				{Title: "b", Status: plan.StatusClosed, Thread: "T2", Comment: "fix b"},
			}},
		},
		Path: plan.MetaPath(dir),
	}
	require.NoError(t, plan.Write(in), "write")
	meta, err := os.ReadFile(plan.MetaPath(dir))
	require.NoError(t, err, "read meta")
	assert.NotContains(t, string(meta), "comment", "meta.toml holds comments")
	data, err := os.ReadFile(filepath.Join(dir, plan.DirName, plan.ReviewFile))
	require.NoError(t, err, "read review")
	var rf plan.ReviewData
	require.NoError(t, toml.Unmarshal(data, &rf), "parse review")
	require.Len(t, rf.PRs, 1, "review.toml PRs = %+v", rf.PRs)
	require.Equal(t, in.PRs[1].URL, rf.PRs[0].URL, "review.toml PR")
	assert.Equal(t, in.PRs[1].Comments, rf.PRs[0].Comments, "review comments")
	got, err := plan.Read(plan.MetaPath(dir))
	require.NoError(t, err, "read")
	samePlan(t, got, in)
}

func TestReviewOrphanKept(t *testing.T) {
	dir := t.TempDir()
	in := plan.Plan{Title: "t", Status: plan.StatusWorking, Path: plan.MetaPath(dir),
		PRs: []plan.PR{{URL: "https://github.com/o/r/pull/1", Title: "one"}}}
	require.NoError(t, plan.Write(in), "write")
	orphan := "[[pr]]\nurl = 'https://github.com/o/r/pull/9'\n\n" +
		"[[pr.comment]]\ntitle = 'kept'\nthread = 'T9'\n"
	review := filepath.Join(dir, plan.DirName, plan.ReviewFile)
	require.NoError(t, os.WriteFile(review, []byte(orphan), 0o644), "write review")
	p, err := plan.Read(plan.MetaPath(dir))
	require.NoError(t, err, "read")
	require.NoError(t, plan.Write(p), "rewrite")
	p, err = plan.Read(plan.MetaPath(dir))
	require.NoError(t, err, "reread")
	var found bool
	for _, pr := range p.PRs {
		if pr.URL == "https://github.com/o/r/pull/9" &&
			len(pr.Comments) == 1 && pr.Comments[0].Title == "kept" {
			found = true
		}
	}
	assert.True(t, found, "orphan comment lost: %+v", p.PRs)
}

func TestReviewParseError(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, plan.Write(plan.Plan{Title: "t", Status: plan.StatusOpen, Path: plan.MetaPath(dir),
		PRs: []plan.PR{{URL: "https://github.com/o/r/pull/2",
			Comments: []plan.Comment{{Title: "a", Thread: "T1"}}}}}), "write")
	review := filepath.Join(dir, plan.DirName, plan.ReviewFile)
	require.NoError(t, os.WriteFile(review, []byte("[[pr]\nurl = "), 0o644), "corrupt review")
	_, err := plan.Read(plan.MetaPath(dir))
	assert.ErrorContains(t, err, "parse review")
}

func TestReviewRemovedWhenEmpty(t *testing.T) {
	dir := t.TempDir()
	p := plan.Plan{
		Title:  "t",
		Status: plan.StatusWorking,
		Issues: []plan.Issue{{URL: "https://github.com/o/r/issues/1", Title: "i"}},
		PRs: []plan.PR{
			{URL: "https://github.com/o/r/pull/1", Title: "one"},
			{URL: "https://github.com/o/r/pull/2", Title: "two", Comments: []plan.Comment{
				{Title: "a", Status: plan.StatusOpen, Thread: "T1", Comment: "fix a"},
				{Title: "b", Status: plan.StatusClosed, Thread: "T2", Comment: "fix b"},
			}},
		},
		Path: plan.MetaPath(dir),
	}
	require.NoError(t, plan.Write(p), "write")
	review := filepath.Join(dir, plan.DirName, plan.ReviewFile)
	require.FileExists(t, review, "review.toml missing after write")
	p.PRs[1].Comments = nil
	require.NoError(t, plan.Write(p), "rewrite")
	assert.NoFileExists(t, review, "review.toml still present")
}

func TestReviewEmptyURL(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, plan.Write(plan.Plan{Title: "t", Status: plan.StatusOpen, Path: plan.MetaPath(dir),
		PRs: []plan.PR{{URL: "https://github.com/o/r/pull/2",
			Comments: []plan.Comment{{Title: "a", Thread: "T1"}}}}}), "write")
	review := filepath.Join(dir, plan.DirName, plan.ReviewFile)
	body := "[[pr]]\nurl = ''\n\n[[pr.comment]]\ntitle = 'lost'\n"
	require.NoError(t, os.WriteFile(review, []byte(body), 0o644))
	_, err := plan.Read(plan.MetaPath(dir))
	assert.ErrorContains(t, err, "review.toml entry with empty url in "+review)
}

func TestCommentFieldsMultiline(t *testing.T) {
	dir := t.TempDir()
	p := plan.Plan{
		Title:  "t",
		Status: plan.StatusWorking,
		Issues: []plan.Issue{{URL: "https://github.com/o/r/issues/1", Title: "i"}},
		PRs: []plan.PR{
			{URL: "https://github.com/o/r/pull/1", Title: "one"},
			{URL: "https://github.com/o/r/pull/2", Title: "two", Comments: []plan.Comment{
				{Title: "a", Status: plan.StatusOpen, Thread: "T1", Comment: "fix a"},
				{Title: "b", Status: plan.StatusClosed, Thread: "T2", Comment: "fix b"},
			}},
		},
		Path: plan.MetaPath(dir),
	}
	p.PRs[1].Comments[0].Plan = "first step\nsecond step"
	p.PRs[1].Comments[0].Reply = "one line"
	p.Slack.Body = "hello\nthere"
	p.Path = plan.MetaPath(dir)
	require.NoError(t, plan.Write(p), "write meta")
	data, err := os.ReadFile(p.Path)
	require.NoError(t, err)
	assert.Contains(t, string(data), "\"\"\"\nhello\nthere\"\"\"",
		"meta.toml lacks a multi-line body")
	back, err := plan.Read(p.Path)
	require.NoError(t, err)
	assert.Equal(t, "first step\nsecond step", back.PRs[1].Comments[0].Plan, "round trip")
	assert.Equal(t, "hello\nthere", back.Slack.Body, "round trip")
	review, err := os.ReadFile(plan.ReviewPath(plan.MetaPath(dir)))
	require.NoError(t, err)
	assert.Contains(t, string(review), "\"\"\"\nfirst step\nsecond step\"\"\"",
		"review.toml lacks a multi-line plan")
}

func TestOutsideWorkDirRefused(t *testing.T) {
	dir := t.TempDir()
	victim, untouched := plantest.Planted(t)
	outside := filepath.Dir(victim)
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, plan.DirName)))
	p := plan.New("t")
	p.Path = plan.MetaPath(dir)
	assert.Error(t, plan.Write(p), "Write through a symlinked .work succeeded")
	_, err := plan.Lock(dir)
	assert.Error(t, err, "Lock through a symlinked .work succeeded")
	untouched()
	assert.NoFileExists(t, filepath.Join(outside, plan.MetaFile),
		"meta.toml written through a symlinked .work")
}

func TestOutsideMetaRefused(t *testing.T) {
	dir := t.TempDir()
	victim, untouched := plantest.Planted(t)
	meta := plan.MetaPath(dir)
	require.NoError(t, os.MkdirAll(filepath.Dir(meta), plan.DirMode))
	require.NoError(t, os.Symlink(victim, meta))
	_, err := plan.Read(meta)
	assert.ErrorContains(t, err, meta, "Read of a symlinked meta.toml")
	// A write replaces the link instead of following it.
	p := plan.New("t")
	p.Path = meta
	require.NoError(t, plan.Write(p))
	untouched()
	fi, err := os.Lstat(meta)
	require.NoError(t, err, "meta.toml after write")
	assert.True(t, fi.Mode().IsRegular(), "meta.toml after write: %v", fi)
}

// TestInsideSymlinksFollowed checks that links staying inside the
// worktree work: only escapes are refused.
func TestInsideSymlinksFollowed(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "real"), plan.DirMode))
	require.NoError(t, os.Symlink("real", filepath.Join(dir, plan.DirName)))
	p := plan.New("t")
	p.Path = plan.MetaPath(dir)
	require.NoError(t, plan.Write(p), "Write")
	back, err := plan.Read(p.Path)
	if assert.NoError(t, err, "Read") {
		assert.Equal(t, "t", back.Title, "Read")
	}
	unlock, err := plan.Lock(dir)
	require.NoError(t, err, "Lock")
	require.NoError(t, unlock())
	assert.FileExists(t, filepath.Join(dir, "real", plan.MetaFile),
		"meta.toml not in the link target")
}

func TestWritePlanKeepsMode(t *testing.T) {
	dir := t.TempDir()
	p := plan.New("t")
	p.Path = plan.MetaPath(dir)
	require.NoError(t, plan.Write(p))
	require.NoError(t, os.Chmod(p.Path, 0o600))
	p.Title = "u"
	require.NoError(t, plan.Write(p))
	fi, err := os.Stat(p.Path)
	if assert.NoError(t, err, "stat after rewrite") {
		assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm(), "mode after rewrite")
	}
	got, err := plan.Read(p.Path)
	if assert.NoError(t, err, "Read") {
		assert.Equal(t, "u", got.Title, "Read")
	}
	entries, err := os.ReadDir(filepath.Dir(p.Path))
	if assert.NoError(t, err, "read .work") {
		assert.Len(t, entries, 1, ".work holds %v; want only meta.toml", entries)
	}
}

func TestSubpath(t *testing.T) {
	tests := []struct {
		root, p string
		rel     string
		ok      bool
	}{
		{"/w", "/w/r/b", "r/b", true},
		{"/w", "/w", ".", true},
		{"/w/", "/w/r", "r", true},
		{"/w", "/wx/r", "", false},
		{"/w", "/elsewhere", "", false},
		{"/w", "/w/../x", "", false},
		{"", "/w/r", "", false},
	}
	for _, tt := range tests {
		rel, ok := plan.Subpath(tt.root, tt.p)
		assert.Equal(t, tt.ok, ok, "%s in %s", tt.p, tt.root)
		assert.Equal(t, tt.rel, rel, "%s in %s", tt.p, tt.root)
	}
}
