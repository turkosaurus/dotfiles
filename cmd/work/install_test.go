package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// oldShimBlock is what `work install` used to write into rc files.
const oldShimBlock = `# work - git worktree wrapper with cd support
# work-binary: $HOME/.local/bin/work
work() {
  local next="$HOME/w/.next"
  rm -f "$next"
  "$HOME/.local/bin/work" "$@"
  local rc=$?
  return $rc
}
`

func writeRC(t *testing.T, body string) string {
	t.Helper()
	rc := filepath.Join(t.TempDir(), ".zshrc")
	require.NoError(t, os.WriteFile(rc, []byte(body), 0o644))
	return rc
}

func TestShimAdviceOldBlock(t *testing.T) {
	rc := writeRC(t, "export A=1\n\n"+oldShimBlock+"\nalias x=y\n")
	before, err := os.ReadFile(rc)
	require.NoError(t, err)

	got := strings.Join(shimAdvice("zsh", rc), "\n")
	assert.Contains(t, got, rc)
	assert.Contains(t, got, "old work() block")
	assert.Contains(t, got, `replace that block with: eval "$(work init zsh)"`)

	after, err := os.ReadFile(rc)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after), "rc was modified")
}

func TestShimAdviceBashNames(t *testing.T) {
	rc := writeRC(t, oldShimBlock)
	got := strings.Join(shimAdvice("bash", rc), "\n")
	assert.Contains(t, got, `eval "$(work init bash)"`)
}

func TestShimAdviceAlreadyInit(t *testing.T) {
	rc := writeRC(t, "command -v work >/dev/null && eval \"$(work init zsh)\"\n")
	assert.Empty(t, shimAdvice("zsh", rc))
}

func TestShimAdviceMissingLine(t *testing.T) {
	for name, rc := range map[string]string{
		"no init line": writeRC(t, "export A=1\n"),
		"no rc file":   filepath.Join(t.TempDir(), ".zshrc"),
	} {
		got := strings.Join(shimAdvice("zsh", rc), "\n")
		assert.Contains(t, got, `add to `+rc+`: eval "$(work init zsh)"`, name)
	}
}

func TestShimAdviceUnknownShell(t *testing.T) {
	got := strings.Join(shimAdvice("fish", ""), "\n")
	assert.Contains(t, got, `eval "$(work init zsh)"`)
}
