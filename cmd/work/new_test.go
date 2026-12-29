package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
)

func TestNewTitleRefused(t *testing.T) {
	err := runNew(&newCmd{Arg: "some idea"})
	assert.ErrorContains(t, err, "open an issue, then work new <issue-url>")
}

// fakePR swaps ghPRView, gitRun, and reposDir for the PR flow.
func fakePR(t *testing.T, head prHead) (*[]string, string) {
	t.Helper()
	savedView, savedGit, savedRepos, savedOrigin := ghPRView, gitRun, reposDir, prOrigin
	t.Cleanup(func() {
		ghPRView, gitRun, reposDir, prOrigin = savedView, savedGit, savedRepos, savedOrigin
	})
	prOrigin = func(string) (string, string, error) { return "O", "Cloud", nil }
	repos := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(repos, "cloud"), 0o755))
	var calls []string
	ghPRView = func(string) (prHead, error) { return head, nil }
	gitRun = func(dir string, args ...string) error {
		calls = append(calls, strings.Join(args, " "))
		if args[0] == "rev-parse" {
			return errors.New("no local branch")
		}
		if args[0] == "worktree" {
			return os.MkdirAll(args[len(args)-2], 0o755)
		}
		return nil
	}
	reposDir = func() string { return repos }
	return &calls, repos
}

func TestNewFromPR(t *testing.T) {
	w := tempWorkDir(t)
	calls, _ := fakePR(t, prHead{HeadRefName: "turk/probe", Title: "Add probe"})
	url := "https://github.com/o/cloud/pull/4418"
	require.NoError(t, newFromPR(url))
	wt := filepath.Join(w, "cloud", "turk-probe")
	want := []string{
		"fetch origin -- +refs/heads/turk/probe:refs/remotes/origin/turk/probe",
		"rev-parse --verify --quiet refs/heads/turk/probe",
		"worktree add --track -b turk/probe " + wt + " origin/turk/probe",
	}
	assert.Equal(t, want, *calls, "git calls")
	p, err := plan.Read(plan.PathFor(wt))
	require.NoError(t, err)
	if assert.Len(t, p.PRs, 1) {
		assert.Equal(t, url, p.PRs[0].URL)
		assert.Equal(t, "Add probe", p.PRs[0].Title)
	}
	// A second run finds the worktree and touches nothing.
	*calls = nil
	assert.NoError(t, newFromPR(url), "rerun")
	assert.Empty(t, *calls, "rerun git calls")
}

func TestNewFromPRRefuses(t *testing.T) {
	for _, tc := range []struct {
		name string
		head prHead
		want string
	}{
		{"fork", prHead{HeadRefName: "main", IsCrossRepository: true}, "fork"},
		{"dash branch", prHead{HeadRefName: "--upload-pack=x"}, "invalid head branch"},
		{"numeric branch", prHead{HeadRefName: "4400"},
			"head branch 4400 would collide with issue stub cloud/4400"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := tempWorkDir(t)
			calls, _ := fakePR(t, tc.head)
			err := newFromPR("https://github.com/o/cloud/pull/9")
			assert.ErrorContains(t, err, tc.want)
			assert.Empty(t, *calls, "git ran")
			entries, _ := os.ReadDir(w)
			assert.Empty(t, entries, "work dir changed")
		})
	}
}

func TestNewFromPROriginMismatch(t *testing.T) {
	for _, tc := range []struct {
		name, owner, repo string
		existing          bool
	}{
		{"other owner", "evil", "cloud", false},
		{"other repo", "o", "cloud-fork", false},
		{"other owner, worktree exists", "evil", "cloud", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := tempWorkDir(t)
			calls, _ := fakePR(t, prHead{HeadRefName: "turk/probe"})
			prOrigin = func(string) (string, string, error) { return tc.owner, tc.repo, nil }
			wt := filepath.Join(w, "cloud", "turk-probe")
			if tc.existing {
				require.NoError(t, os.MkdirAll(wt, 0o755))
			}
			err := newFromPR("https://github.com/o/cloud/pull/9")
			assert.ErrorContains(t, err, "not o/cloud")
			assert.Empty(t, *calls, "git ran")
			if !tc.existing {
				assert.NoDirExists(t, wt, "worktree created")
			}
		})
	}
}

func TestNewFromPRBadRepo(t *testing.T) {
	tempWorkDir(t)
	calls, _ := fakePR(t, prHead{HeadRefName: "turk/probe"})
	err := newFromPR("https://github.com/o/../pull/9")
	assert.Error(t, err)
	assert.Empty(t, *calls, "git ran")
}
