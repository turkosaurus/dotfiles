package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/tty"
)

func TestEnsurePlanFileSeedsMeta(t *testing.T) {
	dir := t.TempDir()
	created, err := ensurePlanFile(dir, "branch")
	require.NoError(t, err)
	require.True(t, created, "ensurePlanFile created")
	p, err := plan.Read(plan.MetaPath(dir))
	require.NoError(t, err, "read seeded")
	assert.Equal(t, "branch", p.Title, "seeded title")
}

func TestEnsurePlanFileRefusesOrphanReview(t *testing.T) {
	dir := t.TempDir()
	review := filepath.Join(dir, plan.DirName, plan.ReviewFile)
	require.NoError(t, os.MkdirAll(filepath.Dir(review), 0o755))
	body := []byte("[[pr]]\nurl = 'https://x/pull/1'\n\n[[pr.comment]]\ntitle = 'keep'\n")
	require.NoError(t, os.WriteFile(review, body, 0o644))
	created, err := ensurePlanFile(dir, "branch")
	assert.ErrorContains(t, err, review)
	assert.False(t, created, "ensurePlanFile created")
	assert.Error(t, seedPlan(dir, "branch"), "seedPlan next to orphan review.toml")
	got, _ := os.ReadFile(review)
	assert.Equal(t, string(body), string(got), "review.toml changed")
	assert.NoFileExists(t, plan.MetaPath(dir), "meta.toml seeded")
}

func TestOpenInEditorNeedsTerminal(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ran")
	t.Setenv("EDITOR", "touch")
	null, err := os.Open(os.DevNull)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, null.Close()) })
	saved := os.Stdin
	os.Stdin = null
	t.Cleanup(func() { os.Stdin = saved })
	assert.ErrorIs(t, openInEditor(marker), tty.ErrNoTerminal)
	assert.NoFileExists(t, marker, "editor ran without a terminal")
}
