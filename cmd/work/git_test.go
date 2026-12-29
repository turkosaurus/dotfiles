package main

import (
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsGitWorktree(t *testing.T) {
	plain := t.TempDir()
	assert.False(t, isGitWorktree(plain), "plain dir %q", plain)

	repo := t.TempDir()
	out, err := exec.Command("git", "init", repo).CombinedOutput()
	require.NoError(t, err, "git init: %s", out)
	assert.True(t, isGitWorktree(repo), "git repo %q", repo)
}
