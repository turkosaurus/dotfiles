package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestShellFuncWrite(t *testing.T) {
	for _, shell := range []string{"zsh", "bash"} {
		t.Run(shell, func(t *testing.T) {
			var buf bytes.Buffer
			require.NoError(t, shellFuncWrite(&buf, shell))
			out := buf.String()
			assert.Contains(t, out, `command work "$@"`)
			assert.Contains(t, out, `WORK_NEXT="$next" command work "$@"`)
			assert.Contains(t, out, "return $rc")
			assert.NotContains(t, out, "$HOME", "baked-in home path")
			assert.NotContains(t, out, "/.next", "fixed next-file path")
			assert.NotContains(t, out, shellFuncHeader,
				"pasted output would look like an old install block")
			if exe, err := os.Executable(); err == nil {
				assert.NotContains(t, out, exe, "baked-in binary path")
			}
			_, _, found := findShimBlock(out)
			assert.False(t, found)
		})
	}
}

func TestShellFuncWriteRejectsOtherShells(t *testing.T) {
	for _, shell := range []string{"fish", "sh", ""} {
		var buf bytes.Buffer
		err := shellFuncWrite(&buf, shell)
		require.ErrorContains(t, err, "unsupported shell", shell)
		assert.Empty(t, buf.String(), shell)
	}
}

func TestWriteNextPath(t *testing.T) {
	w := tempWorkDir(t)
	target := t.TempDir()
	writeNextPath(target)
	assert.Equal(t, target, nextPath(t))
	assert.NoFileExists(t, filepath.Join(w, ".next"))
}

func TestWriteNextPathWithoutEnv(t *testing.T) {
	w := tempWorkDir(t)
	t.Setenv(nextEnv, "")
	writeNextPath(t.TempDir())
	assert.NoFileExists(t, filepath.Join(w, ".next"))
}

func TestPrevWritesWorkNext(t *testing.T) {
	tempWorkDir(t)
	prev := t.TempDir()
	require.NoError(t, savePrevious(prev))
	require.NoError(t, runPrev(&prevCmd{}))
	assert.Equal(t, prev, nextPath(t))
}

// stubWork is a fake `work` binary for the shell tests:
// `work <exit-code> [target]` prints a line, writes target to $WORK_NEXT
// when given, and exits with exit-code.
const stubWork = `#!/usr/bin/env bash
if [[ -n "${2:-}" ]]; then
	printf '%s\n' "$2" >"$WORK_NEXT"
fi
echo "stub-out"
exit "$1"
`

// TestShellFuncRuns evals the printed function in a real shell against
// stubWork and checks the cd, the exit status, stdout, and cleanup.
func TestShellFuncRuns(t *testing.T) {
	shells := map[string][]string{
		"bash": {"--norc", "--noprofile", "-c"},
		"zsh":  {"-f", "-c"},
	}
	for shell, flags := range shells {
		t.Run(shell, func(t *testing.T) {
			bin, err := exec.LookPath(shell)
			if err != nil {
				t.Skipf("%s not installed", shell)
			}
			var fn bytes.Buffer
			require.NoError(t, shellFuncWrite(&fn, shell))

			dir := t.TempDir()
			binDir := filepath.Join(dir, "bin")
			tmp := filepath.Join(dir, "tmp")
			target := filepath.Join(dir, "target dir")
			start := filepath.Join(dir, "start")
			for _, d := range []string{binDir, tmp, target, start} {
				require.NoError(t, os.MkdirAll(d, 0o755))
			}
			stub := filepath.Join(binDir, "work")
			require.NoError(t, os.WriteFile(stub, []byte(stubWork), 0o755))

			script := `eval "$FN"
cd "$START" || exit 99
work 3 "$TARGET"; echo "rc=$? pwd=$PWD"
cd "$START" || exit 99
work 0; echo "rc=$? pwd=$PWD"
work 0 "$START/missing"; echo "rc=$? pwd=$PWD"
`
			cmd := exec.Command(bin, append(flags, script)...)
			cmd.Env = append(os.Environ(),
				"FN="+fn.String(),
				"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
				"TMPDIR="+tmp,
				"START="+start,
				"TARGET="+target,
				"WORK_NEXT=",
			)
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, string(out))

			want := strings.Join([]string{
				"stub-out",
				"rc=3 pwd=" + target,
				"stub-out",
				"rc=0 pwd=" + start,
				"stub-out",
				"rc=0 pwd=" + start,
			}, "\n") + "\n"
			assert.Equal(t, want, string(out))

			left, err := os.ReadDir(tmp)
			require.NoError(t, err)
			assert.Empty(t, left, "temp files left behind")
		})
	}
}
