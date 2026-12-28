package gh

import (
	"embed"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
)

// rateLimitError is returned when a GitHub API call fails due to rate
// limiting. Callers can errors.As(err, &rl) to reach ResetAt and
// format the reset time for users.
//
// GitHub reports rate limit state two ways:
//   - HTTP header X-RateLimit-Reset (Unix seconds), attached to every response
//     that consumed budget. We can't always reach headers through the gh
//     client's error types, so we fall back to the `/rate_limit` REST endpoint.
//   - GET /rate_limit — a REST endpoint that does not itself count against any
//     budget, so it's safe to call when already rate-limited. Its response
//     includes `resources.graphql.reset` (Unix seconds) which we surface here.
type rateLimitError struct {
	ResetAt time.Time
	Cause   error
}

func (e *rateLimitError) Error() string {
	if e.ResetAt.IsZero() {
		return fmt.Sprintf("github rate limit exceeded: %v", e.Cause)
	}
	d := time.Until(e.ResetAt).Round(time.Second)
	if d <= 0 {
		return fmt.Sprintf("github rate limit exceeded — should reset shortly (at %s)",
			e.ResetAt.Format("15:04:05 MST"))
	}
	return fmt.Sprintf("github rate limit exceeded — resets in %s (at %s)",
		d, e.ResetAt.Format("15:04:05 MST"))
}

func (e *rateLimitError) Unwrap() error { return e.Cause }

// asRateLimit inspects a gh client error and, if it looks like a rate limit
// failure, returns a rateLimitError populated with the reset time (fetched
// via /rate_limit). Returns nil if err isn't a rate-limit error.
func asRateLimit(err error) *rateLimitError {
	if err == nil {
		return nil
	}
	// Best signal: gh's GraphQLError has a Type == "RATE_LIMITED" entry.
	var gql *api.GraphQLError
	if errors.As(err, &gql) {
		for _, e := range gql.Errors {
			if strings.EqualFold(e.Type, "RATE_LIMITED") {
				return &rateLimitError{ResetAt: rateLimitReset(), Cause: err}
			}
		}
	}
	// Fallback: message match for both GraphQL wrappers and REST HTTPError.
	if strings.Contains(strings.ToLower(err.Error()), "rate limit") {
		return &rateLimitError{ResetAt: rateLimitReset(), Cause: err}
	}
	return nil
}

// rateLimitReset queries GET /rate_limit for the GraphQL bucket's reset
// time. Returns the zero value if the call fails — rateLimitError handles
// that gracefully.
func rateLimitReset() time.Time {
	client, err := api.DefaultRESTClient()
	if err != nil {
		return time.Time{}
	}
	var resp struct {
		Resources struct {
			GraphQL struct{ Reset int64 } `json:"graphql"`
		} `json:"resources"`
	}
	if err := client.Get("rate_limit", &resp); err != nil {
		return time.Time{}
	}
	if resp.Resources.GraphQL.Reset == 0 {
		return time.Time{}
	}
	return time.Unix(resp.Resources.GraphQL.Reset, 0)
}

//go:embed queries/*.graphql
var queries embed.FS

var (
	issueQuery      = query("issue.graphql")
	prQuery         = query("pr-threads.graphql")
	prByBranchQuery = query("pr-by-branch.graphql")
	sprintQuery     = query("sprint.graphql")
	openPRsQuery    = query("open-prs.graphql")
)

func query(name string) string {
	data, err := queries.ReadFile(path.Join("queries", name))
	if err != nil {
		panic(fmt.Errorf("read embedded query %q: %w", name, err))
	}
	return string(data)
}

// PRRef is a PR as an issue links it, or as a search lists it. Like
// IssueRef, it is never persisted to TOML; it only resolves linkage
// during sync.
type PRRef struct {
	Number      int
	Title       string
	URL         string
	IsDraft     bool
	HeadRefName string // set by OpenPRs only
}

// IssueRef is an issue as a PR links it.
type IssueRef struct {
	Number int
	Title  string
	URL    string
	Closed bool
}

// BranchPR is the lightweight PR summary returned by PRForBranch.
type BranchPR struct {
	URL      string
	State    string // OPEN, CLOSED, MERGED
	MergedAt string // ISO timestamp; empty when not merged
}

// PRForBranch returns the most recent PR from this repo for the given head
// branch, or nil if none exists.
func PRForBranch(owner, repo, branch string) (*BranchPR, error) {
	client, err := api.DefaultGraphQLClient()
	if err != nil {
		return nil, fmt.Errorf("gh client: %w", err)
	}
	var resp struct {
		Repository struct {
			PullRequests struct {
				Nodes []struct {
					URL               string
					State             string
					MergedAt          string
					IsCrossRepository bool
				}
			}
		}
	}
	vars := map[string]interface{}{
		"owner": owner, "repo": repo, "branch": branch,
	}
	if err := client.Do(prByBranchQuery, vars, &resp); err != nil {
		if rl := asRateLimit(err); rl != nil {
			return nil, rl
		}
		return nil, fmt.Errorf("query pr-by-branch %s/%s@%s: %w", owner, repo, branch, err)
	}
	// A fork can open a PR from a branch with the same name as ours.
	// Only a PR from this repo is ours to act on.
	for _, n := range resp.Repository.PullRequests.Nodes {
		if n.IsCrossRepository {
			continue
		}
		return &BranchPR{URL: n.URL, State: n.State, MergedAt: n.MergedAt}, nil
	}
	return nil, nil
}

// ParseURL splits https://github.com/owner/repo/{issues|pull}/N into parts.
func ParseURL(raw string) (owner, repo string, number int, err error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", 0, fmt.Errorf("parse url %q: %w", raw, err)
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 4 {
		return "", "", 0, fmt.Errorf("bad url %q: expected owner/repo/issues|pull/N", raw)
	}
	owner, repo = parts[0], parts[1]
	number, err = strconv.Atoi(parts[3])
	if err != nil {
		return "", "", 0, fmt.Errorf("bad number in %q: %w", raw, err)
	}
	return owner, repo, number, nil
}

// Issue fetches the issue at rawURL and the PRs GitHub links as
// closing it.
func Issue(rawURL string) (plan.Issue, []PRRef, error) {
	owner, repo, number, err := ParseURL(rawURL)
	if err != nil {
		return plan.Issue{}, nil, fmt.Errorf("issue: %w", err)
	}

	client, err := api.DefaultGraphQLClient()
	if err != nil {
		return plan.Issue{}, nil, fmt.Errorf("gh client: %w", err)
	}

	var resp struct {
		Repository struct {
			Issue struct {
				Title                          string
				URL                            string
				Closed                         bool
				StateReason                    string
				ClosedByPullRequestsReferences struct {
					Nodes []struct {
						Number  int
						Title   string
						URL     string
						IsDraft bool
					}
				}
			}
		}
	}
	vars := map[string]interface{}{
		"owner": owner, "repo": repo, "number": number,
	}
	if err := client.Do(issueQuery, vars, &resp); err != nil {
		if rl := asRateLimit(err); rl != nil {
			return plan.Issue{}, nil, rl
		}
		return plan.Issue{}, nil, fmt.Errorf("query issue %s: %w", rawURL, err)
	}

	i := resp.Repository.Issue
	var linked []PRRef
	for _, n := range i.ClosedByPullRequestsReferences.Nodes {
		linked = append(linked, PRRef{
			Number: n.Number, Title: n.Title, URL: n.URL, IsDraft: n.IsDraft,
		})
	}
	return plan.Issue{
		Title:  i.Title,
		URL:    i.URL,
		Closed: i.Closed,
		Reason: closeReason(i.Closed, i.StateReason),
	}, linked, nil
}

// closeReason lowercases GitHub's stateReason for a closed issue. An open
// issue has none, even when GitHub reports REOPENED.
func closeReason(closed bool, stateReason string) string {
	if !closed {
		return ""
	}
	return strings.ToLower(stateReason)
}

// PR fetches the PR at rawURL, its unresolved review comments, and the
// issues it closes.
func PR(rawURL string) (plan.PR, []IssueRef, error) {
	owner, repo, number, err := ParseURL(rawURL)
	if err != nil {
		return plan.PR{}, nil, fmt.Errorf("pr: %w", err)
	}

	client, err := api.DefaultGraphQLClient()
	if err != nil {
		return plan.PR{}, nil, fmt.Errorf("gh client: %w", err)
	}

	var resp struct {
		Repository struct {
			PullRequest struct {
				Title                   string
				URL                     string
				State                   string
				Mergeable               string
				IsDraft                 bool
				ClosingIssuesReferences struct {
					Nodes []struct {
						Number int
						Title  string
						URL    string
						Closed bool
					}
				}
				ReviewThreads struct {
					Nodes []struct {
						ID         string
						IsResolved bool
						Comments   struct {
							Nodes []struct {
								Author struct{ Login string }
								Body   string
								Path   string
								Line   int
								URL    string
							}
						}
					}
				}
			}
		}
	}
	vars := map[string]interface{}{
		"owner": owner, "repo": repo, "number": number,
	}
	if err := client.Do(prQuery, vars, &resp); err != nil {
		if rl := asRateLimit(err); rl != nil {
			return plan.PR{}, nil, rl
		}
		return plan.PR{}, nil, fmt.Errorf("query pr %s: %w", rawURL, err)
	}

	p := resp.Repository.PullRequest
	mergeable := strings.ToLower(p.Mergeable)
	if p.IsDraft {
		mergeable = "draft"
	}

	var comments []plan.Comment
	for _, t := range p.ReviewThreads.Nodes {
		if t.IsResolved {
			continue
		}
		for _, c := range t.Comments.Nodes {
			comments = append(comments, plan.Comment{
				Status:  plan.StatusOpen,
				Source:  fmt.Sprintf("%s:%d", c.Path, c.Line),
				Author:  c.Author.Login,
				Thread:  t.ID,
				Comment: c.Body,
			})
		}
	}

	var closes []IssueRef
	for _, n := range p.ClosingIssuesReferences.Nodes {
		closes = append(closes, IssueRef{
			Number: n.Number, Title: n.Title, URL: n.URL, Closed: n.Closed,
		})
	}

	return plan.PR{
		Title:     p.Title,
		URL:       p.URL,
		State:     p.State,
		Mergeable: mergeable,
		Comments:  comments,
	}, closes, nil
}

// OpenPRs returns the viewer's open PRs, most recently updated
// first, in one GraphQL call.
func OpenPRs() ([]PRRef, error) {
	client, err := api.DefaultGraphQLClient()
	if err != nil {
		return nil, fmt.Errorf("gh client: %w", err)
	}
	var resp struct {
		Viewer struct {
			PullRequests struct {
				Nodes []PRRef
			}
		}
	}
	if err := client.Do(openPRsQuery, nil, &resp); err != nil {
		if rl := asRateLimit(err); rl != nil {
			return nil, rl
		}
		return nil, fmt.Errorf("open prs: %w", err)
	}
	return resp.Viewer.PullRequests.Nodes, nil
}
