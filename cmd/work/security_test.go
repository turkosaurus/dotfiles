package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// --- 1: job names and job scripts ---

func TestMetaPutRejectsJobPath(t *testing.T) {
	tempWorkDir(t)
	dir, _ := stubWith(t)
	for _, job := range []string{"../x", "a/b", ".", "..", ""} {
		payload := `{"title":"probe","status":"working","issue":[{"url":"` + fsIssue +
			`","change":[{"action":"retry","jobs":["` + job + `"]}]}]}`
		var out bytes.Buffer
		if err := metaPut(dir, strings.NewReader(payload), &out); err == nil {
			t.Errorf("job %q accepted:\n%s", job, out.String())
		}
	}
}

func TestFooterRefusesSymlinkedJob(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	dir, p := stubWith(t)
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("TOKEN=hunter2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(dir, workDirName, "leak.sh")); err != nil {
		t.Fatal(err)
	}
	p.Issues[0].Change = []item{{Action: "deploy", Jobs: []string{"leak"}}}
	store := newFakeStore(map[string]string{fsIssue: ""})
	rep, err := syncFooters(dir, &p, store, true, yes)
	if err != nil {
		t.Fatal(err)
	}
	if len(store.sets) != 0 || len(rep.Conflicts) != 1 || !strings.Contains(rep.Conflicts[0], "cannot render footer") {
		t.Errorf("sets=%v report=%+v", store.sets, rep)
	}
	if got := renderIssueFooter(p.Issues[0], dir); strings.Contains(got, "hunter2") {
		t.Errorf("symlink target rendered:\n%s", got)
	}
}

func TestFooterRendersNormalJob(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	dir, p := stubWith(t)
	if err := os.WriteFile(filepath.Join(dir, workDirName, "roll.sh"), []byte("#!/usr/bin/env bash\necho roll\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	p.Issues[0].Change = []item{{Action: "deploy", Jobs: []string{"roll"}}}
	store := newFakeStore(map[string]string{fsIssue: ""})
	if _, err := syncFooters(dir, &p, store, true, yes); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(store.bodies[fsIssue], "  echo roll") {
		t.Errorf("job not rendered:\n%s", store.bodies[fsIssue])
	}
}

// --- 2: terminal escaping ---

func TestPushSummaryEscapesRemote(t *testing.T) {
	remote := footerOpen + "\n### Deliverables\n- [ ] a\x1b[2J\r\u202eevil\n" + footerClose
	s := pushSummary([]pendingPush{{url: fsIssue, remote: remote, footer: footerOpen + "\n" + footerClose}})
	for _, raw := range []string{"\x1b", "\r", "\u202e"} {
		if strings.Contains(s, raw) {
			t.Errorf("summary holds raw %q:\n%s", raw, s)
		}
	}
	for _, esc := range []string{`\x{1b}`, `\x{0d}`, `\u{202e}`} {
		if !strings.Contains(s, esc) {
			t.Errorf("summary lacks %s:\n%s", esc, s)
		}
	}
}

func TestFooterReportEscapes(t *testing.T) {
	var out bytes.Buffer
	printFooterReport(&out, footerReport{
		Conflicts: []string{fsIssue + ": x\x1b]0;title\x07\r\u202e"},
		Pulled:    []string{"a\x1bb"},
	})
	for _, raw := range []string{"\x1b", "\r", "\u202e", "\x07"} {
		if strings.Contains(out.String(), raw) {
			t.Errorf("report holds raw %q: %q", raw, out.String())
		}
	}
	if !strings.Contains(out.String(), `\u{202e}`) || !strings.Contains(out.String(), `\x{07}`) {
		t.Errorf("report = %q", out.String())
	}
}

func TestEscapeUnsafeKeepsText(t *testing.T) {
	in := "plain\ttab\nnew line é 日本"
	if got := escapeUnsafe(in); got != in {
		t.Errorf("escapeUnsafe changed safe text: %q", got)
	}
	if got := escapeUnsafe("a\xffb"); got != `a\x{ff}b` {
		t.Errorf("invalid byte = %q", got)
	}
}

// --- 3: work run file safety ---

func TestWriteLibReplacesSymlink(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(outside, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "lib.sh")); err != nil {
		t.Fatal(err)
	}
	if err := writeLib(dir); err != nil {
		t.Fatalf("writeLib: %v", err)
	}
	if got, _ := os.ReadFile(outside); string(got) != "keep" {
		t.Errorf("outside file changed: %q", got)
	}
	fi, err := os.Lstat(filepath.Join(dir, "lib.sh"))
	if err != nil || !fi.Mode().IsRegular() {
		t.Errorf("lib.sh not a regular file: %v, %v", fi, err)
	}
}

func TestWriteLibRefusesNonRegular(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "template.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeLib(dir); err == nil {
		t.Errorf("writeLib replaced a directory")
	}
}

func TestJobLogSymlinkRefused(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(outside, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "j.log")
	if err := os.Symlink(outside, logPath); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "j.sh")
	if err := os.WriteFile(script, []byte(shebang+"echo hi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var term bytes.Buffer
	if _, err := runJob(script, readSrc(t, script), logPath, &term, false); err == nil {
		t.Errorf("runJob wrote through a log symlink")
	}
	if err := appendReject(logPath, "no"); err == nil {
		t.Errorf("appendReject wrote through a log symlink")
	}
	if got, _ := os.ReadFile(outside); string(got) != "keep" {
		t.Errorf("outside file changed: %q", got)
	}
	if strings.Contains(term.String(), "hi") {
		t.Errorf("job ran: %q", term.String())
	}
}

func TestRunRefusesSymlinkedWorkDir(t *testing.T) {
	cwd := t.TempDir()
	real := t.TempDir()
	if err := os.WriteFile(filepath.Join(real, "j.sh"), []byte(shebang+"echo hi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(cwd, workDirName)); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd)
	for _, c := range []*runCmd{{Job: "j", DryRun: true}, {}} {
		if err := runRun(c); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Errorf("runRun(%+v) = %v, want symlink refusal", c, err)
		}
	}
	if _, err := os.Stat(filepath.Join(real, "lib.sh")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("lib.sh written through the symlink: %v", err)
	}
}

func TestRunDryRunWritesNothing(t *testing.T) {
	cwd := t.TempDir()
	work := filepath.Join(cwd, workDirName)
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "j.sh"), []byte(shebang+"echo hi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd)
	if err := runRun(&runCmd{Job: "j", DryRun: true}); err != nil {
		t.Fatalf("dry run: %v", err)
	}
	entries, err := os.ReadDir(work)
	if err != nil || len(entries) != 1 {
		t.Errorf(".work after dry run = %v, %v; want only j.sh", entries, err)
	}
}

func TestStatusEscapesPlanText(t *testing.T) {
	p := plan{Title: "t\x1b]0;x\x07", Status: statusOpen,
		Issues: []Issue{{URL: fsIssue, Title: "i\r‮b", Deliverable: []deliverable{{Text: "d\x1b"}}}}}
	var out bytes.Buffer
	if err := printPlanStatus(&out, p, nil); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"\x07", "\r", "‮", "d\x1b", "t\x1b"} {
		if strings.Contains(out.String(), raw) {
			t.Errorf("status holds raw %q: %q", raw, out.String())
		}
	}
}

func TestRunRefusesSymlinkedJob(t *testing.T) {
	cwd := t.TempDir()
	work := filepath.Join(cwd, workDirName)
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret.sh")
	if err := os.WriteFile(outside, []byte(shebang+"echo secret\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(work, "j.sh")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd)
	if err := runRun(&runCmd{Job: "j", DryRun: true}); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("runRun = %v, want symlink refusal", err)
	}
}
