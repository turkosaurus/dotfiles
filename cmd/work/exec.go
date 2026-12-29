package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"time"

	"github.com/pterm/pterm"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/job"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/tty"
	"golang.org/x/term"
)

type execCmd struct {
	Job    string `arg:"positional" help:"job name: .work/<job>.sh (empty: pick one; without a terminal, list them)"`
	DryRun bool   `arg:"-n,--dry-run" help:"show the script and stop"`
}

func runExec(c *execCmd) error {
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("exec: %w", err)
	}
	if c.Job == "" {
		dir := filepath.Join(cwd, plan.DirName)
		jobs, err := job.List(dir)
		if err != nil {
			return err
		}
		jobs = newestFirst(dir, jobs)
		if !tty.Stdin() {
			// No one to pick: the names are data.
			for _, j := range jobs {
				fmt.Println(j)
			}
			return nil
		}
		if len(jobs) == 0 {
			pterm.Info.Println("no jobs yet")
			return nil
		}
		picked, err := pterm.DefaultInteractiveSelect.
			WithOptions(jobs).
			WithFilter(true).
			WithMaxHeight(pickerHeight()).
			Show()
		if err != nil {
			return fmt.Errorf("exec: pick job: %w", err)
		}
		c.Job = picked
	}
	con := job.Console{
		In:    os.Stdin,
		Out:   os.Stdout,
		Err:   os.Stderr,
		TTY:   tty.Stdin(),
		Color: term.IsTerminal(int(os.Stdout.Fd())) && os.Getenv("NO_COLOR") == "",
	}
	// Page a tall script only when a human reads it at a terminal.
	if con.TTY && term.IsTerminal(int(os.Stdout.Fd())) {
		if _, h, err := term.GetSize(int(os.Stdout.Fd())); err == nil {
			con.Height, con.Page = h, page
		}
	}
	code, err := job.Exec(cwd, c.Job, c.DryRun, con)
	if err != nil {
		return fmt.Errorf("exec: %w", err)
	}
	if code != 0 {
		return exitWith(code)
	}
	return nil
}

// newestFirst orders jobs by their script's modification time, newest
// first, so the job just written leads the picker. A script that can't
// be stated sorts last.
func newestFirst(dir string, jobs []string) []string {
	mtime := map[string]time.Time{}
	for _, j := range jobs {
		if fi, err := os.Stat(filepath.Join(dir, j+".sh")); err == nil {
			mtime[j] = fi.ModTime()
		}
	}
	out := slices.Clone(jobs)
	slices.SortStableFunc(out, func(a, b string) int {
		return mtime[b].Compare(mtime[a])
	})
	return out
}

// page shows listing in $PAGER (default less), run through sh as git
// does. LESS defaults to FRX: color passes through, and the listing stays
// on screen after quitting, above the Run? prompt.
func page(listing []byte) error {
	pager := os.Getenv("PAGER")
	if pager == "" {
		pager = "less"
	}
	cmd := exec.Command("sh", "-c", pager)
	cmd.Stdin = bytes.NewReader(listing)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.Env = os.Environ()
	if _, ok := os.LookupEnv("LESS"); !ok {
		cmd.Env = append(cmd.Env, "LESS=FRX")
	}
	// The pager handles Ctrl-C itself; work waits for it, as git does,
	// rather than dying and leaving the pager fighting the shell.
	signal.Ignore(os.Interrupt)
	defer signal.Reset(os.Interrupt)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("pager %q: %w", pager, err)
	}
	return nil
}
