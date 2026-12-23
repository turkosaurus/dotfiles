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

// terminalFakers are commands that can fake a terminal to get past a
// work prompt. Asking for them keeps the [y/N] prompts the user's.
var terminalFakers = []string{"script", "expect", "unbuffer"}

// permissions derives the rules from subcommandClass. Claude Code checks
// deny, then ask, then allow, whatever the specificity, so no ask rule
// shares a prefix with an allowed command: global flags go before the
// subcommand (`work -y rm`), and `work .` is its own word.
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
	for _, f := range terminalFakers {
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

// printPermissions writes {"permissions": {...}} for workDir to w.
func printPermissions(w io.Writer, workDir, home string) error {
	out := struct {
		Permissions permissionRules `json:"permissions"`
	}{permissions(workDir, home)}
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return fmt.Errorf("agents --permissions: %w", err)
	}
	if _, err := fmt.Fprintf(w, "%s\n", data); err != nil {
		return fmt.Errorf("agents --permissions: %w", err)
	}
	return nil
}
