package main

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// permissionRules is the permissions block of a Claude Code settings file.
type permissionRules struct {
	Allow []string `json:"allow"`
	Ask   []string `json:"ask"`
	Deny  []string `json:"deny,omitempty"`
}

// sandboxRules is the sandbox block of a Claude Code settings file.
type sandboxRules struct {
	Filesystem struct {
		AllowWrite []string `json:"allowWrite"`
	} `json:"filesystem"`
}

// permissionsGOOS is the OS the rules are emitted for. Tests swap it.
var permissionsGOOS = runtime.GOOS

// terminalFakers are commands that can fake a terminal to get past a
// work prompt. Asking for them keeps the [y/N] prompts the user's.
var terminalFakers = []string{"script", "expect", "unbuffer"}

// terminalTypers are commands that type into another pane or agent, which
// could answer a work prompt on the user's terminal. Every tmux form asks
// (send-keys has aliases and flags can come first), as do herdr's
// flag-first forms; herdr's read-only commands are left alone.
var terminalTypers = []string{
	"herdr pane run",
	"herdr pane send-text",
	"herdr pane send-keys",
	"herdr agent prompt",
	"herdr agent send-keys",
	"herdr agent start",
	"tmux",
}

// permissions derives the rules from subcommandClass. Claude Code checks
// deny, then ask, then allow, whatever the specificity, so no ask rule
// shares a prefix with an allowed command: global flags go before the
// subcommand (`work -y rm`), and `work .` is its own word.
//
// There is no Edit or Write deny on .work: Claude Code merges Edit deny
// rules into the Bash sandbox's denyWrite, which would block a sandboxed
// `work meta put`. Nor is work excluded from the sandbox: the sandbox
// applies per command line, so `work ls && <anything>` would run
// unsandboxed.
func permissions() permissionRules {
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
	p.Ask = append(p.Ask, "Bash(herdr -*)")
	slices.Sort(p.Allow)
	slices.Sort(p.Ask)
	return p
}

// sandbox lets sandboxed commands, work included, write every plan's
// .work under workDir. Only macOS sandbox paths take mid-path globs, so
// elsewhere it returns nil.
func sandbox(workDir, home string) *sandboxRules {
	if permissionsGOOS != "darwin" {
		return nil
	}
	var s sandboxRules
	s.Filesystem.AllowWrite = []string{settingsPath(workDir, home) + "/*/*/" + workDirName}
	return &s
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
// workDir to w. Off macOS there is no sandbox block, and a note on errw
// says what to add by hand.
func printPermissions(w, errw io.Writer, workDir, home string) error {
	out := struct {
		Permissions permissionRules `json:"permissions"`
		Sandbox     *sandboxRules   `json:"sandbox,omitempty"`
	}{permissions(), sandbox(workDir, home)}
	if out.Sandbox == nil {
		fmt.Fprintf(errw, "note: sandbox allowWrite globs need macOS; add %s to "+
			"sandbox.filesystem.allowWrite by hand if agents must write stub plans "+
			"from other directories\n", settingsPath(workDir, home))
	}
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return fmt.Errorf("agents --permissions: %w", err)
	}
	if _, err := fmt.Fprintf(w, "%s\n", data); err != nil {
		return fmt.Errorf("agents --permissions: %w", err)
	}
	return nil
}
