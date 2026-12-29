package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
)

func TestPickMergePrimaryTiers(t *testing.T) {
	// A plain worktree and a worktree with a PR: the worktree+PR (tier 3)
	// is primary even though the plain one is newer.
	plainBranch := inventoryItem{Worktree: &worktree{Path: "/w/repo/br1"}}
	branchWithPR := inventoryItem{Worktree: &worktree{Path: "/w/repo/br2"}}

	newer := time.Now()
	older := newer.Add(-1 * time.Hour)

	cache := map[string]plan.Plan{
		plainBranch.key():  {Path: plainBranch.Worktree.Path, ModTime: newer},
		branchWithPR.key(): {Path: branchWithPR.Worktree.Path, ModTime: older, PRs: []plan.PR{{URL: "https://x"}}},
	}
	picks := []inventoryItem{plainBranch, branchWithPR}
	primary, others := pickMergePrimary(picks, cache)
	assert.Equal(t, branchWithPR.key(), primary.key(), "primary should be branch+PR")
	assert.Len(t, others, 1)
}

func TestPickMergePrimaryTiebreaksByMtime(t *testing.T) {
	// Two plain worktrees at the same tier; newer wins.
	older := inventoryItem{Worktree: &worktree{Path: "/w/repo/older"}}
	newer := inventoryItem{Worktree: &worktree{Path: "/w/repo/newer"}}
	now := time.Now()
	cache := map[string]plan.Plan{
		older.key(): {Path: older.Worktree.Path, ModTime: now.Add(-2 * time.Hour)},
		newer.key(): {Path: newer.Worktree.Path, ModTime: now},
	}
	primary, _ := pickMergePrimary([]inventoryItem{older, newer}, cache)
	assert.Equal(t, newer.key(), primary.key(), "newer worktree should win the tie")
}

func TestMergePlanFieldsUnions(t *testing.T) {
	dst := plan.Plan{
		Issues: []plan.Issue{{URL: "https://issue/1", Title: "one"}},
		PRs:    []plan.PR{{URL: "https://pr/A", Title: "A"}},
	}
	src := plan.Plan{
		Issues: []plan.Issue{
			{URL: "https://issue/1", Title: "still one"}, // dupe URL, skipped
			{URL: "https://issue/2", Title: "two"},
		},
		PRs: []plan.PR{
			{URL: "https://pr/A", Title: "dupe"}, // URL dupe, skipped
			{URL: "https://pr/B", Title: "B"},
		},
	}
	mergePlanFields(&dst, src)

	if assert.Len(t, dst.Issues, 2, "issues union failed") {
		assert.Equal(t, "https://issue/1", dst.Issues[0].URL, "issue order/URLs wrong")
		assert.Equal(t, "https://issue/2", dst.Issues[1].URL, "issue order/URLs wrong")
	}
	if assert.Len(t, dst.PRs, 2, "PRs union failed") {
		assert.Equal(t, "https://pr/A", dst.PRs[0].URL, "PR order/URLs wrong")
		assert.Equal(t, "https://pr/B", dst.PRs[1].URL, "PR order/URLs wrong")
	}
}

func TestMergePlanFieldsSlackFallback(t *testing.T) {
	// Slack: primary empty, src has one → adopt.
	dst := plan.Plan{}
	src := plan.Plan{Slack: plan.Slack{URL: "https://slack/x"}}
	mergePlanFields(&dst, src)
	assert.Equal(t, "https://slack/x", dst.Slack.URL, "expected slack adopted")

	// Primary set, src has one → keep primary.
	dst2 := plan.Plan{Slack: plan.Slack{URL: "https://slack/primary"}}
	src2 := plan.Plan{Slack: plan.Slack{URL: "https://slack/other"}}
	mergePlanFields(&dst2, src2)
	assert.Equal(t, "https://slack/primary", dst2.Slack.URL, "expected primary slack kept")
}

func TestMergePlanFieldsPRUnionDropsEmpty(t *testing.T) {
	// Empty stubs (URL "") should be dropped from both dst and src.
	dst := plan.Plan{PRs: []plan.PR{{}, {URL: "https://a"}}}
	src := plan.Plan{PRs: []plan.PR{{}, {URL: "https://b"}}}
	mergePlanFields(&dst, src)
	urls := make([]string, 0, len(dst.PRs))
	for _, p := range dst.PRs {
		urls = append(urls, p.URL)
	}
	assert.Equal(t, []string{"https://a", "https://b"}, urls, "PR union")
}
