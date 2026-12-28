package main

import (
	"fmt"
	"os"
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
