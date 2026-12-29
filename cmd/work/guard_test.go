package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/footersync"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/gh"
)

// panicValue runs call and returns what it panicked with, or nil.
func panicValue(call func()) (v any) {
	defer func() { v = recover() }()
	call()
	return nil
}

func TestGitHubGuardsFire(t *testing.T) {
	const issue = "https://github.com/o/r/issues/1"
	const pr = "https://github.com/o/r/pull/2"
	cases := map[string]func(){
		"openPRsLookup":  func() { _, _ = openPRsLookup() },
		"issueLookup":    func() { _, _, _ = issueLookup(issue) },
		"prLookup":       func() { _, _, _ = prLookup(pr) },
		"prBranchLookup": func() { _, _ = prBranchLookup("o", "r", "b") },
		"fetchIssue":     func() { _, _ = fetchIssue(issue) },
		"ghPRView":       func() { _, _ = ghPRView(pr) },
		"sprintItems":    func() { _, _ = sprintItems("o", 1, []string{"a"}, nil) },
		"viewerLogin":    func() { _, _ = viewerLogin() },
		// The go-gh client constructors and the gh CLI, reached directly.
		"gh: graphql client": func() { _, _, _ = gh.Issue(issue) },
		"gh: gh issue view":  func() { _, _ = gh.Body(issue) },
		"gh: gh pr edit":     func() { _ = gh.SetBody(pr, "x") },
		// The footer pass's defaults reach gh too.
		"gh: gh pr view": func() {
			_, _ = footersync.GitHub{}.Body(pr)
		},
	}
	for entry, call := range cases {
		v := panicValue(call)
		if assert.NotNil(t, v, "%s: guard did not fire", entry) {
			assert.True(t, strings.HasPrefix(fmt.Sprint(v), entry+" reached GitHub"),
				"%s: guard fired as %v", entry, v)
		}
	}
}

// TestSprintFetchGuarded checks that the sprint fetch path, with a config
// naming a project and @me, stops at a guard rather than calling GitHub.
func TestSprintFetchGuarded(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config.toml")
	assert.NoError(t, os.WriteFile(cfg, []byte(`[sprint]
project_url = "https://github.com/orgs/o/projects/1"
assignees = ["@me"]
[sprint.status_fields]
working = ["In Progress"]
`), 0o644))
	t.Setenv("WORK_CONFIG", cfg)
	v := panicValue(func() { fetchSprint(nil) })
	assert.True(t, strings.HasPrefix(fmt.Sprint(v), "viewerLogin reached GitHub"),
		"sprint fetch with @me: %v", v)

	assert.NoError(t, os.WriteFile(cfg, []byte(`[sprint]
project_url = "https://github.com/orgs/o/projects/1"
assignees = ["octo"]
[sprint.status_fields]
working = ["In Progress"]
`), 0o644))
	v = panicValue(func() { fetchSprint(nil) })
	assert.True(t, strings.HasPrefix(fmt.Sprint(v), "sprintItems reached GitHub"),
		"sprint fetch: %v", v)
}

func TestConfigIsolated(t *testing.T) {
	assert.Equal(t, os.Getenv("WORK_CONFIG"), configPath())
	assert.NotEqual(t, realHome, os.Getenv("HOME"), "HOME is the real one")
	assert.False(t, strings.HasPrefix(configPath(), realHome+"/.config"),
		"config path %s is the user's", configPath())
	assert.False(t, strings.HasPrefix(defaultWorkDir, filepath.Join(realHome, "w")),
		"work dir %s is the user's", defaultWorkDir)
	c, err := loadConfig()
	assert.NoError(t, err)
	assert.Empty(t, c.Sprint.ProjectURL, "tests see a sprint config")
}
