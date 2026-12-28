package plan_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plantest"
)

func TestCheckText(t *testing.T) {
	for _, s := range []string{
		"two\nlines",
		"carriage\rreturn",
		"has " + plan.FooterOpen + " inside",
		"has " + plan.FooterClose + " inside",
		"ends with a marker[^1]",
		"ends with a work marker[^work-2]",
	} {
		assert.Error(t, plan.CheckText(s), "CheckText(%q)", s)
	}
	for _, s := range []string{"", "plain", "mid [^1] marker is fine",
		"closes https://github.com/o/r/pull/2"} {
		assert.NoError(t, plan.CheckText(s), "CheckText(%q)", s)
	}
}

func TestCheckItems(t *testing.T) {
	assert.NoError(t, plan.CheckItems([]plan.Deliverable{{Text: "x"}}, []plan.Item{{Action: "x"}},
		[]plan.Item{{Action: "x"}}), "same text in different sections refused")
	cases := map[string]struct {
		dl             []plan.Deliverable
		change, deploy []plan.Item
		want           string
	}{
		"deliverable": {dl: []plan.Deliverable{{Text: "a\nb"}}, want: "deliverables: "},
		"duplicate": {dl: []plan.Deliverable{{Text: "same"}, {Text: "same", Done: true}},
			want: `"same" listed twice`},
		"confirmation": {change: []plan.Item{{Action: "ok", Confirmation: "a[^1]"}},
			want: "changes confirmation: "},
		"action": {deploy: []plan.Item{{Action: "a" + plan.FooterClose}}, want: "deploy: "},
		"twice":  {deploy: []plan.Item{{Action: "x"}, {Action: "x"}}, want: "listed twice"},
	}
	for name, tc := range cases {
		assert.ErrorContains(t, plan.CheckItems(tc.dl, tc.change, tc.deploy), tc.want, name)
	}
}

func TestValidJobName(t *testing.T) {
	for _, ok := range []string{"deploy", "staging-plan", "a.b_c", "9lives"} {
		assert.NoError(t, plan.ValidJobName(ok), "%q refused", ok)
	}
	for _, bad := range []string{"", ".", "..", ".hidden", "a/b", "../x", "two\nlines",
		"tick`s", "has space", "-flag", "<!-- work:footer -->", "x<!-- /work:footer -->"} {
		assert.Error(t, plan.ValidJobName(bad), "%q accepted", bad)
	}
}

func TestValidate(t *testing.T) {
	w := plantest.WorkDir(t)
	const issA = "https://github.com/o/engineering/issues/4400"
	const issB = "https://github.com/o/engineering/issues/4401"
	const pr = "https://github.com/o/r/pull/2"
	stub, err := plan.StubDir(issA)
	require.NoError(t, err)
	wt := filepath.Join(w, "cloud", "probe")

	ok := plan.Plan{Status: plan.StatusWorking,
		Issues: []plan.Issue{{URL: issA, Deliverable: []plan.Deliverable{{Text: "runbook"}},
			Change: []plan.Item{{Action: "retry", Jobs: []string{"test"}}}}},
		PRs: []plan.PR{{URL: pr, Deploy: []plan.Item{{Action: "apply"}},
			Comments: []plan.Comment{{Status: "done"}, {Status: ""}}}},
	}
	require.NoError(t, plan.Validate(stub, ok), "valid plan refused")
	ok.Repo = "lantern-cloud.v2"
	require.NoError(t, plan.Validate(stub, ok), "plain repo name refused")
	bare := plan.Plan{Status: plan.StatusOpen, Issues: []plan.Issue{{URL: issA, Title: "t"}}}
	assert.NoError(t, plan.Validate(wt, bare), "bare worktree issue refused")

	cases := map[string]struct {
		dir  string
		p    plan.Plan
		want string
	}{
		"status":      {stub, plan.Plan{Status: "busy"}, `status "busy"`},
		"repo parent": {stub, plan.Plan{Status: plan.StatusOpen, Repo: ".."}, `invalid repo ".."`},
		"repo dot":    {stub, plan.Plan{Status: plan.StatusOpen, Repo: "."}, `invalid repo "."`},
		"repo path":   {stub, plan.Plan{Status: plan.StatusOpen, Repo: "a/b"}, `invalid repo "a/b"`},
		"issue url": {stub, plan.Plan{Status: plan.StatusOpen, Issues: []plan.Issue{{}}},
			"issue[0].url is empty"},
		"deliverable text": {stub, plan.Plan{Status: plan.StatusOpen, Issues: []plan.Issue{{URL: issA,
			Deliverable: []plan.Deliverable{{Text: ""}}}}}, "issue[0].deliverable[0].text is empty"},
		"issue action": {stub, plan.Plan{Status: plan.StatusOpen, Issues: []plan.Issue{{URL: issA,
			Deploy: []plan.Item{{Action: ""}}}}}, "issue[0].deploy[0].action is empty"},
		"multi-line deliverable": {stub, plan.Plan{Status: plan.StatusOpen, Issues: []plan.Issue{{URL: issA,
			Deliverable: []plan.Deliverable{{Text: "a\nb"}}}}}, "more than one line"},
		"worktree checklist": {wt, plan.Plan{Status: plan.StatusOpen, Issues: []plan.Issue{{URL: issA,
			Deliverable: []plan.Deliverable{{Text: "runbook"}}}}},
			"issue " + issA + " checklist lives in its stub: work meta put -C " + stub},
		"other issue's checklist": {stub, plan.Plan{Status: plan.StatusOpen, Issues: []plan.Issue{{URL: issA},
			{URL: issB, Change: []plan.Item{{Action: "x"}}}}}, "lives in its stub"},
		"pr url": {stub, plan.Plan{Status: plan.StatusOpen, PRs: []plan.PR{{}}}, "pr[0].url is empty"},
		"issue url escape": {stub, plan.Plan{Status: plan.StatusOpen,
			Issues: []plan.Issue{{URL: issA + "\x1b[2J"}}}, "issue[0].url"},
		"pr url invisible": {stub, plan.Plan{Status: plan.StatusOpen,
			PRs: []plan.PR{{URL: pr + "\u202e"}}}, "pr[0].url"},
		"issue url newline": {stub, plan.Plan{Status: plan.StatusOpen,
			Issues: []plan.Issue{{URL: issA + "\nfake"}}}, "issue[0].url"},
		"pr url tab": {stub, plan.Plan{Status: plan.StatusOpen,
			PRs: []plan.PR{{URL: pr + "\t"}}}, "pr[0].url"},
		"job path": {stub, plan.Plan{Status: plan.StatusOpen, PRs: []plan.PR{{URL: pr,
			Change: []plan.Item{{Action: "retry", Jobs: []string{"../x"}}}}}},
			"pr[0].change[0].jobs[0]: invalid job name"},
		"duplicate change": {stub, plan.Plan{Status: plan.StatusOpen, PRs: []plan.PR{{URL: pr,
			Change: []plan.Item{{Action: "x"}, {Action: "x"}}}}}, "pr[0]: changes"},
		"comment status": {stub, plan.Plan{Status: plan.StatusOpen, PRs: []plan.PR{{URL: pr,
			Comments: []plan.Comment{{Status: plan.StatusWorking}}}}}, "pr[0].comment[0].status"},
	}
	for name, tc := range cases {
		assert.ErrorContains(t, plan.Validate(tc.dir, tc.p), tc.want, name)
	}
}

func TestKeepComments(t *testing.T) {
	kept := []plan.Comment{{Thread: "T1", Comment: "fix a"}}
	old := plan.Plan{PRs: []plan.PR{{URL: "a", Comments: kept}, {URL: "b"}}}

	p := plan.Plan{PRs: []plan.PR{{URL: "a"}, {URL: "b"}}}
	require.NoError(t, plan.KeepComments(old, &p))
	assert.Equal(t, kept, p.PRs[0].Comments, "omitted comments kept")

	p = plan.Plan{PRs: []plan.PR{{URL: "a", Comments: []plan.Comment{}}}}
	require.NoError(t, plan.KeepComments(old, &p))
	assert.Empty(t, p.PRs[0].Comments, "explicit empty list not applied")

	p = plan.Plan{PRs: []plan.PR{{URL: "b"}}}
	assert.ErrorContains(t, plan.KeepComments(old, &p), "pr a has review comments",
		"dropped a PR with comments")
}
