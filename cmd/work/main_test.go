package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/gh"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
)

// realHome is HOME as the test binary started, before TestMain moved it.
var realHome = os.Getenv("HOME")

// TestMain isolates the tests from the user's machine and from GitHub.
// HOME, the config file, and the work dir point into a temp dir, so no
// test reads ~/.config/work/config.toml or touches ~/w. Every GitHub
// entry fails the test loudly unless the test swaps in a fake.
func TestMain(m *testing.M) {
	os.Exit(runIsolated(m))
}

func runIsolated(m *testing.M) int {
	tmp, err := os.MkdirTemp("", "work-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "TestMain:", err)
		return 1
	}
	// Removing the temp dir is the OS's job; tests must never delete.
	if err := isolate(tmp); err != nil {
		fmt.Fprintln(os.Stderr, "TestMain:", err)
		return 1
	}
	blockGitHub()
	return m.Run()
}

// isolate points HOME, WORK_CONFIG, XDG_CONFIG_HOME, and the work dir
// into tmp, with an empty config file. It drops an inherited $WORK_NEXT
// so no test writes the caller's cd-target file.
func isolate(tmp string) error {
	if err := os.Unsetenv(nextEnv); err != nil {
		return fmt.Errorf("isolate: %w", err)
	}
	home := filepath.Join(tmp, "home")
	xdg := filepath.Join(tmp, "xdg")
	cfg := filepath.Join(tmp, "config.toml")
	for _, dir := range []string{home, xdg} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("isolate: %w", err)
		}
	}
	if err := os.WriteFile(cfg, nil, 0o644); err != nil {
		return fmt.Errorf("isolate: %w", err)
	}
	for k, v := range map[string]string{
		"HOME":            home,
		"WORK_CONFIG":     cfg,
		"XDG_CONFIG_HOME": xdg,
	} {
		if err := os.Setenv(k, v); err != nil {
			return fmt.Errorf("isolate: %w", err)
		}
	}
	// defaultWorkDir was computed from the real HOME at init.
	defaultWorkDir = filepath.Join(home, "w")
	plan.WorkDir = defaultWorkDir
	return nil
}

// unswapped fails the test that reached entry without a fake.
func unswapped(entry string) {
	panic(entry + " reached GitHub without a fake; swap it (see noGitHub)")
}

// blockGitHub replaces every GitHub entry with one that panics.
// Tests that need GitHub data swap in fakes explicitly.
func blockGitHub() {
	gh.Block(func(entry string) { unswapped("gh: " + entry) })
	openPRsLookup = func() ([]gh.PRRef, error) {
		unswapped("openPRsLookup")
		return nil, nil
	}
	issueLookup = func(string) (plan.Issue, []gh.PRRef, error) {
		unswapped("issueLookup")
		return plan.Issue{}, nil, nil
	}
	prLookup = func(string) (plan.PR, []gh.IssueRef, error) {
		unswapped("prLookup")
		return plan.PR{}, nil, nil
	}
	prBranchLookup = func(string, string, string) (*gh.BranchPR, error) {
		unswapped("prBranchLookup")
		return nil, nil
	}
	fetchIssue = func(string) (plan.Issue, error) {
		unswapped("fetchIssue")
		return plan.Issue{}, nil
	}
	ghPRView = func(string) (prHead, error) {
		unswapped("ghPRView")
		return prHead{}, nil
	}
	sprintItems = func(string, int, []string, func()) ([]gh.ProjectItem, error) {
		unswapped("sprintItems")
		return nil, nil
	}
	viewerLogin = func() (string, error) {
		unswapped("viewerLogin")
		return "", nil
	}
}
