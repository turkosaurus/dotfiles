package job

import (
	"bufio"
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
	"time"
	"unicode/utf8"

	"github.com/alecthomas/chroma/v2/quick"
	"github.com/pterm/pterm"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/tty"
)

// Console is where Exec talks to the user. Tests stand in for it.
type Console struct {
	In       io.Reader
	Out, Err io.Writer
	TTY      bool // in is a terminal a human answers on
	Color    bool // highlight the script and color the job's output on out
	// Height is the terminal's height in rows, 0 when unknown. A script
	// listing too tall for it goes to Page, when set, instead of Out.
	Height int
	Page   func(listing []byte) error
}

// List creates workDir and returns the names of the jobs in it.
func List(workDir string) ([]string, error) {
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return nil, fmt.Errorf("exec: creating %s: %w", workDir, err)
	}
	matches, err := filepath.Glob(filepath.Join(workDir, "*.sh"))
	if err != nil {
		return nil, fmt.Errorf("exec: listing jobs: %w", err)
	}
	var jobs []string
	for _, m := range matches {
		job := strings.TrimSuffix(filepath.Base(m), ".sh")
		// Older .work dirs hold lib.sh and template.sh, which are not
		// jobs. An invalid name could carry terminal escapes.
		if job == "lib" || job == "template" || plan.ValidJobName(job) != nil {
			continue
		}
		// Exec refuses a symlinked job, so the picker never offers one.
		if fi, err := os.Lstat(m); err != nil || fi.Mode()&os.ModeSymlink != 0 {
			continue
		}
		jobs = append(jobs, job)
	}
	return jobs, nil
}

// script is a job as read and checked, ready to be shown.
type script struct {
	path, logPath string
	src           []byte
	findings      []byte // shellcheck advice, never fatal
}

// load reads dir/.work/<job>.sh and refuses it unless its bytes are
// safe to show: valid UTF-8 with no unsafe runes, the one accepted
// shebang, and no bash syntax error.
func load(dir, job string) (script, error) {
	src, err := read(dir, job)
	if err != nil {
		return script{}, err
	}
	s := script{
		path:    filepath.Join(dir, plan.DirName, job+".sh"),
		logPath: filepath.Join(dir, plan.DirName, job+".log"),
		src:     src,
	}
	if err := checkChars(s.path, src); err != nil {
		return script{}, err
	}
	if first, _, _ := bytes.Cut(src, []byte("\n")); string(first) != shebang {
		return script{}, fmt.Errorf("first line must be %s in %s", shebang, s.path)
	}
	if s.findings, err = lint(s.path, src); err != nil {
		return script{}, err
	}
	return s, nil
}

// Exec checks, shows, and on consent runs dir/.work/<job>.sh.
// The file is read once; those bytes are what is checked, shown, and run,
// so rewriting it after the prompt changes nothing.
// It returns the status work should exit with: 125 when the user
// rejects the job, else the job's own exit code.
func Exec(dir, job string, dryRun bool, con Console) (int, error) {
	s, err := load(dir, job)
	if err != nil {
		return 0, err
	}
	if _, err := con.Err.Write(s.findings); err != nil {
		return 0, fmt.Errorf("writing shellcheck output: %w", err)
	}
	if err := show(s.src, job, con); err != nil {
		return 0, fmt.Errorf("showing %s: %w", s.path, err)
	}
	if dryRun {
		return 0, nil
	}

	if !con.TTY {
		return 0, fmt.Errorf("confirm running %s: %w", job, tty.ErrNoTerminal)
	}
	ok, reason, err := askConsent(con.In, con.Err)
	if err != nil {
		return 0, err
	}
	if !ok {
		if err := appendLog(s.logPath, "reject: "+reason+"\n"); err != nil {
			return 0, err
		}
		pterm.Warning.WithWriter(con.Err).Println("rejected: " + reason)
		return 125, nil
	}

	return run(s.path, s.src, s.logPath, con.In, con.Out, con.Color)
}

// run runs src, the approved bytes of script, reading in, with its
// output on out and appended to logPath. bash gets src as an argument,
// never reads the file, and $0 is script. WORK_LIB is a pipe holding the
// embedded lib.sh, so neither an on-disk lib.sh the user never saw nor a
// file swapped in before `source` can run.
// It returns the job's exit code, or 128+signal when killed.
// An error means the job never started.
func run(script string, src []byte, logPath string, in io.Reader, out io.Writer,
	color bool) (int, error) {
	lib, err := libPipe()
	if err != nil {
		return 0, err
	}
	// Closed right after Start, since the child holds its own copy;
	// this covers the returns before it, so a second close's error is moot.
	defer func() { _ = lib.Close() }()

	f, err := openLog(logPath)
	if err != nil {
		return 0, err
	}
	// The job has run by the time this closes; its exit code is the
	// result, and a log close error cannot change it.
	defer func() { _ = f.Close() }()

	// One writer for both streams, so exec copies them in order. The log
	// copy drops escape sequences so it stays plain text.
	w := io.MultiWriter(out, &plainWriter{w: f})
	cmd := exec.Command("bash", "-c", string(src), script)
	cmd.Stdin = in
	cmd.Stdout = w
	cmd.Stderr = w
	cmd.ExtraFiles = []*os.File{lib}
	cmd.Env = append(withoutEnv(os.Environ(), shellStartup), "WORK_LIB=/dev/fd/3")
	if color {
		// The job writes to a pipe, so it can't see the terminal itself.
		// Only lib.sh reads WORK_COLOR: a convention like CLICOLOR_FORCE
		// would also color gh's JSON inside the job's own pipes.
		cmd.Env = append(cmd.Env, "WORK_COLOR=1")
	}
	// A process the job backgrounds can hold the output pipe open
	// after the job exits; stop waiting on it shortly after.
	cmd.WaitDelay = 2 * time.Second

	// work must outlive the job to finish the log, so it catches
	// these and passes them on rather than dying.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigs)

	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("starting %s: %w", script, err)
	}
	_ = lib.Close() // the child holds its own copy
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case s := <-sigs:
				// Best effort: the job may have exited already.
				_ = cmd.Process.Signal(s)
			case <-done:
				return
			}
		}
	}()

	err = cmd.Wait()
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) && !errors.Is(err, exec.ErrWaitDelay) {
		return 0, fmt.Errorf("waiting for %s: %w", script, err)
	}
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal()), nil
	}
	return cmd.ProcessState.ExitCode(), nil
}

// libPipe returns the read end of a pipe holding the embedded lib.sh,
// with the write end closed. lib.sh is far below the pipe buffer, so the
// write never blocks.
func libPipe() (*os.File, error) {
	lib, err := scripts.ReadFile("scripts/lib.sh")
	if err != nil {
		return nil, fmt.Errorf("reading embedded lib.sh: %w", err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("lib.sh pipe: %w", err)
	}
	_, werr := w.Write(lib)
	if err := errors.Join(werr, w.Close()); err != nil {
		_ = r.Close() // never handed out
		return nil, fmt.Errorf("writing lib.sh to pipe: %w", err)
	}
	return r, nil
}

// appendLog appends s to a job log.
func appendLog(logPath, s string) error {
	f, err := openLog(logPath)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(s); err != nil {
		_ = f.Close() // the write error is the one to report
		return fmt.Errorf("writing %s: %w", logPath, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("closing %s: %w", logPath, err)
	}
	return nil
}

// openLog opens a job log, logPath being <dir>/.work/<job>.log, for
// appending. It opens through dir's root, so a planted link cannot aim
// the log at a file outside dir; see plan.OpenUnder.
func openLog(logPath string) (*os.File, error) {
	root, rel, err := plan.OpenUnder(plan.Dir(logPath), logPath)
	if err != nil {
		return nil, fmt.Errorf("opening %s: %w", logPath, err)
	}
	defer func() { _ = root.Close() }()
	f, err := root.OpenFile(rel, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, fmt.Errorf("opening %s: %w", logPath, err)
	}
	return f, nil
}

// read reads dir/.work/<job>.sh. The name must be a valid job name,
// .work a real directory, and the script a regular file inside dir,
// neither of them a symlink even to a target inside dir, so exec only
// shows and runs the file the user sees at that path. A missing script
// is fs.ErrNotExist.
func read(dir, job string) ([]byte, error) {
	if err := plan.ValidJobName(job); err != nil {
		return nil, err
	}
	p := filepath.Join(dir, plan.DirName, job+".sh")
	root, rel, err := plan.OpenUnder(dir, p)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	wi, err := root.Lstat(plan.DirName)
	if err != nil {
		return nil, err
	}
	switch {
	case wi.Mode()&os.ModeSymlink != 0:
		return nil, fmt.Errorf("%s is a symlink", filepath.Join(dir, plan.DirName))
	case !wi.IsDir():
		return nil, fmt.Errorf("%s is not a directory", filepath.Join(dir, plan.DirName))
	}
	li, err := root.Lstat(rel)
	if err != nil {
		return nil, err
	}
	if li.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s is a symlink", p)
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }() // read-only
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", p)
	}
	// A link swapped in between the Lstat and the open is caught here.
	if !os.SameFile(li, fi) {
		return nil, fmt.Errorf("%s changed while opening", p)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", p, err)
	}
	return data, nil
}

// shebang is the only first line work exec accepts.
const shebang = "#!/usr/bin/env bash"

// checkChars refuses a script whose bytes could make the display differ
// from what runs: invalid UTF-8, or any rune tty.UnsafeRune reports.
func checkChars(script string, src []byte) error {
	line := 1
	for len(src) > 0 {
		r, size := utf8.DecodeRune(src)
		src = src[size:]
		switch {
		case r == utf8.RuneError && size == 1:
			return fmt.Errorf("invalid UTF-8 in %s line %d", script, line)
		case r == '\n':
			line++
		case tty.UnsafeRune(r):
			return fmt.Errorf("unsafe character U+%04X in %s line %d",
				r, script, line)
		}
	}
	return nil
}

// lint fails on a bash syntax error in src, then returns any
// shellcheck findings without failing on them. shellcheck must be
// installed.
func lint(script string, src []byte) ([]byte, error) {
	syntax := exec.Command("bash", "-n")
	syntax.Stdin = bytes.NewReader(src)
	// Checked with the shell options the job runs with; see run.
	syntax.Env = withoutEnv(os.Environ(), shellStartup)
	out, err := syntax.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("syntax error in %s: %s: %w",
			script, bytes.TrimSpace(out), err)
	}
	if _, err := exec.LookPath("shellcheck"); err != nil {
		return nil, fmt.Errorf("shellcheck is required to check %s: %w", script, err)
	}
	// The user's .shellcheckrc and SHELLCHECK_OPTS could turn on
	// external sources, pulling text from outside the script into the
	// review. Only the script itself is checked.
	cmd := exec.Command("shellcheck", "--norc", "-s", "bash", "-")
	cmd.Stdin = bytes.NewReader(src)
	cmd.Env = withoutEnv(os.Environ(), func(k string) bool { return k == "SHELLCHECK_OPTS" })
	// Findings exit non-zero and are only advice; so is a failed run.
	out, err = cmd.CombinedOutput()
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		out = fmt.Appendf(out, "shellcheck %s: %v\n", script, err)
	}
	return bytes.ReplaceAll(out, []byte("In - line"), []byte("In "+script+" line")), nil
}

// shellStartup reports a variable bash reads at startup that could run
// code before the approved bytes, or change how they run: a startup
// file, imported shell options, or an exported function.
func shellStartup(name string) bool {
	switch name {
	case "BASH_ENV", "ENV", "SHELLOPTS", "BASHOPTS",
		"POSIXLY_CORRECT", "BASH_COMPAT", "GLOBIGNORE", "CDPATH":
		return true
	}
	return strings.HasPrefix(name, "BASH_FUNC_")
}

// withoutEnv returns env without the variables whose name drop reports.
func withoutEnv(env []string, drop func(name string) bool) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if !drop(name) {
			out = append(out, kv)
		}
	}
	return out
}

// show writes src to out with line numbers, highlighted as bash
// when color is set. Line numbers are never colored.
func show(src []byte, job string, con Console) error {
	text, n, err := listing(src, con.Color)
	if err != nil {
		return err
	}
	if !paged(n, con) {
		_, err := con.Out.Write(text)
		return err
	}
	if err := con.Page(text); err != nil {
		// A missing or broken pager must not block the review.
		pterm.Warning.WithWriter(con.Err).Printfln("%v; showing the script inline", err)
		_, err := con.Out.Write(text)
		return err
	}
	pterm.Info.WithWriter(con.Err).Printfln("%s: %d lines, reviewed in the pager", job, n)
	return nil
}

// paged reports whether an n-line listing goes to the pager: there is
// one, and the listing would push the prompt below it off the screen.
func paged(n int, con Console) bool {
	const prompt = 2 // the Run? line and its answer
	return con.Page != nil && con.Height > 0 && n+prompt > con.Height
}

// listing numbers src's lines, highlighting them when color is set, and
// returns the text with its line count.
func listing(src []byte, color bool) ([]byte, int, error) {
	text := strings.TrimSuffix(string(src), "\n")
	reset := ""
	if color {
		var buf strings.Builder
		if err := quick.Highlight(&buf, text, "bash", "terminal256", "monokai"); err != nil {
			return nil, 0, fmt.Errorf("highlighting: %w", err)
		}
		text, reset = buf.String(), "\x1b[0m"
	}
	lines := strings.Split(text, "\n")
	width := len(fmt.Sprint(len(lines)))
	var buf bytes.Buffer
	for i, l := range lines {
		fmt.Fprintf(&buf, "%s%*d  %s\n", reset, width, i+1, l)
	}
	return buf.Bytes(), len(lines), nil
}

// askConsent prompts on out and reads the answer from in. Anything
// but y or Y is a rejection, followed by an optional reason.
func askConsent(in io.Reader, out io.Writer) (ok bool, reason string, err error) {
	const noReason = "no reason given"
	r := bufio.NewReader(in)
	fmt.Fprint(out, "Run? [y/N] ")
	ans, err := r.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, "", fmt.Errorf("reading answer: %w", err)
	}
	if errors.Is(err, io.EOF) && ans == "" {
		return false, noReason, nil
	}
	if a := strings.TrimSpace(ans); a == "y" || a == "Y" {
		return true, "", nil
	}
	fmt.Fprint(out, "Reason (optional): ")
	reason, err = r.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, "", fmt.Errorf("reading reason: %w", err)
	}
	if reason = strings.TrimSpace(reason); reason == "" {
		reason = noReason
	}
	return false, reason, nil
}
