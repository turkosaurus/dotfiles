package main

import (
	"fmt"
	"io"
	"os"
)

type initCmd struct {
	Shell string `arg:"positional,required" help:"zsh or bash"`
}

// nextEnv names the file the binary writes its cd-target to.
// The shell function from `work init` sets it to a fresh temp file per run,
// so the shim and the binary never have to agree on a path.
const nextEnv = "WORK_NEXT"

// initShells are the shells `work init` can print a function for.
var initShells = map[string]bool{"zsh": true, "bash": true}

// shellFunc wraps the binary so it can change the caller's directory.
// The binary writes the target to $WORK_NEXT, never stdout, so stdout stays
// free for pipes. `command work` finds the binary on PATH, so nothing about
// its location is baked in. The body is plain POSIX-ish shell that both
// zsh and bash accept.
const shellFunc = `# work: cd-aware wrapper from 'work init'
# Load with: eval "$(work init <shell>)"
work() {
  local next rc target
  if ! next=$(mktemp "${TMPDIR:-/tmp}/work-next.XXXXXX"); then
    command work "$@"
    return
  fi
  WORK_NEXT="$next" command work "$@"
  rc=$?
  if [ -s "$next" ]; then
    target=$(cat "$next")
    [ -d "$target" ] && cd -- "$target"
  fi
  rm -f -- "$next"
  return $rc
}
`

// runInit prints the shell function for c.Shell to stdout.
func runInit(c *initCmd) error {
	return shellFuncWrite(os.Stdout, c.Shell)
}

// shellFuncWrite writes the shell function for shell to w.
func shellFuncWrite(w io.Writer, shell string) error {
	if !initShells[shell] {
		return fmt.Errorf("init: unsupported shell %q (want zsh or bash)", shell)
	}
	if _, err := io.WriteString(w, shellFunc); err != nil {
		return fmt.Errorf("init: write: %w", err)
	}
	return nil
}
