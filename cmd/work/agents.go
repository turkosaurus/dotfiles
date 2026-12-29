package main

import (
	_ "embed"
	"fmt"
	"io"
	"os"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/job"
)

// agentsDoc is docs/agents.md, the instructions `work agents` prints.
//
//go:embed docs/agents.md
var agentsDoc string

type agentsCmd struct{}

// printAgents writes the agent instructions to w verbatim,
// followed by the job template agents start new jobs from.
func printAgents(w io.Writer) error {
	tmpl, err := job.Template()
	if err != nil {
		return fmt.Errorf("agents: %w", err)
	}
	if _, err := fmt.Fprintf(w, "%s\n## Job template\n\n```bash\n%s```\n", agentsDoc, tmpl); err != nil {
		return fmt.Errorf("agents: %w", err)
	}
	return nil
}

func runAgents(c *agentsCmd) error {
	return printAgents(os.Stdout)
}
