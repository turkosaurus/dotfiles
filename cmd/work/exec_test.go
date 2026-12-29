package main

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExitWithCode(t *testing.T) {
	err := exitWith(125)
	var ee exitError
	require.ErrorAs(t, err, &ee)
	assert.Equal(t, 125, ee.code)
	assert.Empty(t, err.Error(), "Error() should be empty so main prints nothing")
}

// writeJobs writes empty job scripts into dir, each one a minute newer
// than the last.
func writeJobs(t *testing.T, dir string, names ...string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	base := time.Now().Add(-time.Hour)
	for i, n := range names {
		p := filepath.Join(dir, n+".sh")
		require.NoError(t, os.WriteFile(p, []byte("#!/usr/bin/env bash\n"), 0o755))
		at := base.Add(time.Duration(i) * time.Minute)
		require.NoError(t, os.Chtimes(p, at, at))
	}
}

func TestNewestFirst(t *testing.T) {
	dir := t.TempDir()
	writeJobs(t, dir, "alpha", "beta", "gamma")
	got := newestFirst(dir, []string{"alpha", "beta", "gamma", "gone"})
	assert.Equal(t, []string{"gamma", "beta", "alpha", "gone"}, got)
}

// TestExecListsWithoutTerminal checks that a bare `work exec` with no
// terminal prints job names, newest first, on stdout and runs nothing.
func TestExecListsWithoutTerminal(t *testing.T) {
	wt := t.TempDir()
	writeJobs(t, filepath.Join(wt, ".work"), "older", "newer")
	t.Chdir(wt)

	r, w, err := os.Pipe()
	require.NoError(t, err)
	saved := os.Stdout
	os.Stdout = w
	t.Cleanup(func() { os.Stdout = saved })
	stdin, err := os.Open(os.DevNull)
	require.NoError(t, err)
	savedIn := os.Stdin
	os.Stdin = stdin
	t.Cleanup(func() { os.Stdin = savedIn; stdin.Close() })

	require.NoError(t, runExec(&execCmd{}))
	require.NoError(t, w.Close())
	out, err := io.ReadAll(r)
	require.NoError(t, err)
	assert.Equal(t, "newer\nolder\n", string(out))
}

func TestPageUsesPagerAndLess(t *testing.T) {
	got := filepath.Join(t.TempDir(), "got")
	t.Setenv("PAGER", `{ printf '%s|' "$LESS"; cat; } > `+got)
	t.Setenv("LESS", "") // restores the real value afterwards
	require.NoError(t, os.Unsetenv("LESS"))
	require.NoError(t, page([]byte("listing\n")))
	b, err := os.ReadFile(got)
	require.NoError(t, err)
	assert.Equal(t, "FRX|listing\n", string(b), "default LESS")

	t.Setenv("LESS", "R")
	require.NoError(t, page([]byte("listing\n")))
	b, err = os.ReadFile(got)
	require.NoError(t, err)
	assert.Equal(t, "R|listing\n", string(b), "user LESS kept")
}
