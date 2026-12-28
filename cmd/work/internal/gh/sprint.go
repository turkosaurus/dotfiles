package gh

import (
	"fmt"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"
)

// ProjectItem mirrors the subset of `gh project item-list --format json` we
// consume. Extra fields are ignored.
type ProjectItem struct {
	Title     string             `json:"title"`
	Status    string             `json:"status"`
	Closed    bool               `json:"closed"` // GitHub issue/PR state, not project column
	Reason    string             `json:"reason"` // closed issues: see plan.Issue.Reason
	Assignees []string           `json:"assignees"`
	Content   ProjectItemContent `json:"content"`
	// SprintEnd is the last day of the item's iteration on the Sprint
	// field (startDate + duration - 1, midnight local). Zero when the
	// item isn't assigned to any iteration on this project.
	SprintEnd time.Time `json:"-"`
}

// ProjectItemContent is the issue or PR behind a ProjectItem.
type ProjectItemContent struct {
	URL   string `json:"url"`
	Title string `json:"title"`
	Type  string `json:"type"`
}

// Login queries `{ viewer { login } }` and returns the
// authenticated user's handle. Used to expand "@me" in config.sprint.assignees.
func Login() (string, error) {
	client, err := api.DefaultGraphQLClient()
	if err != nil {
		return "", fmt.Errorf("gh client: %w", err)
	}
	var resp struct {
		Viewer struct{ Login string }
	}
	if err := client.Do(`query { viewer { login } }`, nil, &resp); err != nil {
		if rl := asRateLimit(err); rl != nil {
			return "", rl
		}
		return "", fmt.Errorf("viewer: %w", err)
	}
	return resp.Viewer.Login, nil
}

// iterationEnd returns the last day of an iteration (startDate + duration
// - 1) at midnight local. startDate arrives as "YYYY-MM-DD" from the
// ProjectV2ItemFieldIterationValue payload; duration is in days. Any
// missing / unparseable input yields the zero Time — callers should
// check IsZero() before using the result.
func iterationEnd(startDate string, duration int) time.Time {
	if startDate == "" || duration <= 0 {
		return time.Time{}
	}
	t, err := time.ParseInLocation("2006-01-02", startDate, time.Local)
	if err != nil {
		return time.Time{}
	}
	return t.AddDate(0, 0, duration-1)
}

// searchNode mirrors the subset of the GraphQL response we consume for one
// search hit. Extracted so the paginated fetch loop can reuse it without
// re-declaring the anonymous shape.
type searchNode struct {
	URL          string
	Title        string
	Closed       bool   // true if the issue/PR is closed on GitHub
	StateReason  string // issues only: COMPLETED, NOT_PLANNED, DUPLICATE
	Assignees    struct{ Nodes []struct{ Login string } }
	ProjectItems struct {
		Nodes []struct {
			Project struct{ Number int }
			// Status holds the current column name; Sprint holds the
			// iteration this item is assigned to (startDate + duration
			// in days). Both come back as the GraphQL union type when
			// unset — an empty struct — so callers must check .Name /
			// .StartDate before use.
			Status struct{ Name string } `json:"status"`
			Sprint struct {
				StartDate string `json:"startDate"`
				Duration  int    `json:"duration"`
			} `json:"sprint"`
		}
	}
}

// sprintSearchResponse wraps searchNode with the pagination cursor GitHub
// returns on the `search` connection.
type sprintSearchResponse struct {
	Search struct {
		PageInfo struct {
			HasNextPage bool
			EndCursor   string
		}
		Nodes []searchNode
	}
}

// SprintItems runs the sprint GraphQL query per assignee, scoped
// server-side by `assignee:X project:owner/N`. Follows the search cursor
// until `hasNextPage` is false so we never truncate at 100. Results are
// dedup'd by URL across assignees.
//
// onFirstReply, if non-nil, is invoked exactly once after the first page
// of the first assignee returns successfully — used by callers to advance
// a progress bar to "server has replied" before all pagination completes.
func SprintItems(owner string, num int, assignees []string, onFirstReply func()) ([]ProjectItem, error) {
	client, err := api.DefaultGraphQLClient()
	if err != nil {
		return nil, fmt.Errorf("gh client: %w", err)
	}
	seen := map[string]bool{}
	var out []ProjectItem
	firstReplyFired := false
	for _, a := range assignees {
		q := fmt.Sprintf("assignee:%s project:%s/%d", a, owner, num)
		cursor := ""
		for {
			var resp sprintSearchResponse
			vars := map[string]interface{}{"q": q}
			if cursor != "" {
				vars["after"] = cursor
			} else {
				vars["after"] = nil
			}
			if err := client.Do(sprintQuery, vars, &resp); err != nil {
				if rl := asRateLimit(err); rl != nil {
					return nil, rl
				}
				return nil, fmt.Errorf("search %q: %w", q, err)
			}
			if !firstReplyFired && onFirstReply != nil {
				onFirstReply()
				firstReplyFired = true
			}
			for _, n := range resp.Search.Nodes {
				if n.URL == "" || seen[n.URL] {
					continue
				}
				var status string
				var sprintEnd time.Time
				for _, pi := range n.ProjectItems.Nodes {
					if pi.Project.Number == num {
						status = pi.Status.Name
						sprintEnd = iterationEnd(pi.Sprint.StartDate, pi.Sprint.Duration)
						break
					}
				}
				logins := make([]string, 0, len(n.Assignees.Nodes))
				for _, ass := range n.Assignees.Nodes {
					logins = append(logins, ass.Login)
				}
				out = append(out, ProjectItem{
					Title:     n.Title,
					Status:    status,
					Closed:    n.Closed,
					Reason:    closeReason(n.Closed, n.StateReason),
					Assignees: logins,
					Content:   ProjectItemContent{URL: n.URL, Title: n.Title},
					SprintEnd: sprintEnd,
				})
				seen[n.URL] = true
			}
			if !resp.Search.PageInfo.HasNextPage {
				break
			}
			// Guard against an infinite loop if the server ever returns
			// HasNextPage=true with an empty cursor (spec violation, but
			// cheap insurance).
			if resp.Search.PageInfo.EndCursor == "" {
				return nil, fmt.Errorf("search %q: server reported more pages but no cursor", q)
			}
			cursor = resp.Search.PageInfo.EndCursor
		}
	}
	return out, nil
}
