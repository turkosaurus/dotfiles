package job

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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plantest"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/tty"
)

const shebangLine = "#!/usr/bin/env bash\n"

// jobDir returns a dir holding .work/j.sh with src, and puts a
// shellcheck stub on PATH so tests do not depend on the real one.
func jobDir(t *testing.T, src string) string {
	t.Helper()
	dir := t.TempDir()
	work := filepath.Join(dir, plan.DirName)
	require.NoError(t, os.Mkdir(work, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(work, "j.sh"), []byte(src), 0o644))
	bin := t.TempDir()
	stub := "#!/bin/bash\necho SC0000 finding\nexit 1\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "shellcheck"), []byte(stub), 0o755))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	return dir
}

// answer returns a console that answers the prompt with in.
func answer(in string) Console {
	return Console{In: strings.NewReader(in), Out: io.Discard, Err: io.Discard, TTY: true}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	require.NoError(t, err)
	return string(b)
}

// rewriter answers y, but first rewrites the job: the prompt comes
// after the display, so this is a change between consent and run.
type rewriter struct {
	t    *testing.T
	path string
	done bool
}

func (r *rewriter) Read(p []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	r.done = true
	err := os.WriteFile(r.path, []byte(shebangLine+"echo swapped > \"$MARK\"\n"), 0o644)
	require.NoError(r.t, err)
	return copy(p, "y\n"), nil
}

func TestExecRunsShownBytes(t *testing.T) {
	mark := filepath.Join(t.TempDir(), "mark")
	t.Setenv("MARK", mark)
	dir := jobDir(t, shebangLine+"printf '%s\\n' approved \"$0\" > \"$MARK\"\n")
	script := filepath.Join(dir, plan.DirName, "j.sh")
	con := Console{In: &rewriter{t: t, path: script}, Out: io.Discard, Err: io.Discard, TTY: true}
	_, err := Exec(dir, "j", false, con)
	require.NoError(t, err, "Exec")
	// The approved bytes ran, not the rewrite, with $0 the script.
	assert.Equal(t, "approved\n"+script+"\n", readFile(t, mark), "want the shown bytes run")
}

func TestLoad(t *testing.T) {
	src := shebangLine + "echo hi\n"
	dir := jobDir(t, src)
	s, err := load(dir, "j")
	require.NoError(t, err)
	assert.Equal(t, []byte(src), s.src)
	assert.Equal(t, filepath.Join(dir, plan.DirName, "j.sh"), s.path)
	assert.Equal(t, filepath.Join(dir, plan.DirName, "j.log"), s.logPath)
	assert.NotEmpty(t, s.findings, "shellcheck findings dropped")
}

func TestList(t *testing.T) {
	work := filepath.Join(t.TempDir(), plan.DirName)
	jobs, err := List(work)
	require.NoError(t, err)
	assert.Empty(t, jobs)
	assert.DirExists(t, work)
	for _, name := range []string{"deploy", "lib", "template", "-flag", "apply"} {
		require.NoError(t, os.WriteFile(filepath.Join(work, name+".sh"), nil, 0o644))
	}
	jobs, err = List(work)
	require.NoError(t, err)
	assert.Equal(t, []string{"apply", "deploy"}, jobs)
}

func TestCheckChars(t *testing.T) {
	cases := []struct {
		name, src, want string // want: error substring; empty means clean
	}{
		{"esc", "echo hi\necho \x1b[2Ahidden\n", "unsafe character U+001B in j.sh line 2"},
		{"cr", "echo safe\rrm -rf x\n", "unsafe character U+000D"},
		{"rlo", "echo \u202eevil\n", "unsafe character U+202E"},
		{"zwsp", "echo a\u200bb\n", "unsafe character U+200B"},
		{"vs16", "echo a\ufe0fb\n", "unsafe character U+FE0F"},
		{"cgj", "echo a\u034fb\n", "unsafe character U+034F"},
		{"hangul filler", "echo a\u3164b\n", "unsafe character U+3164"},
		{"braille blank", "echo a\u2800b\n", "unsafe character U+2800"},
		{"line sep", "echo a\u2028b\n", "unsafe character U+2028"},
		{"accent", "echo caf\u00e9\n", ""},
		{"utf8", "echo \xff\n", "invalid UTF-8"},
		{"tabs", "if true; then\n\techo ok\nfi\n", ""},
		{"dollar", "printf $'\\e[31mred\\e[0m\\n'\n", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := checkChars("j.sh", []byte(c.src))
			if c.want == "" {
				assert.NoError(t, err)
				return
			}
			assert.ErrorContains(t, err, c.want)
		})
	}
}

// TestLoadRefuses covers scripts refused before Exec shows anything:
// Exec shows only what load returns.
func TestLoadRefuses(t *testing.T) {
	for name, tc := range map[string]struct{ src, want string }{
		"unsafe":  {shebangLine + "echo \x1b[2Ahidden\n", "unsafe character"},
		"shebang": {"#!/bin/bash\necho hi\n", "first line must be"},
		"syntax":  {shebangLine + "if [[ x ]; then\n", "syntax error"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := jobDir(t, tc.src)
			_, err := load(dir, "j")
			assert.ErrorContains(t, err, tc.want)
			_, err = Exec(dir, "j", false, answer("y\n"))
			assert.ErrorContains(t, err, tc.want)
			assert.NoFileExists(t, filepath.Join(dir, plan.DirName, "j.log"), "ran")
		})
	}
}

func TestExecRequiresShellcheck(t *testing.T) {
	dir := jobDir(t, shebangLine+"echo hi\n")
	bin := t.TempDir()
	require.NoError(t, os.Symlink("/bin/bash", filepath.Join(bin, "bash")))
	t.Setenv("PATH", bin)
	_, err := Exec(dir, "j", false, answer("y\n"))
	assert.ErrorContains(t, err, "shellcheck is required")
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
		t.Run(fmt.Sprintf("%q", c.in), func(t *testing.T) {
			ok, reason, err := askConsent(strings.NewReader(c.in), io.Discard)
			require.NoError(t, err)
			assert.Equal(t, c.ok, ok, "ok")
			assert.Equal(t, c.reason, reason, "reason")
		})
	}
}

func TestExecReject(t *testing.T) {
	dir := jobDir(t, shebangLine+"echo ran\n")
	code, err := Exec(dir, "j", false, answer("n\ntouches prod\n"))
	require.NoError(t, err)
	assert.Equal(t, 125, code)
	// Only the rejection is logged: the job never ran.
	log := readFile(t, filepath.Join(dir, plan.DirName, "j.log"))
	assert.Equal(t, "reject: touches prod\n", log, "log")
}

func TestExecNeedsTerminal(t *testing.T) {
	dir := jobDir(t, shebangLine+"echo ran\n")
	con := answer("y\n")
	con.TTY = false
	_, err := Exec(dir, "j", false, con)
	assert.ErrorIs(t, err, tty.ErrNoTerminal)
	assert.NoFileExists(t, filepath.Join(dir, plan.DirName, "j.log"), "job ran without a terminal")
}

func TestExecExitCode(t *testing.T) {
	dir := jobDir(t, shebangLine+"exit 3\n")
	code, err := Exec(dir, "j", false, answer("y\n"))
	require.NoError(t, err)
	assert.Equal(t, 3, code)
}

func TestRunTeesLog(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "j.log")
	src := []byte(shebangLine + "echo hi; echo oops >&2; exit 3\n")
	for range 2 {
		code, err := run("j.sh", src, logPath, nil, io.Discard, false)
		require.NoError(t, err)
		require.Equal(t, 3, code)
	}
	assert.Equal(t, "hi\noops\nhi\noops\n", readFile(t, logPath),
		"log should have both runs appended")
}

// TestRunCleansShellEnv checks that nothing in work's environment can
// run code before the approved bytes, or change how bash runs them.
func TestRunCleansShellEnv(t *testing.T) {
	tmp := t.TempDir()
	sourced := filepath.Join(tmp, "sourced")
	startup := filepath.Join(tmp, "startup.sh")
	require.NoError(t, os.WriteFile(startup, []byte("echo ran > "+sourced+"\n"), 0o644))
	envOut := filepath.Join(tmp, "env")
	t.Setenv("BASH_ENV", startup)
	t.Setenv("ENV", startup)
	t.Setenv("SHELLOPTS", "xtrace")
	t.Setenv("BASHOPTS", "extglob")
	t.Setenv("BASH_FUNC_probe_fn%%", "() { echo injected; }")
	t.Setenv("BASH_FUNC_other%%", "() { :; }")
	t.Setenv("POSIXLY_CORRECT", "1")
	t.Setenv("BASH_COMPAT", "31")
	t.Setenv("GLOBIGNORE", "*")
	t.Setenv("CDPATH", tmp)
	t.Setenv("WORK_NORMAL", "kept")
	src := []byte(shebangLine + "env > " + envOut + "\n" +
		"declare -F probe_fn >/dev/null && echo FUNC_DEFINED=1 >> " + envOut + "\n" +
		"exit 0\n")
	code, err := run("j.sh", src, filepath.Join(tmp, "j.log"), nil, io.Discard, false)
	require.NoError(t, err)
	require.Equal(t, 0, code)
	env := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(readFile(t, envOut)), "\n") {
		k, v, _ := strings.Cut(line, "=")
		env[k] = v
	}
	var leaked []string
	for _, k := range []string{"BASH_ENV", "ENV", "SHELLOPTS", "BASHOPTS",
		"POSIXLY_CORRECT", "BASH_COMPAT", "GLOBIGNORE", "CDPATH",
		"BASH_FUNC_probe_fn%%", "BASH_FUNC_other%%", "FUNC_DEFINED"} {
		if _, ok := env[k]; ok {
			leaked = append(leaked, k)
		}
	}
	assert.Empty(t, leaked, "the job saw these")
	assert.Equal(t, "kept", env["WORK_NORMAL"], "a normal variable was dropped")
	assert.NoFileExists(t, sourced, "BASH_ENV ran before the job")
}

func TestRunLogSymlinkRefused(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "victim")
	require.NoError(t, os.WriteFile(outside, []byte("keep"), 0o644))
	require.NoError(t, os.Mkdir(filepath.Join(dir, plan.DirName), 0o755))
	logPath := filepath.Join(dir, plan.DirName, "j.log")
	require.NoError(t, os.Symlink(outside, logPath))
	_, err := run("j.sh", []byte("echo hi\n"), logPath, nil, io.Discard, false)
	assert.Error(t, err, "run wrote through a log symlink")
	assert.Equal(t, "keep", readFile(t, outside), "outside file changed")
}

func TestRunSignal(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "j.log")
	src := []byte(shebangLine + "echo before\nkill -TERM $$\n")
	code, err := run("j.sh", src, logPath, nil, io.Discard, false)
	require.NoError(t, err)
	assert.Equal(t, 128+15, code)
	assert.Equal(t, "before\n", readFile(t, logPath), "log")
}

// TestRunInterrupt mimics Ctrl-C: SIGINT reaches the whole process
// group, so work itself must survive it, finish the log and report 130.
// run runs in a re-exec'd copy of this test binary in its own
// process group, so the signal cannot reach go test.
func TestRunInterrupt(t *testing.T) {
	if dir := os.Getenv("WORK_INTERRUPT_HELPER"); dir != "" {
		src := []byte(shebangLine + "echo before\nkill -INT 0\nsleep 5\necho after\n")
		code, err := run("j.sh", src, filepath.Join(dir, "j.log"), nil, io.Discard, false)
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
	cmd := exec.Command(os.Args[0], "-test.run=^TestRunInterrupt$")
	cmd.Env = append(os.Environ(), "WORK_INTERRUPT_HELPER="+dir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "helper died instead of catching SIGINT: %s", out)
	assert.Contains(t, string(out), "code=130", "helper output")
	assert.Equal(t, "before\n", readFile(t, filepath.Join(dir, "j.log")), "log")
}

// TestRunWaitDelay checks that a background child still holding
// the output pipe cannot hang work after the job itself exits.
func TestRunWaitDelay(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "sleep.pid")
	t.Cleanup(func() {
		var pid int
		if b, err := os.ReadFile(pidFile); err == nil {
			if _, err := fmt.Sscan(string(b), &pid); err == nil && pid > 0 {
				// ESRCH: it already exited, which is fine.
				err := syscall.Kill(pid, syscall.SIGKILL)
				if !errors.Is(err, syscall.ESRCH) {
					require.NoError(t, err)
				}
			}
		}
	})
	src := fmt.Sprintf("%ssleep 30 &\necho $! > %q\nexit 4\n", shebangLine, pidFile)
	start := time.Now()
	code, err := run("j.sh", []byte(src), filepath.Join(dir, "j.log"), nil, io.Discard, false)
	assert.Less(t, time.Since(start), 5*time.Second, "run took too long")
	require.NoError(t, err)
	assert.Equal(t, 4, code)
}

// TestExecUsesEmbeddedLib checks that WORK_LIB is the embedded lib.sh
// on a pipe, never .work/lib.sh, which the user is not shown, and that
// no temp copy is written.
func TestExecUsesEmbeddedLib(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	mark := filepath.Join(t.TempDir(), "mark")
	t.Setenv("MARK", mark)
	// Only the embedded lib defines fail; the tampered one does not.
	dir := jobDir(t, shebangLine+
		"source \"${WORK_LIB:?run with: work exec <job>}\"\n"+
		"declare -F fail >/dev/null && printf '%s' \"$WORK_LIB\" > \"$MARK\"\n")
	tampered := "info() { echo TAMPERED; }\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, plan.DirName, "lib.sh"), []byte(tampered), 0o644))
	_, err := Exec(dir, "j", false, answer("y\n"))
	require.NoError(t, err, "Exec")
	assert.Equal(t, "/dev/fd/3", readFile(t, mark), "job did not use the embedded lib on the pipe")
	left, err := os.ReadDir(tmp)
	require.NoError(t, err)
	assert.Empty(t, left, "temp files written")
}

func TestLibSH(t *testing.T) {
	src := "source scripts/lib.sh; info hello world; warn w; err e; debug d; " +
		"fail boom; echo not-reached"
	out, err := exec.Command("bash", "-c", src).CombinedOutput()
	var ee *exec.ExitError
	require.ErrorAs(t, err, &ee, "want exit 1 from fail: %s", out)
	require.Equal(t, 1, ee.ExitCode(), "want exit 1 from fail: %s", out)
	want := " INFO   hello world\n WARN   w\n ERROR  e\n DEBUG  d\n ERROR  boom\n"
	assert.Equal(t, want, string(out), "output")
	out, err = exec.Command("bash", "-n", "scripts/template.sh").CombinedOutput()
	assert.NoError(t, err, "bash -n template.sh: %s", out)
}

// TestLintIgnoresUserConfig checks that neither a .shellcheckrc nor
// SHELLCHECK_OPTS can make lint follow a source outside the script:
// its parse errors, and its text, must never reach the review.
func TestLintIgnoresUserConfig(t *testing.T) {
	if _, err := exec.LookPath("shellcheck"); err != nil {
		t.Skip("shellcheck not installed")
	}
	const marker = "MARKER_OUTSIDE_7f3a"
	outside := filepath.Join(t.TempDir(), "outside.sh")
	require.NoError(t, os.WriteFile(outside, []byte("if then fi ) "+marker+"\n"), 0o644))
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".shellcheckrc"),
		[]byte("external-sources=true\n"), 0o644))
	t.Chdir(dir)
	src := []byte(shebangLine + "# shellcheck source=" + outside + "\nsource " + outside + "\necho hi\n")
	for _, opts := range []string{"", "-x", "-x -P /"} {
		if opts == "" {
			unsetEnv(t, "SHELLCHECK_OPTS")
		} else {
			t.Setenv("SHELLCHECK_OPTS", opts)
		}
		out, err := lint("j.sh", src)
		require.NoError(t, err, "SHELLCHECK_OPTS=%q", opts)
		assert.NotContains(t, string(out), "SC1094", "SHELLCHECK_OPTS=%q followed the source", opts)
		assert.NotContains(t, string(out), marker, "SHELLCHECK_OPTS=%q leaked the outside file", opts)
	}
}

// unsetEnv unsets key for the test and restores it afterwards.
func unsetEnv(t *testing.T, key string) {
	t.Helper()
	t.Setenv(key, "") // registers the restore
	require.NoError(t, os.Unsetenv(key))
}

// TestTemplateLints checks the job template agents copy passes the
// check exec applies, so a fresh job starts clean.
func TestTemplateLints(t *testing.T) {
	if _, err := exec.LookPath("shellcheck"); err != nil {
		t.Skip("shellcheck not installed")
	}
	cmd := exec.Command("shellcheck", "--norc", "-s", "bash", "scripts/template.sh")
	cmd.Env = withoutEnv(os.Environ(), func(k string) bool { return k == "SHELLCHECK_OPTS" })
	out, err := cmd.CombinedOutput()
	assert.NoError(t, err, "shellcheck template.sh: %s", out)
	out, err = exec.Command("/bin/bash", "-n", "scripts/template.sh").CombinedOutput()
	assert.NoError(t, err, "/bin/bash -n template.sh: %s", out)
}

func TestReadRefusesOutsideLinks(t *testing.T) {
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "j.sh"), []byte(shebangLine), 0o644))

	linkedWork := t.TempDir()
	require.NoError(t, os.Symlink(outside, filepath.Join(linkedWork, plan.DirName)))
	linkedJob := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(linkedJob, plan.DirName), 0o755))
	link := filepath.Join(linkedJob, plan.DirName, "j.sh")
	require.NoError(t, os.Symlink(filepath.Join(outside, "j.sh"), link))

	t.Run("symlinked .work", func(t *testing.T) {
		_, err := read(linkedWork, "j")
		assert.Error(t, err, "read through a symlinked .work")
	})
	t.Run("job symlinked outside", func(t *testing.T) {
		_, err := read(linkedJob, "j")
		assert.Error(t, err, "read through a job symlinked outside the worktree")
	})
	t.Run("parent path", func(t *testing.T) {
		_, err := read(linkedJob, "../x")
		assert.Error(t, err, "accepted ../x")
	})
}

// TestReadRefusesInTreeLinks checks that a symlinked .work or job is
// refused even when its target stays inside the worktree.
func TestReadRefusesInTreeLinks(t *testing.T) {
	t.Run("symlinked .work", func(t *testing.T) {
		dir := t.TempDir()
		real := filepath.Join(dir, "real")
		require.NoError(t, os.Mkdir(real, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(real, "j.sh"), []byte(shebangLine), 0o644))
		require.NoError(t, os.Symlink("real", filepath.Join(dir, plan.DirName)))
		_, err := read(dir, "j")
		assert.ErrorContains(t, err, "symlink", "read through an in-tree symlinked .work")
	})
	t.Run("symlinked job", func(t *testing.T) {
		dir := t.TempDir()
		work := filepath.Join(dir, plan.DirName)
		require.NoError(t, os.Mkdir(work, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(work, "other.sh"), []byte(shebangLine), 0o644))
		require.NoError(t, os.Symlink("other.sh", filepath.Join(work, "j.sh")))
		_, err := read(dir, "j")
		assert.ErrorContains(t, err, "symlink", "read an in-tree symlinked job")
		// The target itself is a plain job and still reads.
		_, err = read(dir, "other")
		assert.NoError(t, err)
	})
}

func TestAppendLogOutsideWorkDirRefused(t *testing.T) {
	dir := t.TempDir()
	victim, untouched := plantest.Planted(t)
	require.NoError(t, os.Symlink(filepath.Dir(victim), filepath.Join(dir, plan.DirName)))
	logPath := filepath.Join(dir, plan.DirName, "zshrc")
	err := appendLog(logPath, "x")
	untouched()
	assert.Error(t, err, "appendLog through a symlinked .work succeeded")
}

// failWriter fails every write.
type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestExecDryRun(t *testing.T) {
	dir := jobDir(t, shebangLine+"echo ran\n")
	code, err := Exec(dir, "j", true, answer(""))
	require.NoError(t, err)
	assert.Zero(t, code)
	assert.NoFileExists(t, filepath.Join(dir, plan.DirName, "j.log"), "dry run ran")
}

func TestExecConsoleFails(t *testing.T) {
	dir := jobDir(t, shebangLine+"echo ran\n")
	con := answer("y\n")
	con.Err = failWriter{}
	_, err := Exec(dir, "j", false, con)
	assert.Error(t, err)
	assert.NoFileExists(t, filepath.Join(dir, plan.DirName, "j.log"), "ran")
}

func TestPlainWriterStripsSplitSequences(t *testing.T) {
	var b strings.Builder
	p := &plainWriter{w: &b}
	for _, chunk := range []string{"\x1b[30;4", "6m INFO \x1b[0m \x1b[96mhi\x1b", "[0m\n", "\x1b]0;title\x07ok\n"} {
		n, err := p.Write([]byte(chunk))
		require.NoError(t, err)
		assert.Equal(t, len(chunk), n)
	}
	assert.Equal(t, " INFO  hi\nok\n", b.String())
}

// TestRunColorsTerminalNotLog checks that a colored run forces color in
// the job while its log stays plain.
func TestRunColorsTerminalNotLog(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "j.log")
	var out bytes.Buffer
	src := []byte(shebangLine + `printf '%s %s\n' "${WORK_COLOR:-unset}" "${CLICOLOR_FORCE:-unset}"; printf '\e[31mred\e[0m\n'` + "\n")
	code, err := run("j.sh", src, logPath, nil, &out, true)
	require.NoError(t, err)
	require.Equal(t, 0, code)
	assert.Equal(t, "1 unset\n\x1b[31mred\x1b[0m\n", out.String(), "terminal")
	got, err := os.ReadFile(logPath)
	require.NoError(t, err)
	assert.Equal(t, "1 unset\nred\n", string(got), "log")

	out.Reset()
	_, err = run("j.sh", src, filepath.Join(dir, "k.log"), nil, &out, false)
	require.NoError(t, err)
	assert.Contains(t, out.String(), "unset", "color forced without a terminal")
}

// TestExecPagesTallScript checks that a listing too tall for the
// terminal goes to the pager, and a short one prints inline.
func TestExecPagesTallScript(t *testing.T) {
	src := shebangLine + strings.Repeat("echo hi\n", 9)
	dir := jobDir(t, src)
	var paged []byte
	pager := func(b []byte) error { paged = b; return nil }

	var out, errOut bytes.Buffer
	con := Console{In: strings.NewReader(""), Out: &out, Err: &errOut, Height: 6, Page: pager}
	_, err := Exec(dir, "j", true, con)
	require.NoError(t, err)
	assert.Contains(t, string(paged), "10  echo hi", "listing not paged")
	assert.Empty(t, out.String(), "tall listing printed inline too")
	assert.Contains(t, errOut.String(), "j: 10 lines, reviewed in the pager")

	paged = nil
	out.Reset()
	con.Height = 40
	_, err = Exec(dir, "j", true, con)
	require.NoError(t, err)
	assert.Nil(t, paged, "short listing paged")
	assert.Contains(t, out.String(), "10  echo hi")

	out.Reset()
	con.Height, con.Page = 6, nil
	_, err = Exec(dir, "j", true, con)
	require.NoError(t, err)
	assert.Contains(t, out.String(), "10  echo hi", "no pager: want inline")
}

func TestPlainWriterStripsCharsetSequence(t *testing.T) {
	var b strings.Builder
	p := &plainWriter{w: &b}
	// tput sgr0 on many terminals: ESC ( B ESC [ m
	_, err := p.Write([]byte("a\x1b(B\x1b[mb\n"))
	require.NoError(t, err)
	assert.Equal(t, "ab\n", b.String())
}

// TestExecFallsBackWhenPagerFails checks that a broken pager still
// leaves the script on screen, so the job can be reviewed and run.
func TestExecFallsBackWhenPagerFails(t *testing.T) {
	dir := jobDir(t, shebangLine+strings.Repeat("echo hi\n", 9))
	var out, errOut bytes.Buffer
	broken := func([]byte) error { return errors.New(`pager "less": exit status 127`) }
	con := Console{In: strings.NewReader(""), Out: &out, Err: &errOut, Height: 6, Page: broken}
	_, err := Exec(dir, "j", true, con)
	require.NoError(t, err)
	assert.Contains(t, out.String(), "10  echo hi", "listing not shown inline")
	assert.Contains(t, errOut.String(), "showing the script inline")
}

// TestListSkipsSymlinkedJobs checks that the picker never offers a job
// Exec would refuse.
func TestListSkipsSymlinkedJobs(t *testing.T) {
	work := filepath.Join(t.TempDir(), plan.DirName)
	require.NoError(t, os.MkdirAll(work, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(work, "real.sh"), []byte(shebangLine), 0o644))
	require.NoError(t, os.Symlink("real.sh", filepath.Join(work, "link.sh")))
	jobs, err := List(work)
	require.NoError(t, err)
	assert.Equal(t, []string{"real"}, jobs)
}
