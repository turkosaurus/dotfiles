package footer

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
)

func TestParseFooterRoundTrip(t *testing.T) {
	pr := plan.PR{
		URL: "https://github.com/getlantern/lantern-cloud/pull/4418",
		Change: []plan.Item{{
			Action:       "retry probe three times before failing",
			Confirmation: "unit test covers the retry path",
		}},
		Deploy: []plan.Item{{
			Action:       "apply terraform to staging",
			Confirmation: "curl staging/health returns 419",
			Jobs:         []string{"staging-plan", "staging-apply"},
		}},
	}
	pr.Deploy[0].Done = true
	parsed := Parse(renderPR(pr, []string{"#4400"}))
	want := []section{
		{sectionChanges, []item{{text: pr.Change[0].Action, confirm: pr.Change[0].Confirmation}}},
		{sectionDeploy, []item{{text: pr.Deploy[0].Action, confirm: pr.Deploy[0].Confirmation,
			done: true}}},
	}
	assert.Equal(t, want, parsed.sections)

	iss := plan.Issue{
		URL: "https://github.com/getlantern/engineering/issues/4400",
		Deliverable: []plan.Deliverable{
			{Text: "runbook page for the new probe", Done: true},
			{Text: "https://github.com/getlantern/lantern-cloud/pull/4412"},
			{Text: "closes https://github.com/getlantern/lantern-cloud/pull/4418"},
		},
		Change: []plan.Item{{Action: "write the probe", Done: true}},
		Deploy: []plan.Item{{Action: "announce in #ops", Confirmation: "thread posted"}},
	}
	got := Parse(renderIssue(iss))
	back := plan.Issue{URL: iss.URL}
	require.NoError(t, got.Apply(IssueChecklist(&back)))
	assert.Equal(t, iss, back, "issue round trip")
}

func TestParseFooterKeepsLocalJobs(t *testing.T) {
	local := plan.PR{
		Change: []plan.Item{{Action: "roll", Jobs: []string{"prod-apply"}}},
		Deploy: []plan.Item{{Action: "roll", Jobs: []string{"other"}}},
	}
	remote := plan.PR{
		Change: []plan.Item{{Action: "roll", Done: true}, {Action: "added on github"}},
		Deploy: []plan.Item{{Action: "roll"}},
	}
	back := local
	require.NoError(t, Parse(renderPR(remote, nil)).Apply(PRChecklist(&back)))
	want := plan.PR{
		Change: []plan.Item{{Action: "roll", Done: true, Jobs: []string{"prod-apply"}},
			{Action: "added on github"}},
		Deploy: []plan.Item{{Action: "roll", Jobs: []string{"other"}}},
	}
	assert.Equal(t, want, back)
}

func TestParseFooterLostJobs(t *testing.T) {
	local := plan.PR{
		Change: []plan.Item{{Action: "roll", Jobs: []string{"prod-apply"}},
			{Action: "gone", Jobs: []string{"a", "b"}}, {Action: "plain"}},
		Deploy: []plan.Item{{Action: "roll", Jobs: []string{"other"}}},
	}
	// changes: roll is kept; changes: gone and deploy: roll are not.
	remote := plan.PR{Change: []plan.Item{{Action: "roll"}, {Action: "plain"}},
		Deploy: []plan.Item{{Action: "rolled"}}}
	got := Parse(renderPR(remote, nil)).LostJobs(PRChecklist(&local))
	assert.Equal(t, []LostJob{
		{Job: "a", Item: "changes: gone"},
		{Job: "b", Item: "changes: gone"},
		{Job: "other", Item: "deploy: roll"},
	}, got)
	assert.Empty(t, Parse(renderPR(local, nil)).LostJobs(PRChecklist(&local)),
		"an unchanged list loses nothing")
}

func TestParseLegacyFooter(t *testing.T) {
	// A footer as older versions rendered it: a job line under one item
	// and a job script under another.
	legacy := delimOpen + `
## changes
- [x] retry
  job: ` + "`work exec retry-test`" + `

## deploy
- [ ] apply[^work-1]

  ` + "```sh" + `
  # staging-apply
  ## not a section
  - [ ] not an item

  echo apply
  ` + "```" + `
- [ ] announce

[^work-1]: health is green
` + delimClose
	parsed := Parse(legacy)
	want := []section{
		{sectionChanges, []item{{text: "retry", done: true}}},
		{sectionDeploy, []item{{text: "apply", confirm: "health is green"},
			{text: "announce"}}},
	}
	assert.Equal(t, want, parsed.sections)
	assert.True(t, parsed.stale, "legacy footer not parsed as stale")
	current := plan.PR{Deploy: []plan.Item{{Action: "apply", Confirmation: "health is green",
		Jobs: []string{"staging-apply"}}}}
	assert.False(t, Parse(renderPR(current, nil)).stale,
		"current footer parsed as stale")
}

func TestParseFooterApplyRefuses(t *testing.T) {
	deliv := Parse(renderIssue(plan.Issue{Deliverable: []plan.Deliverable{{Text: "a"}}}))
	assert.Error(t, deliv.Apply(PRChecklist(&plan.PR{})),
		"a Deliverables section imported into a PR")
	odd := Parse(delimOpen + "\n## Notes\n- [ ] x\n" + delimClose)
	assert.Error(t, odd.Apply(IssueChecklist(&plan.Issue{})),
		"an unknown section imported")
	dup := Parse(delimOpen + "\n## changes\n- [ ] x\n- [x] x\n" + delimClose)
	assert.Error(t, dup.Apply(IssueChecklist(&plan.Issue{})),
		"a duplicate item imported")
}

func TestParseFooterManyConfirmations(t *testing.T) {
	var pr plan.PR
	for _, a := range []string{"a", "b", "c", "d", "e"} {
		pr.Change = append(pr.Change, plan.Item{Action: a, Confirmation: "see " + a})
	}
	var back plan.PR
	require.NoError(t, Parse(renderPR(pr, nil)).Apply(PRChecklist(&back)))
	assert.Equal(t, pr, back, "round trip")
}
