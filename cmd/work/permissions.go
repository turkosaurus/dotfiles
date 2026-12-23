package main

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
)

// permissionRules is the permissions block of a Claude Code settings file.
type permissionRules struct {
	Allow []string `json:"allow"`
	Ask   []string `json:"ask"`
	Deny  []string `json:"deny"`
}

// sandboxRules is the sandbox block of a Claude Code settings file.
type sandboxRules struct {
	ExcludedCommands []string `json:"excludedCommands"`
}

// terminalFakers are commands that can fake a terminal to get past a
// work prompt. Asking for them keeps the [y/N] prompts the user's.
var terminalFakers = []string{"script", "expect", "unbuffer"}

// terminalTypers are commands that type into another pane or agent, which
// could answer a work prompt on the user's terminal.
var terminalTypers = []string{
	"herdr pane run",
	"herdr pane send-text",
	"herdr pane send-keys",
	"herdr agent prompt",
	"herdr agent send-keys",
	"tmux send-keys",
}

// permissions derives the rules from subcommandClass. Claude Code checks
// deny, then ask, then allow, whatever the specificity, so no ask rule
// shares a prefix with an allowed command: global flags go before the
// subcommand (`work -y rm`), and `work .` is its own word. Claude Code
// merges the Edit deny on .work/*.toml into the Bash sandbox's denyWrite,
// so plan files change only through work, which runs outside the sandbox.
func permissions(workDir, home string) permissionRules {
	var p permissionRules
	for name, class := range subcommandClass {
		if name == "-" {
			continue // Bash(work -*) below covers it
		}
		rule := "Bash(work " + name + " *)"
		if class == permAllow {
			p.Allow = append(p.Allow, rule)
		} else {
			p.Ask = append(p.Ask, rule)
		}
	}
	p.Ask = append(p.Ask, "Bash(work -*)", "Bash(work .)", "Bash(work . *)")
	for _, f := range slices.Concat(terminalFakers, terminalTypers) {
		p.Ask = append(p.Ask, "Bash("+f+" *)")
	}
	root := settingsPath(workDir, home)
	p.Deny = []string{
		"Edit(" + root + "/**/.work/*.toml)",
		"Write(" + root + "/**/.work/*.toml)",
	}
	slices.Sort(p.Allow)
	slices.Sort(p.Ask)
	slices.Sort(p.Deny)
	return p
}

// sandbox runs the work binary outside the Bash sandbox, so it can write
// the plan files the deny rules close to everything else. Its
// subcommands still go through the allow and ask rules.
func sandbox() sandboxRules {
	return sandboxRules{ExcludedCommands: []string{"work"}}
}

// settingsPath writes dir the way Claude Code path rules read it: ~/rest
// when under home, else //abs.
func settingsPath(dir, home string) string {
	dir, home = filepath.Clean(dir), filepath.Clean(home)
	if dir == home {
		return "~"
	}
	if rest, ok := strings.CutPrefix(dir, home+"/"); ok {
		return "~/" + rest
	}
	return "/" + dir
}

// printPermissions writes {"permissions": {...}, "sandbox": {...}} for
// workDir to w.
func printPermissions(w io.Writer, workDir, home string) error {
	out := struct {
		Permissions permissionRules `json:"permissions"`
		Sandbox     sandboxRules    `json:"sandbox"`
	}{permissions(workDir, home), sandbox()}
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return fmt.Errorf("agents --permissions: %w", err)
	}
	if _, err := fmt.Fprintf(w, "%s\n", data); err != nil {
		return fmt.Errorf("agents --permissions: %w", err)
	}
	return nil
}
