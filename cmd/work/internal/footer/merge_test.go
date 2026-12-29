package footer

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
)

// footerOf renders an issue with deliverables a and b ticked as given,
// plus any extra deliverables.
func footerOf(t *testing.T, a, b bool, extra ...string) string {
	t.Helper()
	iss := plan.Issue{Deliverable: []plan.Deliverable{{Text: "a", Done: a}, {Text: "b", Done: b}}}
	for _, e := range extra {
		iss.Deliverable = append(iss.Deliverable, plan.Deliverable{Text: e})
	}
	return renderIssue(iss)
}

func TestMergeChecks(t *testing.T) {
	keyA, keyB := "deliverables\x00a", "deliverables\x00b"
	base := footerOf(t, false, false)
	cases := []struct {
		name             string
		base, local, rem string
		push             bool
		pulled           []string
		conflict         bool
		wantA, wantB     bool
	}{
		{"first sync pushes", "", base, "", true, nil, false, false, false},
		{"remote tick pulled", base, base, footerOf(t, true, false), false, []string{keyA}, false, true, false},
		{"local tick pushed", base, footerOf(t, false, true), base, true, nil, false, false, true},
		{"both ticked same item", base, footerOf(t, true, false), footerOf(t, true, false), false, nil, false, true, false},
		{"both changed, different items", base, footerOf(t, true, false), footerOf(t, false, true), true, []string{keyB}, false, true, true},
		{"opposite values without a base", "", footerOf(t, false, false), footerOf(t, true, false), false, nil, true, false, false},
		{"remote added an item", base, base, footerOf(t, false, false, "c"), false, nil, false, false, false},
		{"local added an item", base, footerOf(t, false, false, "c"), base, true, nil, false, false, false},
		{"remote reworded an item", base, base, renderIssue(plan.Issue{Deliverable: []plan.Deliverable{{Text: "a2"}, {Text: "b"}}}), false, nil, false, false, false},
		{"remote added, local ticked", base, footerOf(t, true, false), footerOf(t, false, true, "c"), true, []string{keyB}, false, true, true},
		{"both added items", base, footerOf(t, false, false, "c"), footerOf(t, false, false, "d"), false, nil, true, false, false},
		{"no base, nothing local", "", "", footerOf(t, true, false), false, nil, false, true, false},
		{"remote footer removed", base, base, "", false, nil, true, false, false},
		{"local confirmation changed", confirmed(t, "", false), confirmed(t, "seen", false), confirmed(t, "", false), true, nil, false, false, false},
		{"remote confirmation changed", confirmed(t, "", false), confirmed(t, "", false), confirmed(t, "seen", false), false, nil, false, false, false},
		{"in sync", base, base, base, false, nil, false, false, false},
	}
	imports := map[string]bool{
		"remote added an item": true, "remote reworded an item": true, "remote added, local ticked": true,
		"no base, nothing local": true, "remote confirmation changed": true,
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := Merge(tc.base, tc.local, tc.rem)
			require.Equal(t, tc.conflict, r.Conflict != "",
				"conflict = %q", r.Conflict)
			if tc.conflict {
				return
			}
			assert.Equal(t, imports[tc.name], r.Import, "import")
			assert.Equal(t, tc.push, r.PushFooter, "push")
			assert.Equal(t, tc.pulled, r.PullChanges, "pulled")
			assert.Equal(t, tc.wantA, r.Local[keyA], "local = %v", r.Local)
			assert.Equal(t, tc.wantB, r.Local[keyB], "local = %v", r.Local)
		})
	}
}

// confirmed renders a PR whose one change item has confirmation c.
func confirmed(t *testing.T, c string, done bool) string {
	t.Helper()
	return renderPR(plan.PR{Change: []plan.Item{{Action: "a", Confirmation: c, Done: done}}}, nil)
}

func TestApplyChecks(t *testing.T) {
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
	cs := CheckState{
		"deliverables\x00runbook page for the new probe":                        false,
		"deliverables\x00https://github.com/getlantern/lantern-cloud/pull/4412": true,
		"deploy\x00announce in #ops":                                            true,
		"changes\x00not an item":                                                true,
	}
	IssueChecklist(&iss).SetChecks(cs)
	assert.False(t, iss.Deliverable[0].Done, "issue after apply = %+v", iss)
	assert.True(t, iss.Deliverable[1].Done, "issue after apply = %+v", iss)
	assert.True(t, iss.Change[0].Done, "issue after apply = %+v", iss)
	assert.True(t, iss.Deploy[0].Done, "issue after apply = %+v", iss)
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
	PRChecklist(&pr).SetChecks(CheckState{
		"changes\x00retry probe three times before failing": true,
	})
	assert.True(t, pr.Change[0].Done, "pr after apply = %+v", pr)
	assert.False(t, pr.Deploy[0].Done, "pr after apply = %+v", pr)
}
