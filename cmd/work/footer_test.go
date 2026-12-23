package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// jobDir writes .work/<name>.sh files into a temp dir and returns it.
func jobDir(t *testing.T, jobs map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, workDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range jobs {
		if err := os.WriteFile(filepath.Join(dir, workDirName, name+".sh"), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func examplePR() PR {
	return PR{
		URL: "https://github.com/getlantern/lantern-cloud/pull/4418",
		Change: []item{{
			Action:       "retry probe three times before failing",
			Confirmation: "unit test covers the retry path",
		}},
		Deploy: []item{{
			Action:       "apply terraform to staging",
			Confirmation: "curl staging/health returns 419",
			Jobs:         []string{"staging-plan", "staging-apply"},
		}},
	}
}

func exampleIssue() Issue {
	return Issue{
		URL: "https://github.com/getlantern/engineering/issues/4400",
		Deliverable: []deliverable{
			{Text: "runbook page for the new probe", Done: true},
			{Text: "https://github.com/getlantern/lantern-cloud/pull/4412"},
			{Text: "closes https://github.com/getlantern/lantern-cloud/pull/4418"},
		},
		Change: []item{{Action: "write the probe", Done: true}},
		Deploy: []item{{Action: "announce in #ops", Confirmation: "thread posted"}},
	}
}

func TestRenderPRFooterGolden(t *testing.T) {
	dir := jobDir(t, map[string]string{
		"staging-plan":  "#!/usr/bin/env bash\nterraform plan\n\necho done\n",
		"staging-apply": "terraform apply\n",
	})
	got := renderPRFooter(examplePR(), []string{"#4400"}, dir)
	want := strings.Join([]string{
		"<!-- work:footer -->",
		"### Change",
		"- [ ] retry probe three times before failing[^work-1]",
		"",
		"### Deploy",
		"- [ ] apply terraform to staging[^work-2]",
		"",
		"  ```sh",
		"  # staging-plan",
		"  #!/usr/bin/env bash",
		"  terraform plan",
		"",
		"  echo done",
		"  ```",
		"",
		"  ```sh",
		"  # staging-apply",
		"  terraform apply",
		"  ```",
		"",
		"Closes #4400",
		"",
		"[^work-1]: unit test covers the retry path",
		"[^work-2]: curl staging/health returns 419",
		"<!-- /work:footer -->",
	}, "\n")
	if got != want {
		t.Errorf("render mismatch\n got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRenderIssueFooterGolden(t *testing.T) {
	got := renderIssueFooter(exampleIssue(), t.TempDir())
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
	if got != want {
		t.Errorf("render mismatch\n got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRenderIssueOnlyDeliverables(t *testing.T) {
	iss := Issue{Deliverable: []deliverable{{Text: "runbook"}}}
	want := "<!-- work:footer -->\n### Deliverables\n- [ ] runbook\n<!-- /work:footer -->"
	if got := renderIssueFooter(iss, t.TempDir()); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRenderEmpty(t *testing.T) {
	if got := renderPRFooter(PR{URL: "https://x/pull/1"}, nil, t.TempDir()); got != "" {
		t.Errorf("empty PR rendered %q", got)
	}
	if got := renderIssueFooter(Issue{URL: "https://x/issues/1"}, t.TempDir()); got != "" {
		t.Errorf("empty issue rendered %q", got)
	}
}

func TestRenderMissingJob(t *testing.T) {
	pr := PR{Deploy: []item{{Action: "roll", Jobs: []string{"prod-apply"}}}}
	got := renderPRFooter(pr, nil, t.TempDir())
	want := "- [ ] roll\n\n  missing: .work/prod-apply.sh\n<!-- /work:footer -->"
	if !strings.HasSuffix(got, want) {
		t.Errorf("got:\n%s\nwant suffix:\n%s", got, want)
	}
}

func TestRenderJobWithFence(t *testing.T) {
	dir := jobDir(t, map[string]string{"doc": "cat <<'EOF'\n```\nEOF\n"})
	pr := PR{Deploy: []item{{Action: "doc", Jobs: []string{"doc"}}}}
	got := renderPRFooter(pr, nil, dir)
	if !strings.Contains(got, "  ````sh\n") || !strings.Contains(got, "\n  ````\n") {
		t.Errorf("fence not lengthened past the job's backticks:\n%s", got)
	}
}

// issueChecks builds the checkState an issue's done flags should parse to.
func issueChecks(iss Issue) checkState {
	cs := checkState{}
	for _, d := range iss.Deliverable {
		cs["Deliverables\x00"+d.Text] = d.Done
	}
	for _, it := range iss.Change {
		cs["Change\x00"+it.Action] = it.Done
	}
	for _, it := range iss.Deploy {
		cs["Deploy\x00"+it.Action] = it.Done
	}
	return cs
}

func TestParseChecksRoundTrip(t *testing.T) {
	iss := exampleIssue()
	if got := parseChecks(renderIssueFooter(iss, t.TempDir())); !reflect.DeepEqual(got, issueChecks(iss)) {
		t.Errorf("issue checks = %v, want %v", got, issueChecks(iss))
	}
	pr := examplePR()
	pr.Deploy[0].Done = true
	dir := jobDir(t, map[string]string{"staging-plan": "- [ ] not an item\n", "staging-apply": "x\n"})
	want := checkState{
		"Change\x00retry probe three times before failing": false,
		"Deploy\x00apply terraform to staging":             true,
	}
	if got := parseChecks(renderPRFooter(pr, []string{"#1"}, dir)); !reflect.DeepEqual(got, want) {
		t.Errorf("pr checks = %v, want %v", got, want)
	}
}

func TestFooterShape(t *testing.T) {
	got := footerShape(renderIssueFooter(exampleIssue(), t.TempDir()))
	want := []string{
		"Deliverables\x00runbook page for the new probe",
		"Deliverables\x00https://github.com/getlantern/lantern-cloud/pull/4412",
		"Deliverables\x00closes https://github.com/getlantern/lantern-cloud/pull/4418",
		"Change\x00write the probe",
		"Deploy\x00announce in #ops",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("shape = %q, want %q", got, want)
	}
}

func TestExtractFooter(t *testing.T) {
	footer := renderIssueFooter(exampleIssue(), t.TempDir())
	body := "intro\n\n" + footer + "\n\ntrailer"
	got, found, err := extractFooter(body)
	if err != nil || !found || got != footer {
		t.Errorf("extract = %q, %v, %v", got, found, err)
	}
	if _, found, err := extractFooter("plain body"); err != nil || found {
		t.Errorf("no footer: found=%v err=%v", found, err)
	}
	for name, bad := range map[string]string{
		"two blocks":    footer + "\n" + footer,
		"no close":      "x\n" + footerOpen + "\n- [ ] a\n",
		"close only":    "x\n" + footerClose + "\n",
		"close first":   footerClose + "\n" + footerOpen + "\n",
		"two opens one": footerOpen + "\n" + footerOpen + "\n" + footerClose,
	} {
		if _, _, err := extractFooter(bad); err == nil || !strings.Contains(err.Error(), "malformed footer") {
			t.Errorf("%s: err = %v, want malformed footer", name, err)
		}
	}
}

func TestSpliceFooter(t *testing.T) {
	old := renderIssueFooter(Issue{Deliverable: []deliverable{{Text: "a"}}}, t.TempDir())
	updated := renderIssueFooter(Issue{Deliverable: []deliverable{{Text: "a", Done: true}}}, t.TempDir())
	before, after := "## Summary\r\nkeep *this*  \n\n", "\n\n<!-- other comment -->\ntail without newline"

	got, err := spliceFooter(before+old+after, updated)
	if err != nil || got != before+updated+after {
		t.Errorf("replace: %q, %v", got, err)
	}

	got, err = spliceFooter("just text\n", updated)
	if err != nil || got != "just text\n\n\n"+updated {
		t.Errorf("append: %q, %v", got, err)
	}

	got, err = spliceFooter("", updated)
	if err != nil || got != updated {
		t.Errorf("append to empty: %q, %v", got, err)
	}

	got, err = spliceFooter("text\n\n"+old+"\ntrailer", "")
	if err != nil || got != "text\ntrailer" {
		t.Errorf("remove: %q, %v", got, err)
	}

	got, err = spliceFooter("no footer here", "")
	if err != nil || got != "no footer here" {
		t.Errorf("remove absent: %q, %v", got, err)
	}

	if _, err := spliceFooter(old+old, updated); err == nil {
		t.Errorf("splice into malformed body succeeded")
	}
}

func TestFooterInputRules(t *testing.T) {
	bad := []string{
		"two\nlines",
		"carriage\rreturn",
		"has " + footerOpen + " inside",
		"has " + footerClose + " inside",
		"ends with a marker[^1]",
		"ends with a work marker[^work-2]",
	}
	for _, s := range bad {
		if err := footerTextError(s); err == nil {
			t.Errorf("footerTextError(%q) = nil", s)
		}
		iss := Issue{URL: "https://github.com/o/r/issues/1", Deliverable: []deliverable{{Text: s}}}
		if err := issueFooterError(iss); err == nil {
			t.Errorf("deliverable %q accepted", s)
		}
		pr := PR{URL: "https://github.com/o/r/pull/2", Change: []item{{Action: "ok", Confirmation: s}}}
		if err := prFooterError(pr, nil); err == nil {
			t.Errorf("confirmation %q accepted", s)
		}
		if err := prFooterError(PR{Deploy: []item{{Action: s}}}, nil); err == nil {
			t.Errorf("action %q accepted", s)
		}
		if err := prFooterError(PR{}, []string{s}); err == nil {
			t.Errorf("closes ref %q accepted", s)
		}
	}
	for _, s := range []string{"plain", "mid [^1] marker is fine", "closes https://github.com/o/r/pull/2"} {
		if err := footerTextError(s); err != nil {
			t.Errorf("footerTextError(%q) = %v", s, err)
		}
	}
	dup := Issue{Deliverable: []deliverable{{Text: "same"}, {Text: "same", Done: true}}}
	if err := issueFooterError(dup); err == nil || !strings.Contains(err.Error(), "same") {
		t.Errorf("duplicate deliverables accepted: %v", err)
	}
	if err := prFooterError(PR{Change: []item{{Action: "x"}}, Deploy: []item{{Action: "x"}}}, nil); err != nil {
		t.Errorf("same text in different sections refused: %v", err)
	}
	if err := prFooterError(PR{Deploy: []item{{Action: "x"}, {Action: "x"}}}, nil); err == nil {
		t.Errorf("duplicate deploy items accepted")
	}
}

func TestValidatePlanFooterRules(t *testing.T) {
	tempWorkDir(t)
	ok := plan{Status: statusOpen, Issues: []Issue{{URL: "https://github.com/o/r/issues/1"}}}
	dir, err := stubDir(ok.Issues[0].URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := validatePlan(dir, ok); err != nil {
		t.Fatalf("valid plan refused: %v", err)
	}
	withDeliverable := ok
	withDeliverable.Issues = []Issue{{URL: ok.Issues[0].URL, Deliverable: []deliverable{{Text: "a\nb"}}}}
	if err := validatePlan(dir, withDeliverable); err == nil || !strings.Contains(err.Error(), "more than one line") {
		t.Errorf("multi-line deliverable accepted")
	}
	withPR := ok
	withPR.PRs = []PR{{URL: "https://github.com/o/r/pull/2", Change: []item{{Action: "x"}, {Action: "x"}}}}
	if err := validatePlan(dir, withPR); err == nil {
		t.Errorf("duplicate change items accepted")
	}
}

func TestUnterminatedFenceMalformed(t *testing.T) {
	footer := footerOpen + "\n### Deploy\n- [ ] roll\n\n  ```sh\n  echo\n\n- [x] hidden\n" + footerClose
	if _, _, err := extractFooter(footer); err == nil || !strings.Contains(err.Error(), "malformed footer") {
		t.Errorf("err = %v, want malformed footer", err)
	}
}

func TestCRLFFooters(t *testing.T) {
	lf := renderIssueFooter(exampleIssue(), t.TempDir())
	crlf := strings.ReplaceAll(lf, "\n", "\r\n")
	if !reflect.DeepEqual(parseChecks(crlf), parseChecks(lf)) || !reflect.DeepEqual(footerShape(crlf), footerShape(lf)) {
		t.Errorf("CRLF footer parses differently")
	}
	body := "intro\r\nline\r\n\r\n" + crlf + "\r\n\r\ntail\r\n"
	got, found, err := extractFooter(body)
	if err != nil || !found || got != lf {
		t.Errorf("extract CRLF = %q, %v, %v", got, found, err)
	}
	spliced, err := spliceFooter(body, lf)
	if err != nil || spliced != "intro\r\nline\r\n\r\n"+lf+"\r\n\r\ntail\r\n" {
		t.Errorf("splice changed outside text: %q, %v", spliced, err)
	}
}
