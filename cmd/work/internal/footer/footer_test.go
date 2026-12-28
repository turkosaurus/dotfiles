package footer

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
)

func TestRenderPRFooterGolden(t *testing.T) {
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
	got := renderPR(pr, []string{"#4400"})
	want := strings.Join([]string{
		"<!-- work:footer -->",
		"### Change",
		"- [ ] retry probe three times before failing[^work-1]",
		"",
		"### Deploy",
		"- [ ] apply terraform to staging[^work-2]",
		"",
		"Closes #4400",
		"",
		"[^work-1]: unit test covers the retry path",
		"[^work-2]: curl staging/health returns 419",
		"<!-- /work:footer -->",
	}, "\n")
	assert.Equal(t, want, got, "render mismatch")
}

func TestRenderIssueFooterGolden(t *testing.T) {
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
	got := renderIssue(iss)
	want := strings.Join([]string{
		"<!-- work:footer -->",
		"### Deliverables",
		"- [x] runbook page for the new probe",
		"- [ ] https://github.com/getlantern/lantern-cloud/pull/4412",
		"- [ ] closes https://github.com/getlantern/lantern-cloud/pull/4418",
		"",
		"### Change",
		"- [x] write the probe",
		"",
		"### Deploy",
		"- [ ] announce in #ops[^work-1]",
		"",
		"[^work-1]: thread posted",
		"<!-- /work:footer -->",
	}, "\n")
	assert.Equal(t, want, got, "render mismatch")
}

func TestRenderSmall(t *testing.T) {
	deploy := "<!-- work:footer -->\n### Deploy\n- [ ] roll\n<!-- /work:footer -->"
	for _, tc := range []struct {
		name, got, want string
	}{
		{"empty PR", renderPR(plan.PR{URL: "https://x/pull/1"}, nil), ""},
		{"empty issue", renderIssue(plan.Issue{URL: "https://x/issues/1"}), ""},
		{"only deliverables",
			renderIssue(plan.Issue{Deliverable: []plan.Deliverable{{Text: "runbook"}}}),
			"<!-- work:footer -->\n### Deliverables\n- [ ] runbook\n<!-- /work:footer -->"},
		{"jobs omitted",
			renderPR(plan.PR{Deploy: []plan.Item{{Action: "roll", Jobs: []string{"prod-apply"}}}}, nil),
			deploy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.got)
		})
	}
}

func TestFooterShape(t *testing.T) {
	iss := plan.Issue{
		Deliverable: []plan.Deliverable{{Text: "runbook", Done: true}, {Text: "closes x"}},
		Change:      []plan.Item{{Action: "write the probe"}},
		Deploy:      []plan.Item{{Action: "announce", Confirmation: "thread posted"}},
	}
	got := Parse(renderIssue(iss)).keys()
	want := []string{
		"Deliverables\x00runbook",
		"Deliverables\x00closes x",
		"Change\x00write the probe",
		"Deploy\x00announce",
	}
	assert.Equal(t, want, got, "shape")
}

func TestExtractFooter(t *testing.T) {
	iss := plan.Issue{
		Deliverable: []plan.Deliverable{{Text: "runbook", Done: true}},
		Deploy:      []plan.Item{{Action: "announce", Confirmation: "thread posted"}},
	}
	footer := renderIssue(iss)
	body := "intro\n\n" + footer + "\n\ntrailer"
	got, found, err := Extract(body)
	require.NoError(t, err, "extract")
	assert.True(t, found, "extract found")
	assert.Equal(t, footer, got, "extract")
	_, found, err = Extract("plain body")
	require.NoError(t, err, "no footer")
	assert.False(t, found, "no footer: found")
	for name, bad := range map[string]string{
		"two blocks":    footer + "\n" + footer,
		"no close":      "x\n" + delimOpen + "\n- [ ] a\n",
		"close only":    "x\n" + delimClose + "\n",
		"close first":   delimClose + "\n" + delimOpen + "\n",
		"two opens one": delimOpen + "\n" + delimOpen + "\n" + delimClose,
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := Extract(bad)
			assert.ErrorIs(t, err, ErrMalformed)
		})
	}
}

func TestSpliceFooter(t *testing.T) {
	old := renderIssue(plan.Issue{Deliverable: []plan.Deliverable{{Text: "a"}}})
	updated := renderIssue(plan.Issue{Deliverable: []plan.Deliverable{{Text: "a", Done: true}}})
	before, after := "## Summary\r\nkeep *this*  \n\n", "\n\n<!-- other comment -->\ntail without newline"

	got, err := Splice(before+old+after, updated)
	require.NoError(t, err, "replace")
	assert.Equal(t, before+updated+after, got, "replace")

	got, err = Splice("just text\n", updated)
	require.NoError(t, err, "append")
	assert.Equal(t, "just text\n\n\n"+updated, got, "append")

	got, err = Splice("", updated)
	require.NoError(t, err, "append to empty")
	assert.Equal(t, updated, got, "append to empty")

	got, err = Splice("text\n\n"+old+"\ntrailer", "")
	require.NoError(t, err, "remove")
	assert.Equal(t, "text\ntrailer", got, "remove")

	got, err = Splice("no footer here", "")
	require.NoError(t, err, "remove absent")
	assert.Equal(t, "no footer here", got, "remove absent")

	_, err = Splice(old+old, updated)
	assert.Error(t, err, "splice into malformed body succeeded")
}

func TestFooterInputRules(t *testing.T) {
	bad := []string{
		"two\nlines",
		"carriage\rreturn",
		"has " + delimOpen + " inside",
		"has " + delimClose + " inside",
		"ends with a marker[^1]",
		"ends with a work marker[^work-2]",
	}
	for _, s := range bad {
		iss := plan.Issue{URL: "https://github.com/o/r/issues/1", Deliverable: []plan.Deliverable{{Text: s}}}
		pr := plan.PR{URL: "https://github.com/o/r/pull/2", Change: []plan.Item{{Action: "ok", Confirmation: s}}}
		assert.Error(t, plan.CheckText(s), "CheckText(%q)", s)
		assert.Error(t, IssueChecklist(&iss).Check(nil), "deliverable %q accepted", s)
		assert.Error(t, PRChecklist(&pr).Check(nil), "confirmation %q accepted", s)
		assert.Error(t, PRChecklist(&plan.PR{Deploy: []plan.Item{{Action: s}}}).Check(nil),
			"action %q accepted", s)
		assert.Error(t, PRChecklist(&plan.PR{}).Check([]string{s}), "closes ref %q accepted", s)
	}
	for _, s := range []string{"plain", "mid [^1] marker is fine", "closes https://github.com/o/r/pull/2"} {
		assert.NoError(t, plan.CheckText(s), "CheckText(%q)", s)
	}
	dup := plan.Issue{Deliverable: []plan.Deliverable{{Text: "same"}, {Text: "same", Done: true}}}
	assert.ErrorContains(t, IssueChecklist(&dup).Check(nil), "same",
		"duplicate deliverables accepted")
	both := plan.PR{Change: []plan.Item{{Action: "x"}}, Deploy: []plan.Item{{Action: "x"}}}
	assert.NoError(t, PRChecklist(&both).Check(nil),
		"same text in different sections refused")
	twice := plan.PR{Deploy: []plan.Item{{Action: "x"}, {Action: "x"}}}
	assert.Error(t, PRChecklist(&twice).Check(nil), "duplicate deploy items accepted")
}

func TestCRLFFooters(t *testing.T) {
	iss := plan.Issue{
		Deliverable: []plan.Deliverable{{Text: "runbook", Done: true}},
		Deploy:      []plan.Item{{Action: "announce", Confirmation: "thread posted"}},
	}
	lf := renderIssue(iss)
	crlf := strings.ReplaceAll(lf, "\n", "\r\n")
	assert.Equal(t, Parse(lf), Parse(crlf), "CRLF footer parses differently")
	body := "intro\r\nline\r\n\r\n" + crlf + "\r\n\r\ntail\r\n"
	got, found, err := Extract(body)
	require.NoError(t, err, "extract CRLF")
	assert.True(t, found, "extract CRLF found")
	assert.Equal(t, lf, got, "extract CRLF")
	spliced, err := Splice(body, lf)
	require.NoError(t, err, "splice")
	assert.Equal(t, "intro\r\nline\r\n\r\n"+lf+"\r\n\r\ntail\r\n", spliced,
		"splice changed outside text")
}

func TestSplicedFooterCheck(t *testing.T) {
	good := delimOpen + "\n### Deliverables\n- [ ] a\n" + delimClose
	assert.NoError(t, CheckSpliced("intro", good), "good footer refused")
	// A rendered footer smuggling a second block.
	two := good + "\n" + good
	assert.Error(t, CheckSpliced("intro", two), "two blocks accepted")
}
