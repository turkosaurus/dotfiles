package main

import (
	_ "embed"
	"fmt"
	"io"
	"os"
)

// agentsDoc is docs/agents.md, the instructions `work agents` prints.
//
//go:embed docs/agents.md
var agentsDoc string

type agentsCmd struct {
	Permissions bool `arg:"--permissions" help:"print Claude Code permission rules (JSON) matching these instructions"`
}

// printAgents writes the agent instructions to w verbatim.
func printAgents(w io.Writer) error {
	if _, err := io.WriteString(w, agentsDoc); err != nil {
		return fmt.Errorf("agents: %w", err)
	}
	return nil
}

func runAgents(c *agentsCmd) error {
	if c.Permissions {
		home, err := os.UserHomeDir()
		if err != nil {
			return fmt.Errorf("agents: %w", err)
		}
		return printPermissions(os.Stdout, os.Stderr, defaultWorkDir, home)
	}
	return printAgents(os.Stdout)
}
