package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/pterm/pterm"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/job"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/tty"
	"golang.org/x/term"
)

type execCmd struct {
	Job    string `arg:"positional" help:"job name: .work/<job>.sh (empty: create .work and list jobs)"`
	DryRun bool   `arg:"-n,--dry-run" help:"show the script and stop"`
}

func runExec(c *execCmd) error {
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("exec: %w", err)
	}
	if c.Job == "" {
		jobs, err := job.List(filepath.Join(cwd, plan.DirName))
		if err != nil {
			return err
		}
		if len(jobs) == 0 {
			pterm.Info.Println("no jobs yet")
		}
		for _, j := range jobs {
			pterm.Info.Println(j)
		}
		return nil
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
