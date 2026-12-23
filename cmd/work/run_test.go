package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestExitWithCode(t *testing.T) {
	err := exitWith(125)
	var ee exitError
	if !errors.As(err, &ee) || ee.code != 125 {
		t.Fatalf("exitWith(125) = %v, want exitError{125}", err)
	}
	if err.Error() != "" {
		t.Errorf("Error() = %q, want empty so main prints nothing", err.Error())
	}
}

func TestLibSH(t *testing.T) {
	dir := t.TempDir()
	if err := writeLib(dir); err != nil {
		t.Fatal(err)
	}
	src := "source " + dir + "/lib.sh; info hello world; warn w; err e; debug d; fail boom; echo not-reached"
	out, err := exec.Command("/bin/bash", "-c", src).CombinedOutput()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 1 {
		t.Fatalf("want exit 1 from fail, got %v: %s", err, out)
	}
	want := "info:   hello world\nwarn:   w\nerror:  e\ndebug:  d\nerror:  boom\n"
	if string(out) != want {
		t.Errorf("plain output:\n%q\nwant:\n%q", out, want)
	}

	cmd := exec.Command("/bin/bash", "-c", "source "+dir+"/lib.sh; info x")
	cmd.Env = append(os.Environ(), "CLICOLOR_FORCE=1")
	out, _ = cmd.CombinedOutput()
	if string(out) != "\x1b[34minfo:   \x1b[0mx\n" {
		t.Errorf("forced color: %q", out)
	}

	cmd = exec.Command("/bin/bash", "-c", "source "+dir+"/lib.sh; info x")
	cmd.Env = append(os.Environ(), "CLICOLOR_FORCE=1", "NO_COLOR=1")
	out, _ = cmd.CombinedOutput()
	if string(out) != "info:   x\n" {
		t.Errorf("NO_COLOR should win: %q", out)
	}

	tmpl := dir + "/template.sh"
	fi, err := os.Stat(tmpl)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm()&0o111 == 0 {
		t.Errorf("template.sh mode = %v, want executable", fi.Mode())
	}
	b, err := os.ReadFile(tmpl)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(b, []byte("#!/usr/bin/env bash\n")) {
		t.Errorf("template.sh missing shebang: %q", b[:min(len(b), 40)])
	}
	if out, err := exec.Command("/bin/bash", "-n", tmpl).CombinedOutput(); err != nil {
		t.Errorf("bash -n template.sh: %v: %s", err, out)
	}

	got, err := os.ReadFile(dir + "/lib.sh")
	if err != nil {
		t.Fatal(err)
	}
	src2, err := os.ReadFile("scripts/lib.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, src2) {
		t.Error("written lib.sh differs from scripts/lib.sh")
	}
}

func TestStripWriter(t *testing.T) {
	var buf bytes.Buffer
	s := &stripWriter{w: &buf}
	io.WriteString(s, "\x1b[34minfo:   \x1b[0mhello\n")
	io.WriteString(s, "plain\n")
	io.WriteString(s, "\x1b[3") // split escape
	io.WriteString(s, "3mwarn\x1b[0m\n")
	io.WriteString(s, "tail\x1b[")
	s.Flush()
	want := "info:   hello\nplain\nwarn\ntail\x1b["
	if buf.String() != want {
		t.Errorf("got %q, want %q", buf.String(), want)
	}
}

func TestJobPaths(t *testing.T) {
	s, l, err := jobPaths("/w/.work", "deploy")
	if err != nil || s != "/w/.work/deploy.sh" || l != "/w/.work/deploy.log" {
		t.Fatalf("got %q %q %v", s, l, err)
	}
	for _, bad := range []string{"", "a/b", "..", ".", "../x", ".x", "a b"} {
		if _, _, err := jobPaths("/w/.work", bad); err == nil {
			t.Errorf("jobPaths(%q) accepted, want error", bad)
		}
	}
}

func TestCheckJob(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "x.sh")
	if err := checkJob(missing); err == nil || !strings.HasPrefix(err.Error(), "not found: ") {
		t.Errorf("missing: %v", err)
	}
	os.WriteFile(missing, []byte("#!/bin/bash\n"), 0o644)
	if err := checkJob(missing); err == nil || !strings.HasPrefix(err.Error(), "not executable: ") {
		t.Errorf("non-exec: %v", err)
	}
	os.Chmod(missing, 0o755)
	if err := checkJob(missing); err != nil {
		t.Errorf("exec: %v", err)
	}
}

func TestAskConsent(t *testing.T) {
	cases := []struct {
		in     string
		ok     bool
		reason string
	}{
		{"y\n", true, ""},
		{"Y\n", true, ""},
		{"n\ntouches prod\n", false, "touches prod"},
		{"n\n\n", false, "no reason given"},
		{"\n\n", false, "no reason given"},
		{"yes\nwhy\n", false, "why"},
		{"", false, "no reason given"},
	}
	for _, c := range cases {
		var out bytes.Buffer
		ok, reason, err := askConsent(strings.NewReader(c.in), &out)
		if err != nil || ok != c.ok || reason != c.reason {
			t.Errorf("askConsent(%q) = %v %q %v, want %v %q", c.in, ok, reason, err, c.ok, c.reason)
		}
		if !strings.HasPrefix(out.String(), "Run? [y/N] ") {
			t.Errorf("prompt text: %q", out.String())
		}
	}
}

func TestLintScript(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.sh")
	os.WriteFile(bad, []byte("#!/bin/bash\nif [[ x ]; then\n"), 0o755)
	if err := lintScript(bad, readSrc(t, bad), io.Discard); err == nil || !strings.Contains(err.Error(), "syntax error") {
		t.Errorf("bad script: %v", err)
	}
	good := filepath.Join(dir, "good.sh")
	os.WriteFile(good, []byte("#!/bin/bash\necho hi\n"), 0o755)
	if err := lintScript(good, readSrc(t, good), io.Discard); err != nil {
		t.Errorf("good script: %v", err)
	}
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "shellcheck"), []byte("#!/bin/bash\necho SC0000 finding; exit 1\n"), 0o755)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	var stderr bytes.Buffer
	if err := lintScript(good, readSrc(t, good), &stderr); err != nil {
		t.Errorf("shellcheck findings must be non-fatal: %v", err)
	}
	if !strings.Contains(stderr.String(), "SC0000 finding") {
		t.Errorf("findings not shown: %q", stderr.String())
	}
}

func TestShowScript(t *testing.T) {
	script := filepath.Join(t.TempDir(), "j.sh")
	os.WriteFile(script, []byte("#!/bin/bash\necho hi # c\n"), 0o755)

	var plain bytes.Buffer
	if err := showScript(script, readSrc(t, script), &plain, false); err != nil {
		t.Fatal(err)
	}
	if plain.String() != "1  #!/bin/bash\n2  echo hi # c\n" {
		t.Errorf("plain: %q", plain.String())
	}

	var color bytes.Buffer
	if err := showScript(script, readSrc(t, script), &color, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(color.String(), "\x1b[") {
		t.Error("color=true produced no escapes")
	}
	stripped := &bytes.Buffer{}
	sw := &stripWriter{w: stripped}
	sw.Write(color.Bytes())
	sw.Flush()
	if stripped.String() != plain.String() {
		t.Errorf("stripped color output %q != plain %q", stripped.String(), plain.String())
	}

	odd := filepath.Join(t.TempDir(), "noshebang.txt")
	os.WriteFile(odd, []byte("just text\n"), 0o644)
	var out bytes.Buffer
	if err := showScript(odd, readSrc(t, odd), &out, true); err != nil || !strings.Contains(out.String(), "just text") {
		t.Errorf("fallback lexer: err=%v out=%q", err, out.String())
	}
}
func TestRunJobExitCodeAndLog(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "j.sh")
	os.WriteFile(script, []byte("#!/bin/bash\nprintf '\\e[34mhi\\e[0m\\n'; echo oops >&2; exit 3\n"), 0o755)
	logPath := filepath.Join(dir, "j.log")
	var term bytes.Buffer
	code, err := runJob(script, readSrc(t, script), logPath, &term, false)
	if err != nil || code != 3 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	if term.String() != "\x1b[34mhi\x1b[0m\noops\n" {
		t.Errorf("terminal got %q", term.String())
	}
	log, _ := os.ReadFile(logPath)
	if string(log) != "hi\noops\n" {
		t.Errorf("log got %q", log)
	}
	runJob(script, readSrc(t, script), logPath, &term, false)
	log, _ = os.ReadFile(logPath)
	if string(log) != "hi\noops\nhi\noops\n" {
		t.Errorf("second run should append, got %q", log)
	}
}

func TestRunJobForceColor(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "j.sh")
	os.WriteFile(script, []byte("#!/bin/bash\necho \"${CLICOLOR_FORCE:-unset}\"\n"), 0o755)
	var term bytes.Buffer
	runJob(script, readSrc(t, script), filepath.Join(dir, "j.log"), &term, true)
	if term.String() != "1\n" {
		t.Errorf("forceColor=true: got %q", term.String())
	}
	term.Reset()
	t.Setenv("CLICOLOR_FORCE", "") // empty counts as unset for ${VAR:-unset}
	runJob(script, readSrc(t, script), filepath.Join(dir, "j.log"), &term, false)
	if term.String() != "unset\n" {
		t.Errorf("forceColor=false: got %q", term.String())
	}
}

func TestRunJobSignal(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "j.sh")
	os.WriteFile(script, []byte("#!/bin/bash\necho before\nkill -TERM $$\n"), 0o755)
	var term bytes.Buffer
	code, err := runJob(script, readSrc(t, script), filepath.Join(dir, "j.log"), &term, false)
	if err != nil || code != 128+15 {
		t.Errorf("code=%d err=%v, want 143", code, err)
	}
	log, _ := os.ReadFile(filepath.Join(dir, "j.log"))
	if string(log) != "before\n" {
		t.Errorf("log should be flushed before return, got %q", log)
	}
}

func TestGitIgnores(t *testing.T) {
	repo := t.TempDir()
	exec.Command("git", "init", repo).Run()
	if gitIgnores(repo, ".work") {
		t.Error("nothing ignored yet")
	}
	os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(".work\n"), 0o644)
	if !gitIgnores(repo, ".work") {
		t.Error(".work should be ignored")
	}
	if gitIgnores(t.TempDir(), ".work") {
		t.Error("non-repo must report false, not error")
	}
}

// TestRunJobInterrupt mimics Ctrl-C: SIGINT reaches the whole process
// group, so work itself must survive it, flush the log and report 130.
// runJob runs in a re-exec'd copy of this test binary in its own
// process group, so the signal cannot reach go test.
func TestRunJobInterrupt(t *testing.T) {
	if dir := os.Getenv("WORK_INTERRUPT_HELPER"); dir != "" {
		script := filepath.Join(dir, "j.sh")
		code, err := runJob(script, readSrc(t, script), filepath.Join(dir, "j.log"), io.Discard, false)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		fmt.Printf("code=%d\n", code)
		os.Exit(0)
	}
	if signal.Ignored(syscall.SIGINT) {
		t.Skip("SIGINT is ignored in this environment")
	}

	dir := t.TempDir()
	script := filepath.Join(dir, "j.sh")
	os.WriteFile(script, []byte("#!/bin/bash\necho before\nkill -INT 0\nsleep 5\necho after\n"), 0o755)
	cmd := exec.Command(os.Args[0], "-test.run=^TestRunJobInterrupt$")
	cmd.Env = append(os.Environ(), "WORK_INTERRUPT_HELPER="+dir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("helper died instead of catching SIGINT: %v: %s", err, out)
	}
	if !strings.Contains(string(out), "code=130") {
		t.Errorf("helper output %q, want code=130", out)
	}
	log, _ := os.ReadFile(filepath.Join(dir, "j.log"))
	if string(log) != "before\n" {
		t.Errorf("log should be flushed before return, got %q", log)
	}
}

func TestCheckSource(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		src  string
		want string // error substring; empty means clean
	}{
		{"esc", "echo hi\necho \x1b[2Ahidden\n", "unsafe character U+001B"},
		{"cr", "echo safe\rrm -rf x\n", "unsafe character U+000D"},
		{"rlo", "echo \u202eevil\n", "unsafe character U+202E"},
		{"zwsp", "echo a\u200bb\n", "unsafe character U+200B"},
		{"utf8", "echo \xff\n", "invalid UTF-8"},
		{"tabs", "if true; then\n\techo ok\nfi\n", ""},
		{"dollar", "printf $'\\e[31mred\\e[0m\\n'\n", ""},
	}
	for _, c := range cases {
		p := filepath.Join(dir, c.name+".sh")
		os.WriteFile(p, []byte(shebang+c.src), 0o755)
		err := checkSource(p, readSrc(t, p))
		if c.want == "" {
			if err != nil {
				t.Errorf("%s: unexpected error %v", c.name, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
		}
	}
	esc := filepath.Join(dir, "esc.sh")
	err := checkSource(esc, readSrc(t, esc))
	if err == nil || !strings.HasSuffix(err.Error(), "esc.sh line 3") {
		t.Errorf("line number: %v", err)
	}

	for name, src := range map[string]string{
		"none":     "echo hi\n",
		"empty":    "",
		"binbash":  "#!/bin/bash\necho hi\n",
		"trailing": "#!/usr/bin/env bash -x\necho hi\n",
		"sh":       "#!/usr/bin/env sh\necho hi\n",
	} {
		p := filepath.Join(dir, name+".sh")
		os.WriteFile(p, []byte(src), 0o755)
		err := checkSource(p, readSrc(t, p))
		if err == nil || err.Error() != "first line must be #!/usr/bin/env bash in "+p {
			t.Errorf("shebang %s: err = %v", name, err)
		}
	}
}

// TestRunJobUsesEmbeddedLib checks that a job sources the embedded
// lib.sh from fd 4, so a rewritten .work/lib.sh changes nothing.
func TestRunJobUsesEmbeddedLib(t *testing.T) {
	dir := t.TempDir()
	if err := writeLib(dir); err != nil {
		t.Fatal(err)
	}
	tampered := "info() { echo TAMPERED; }\nfail() { echo TAMPERED; }\n"
	os.WriteFile(filepath.Join(dir, "lib.sh"), []byte(tampered), 0o644)

	script := filepath.Join(dir, "j.sh")
	os.WriteFile(script, []byte(shebang+
		"# shellcheck source=lib.sh\n"+
		"source \"${WORK_LIB:?run with: work run <job>}\"\n"+
		"info from job\n"), 0o755)
	var term bytes.Buffer
	code, err := runJob(script, readSrc(t, script), filepath.Join(dir, "j.log"), &term, false)
	if err != nil || code != 0 {
		t.Fatalf("code=%d err=%v out=%q", code, err, term.String())
	}
	if strings.Contains(term.String(), "TAMPERED") {
		t.Errorf("job used on-disk lib.sh: %q", term.String())
	}
	if term.String() != "info:   from job\n" {
		t.Errorf("got %q", term.String())
	}
}

// TestRunJobWaitDelay checks that a background child still holding
// stdout cannot hang work after the job itself exits. Exit 4 takes
// the ExitError path; exit 0 is the only way Wait reports
// ErrWaitDelay, so both are covered.
func TestRunJobWaitDelay(t *testing.T) {
	for _, want := range []int{4, 0} {
		dir := t.TempDir()
		pidFile := filepath.Join(dir, "sleep.pid")
		t.Cleanup(func() {
			b, err := os.ReadFile(pidFile)
			if err != nil {
				return
			}
			var pid int
			if _, err := fmt.Sscan(string(b), &pid); err == nil && pid > 0 {
				syscall.Kill(pid, syscall.SIGKILL)
			}
		})
		script := filepath.Join(dir, "j.sh")
		os.WriteFile(script, []byte(fmt.Sprintf(
			"%ssleep 30 &\necho $! > %q\nexit %d\n", shebang, pidFile, want)), 0o755)

		start := time.Now()
		code, err := runJob(script, readSrc(t, script), filepath.Join(dir, "j.log"), io.Discard, false)
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Errorf("exit %d: runJob took %v, want < 5s", want, elapsed)
		}
		if err != nil || code != want {
			t.Errorf("exit %d: code=%d err=%v", want, code, err)
		}
	}
}

// readSrc returns the bytes of path, failing the test on error.
func readSrc(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestRunJobRunsApprovedBytes checks that a job rewritten after
// consent still runs as approved, with $0 set to its real path.
func TestRunJobRunsApprovedBytes(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "j.sh")
	os.WriteFile(script, []byte("#!/usr/bin/env bash\necho approved\necho \"$0\"\n"), 0o755)
	src := readSrc(t, script)
	os.WriteFile(script, []byte("#!/usr/bin/env bash\necho swapped\n"), 0o755)

	var term bytes.Buffer
	code, err := runJob(script, src, filepath.Join(dir, "j.log"), &term, false)
	if err != nil || code != 0 {
		t.Fatalf("code=%d err=%v out=%q", code, err, term.String())
	}
	if want := "approved\n" + script + "\n"; term.String() != want {
		t.Errorf("got %q, want %q", term.String(), want)
	}
}

const shebang = "#!/usr/bin/env bash\n"

func TestLintScriptReadsNoSourcedFile(t *testing.T) {
	if _, err := exec.LookPath("shellcheck"); err != nil {
		t.Skip("shellcheck not installed")
	}
	outside := filepath.Join(t.TempDir(), "secret.sh")
	// Unparsable: shellcheck says SC1094 if it ever reads the file, which
	// tells the reader the file exists and what it holds.
	if err := os.WriteFile(outside, []byte("MARKER_7f3a=( \nif [[ x ]; then\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	job := filepath.Join(t.TempDir(), "j.sh")
	src := "#!/usr/bin/env bash\n# shellcheck source=" + outside + "\nsource ./lib.sh\necho hi\n"
	if err := os.WriteFile(job, []byte(src), 0o755); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if err := lintScript(job, []byte(src), &stderr); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stderr.String(), "MARKER_7f3a") || strings.Contains(stderr.String(), outside) ||
		strings.Contains(stderr.String(), "SC1094") {
		t.Errorf("lint read a sourced file:\n%s", stderr.String())
	}
	if strings.Contains(stderr.String(), "SC1091") {
		t.Errorf("SC1091 not excluded:\n%s", stderr.String())
	}
}

func TestLintScriptIgnoresRcAndEnv(t *testing.T) {
	if _, err := exec.LookPath("shellcheck"); err != nil {
		t.Skip("shellcheck not installed")
	}
	outside := filepath.Join(t.TempDir(), "secret.sh")
	// Unparsable: shellcheck says SC1094 if it ever reads the file.
	if err := os.WriteFile(outside, []byte("MARKER_7f3a=( \nif [[ x ]; then\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, ".shellcheckrc"), []byte("external-sources=true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	job := filepath.Join(cwd, "j.sh")
	src := "#!/usr/bin/env bash\n# shellcheck source=" + outside + "\nsource ./lib.sh\necho hi\n"
	if err := os.WriteFile(job, []byte(src), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd)
	for _, opts := range []string{"", "-x", "-x -P /"} {
		t.Setenv("SHELLCHECK_OPTS", opts)
		var stderr bytes.Buffer
		if err := lintScript(job, []byte(src), &stderr); err != nil {
			t.Fatal(err)
		}
		out := stderr.String()
		if strings.Contains(out, "MARKER_7f3a") || strings.Contains(out, outside) || strings.Contains(out, "SC1094") {
			t.Errorf("SHELLCHECK_OPTS=%q: lint read a sourced file:\n%s", opts, out)
		}
	}
}
