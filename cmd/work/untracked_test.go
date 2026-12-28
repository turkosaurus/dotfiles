package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/gh"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plantest"
)

func TestUntrackedPRs(t *testing.T) {
	w := tempWorkDir(t)
	saved := openPRsLookup
	t.Cleanup(func() { openPRsLookup = saved })
	other := "https://github.com/o/cloud/pull/13"
	odd := "https://github.com/o/cloud/pull/14\x1b]0;x"
	calls := 0
	openPRsLookup = func() ([]gh.PRRef, error) {
		calls++
		return []gh.PRRef{{URL: fsPR}, {URL: other, Title: "tidy"}, {URL: odd}}, nil
	}
	plantest.WriteMeta(t, filepath.Join(w, "cloud", "probe"), plan.Plan{Title: "probe", Status: plan.StatusWorking,
		PRs: []plan.PR{{URL: fsPR, State: "OPEN"}}})
	got, err := untrackedPRs()
	require.NoError(t, err)
	assert.Equal(t, 1, calls, "lookups")
	// The tracked PR and the one with an unsafe URL are left out.
	assert.Equal(t, []string{other}, got)

	// A worktree on the PR's branch tracks it, even with no plan file.
	// A same-named branch in another repo does not.
	require.NoError(t, os.MkdirAll(filepath.Join(w, "Cloud", "tidy"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(w, "lab", "wg"), 0o755))
	wg := "https://github.com/o/cloud/pull/15"
	openPRsLookup = func() ([]gh.PRRef, error) {
		return []gh.PRRef{{URL: other, HeadRefName: "tidy"}, {URL: wg, HeadRefName: "wg"}}, nil
	}
	got, err = untrackedPRs()
	require.NoError(t, err)
	assert.Equal(t, []string{wg}, got)

	limited := errors.New("rate limited")
	openPRsLookup = func() ([]gh.PRRef, error) { return nil, limited }
	_, err = untrackedPRs()
	assert.ErrorIs(t, err, limited, "lookup error not reported")
}
