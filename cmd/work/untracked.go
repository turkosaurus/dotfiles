package main

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/pterm/pterm"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/gh"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
)

// openPRsLookup fetches the user's open authored PRs. Tests swap it for
// a fake.
var openPRsLookup = gh.OpenPRs

// untrackedPRs returns the URLs of the user's open PRs that have no
// worktree. A PR is tracked when a plan under ~/w holds its URL, or a
// worktree is checked out on its branch in a repo of the same name.
// The branch match covers plans that have not recorded their PR yet,
// including unmigrated ones. Only plain PR URLs are returned, since
// they are printed.
func untrackedPRs() ([]string, error) {
	prs, err := openPRsLookup()
	if err != nil {
		return nil, fmt.Errorf("open prs: %w", err)
	}
	tracked, err := trackedPRURLs()
	if err != nil {
		return nil, fmt.Errorf("open prs: %w", err)
	}
	wts, err := listWorktrees()
	if err != nil {
		return nil, fmt.Errorf("open prs: %w", err)
	}
	branches := map[string]bool{}
	for _, wt := range wts {
		if !wt.Stub {
			branches[branchKey(wt.Repo, wt.Branch)] = true
		}
	}
	var urls []string
	for _, pr := range prs {
		url := strings.TrimSuffix(pr.URL, "/")
		if !gh.PRURLRe.MatchString(url) || slices.Contains(tracked, url) || slices.Contains(urls, url) {
			continue
		}
		if _, repo, _, err := gh.ParseURL(url); err == nil &&
			branches[branchKey(repo, pr.HeadRefName)] {
			continue
		}
		urls = append(urls, url)
	}
	return urls, nil
}

// branchKey identifies a branch within a repo. Repo names compare
// case-insensitively, as GitHub's do.
func branchKey(repo, branch string) string {
	return strings.ToLower(repo) + "\x00" + branch
}

// reportUntrackedPRs lists the user's untracked open PRs on w as
// `work new <url>` lines to run; the heading and any error go to stderr.
// It creates nothing.
func reportUntrackedPRs(w io.Writer) {
	urls, err := untrackedPRs()
	if err != nil {
		pterm.Warning.Printfln("%v", err)
		return
	}
	if len(urls) == 0 {
		return
	}
	pterm.Info.Println("open PRs with no worktree:")
	for _, url := range urls {
		fmt.Fprintf(w, "  work new %s\n", url)
	}
}

// trackedPRURLs returns the URL of every [[pr]] in a plan under ~/w.
func trackedPRURLs() ([]string, error) {
	paths, err := plan.Glob()
	if err != nil {
		return nil, err
	}
	var urls []string
	for _, path := range paths {
		p, err := plan.Read(path)
		if err != nil {
			continue
		}
		for _, pr := range p.PRs {
			urls = append(urls, strings.TrimSuffix(pr.URL, "/"))
		}
	}
	return urls, nil
}
