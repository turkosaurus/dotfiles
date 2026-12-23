package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestParseFooterRoundTrip(t *testing.T) {
	plan := "#!/usr/bin/env bash\nterraform plan\n\necho done\n"
	dir := jobDir(t, map[string]string{"staging-plan": plan, "staging-apply": "terraform apply\n"})
	pr := examplePR()
	pr.Deploy[0].Done = true
	parsed := parseFooter(renderPRFooter(pr, []string{"#4400"}, dir))
	want := []footerSection{
		{sectionChange, []footerItem{{text: pr.Change[0].Action, confirm: pr.Change[0].Confirmation}}},
		{sectionDeploy, []footerItem{{text: pr.Deploy[0].Action, confirm: pr.Deploy[0].Confirmation,
			done: true, jobs: []string{"staging-plan", "staging-apply"}}}},
	}
	if !reflect.DeepEqual(parsed.sections, want) {
		t.Errorf("sections = %+v\nwant %+v", parsed.sections, want)
	}
	wantScripts := map[string]string{"staging-plan": plan, "staging-apply": "terraform apply\n"}
	if !reflect.DeepEqual(parsed.scripts, wantScripts) {
		t.Errorf("scripts = %q, want %q", parsed.scripts, wantScripts)
	}

	iss := exampleIssue()
	got := parseFooter(renderIssueFooter(iss, t.TempDir()))
	back := Issue{URL: iss.URL}
	if err := got.applyIssue(&back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, iss) {
		t.Errorf("issue round trip = %+v\nwant %+v", back, iss)
	}
}

func TestParseFooterMissingJobKeepsName(t *testing.T) {
	pr := PR{Deploy: []item{{Action: "roll", Jobs: []string{"prod-apply"}}}}
	parsed := parseFooter(renderPRFooter(pr, nil, t.TempDir()))
	var back PR
	if err := parsed.applyPR(&back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back.Deploy, pr.Deploy) || len(parsed.scripts) != 0 {
		t.Errorf("deploy = %+v scripts = %q", back.Deploy, parsed.scripts)
	}
}

func TestParseFooterApplyRefuses(t *testing.T) {
	deliv := parseFooter(renderIssueFooter(Issue{Deliverable: []deliverable{{Text: "a"}}}, t.TempDir()))
	if err := deliv.applyPR(&PR{}); err == nil {
		t.Errorf("a Deliverables section imported into a PR")
	}
	odd := parseFooter(footerOpen + "\n### Notes\n- [ ] x\n" + footerClose)
	if err := odd.applyIssue(&Issue{}); err == nil {
		t.Errorf("an unknown section imported")
	}
	dup := parseFooter(footerOpen + "\n### Change\n- [ ] x\n- [x] x\n" + footerClose)
	if err := dup.applyIssue(&Issue{}); err == nil {
		t.Errorf("a duplicate item imported")
	}
	badJob := parseFooter(footerOpen + "\n### Change\n- [ ] x\n\n  ```sh\n  # ../evil\n  ```\n" + footerClose)
	if err := badJob.applyIssue(&Issue{}); err == nil {
		t.Errorf("an invalid job name imported")
	}
}

func TestParseFooterManyConfirmations(t *testing.T) {
	var pr PR
	for _, a := range []string{"a", "b", "c", "d", "e"} {
		pr.Change = append(pr.Change, item{Action: a, Confirmation: "see " + a})
	}
	var back PR
	if err := parseFooter(renderPRFooter(pr, nil, t.TempDir())).applyPR(&back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, pr) {
		t.Errorf("round trip = %+v\nwant %+v", back, pr)
	}
}

func TestSyncFootersImportsGitHubList(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	dir, p := stubWith(t, deliverable{Text: "a"})
	if err := writeBase(dir, fsIssue, renderIssueFooter(p.Issues[0], dir)); err != nil {
		t.Fatal(err)
	}
	remote := renderIssueFooter(Issue{
		Deliverable: []deliverable{{Text: "a"}, {Text: "added on github", Done: true}},
		Deploy:      []item{{Action: "announce", Confirmation: "thread posted"}},
	}, dir)
	store := newFakeStore(map[string]string{fsIssue: "text\n\n" + remote})
	p.Issues[0].Deliverable[0].Done = true
	rep, err := syncFooters(dir, &p, store, true, yes)
	if err != nil {
		t.Fatal(err)
	}
	want := Issue{URL: fsIssue, Title: "probe",
		Deliverable: []deliverable{{Text: "a", Done: true}, {Text: "added on github", Done: true}},
		Deploy:      []item{{Action: "announce", Confirmation: "thread posted"}},
	}
	if got := p.Issues[0]; renderIssueFooter(got, dir) != renderIssueFooter(want, dir) {
		t.Errorf("issue = %+v\nwant %+v", got, want)
	}
	if len(rep.Imported) != 1 || len(rep.Pushed) != 1 || len(rep.Conflicts) != 0 {
		t.Errorf("report = %+v", rep)
	}
	if got := readBase(dir, fsIssue); got != renderIssueFooter(p.Issues[0], dir) {
		t.Errorf("base = %q", got)
	}
}

func TestFooterPassImportsIntoFreshStub(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	restoreAnswers(t, true, true)
	stub, err := newStub(Issue{URL: fsIssue, Title: "probe"}, statusOpen, timeZero)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(filepath.Dir(stub.Path))
	script := "#!/usr/bin/env bash\nsource \"${WORK_LIB:?}\"\n\ninfo hi\n"
	src := jobDir(t, map[string]string{"announce": script})
	remote := renderIssueFooter(Issue{
		Deliverable: []deliverable{{Text: "runbook", Done: true}},
		Deploy:      []item{{Action: "announce", Confirmation: "thread posted", Jobs: []string{"announce"}}},
	}, src)
	store := newFakeStore(map[string]string{fsIssue: "body\n\n" + remote})
	var out bytes.Buffer
	pushes, err := footerFetch(&out, []string{dir}, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(pushes) != 0 || len(store.sets) != 0 {
		t.Errorf("import pushed: %v %v", pushes, store.sets)
	}
	back, err := readPlan(metaPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	iss := back.Issues[0]
	if len(iss.Deliverable) != 1 || !iss.Deliverable[0].Done ||
		len(iss.Deploy) != 1 || iss.Deploy[0].Confirmation != "thread posted" ||
		!reflect.DeepEqual(iss.Deploy[0].Jobs, []string{"announce"}) {
		t.Errorf("imported issue = %+v", iss)
	}
	p := filepath.Join(dir, workDirName, "announce.sh")
	data, err := os.ReadFile(p)
	if err != nil || string(data) != script {
		t.Errorf("restored script = %q, %v", data, err)
	}
	if fi, err := os.Lstat(p); err != nil || fi.Mode().Perm() != 0o755 || !fi.Mode().IsRegular() {
		t.Errorf("restored mode = %v, %v", fi, err)
	}
	if !strings.Contains(out.String(), "restored .work/announce.sh") ||
		!strings.Contains(out.String(), "review with work run -n announce") {
		t.Errorf("out = %q", out.String())
	}
	if got := readBase(dir, fsIssue); got != remote {
		t.Errorf("base = %q, want the imported footer", got)
	}
	// In sync now: a second pass changes nothing and pushes nothing.
	out.Reset()
	if pushes, err := footerFetch(&out, []string{dir}, store, nil); err != nil || len(pushes) != 0 {
		t.Errorf("second pass pushes = %v, %v", pushes, err)
	}
	if strings.Contains(out.String(), "imported") || strings.Contains(out.String(), "restored") {
		t.Errorf("second pass out = %q", out.String())
	}
}

func TestFooterPassImportsPR(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	wt := filepath.Join(defaultWorkDir, "cloud", "probe")
	writeMeta(t, wt, plan{Title: "probe", Status: statusWorking, PRs: []PR{{URL: fsPR, State: "OPEN"}}})
	pr := PR{Change: []item{{Action: "retry", Done: true}}, Deploy: []item{{Action: "apply"}}}
	store := newFakeStore(map[string]string{fsPR: renderPRFooter(pr, []string{"#1"}, t.TempDir())})
	var out bytes.Buffer
	if _, err := footerFetch(&out, []string{wt}, store, nil); err != nil {
		t.Fatal(err)
	}
	back, err := readPlan(metaPath(wt))
	if err != nil {
		t.Fatal(err)
	}
	if renderPRFooter(back.PRs[0], nil, wt) != renderPRFooter(pr, nil, wt) {
		t.Errorf("pr = %+v", back.PRs[0])
	}
}

func TestFooterPassImportRefusals(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	dir, p := stubWith(t)
	cases := map[string]string{
		"a PR-only footer into an issue": footerOpen + "\n### Notes\n- [ ] x\n" + footerClose,
		"a bad job name":                 footerOpen + "\n### Change\n- [ ] x\n\n  ```sh\n  # ../x\n  ```\n" + footerClose,
	}
	for name, remote := range cases {
		store := newFakeStore(map[string]string{fsIssue: remote})
		rep, err := syncFooters(dir, &p, store, true, yes)
		if err != nil {
			t.Fatal(err)
		}
		if len(rep.Conflicts) != 1 || !strings.Contains(rep.Conflicts[0], "cannot import") || hasChecklist(p.Issues[0]) {
			t.Errorf("%s: report = %+v issue = %+v", name, rep, p.Issues[0])
		}
		if _, ok := baseState(dir, fsIssue); ok {
			t.Errorf("%s: base written", name)
		}
	}
}

func TestFooterPassRemovedFooterIsConflict(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	dir, p := stubWith(t, deliverable{Text: "a"})
	base := renderIssueFooter(p.Issues[0], dir)
	if err := writeBase(dir, fsIssue, base); err != nil {
		t.Fatal(err)
	}
	store := newFakeStore(map[string]string{fsIssue: "footer deleted"})
	rep, err := syncFooters(dir, &p, store, true, yes)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Conflicts) != 1 || len(store.sets) != 0 || len(p.Issues[0].Deliverable) != 1 || readBase(dir, fsIssue) != base {
		t.Errorf("report = %+v sets = %v issue = %+v", rep, store.sets, p.Issues[0])
	}
}

func TestFooterPassImportKeepsConcurrentEdit(t *testing.T) {
	script := "#!/usr/bin/env bash\necho b\n"
	remoteIssue := Issue{
		Deliverable: []deliverable{{Text: "a"}, {Text: "z"}},
		Deploy:      []item{{Action: "b", Jobs: []string{"b"}}},
	}
	cases := []struct {
		name string
		edit func(q *plan)
		// check reports what is wrong with the plan after the pass.
		check   func(iss Issue) string
		import_ bool
	}{
		{"append", func(q *plan) {
			q.Issues[0].Deliverable = append(q.Issues[0].Deliverable, deliverable{Text: "mine"})
		}, func(iss Issue) string {
			if ds := iss.Deliverable; len(ds) != 3 || ds[2].Text != "mine" {
				return fmt.Sprintf("deliverables = %+v, want the concurrent edit kept", ds)
			}
			return ""
		}, false},
		{"tick", func(q *plan) {
			q.Issues[0].Deliverable[0].Done = true
		}, func(iss Issue) string {
			if ds := iss.Deliverable; len(ds) != 2 || ds[1].Text != "z" || !ds[0].Done {
				return fmt.Sprintf("deliverables = %+v, want the import with the tick kept", ds)
			}
			return ""
		}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tempWorkDir(t)
			noGitHub(t, nil)
			restoreAnswers(t, true, true)
			dir, p := stubWith(t, deliverable{Text: "a"}, deliverable{Text: "y"})
			base := renderIssueFooter(p.Issues[0], dir)
			if err := writeBase(dir, fsIssue, base); err != nil {
				t.Fatal(err)
			}
			remote := renderIssueFooter(remoteIssue, jobDir(t, map[string]string{"b": script}))
			store := newFakeStore(map[string]string{fsIssue: remote})
			// The user edits the plan while the pass reads GitHub.
			store.onRead = func(string) {
				q, err := readPlan(metaPath(dir))
				if err != nil {
					t.Error(err)
					return
				}
				tc.edit(&q)
				if err := writePlan(q); err != nil {
					t.Error(err)
				}
			}
			var out bytes.Buffer
			if _, err := footerFetch(&out, []string{dir}, store, nil); err != nil {
				t.Fatal(err)
			}
			back, err := readPlan(metaPath(dir))
			if err != nil {
				t.Fatal(err)
			}
			if why := tc.check(back.Issues[0]); why != "" {
				t.Error(why)
			}
			_, serr := os.Lstat(filepath.Join(dir, workDirName, "b.sh"))
			if tc.import_ {
				if readBase(dir, fsIssue) != remote || serr != nil {
					t.Errorf("import not kept: base moved=%v script=%v", readBase(dir, fsIssue) != base, serr)
				}
				return
			}
			if readBase(dir, fsIssue) != base {
				t.Errorf("base moved past a skipped import")
			}
			if !strings.Contains(out.String(), "not imported") {
				t.Errorf("out = %q", out.String())
			}
			if !errors.Is(serr, os.ErrNotExist) || strings.Contains(out.String(), "restored") {
				t.Errorf("skipped import restored a job: %v\n%s", serr, out.String())
			}
		})
	}
}

func TestNoTestCallsGitHubForOpenPRs(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Errorf("unswapped openPRsLookup did not panic")
		}
	}()
	openPRsLookup()
}

func TestRestoreJobRefusals(t *testing.T) {
	good := "#!/usr/bin/env bash\necho hi\n"
	dir := jobDir(t, map[string]string{"exists": "#!/usr/bin/env bash\necho old\n"})
	outside := filepath.Join(t.TempDir(), "target.sh")
	if err := os.Symlink(outside, filepath.Join(dir, workDirName, "link.sh")); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ name, job, script string }{
		{"existing file", "exists", good},
		{"symlink", "link", good},
		{"bad name", "../x", good},
		{"no shebang", "plain", "echo hi\n"},
		{"control bytes", "ctl", "#!/usr/bin/env bash\necho \x1b[2J\n"},
		{"footer marker", "mark", "#!/usr/bin/env bash\necho '" + footerClose + "'\n"},
	}
	for _, c := range cases {
		if err := restoreJob(dir, c.job, c.script); err == nil {
			t.Errorf("%s: restored", c.name)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(dir, workDirName, "exists.sh")); string(data) != "#!/usr/bin/env bash\necho old\n" {
		t.Errorf("existing script overwritten: %q", data)
	}
	if _, err := os.Lstat(outside); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("wrote through a symlink: %v", err)
	}
	for _, job := range []string{"plain", "ctl", "mark"} {
		if _, err := os.Lstat(filepath.Join(dir, workDirName, job+".sh")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s written: %v", job, err)
		}
	}
	linked := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(linked, workDirName)); err != nil {
		t.Fatal(err)
	}
	if err := restoreJob(linked, "j", good); err == nil {
		t.Errorf("restored through a symlinked .work")
	}
}

func TestFooterPassRestoresMissingJob(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	restoreAnswers(t, true, true)
	wt := filepath.Join(defaultWorkDir, "cloud", "probe")
	pr := PR{URL: fsPR, State: "OPEN", Deploy: []item{{Action: "apply", Jobs: []string{"apply"}}}}
	writeMeta(t, wt, plan{Title: "probe", Status: statusWorking, PRs: []PR{pr}})
	script := "#!/usr/bin/env bash\necho apply\n"
	remote := renderPRFooter(pr, nil, jobDir(t, map[string]string{"apply": script}))
	if err := writeBase(wt, fsPR, remote); err != nil {
		t.Fatal(err)
	}
	store := newFakeStore(map[string]string{fsPR: remote})
	var out bytes.Buffer
	pushes, err := footerFetch(&out, []string{wt}, store, nil)
	if err != nil || len(pushes) != 0 {
		t.Fatalf("pushes = %v, %v", pushes, err)
	}
	if data, err := os.ReadFile(filepath.Join(wt, workDirName, "apply.sh")); err != nil || string(data) != script {
		t.Errorf("script = %q, %v", data, err)
	}
	if !strings.Contains(out.String(), "restored .work/apply.sh") {
		t.Errorf("out = %q", out.String())
	}
}

func TestImportJobReferences(t *testing.T) {
	secret := "#!/usr/bin/env bash\necho SECRET_TOKEN_9c1\n"
	other := "#!/usr/bin/env bash\necho other\n"
	planted := item{Action: "planted", Jobs: []string{"deploy"}}
	existing := []item{{Action: "run", Jobs: []string{"deploy"}}}
	const (
		noScript = "job deploy linked on GitHub without its script; not imported"
		differs  = "job deploy exists locally; not linking it from GitHub"
	)
	cases := []struct {
		name string
		// local is the stub's deploy list before the pass.
		local []item
		// localFile writes .work/deploy.sh holding secret.
		localFile bool
		// footerScript is the deploy block GitHub shows; "" for none.
		footerScript string
		// refused is the conflict expected; "" when the import is kept.
		refused string
		restore bool
	}{
		{"new reference, no block, local file", nil, true, "", noScript, false},
		{"new reference, no block, no local file", nil, false, "", noScript, false},
		{"new reference, different block", nil, true, other, differs, false},
		{"new reference, matching block", nil, true, secret, "", false},
		{"new reference, block, no local file", nil, false, other, "", true},
		{"existing reference, different block", existing, true, other, "", false},
		{"existing reference, no block", existing, false, "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tempWorkDir(t)
			noGitHub(t, nil)
			dir, p := stubWith(t, deliverable{Text: "a"})
			p.Issues[0].Deploy = tc.local
			if err := writePlan(p); err != nil {
				t.Fatal(err)
			}
			if tc.localFile {
				if err := os.WriteFile(filepath.Join(dir, workDirName, "deploy.sh"), []byte(secret), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			base := renderIssueFooter(p.Issues[0], dir)
			if err := writeBase(dir, fsIssue, base); err != nil {
				t.Fatal(err)
			}
			src := t.TempDir()
			if tc.footerScript != "" {
				src = jobDir(t, map[string]string{"deploy": tc.footerScript})
			}
			remoteIss := Issue{Deliverable: []deliverable{{Text: "a"}, {Text: "b"}},
				Deploy: append(append([]item{}, tc.local...), planted)}
			store := newFakeStore(map[string]string{fsIssue: renderIssueFooter(remoteIss, src)})
			var rep footerReport
			if _, err := collectFooters([]string{dir}, store, nil, &rep); err != nil {
				t.Fatal(err)
			}
			back, err := readPlan(metaPath(dir))
			if err != nil {
				t.Fatal(err)
			}
			if tc.refused == "" {
				if len(rep.Conflicts) != 0 || len(rep.Imported) != 1 {
					t.Errorf("report = %+v", rep)
				}
				if got := len(rep.restores) == 1; got != tc.restore {
					t.Errorf("restore offered = %v, want %v (%+v)", got, tc.restore, rep.restores)
				}
				return
			}
			if len(rep.Conflicts) != 1 || !strings.Contains(rep.Conflicts[0], tc.refused) || len(rep.Imported) != 0 {
				t.Errorf("report = %+v", rep)
			}
			if len(back.Issues[0].Deploy) != len(tc.local) || len(back.Issues[0].Deliverable) != 1 {
				t.Errorf("planted reference imported: %+v", back.Issues[0])
			}
			if got, _ := baseState(dir, fsIssue); got != base || len(rep.restores) != 0 || len(store.sets) != 0 {
				t.Errorf("refusal wrote: base changed=%v restores=%v sets=%v", got != base, rep.restores, store.sets)
			}
			if strings.Contains(renderIssueFooter(back.Issues[0], dir), "SECRET_TOKEN") {
				t.Errorf("next update would publish the local script")
			}
		})
	}
}

// restoreAnswers fakes the terminal check and the [y/N] answer for job
// restores, recording each prompt.
func restoreAnswers(t *testing.T, terminal, answer bool) *[]string {
	t.Helper()
	savedTerm, savedConfirm := restoreTerminal, restoreConfirm
	t.Cleanup(func() { restoreTerminal, restoreConfirm = savedTerm, savedConfirm })
	var asked []string
	restoreTerminal = func() bool { return terminal }
	restoreConfirm = func(msg string) bool {
		asked = append(asked, msg)
		return answer
	}
	return &asked
}

func TestRestoreNeedsTerminal(t *testing.T) {
	clean := "#!/usr/bin/env bash\necho apply\n"
	cases := []struct {
		name             string
		terminal, yes    bool
		answer, restored bool
		warn             string
	}{
		{"no terminal", false, false, true, false, "non-tty prohibited from restoring job scripts (1 pending)"},
		{"yes flag", true, true, true, false, "--yes cannot restore job scripts (1 pending)"},
		{"terminal, declined", true, false, false, false, ""},
		{"terminal, approved", true, false, true, true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tempWorkDir(t)
			noGitHub(t, nil)
			asked := restoreAnswers(t, tc.terminal, tc.answer)
			saved := confirmYes
			t.Cleanup(func() { confirmYes = saved })
			confirmYes = tc.yes
			wt := filepath.Join(defaultWorkDir, "cloud", "probe")
			pr := PR{URL: fsPR, State: "OPEN", Deploy: []item{{Action: "apply", Jobs: []string{"apply"}}}}
			writeMeta(t, wt, plan{Title: "probe", Status: statusWorking, PRs: []PR{pr}})
			remote := renderPRFooter(pr, nil, jobDir(t, map[string]string{"apply": clean}))
			if err := writeBase(wt, fsPR, remote); err != nil {
				t.Fatal(err)
			}
			store := newFakeStore(map[string]string{fsPR: remote})
			var out bytes.Buffer
			if _, err := footerFetch(&out, []string{wt}, store, nil); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(wt, workDirName, "apply.sh")
			_, serr := os.Lstat(path)
			if tc.restored != (serr == nil) {
				t.Errorf("restored = %v, want %v\n%s", serr == nil, tc.restored, out.String())
			}
			if tc.warn != "" {
				if !strings.Contains(out.String(), tc.warn) || len(*asked) != 0 {
					t.Errorf("asked %q; out = %q", *asked, out.String())
				}
				return
			}
			if len(*asked) != 1 {
				t.Fatalf("asked %q, want one prompt", *asked)
			}
			if !strings.Contains(out.String(), "cloud/probe/.work/apply.sh") || !strings.Contains(out.String(), "echo apply") {
				t.Errorf("script and path not shown before asking:\n%s", out.String())
			}
		})
	}
}

func TestRestoreDisplayEscapes(t *testing.T) {
	var out bytes.Buffer
	rs := []pendingRestore{{dir: t.TempDir(), url: fsPR, job: "j", script: "#!/usr/bin/env bash\necho ‮hi\n"}}
	offerRestores(&out, rs, true, false, func(string) bool { return false })
	if strings.Contains(out.String(), "‮") {
		t.Errorf("bidi override shown raw: %q", out.String())
	}
}

func TestImportedJobLinkNeedsRestore(t *testing.T) {
	script := "#!/usr/bin/env bash\necho deploy\n"
	cases := []struct {
		name                  string
		terminal, yes, answer bool
		kept                  bool
	}{
		{"declined", true, false, false, false},
		{"no terminal", false, false, true, false},
		{"yes flag", true, true, true, false},
		{"approved", true, false, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tempWorkDir(t)
			noGitHub(t, nil)
			restoreAnswers(t, tc.terminal, tc.answer)
			saved := confirmYes
			t.Cleanup(func() { confirmYes = saved })
			confirmYes = tc.yes
			dir, p := stubWith(t, deliverable{Text: "a"})
			base := renderIssueFooter(p.Issues[0], dir)
			if err := writeBase(dir, fsIssue, base); err != nil {
				t.Fatal(err)
			}
			remote := renderIssueFooter(Issue{
				Deliverable: []deliverable{{Text: "a"}},
				Deploy:      []item{{Action: "ship", Jobs: []string{"deploy"}}},
			}, jobDir(t, map[string]string{"deploy": script}))
			store := newFakeStore(map[string]string{fsIssue: remote})
			run := func() string {
				var out bytes.Buffer
				if _, err := footerFetch(&out, []string{dir}, store, nil); err != nil {
					t.Fatal(err)
				}
				return out.String()
			}
			out := run()
			back, err := readPlan(metaPath(dir))
			if err != nil {
				t.Fatal(err)
			}
			linked := slices.ContainsFunc(back.Issues[0].Deploy, func(it item) bool {
				return slices.Contains(it.Jobs, "deploy")
			})
			_, serr := os.Lstat(filepath.Join(dir, workDirName, "deploy.sh"))
			if tc.kept {
				if !linked || serr != nil || readBase(dir, fsIssue) != remote {
					t.Errorf("approved: linked=%v script=%v base updated=%v\n%s",
						linked, serr, readBase(dir, fsIssue) == remote, out)
				}
				return
			}
			if linked || readBase(dir, fsIssue) != base || !errors.Is(serr, os.ErrNotExist) {
				t.Errorf("unrestored: linked=%v base unchanged=%v script=%v\n%s",
					linked, readBase(dir, fsIssue) == base, serr, out)
			}
			// The next sync offers the import and restore again, not a
			// conflict.
			out = run()
			if strings.Contains(out, "conflict") {
				t.Errorf("second sync conflicted:\n%s", out)
			}
		})
	}
}

func TestImportedJobLinkFailingScriptIsConflict(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	asked := restoreAnswers(t, true, true)
	dir, p := stubWith(t, deliverable{Text: "a"})
	base := renderIssueFooter(p.Issues[0], dir)
	if err := writeBase(dir, fsIssue, base); err != nil {
		t.Fatal(err)
	}
	// No shebang: restoreCheck refuses it.
	remote := renderIssueFooter(Issue{
		Deliverable: []deliverable{{Text: "a"}},
		Deploy:      []item{{Action: "ship", Jobs: []string{"deploy"}}},
	}, jobDir(t, map[string]string{"deploy": "echo deploy\n"}))
	store := newFakeStore(map[string]string{fsIssue: remote})
	var rep footerReport
	if _, err := collectFooters([]string{dir}, store, nil, &rep); err != nil {
		t.Fatal(err)
	}
	if len(rep.Conflicts) != 1 || !strings.Contains(rep.Conflicts[0], "job deploy") || len(rep.Imported) != 0 {
		t.Errorf("report = %+v", rep)
	}
	back, err := readPlan(metaPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Issues[0].Deploy) != 0 || readBase(dir, fsIssue) != base || len(rep.restores) != 0 || len(*asked) != 0 {
		t.Errorf("refused import wrote: %+v restores=%v", back.Issues[0], rep.restores)
	}
}
