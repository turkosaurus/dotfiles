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

type agentsCmd struct{}

// printAgents writes the agent instructions to w verbatim.
func printAgents(w io.Writer) error {
	if _, err := io.WriteString(w, agentsDoc); err != nil {
		return fmt.Errorf("agents: %w", err)
	}
	return nil
}

func runAgents(_ *agentsCmd) error {
	return printAgents(os.Stdout)
}
