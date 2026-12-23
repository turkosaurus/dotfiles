package main

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/cli/go-gh/v2/pkg/api"
	"github.com/pterm/pterm"
)

// openPRsLookup fetches the user's open authored PRs. Tests swap it for
// a fake.
var openPRsLookup = openAuthoredPRs

// openAuthoredPRs returns the viewer's open PRs, most recently updated
// first, in one GraphQL call.
func openAuthoredPRs() ([]ghPR, error) {
	client, err := api.DefaultGraphQLClient()
	if err != nil {
		return nil, fmt.Errorf("gh client: %w", err)
	}
	var resp struct {
		Viewer struct {
			PullRequests struct {
				Nodes []ghPR
			}
		}
	}
	if err := client.Do(openPRsQuery, nil, &resp); err != nil {
		if rl := asGhRateLimit(err); rl != nil {
			return nil, rl
		}
		return nil, fmt.Errorf("open prs: %w", err)
	}
	return resp.Viewer.PullRequests.Nodes, nil
}

// reportUntrackedPRs lists the user's open PRs that no plan under ~/w
// holds, as `work new <url>` lines to run. It creates nothing.
func reportUntrackedPRs(w io.Writer) {
	warn := pterm.Warning.WithWriter(w)
	prs, err := openPRsLookup()
	if err != nil {
		warn.Printfln("open prs: %v", err)
		return
	}
	tracked, err := trackedPRURLs()
	if err != nil {
		warn.Printfln("open prs: %v", err)
		return
	}
	var lines []string
	for _, pr := range prs {
		url := strings.TrimSuffix(pr.URL, "/")
		if !prURLRe.MatchString(url) || slices.Contains(tracked, url) || slices.Contains(lines, url) {
			continue
		}
		lines = append(lines, url)
	}
	if len(lines) == 0 {
		return
	}
	fmt.Fprintf(w, "open PRs with no worktree:\n")
	for _, url := range lines {
		fmt.Fprintf(w, "  work new %s\n", url)
	}
}

// trackedPRURLs returns the URL of every [[pr]] in a plan under ~/w.
func trackedPRURLs() ([]string, error) {
	paths, err := planGlob()
	if err != nil {
		return nil, err
	}
	var urls []string
	for _, path := range paths {
		p, err := readPlan(path)
		if err != nil {
			continue
		}
		for _, pr := range p.PRs {
			urls = append(urls, strings.TrimSuffix(pr.URL, "/"))
		}
	}
	return urls, nil
}
