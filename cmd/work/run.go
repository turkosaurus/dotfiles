package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/alecthomas/chroma/v2/formatters"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
	"github.com/pterm/pterm"
	"golang.org/x/term"
)

type runCmd struct {
	Job    string `arg:"positional" help:"job name: .work/<job>.sh (empty: create .work, write lib.sh and template.sh, list jobs)"`
	DryRun bool   `arg:"-n,--dry-run" help:"show the script and stop"`
}

// rejectPrinter labels a declined run on stderr.
var rejectPrinter = pterm.PrefixPrinter{
	MessageStyle: pterm.NewStyle(pterm.FgMagenta),
	Prefix: pterm.Prefix{
		Style: pterm.NewStyle(pterm.FgBlack, pterm.BgMagenta),
		Text:  "REJECT",
	},
	Writer: os.Stderr,
}

func runRun(c *runCmd) error {
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("run: %w", err)
	}
	workDir := path.Join(cwd, ".work")
	if err := checkWorkDir(workDir); err != nil {
		return fmt.Errorf("run: %w", err)
	}
	if c.Job == "" {
		return bootstrap(workDir)
	}

	script, logPath, err := jobPaths(workDir, c.Job)
	if err != nil {
		return fmt.Errorf("run: %w", err)
	}
	if err := checkJob(script); err != nil {
		return fmt.Errorf("run: %w", err)
	}
	if !gitIgnores(cwd, ".work") && isGitWorktree(cwd) {
		root, err := repoRoot(cwd)
		if err != nil {
			root = cwd
		}
		pterm.Warning.Printfln(".work is not gitignored in %s", root)
	}
	// Read once: these bytes are checked, shown, and run, so a
	// rewrite of the file after consent changes nothing. readJob never
	// follows a symlink, so only a file kept in .work is shown.
	src, err := readJob(cwd, c.Job)
	if err != nil {
		return fmt.Errorf("run: reading %s: %w", script, err)
	}
	if err := checkSource(script, src); err != nil {
		return fmt.Errorf("run: %w", err)
	}
	if err := lintScript(script, src, os.Stderr); err != nil {
		return fmt.Errorf("run: %w", err)
	}
	color := stdoutIsTerminal() && os.Getenv("NO_COLOR") == ""
	if err := showScript(script, src, os.Stdout, color); err != nil {
		return fmt.Errorf("run: %w", err)
	}
	if c.DryRun {
		return nil
	}

	if !stdinIsTerminal() {
		return fmt.Errorf("run: needs a terminal to confirm; refusing to run %s", c.Job)
	}
	ok, reason, err := askConsent(os.Stdin, os.Stderr)
	if err != nil {
		return fmt.Errorf("run: %w", err)
	}
	if !ok {
		if err := appendReject(logPath, reason); err != nil {
			return fmt.Errorf("run: %w", err)
		}
		rejectPrinter.Println(reason)
		return exitWith(125)
	}
	// Refresh the shipped scripts only once the user has said yes; the job
	// itself gets lib.sh on fd 4, never from disk.
	if err := writeLib(workDir); err != nil {
		return fmt.Errorf("run: %w", err)
	}

	code, err := runJob(script, src, logPath, os.Stdout, color)
	if err != nil {
		return fmt.Errorf("run: %w", err)
	}
	if code != 0 {
		return exitWith(code)
	}
	return nil
}

// bootstrap creates workDir, writes the shipped scripts into it,
// and lists existing jobs. It is the only path that creates .work.
func bootstrap(workDir string) error {
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return fmt.Errorf("run: creating %s: %w", workDir, err)
	}
	if err := writeLib(workDir); err != nil {
		return fmt.Errorf("run: %w", err)
	}
	pterm.Success.Println("wrote .work/lib.sh and .work/template.sh")
	matches, err := filepath.Glob(filepath.Join(workDir, "*.sh"))
	if err != nil {
		return fmt.Errorf("run: listing jobs: %w", err)
	}
	var jobs []string
	for _, m := range matches {
		name := filepath.Base(m)
		if name == "lib.sh" || name == "template.sh" {
			continue
		}
		jobs = append(jobs, strings.TrimSuffix(name, ".sh"))
	}
	if len(jobs) == 0 {
		pterm.Info.Println("no jobs yet")
		return nil
	}
	for _, j := range jobs {
		pterm.Info.Println(j)
	}
	return nil
}

// runJob runs src, the approved bytes of script, with its output on
// stdout and a color-stripped copy appended to logPath. Neither the
// file on disk nor .work/lib.sh is read: src arrives on fd 3 and the
// embedded lib.sh on fd 4, named by WORK_LIB. $0 is still script.
// It returns the job's exit code, or 128+signal when killed.
// An error means the job never started.
func runJob(script string, src []byte, logPath string, stdout io.Writer, forceColor bool) (int, error) {
	f, err := openLog(logPath)
	if err != nil {
		return 0, err
	}
	strip := &stripWriter{w: f}
	defer func() {
		if err := strip.Flush(); err != nil {
			pterm.Warning.Printfln("flushing %s: %v", logPath, err)
		}
		if err := f.Close(); err != nil {
			pterm.Warning.Printfln("closing %s: %v", logPath, err)
		}
	}()

	// One writer for both streams so exec copies them in order
	// on a single goroutine.
	out := io.MultiWriter(stdout, strip)

	lib, err := scripts.ReadFile("scripts/lib.sh")
	if err != nil {
		return 0, fmt.Errorf("reading embedded lib.sh: %w", err)
	}
	// bash reads a script lazily, so src and lib go through pipes
	// on fd 3 and fd 4 rather than files that could change under it.
	feeds := [][]byte{src, lib}
	var readers, writers []*os.File
	closeAll := func(fs []*os.File) {
		for _, f := range fs {
			f.Close()
		}
	}
	for range feeds {
		r, w, err := os.Pipe()
		if err != nil {
			closeAll(readers)
			closeAll(writers)
			return 0, fmt.Errorf("piping %s: %w", script, err)
		}
		readers = append(readers, r)
		writers = append(writers, w)
	}

	cmd := exec.Command("bash", "-c", "source /dev/fd/3", script)
	cmd.ExtraFiles = readers
	cmd.Stdin = os.Stdin
	cmd.Stdout = out
	cmd.Stderr = out
	// A job that backgrounds a process keeps our output pipes open
	// after it exits, and Wait would block on them until that
	// process ends. Stop waiting on them shortly after the job exits.
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = append(os.Environ(), "WORK_LIB=/dev/fd/4")
	if forceColor {
		cmd.Env = append(cmd.Env, "CLICOLOR_FORCE=1")
	}

	// Ctrl-C signals the whole foreground group. The job gets it
	// directly; work must outlive the job to flush the log.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigs)

	if err := cmd.Start(); err != nil {
		closeAll(readers)
		closeAll(writers)
		return 0, fmt.Errorf("starting %s: %w", script, err)
	}
	// The child holds its own copies of the read ends. Closing ours
	// lets a writer see EPIPE if the job exits without reading all.
	closeAll(readers)
	var wg sync.WaitGroup
	for i, w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// A job that exits early stops reading; that write error
			// is expected and the job's exit code tells the story.
			w.Write(feeds[i])
			w.Close()
		}()
	}
	err = cmd.Wait()
	// A background child may still hold a read end; closing the
	// writers unblocks any write still waiting on it.
	closeAll(writers)
	wg.Wait()
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) && !errors.Is(err, exec.ErrWaitDelay) {
		return 0, fmt.Errorf("waiting for %s: %w", script, err)
	}
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal()), nil
	}
	return cmd.ProcessState.ExitCode(), nil
}

// stdinIsTerminal reports whether stdin is a terminal. A character
// device check is not enough: /dev/null is one too.
func stdinIsTerminal() bool { return term.IsTerminal(int(os.Stdin.Fd())) }

// stdoutIsTerminal reports whether stdout is a terminal.
func stdoutIsTerminal() bool { return term.IsTerminal(int(os.Stdout.Fd())) }

// gitIgnores reports whether git ignores name in dir.
// Outside a repo it reports false.
func gitIgnores(dir, name string) bool {
	return exec.Command("git", "-C", dir, "check-ignore", "-q", name).Run() == nil
}

// appendReject records a declined run in the job's log.
func appendReject(logPath, reason string) error {
	f, err := openLog(logPath)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(f, "reject: %s\n", reason); err != nil {
		f.Close()
		return fmt.Errorf("writing %s: %w", logPath, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("closing %s: %w", logPath, err)
	}
	return nil
}

// openLog opens a job log for appending, creating it when missing. It
// never follows a symlink and refuses anything but a regular file, so a
// planted link cannot aim the log at a file outside .work.
func openLog(logPath string) (*os.File, error) {
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY|syscall.O_NOFOLLOW, 0o644)
	if errors.Is(err, syscall.ELOOP) {
		return nil, fmt.Errorf("opening %s: is a symlink; refusing", logPath)
	}
	if err != nil {
		return nil, fmt.Errorf("opening %s: %w", logPath, err)
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("opening %s: not a regular file; refusing", logPath)
	}
	return f, nil
}

// checkWorkDir refuses a .work that is a symlink or not a directory. A
// missing .work is fine; bootstrap creates it.
func checkWorkDir(workDir string) error {
	fi, err := os.Lstat(workDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("checking %s: %w", workDir, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is a symlink; refusing", workDir)
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a directory", workDir)
	}
	return nil
}

// jobNameRe is the only job-name shape accepted: it cannot escape .work,
// hide as a dotfile, read as a flag, or carry markup or whitespace into
// a footer.
var jobNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// validJobName rejects any job name jobNameRe does not match.
func validJobName(job string) error {
	if !jobNameRe.MatchString(job) {
		return fmt.Errorf("invalid job name %q: want %s", job, jobNameRe)
	}
	return nil
}

// jobPaths returns the script and log paths for job under workDir.
// It rejects names that could escape workDir and stats nothing.
func jobPaths(workDir, job string) (script, logPath string, err error) {
	if err := validJobName(job); err != nil {
		return "", "", err
	}
	base := filepath.Join(workDir, job)
	return base + ".sh", base + ".log", nil
}

// checkJob reports whether script exists and has an execute bit.
func checkJob(script string) error {
	fi, err := os.Stat(script)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("not found: %s", script)
	}
	if err != nil {
		return fmt.Errorf("checking %s: %w", script, err)
	}
	if fi.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("not executable: %s", script)
	}
	return nil
}

// jobShebang is the only first line work run accepts.
const jobShebang = "#!/usr/bin/env bash"

// checkSource refuses a script whose bytes could make the review
// display differ from what runs: control characters other than
// newline and tab, Unicode format characters (bidi overrides,
// zero-width marks), and invalid UTF-8. It also refuses any
// first line but jobShebang.
func checkSource(script string, src []byte) error {
	if err := checkChars(script, src); err != nil {
		return err
	}
	first, _, _ := bytes.Cut(src, []byte("\n"))
	if string(first) != jobShebang {
		return fmt.Errorf("first line must be %s in %s", jobShebang, script)
	}
	return nil
}

// checkChars implements checkSource's character rules.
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
		case unsafeRune(r):
			return fmt.Errorf("unsafe character U+%04X in %s line %d",
				r, script, line)
		}
	}
	return nil
}

// unsafeRune reports a rune that could make what a terminal shows differ
// from the text: a control character other than newline and tab, or a
// Unicode format character (bidi overrides, zero-width marks).
func unsafeRune(r rune) bool {
	if r == '\n' || r == '\t' {
		return false
	}
	return unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
}

// escapeUnsafe returns s with every rune checkChars refuses, and every
// invalid UTF-8 byte, written as a visible \x{..} or \u{....} sequence,
// so text from GitHub or a plan cannot drive the terminal.
func escapeUnsafe(s string) string {
	var b strings.Builder
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&b, "\\x{%02x}", s[0])
		case unsafeRune(r) && r < 0x100:
			fmt.Fprintf(&b, "\\x{%02x}", r)
		case unsafeRune(r):
			fmt.Fprintf(&b, "\\u{%04x}", r)
		default:
			b.WriteString(s[:size])
		}
		s = s[size:]
	}
	return b.String()
}

// lintScript fails on a bash syntax error in src, then prints any
// shellcheck findings to stderr without failing on them. Both read
// src on stdin; script names it in messages.
func lintScript(script string, src []byte, stderr io.Writer) error {
	syntax := exec.Command("/bin/bash", "-n")
	syntax.Stdin = bytes.NewReader(src)
	out, err := syntax.CombinedOutput()
	if err != nil {
		return fmt.Errorf("syntax error in %s: %s: %w",
			script, bytes.TrimSpace(out), err)
	}
	if _, err := exec.LookPath("shellcheck"); err != nil {
		log.Debug("shellcheck not installed")
		return nil
	}
	// No -x: a source= directive in the script could name any file, and
	// shellcheck's findings on it would leak what it holds. SC1091 is the
	// "not following" notice that leaves behind. --norc and dropping
	// SHELLCHECK_OPTS keep a planted .shellcheckrc or the environment from
	// turning following back on.
	cmd := exec.Command("shellcheck", "--norc", "-s", "bash", "-e", "SC1091", "-")
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "SHELLCHECK_OPTS=")
	})
	cmd.Stdin = bytes.NewReader(src)
	out, err = cmd.CombinedOutput()
	// Findings exit non-zero; only a failure to run is worth noting.
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		log.Debug("shellcheck failed", log.Args("err", err))
	}
	out = bytes.ReplaceAll(out, []byte("In - line"), []byte("In "+script+" line"))
	if _, err := stderr.Write(out); err != nil {
		return fmt.Errorf("writing shellcheck output: %w", err)
	}
	return nil
}

// showScript writes script to out with line numbers, highlighted
// as bash when color is set. Line numbers are never colored.
func showScript(script string, src []byte, out io.Writer, color bool) error {
	text := string(src)
	if color {
		var err error
		if text, err = highlight(script, text); err != nil {
			return fmt.Errorf("highlighting %s: %w", script, err)
		}
	}
	lines := strings.Split(text, "\n")
	if last := lines[len(lines)-1]; strings.TrimSpace(stripANSI(last)) == "" {
		// Trailing newline, possibly followed by a bare reset.
		lines = lines[:len(lines)-1]
	}
	reset := ""
	if color {
		reset = "\x1b[0m"
	}
	width := len(fmt.Sprint(len(lines)))
	var buf bytes.Buffer
	for i, l := range lines {
		fmt.Fprintf(&buf, "%s%*d  %s\n", reset, width, i+1, l)
	}
	if _, err := out.Write(buf.Bytes()); err != nil {
		return fmt.Errorf("writing %s: %w", script, err)
	}
	return nil
}

// highlight renders text for a 256-color terminal: as bash when
// it looks like a shell script, else with the plain fallback lexer.
// A bash lexing failure also retries with the fallback,
// so a script is always shown.
func highlight(name, text string) (string, error) {
	lexer := lexers.Fallback
	if isShell(name, text) {
		if l := lexers.Get("bash"); l != nil {
			lexer = l
		}
	}
	it, err := lexer.Tokenise(nil, text)
	if err != nil {
		if it, err = lexers.Fallback.Tokenise(nil, text); err != nil {
			return "", fmt.Errorf("tokenising: %w", err)
		}
	}
	style := styles.Get("monokai")
	var buf bytes.Buffer
	if err := formatters.TTY256.Format(&buf, style, it); err != nil {
		return "", fmt.Errorf("formatting: %w", err)
	}
	return buf.String(), nil
}

// isShell reports whether name has a .sh extension
// or text starts with a shell shebang.
func isShell(name, text string) bool {
	if filepath.Ext(name) == ".sh" {
		return true
	}
	first, _, _ := strings.Cut(text, "\n")
	return strings.HasPrefix(first, "#!") && strings.Contains(first, "sh")
}

// stripANSI returns s without color sequences.
func stripANSI(s string) string {
	var buf bytes.Buffer
	sw := &stripWriter{w: &buf}
	sw.Write([]byte(s))
	sw.Flush()
	return buf.String()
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

// stripWriter removes ANSI color sequences (ESC [ digits/; m) on the
// way to w. A sequence split across writes is held in pending
// until the next Write or Flush.
type stripWriter struct {
	w       io.Writer
	pending []byte
}

func (s *stripWriter) Write(p []byte) (int, error) {
	data := append(s.pending, p...)
	s.pending = nil
	out := make([]byte, 0, len(data))
	for i := 0; i < len(data); {
		if data[i] != 0x1b {
			out = append(out, data[i])
			i++
			continue
		}
		if i+1 == len(data) {
			s.pending = append([]byte(nil), data[i:]...)
			break
		}
		if data[i+1] != '[' {
			out = append(out, data[i])
			i++
			continue
		}
		j := i + 2
		for j < len(data) && (data[j] >= '0' && data[j] <= '9' || data[j] == ';') {
			j++
		}
		if j == len(data) {
			s.pending = append([]byte(nil), data[i:]...)
			break
		}
		if data[j] == 'm' {
			i = j + 1
			continue
		}
		// Not a color sequence: pass the prefix through and let the
		// terminator be scanned as ordinary input.
		out = append(out, data[i:j]...)
		i = j
	}
	if _, err := s.w.Write(out); err != nil {
		return 0, fmt.Errorf("writing stripped output: %w", err)
	}
	return len(p), nil
}

// Flush writes any held partial sequence through unchanged.
func (s *stripWriter) Flush() error {
	if len(s.pending) == 0 {
		return nil
	}
	p := s.pending
	s.pending = nil
	if _, err := s.w.Write(p); err != nil {
		return fmt.Errorf("flushing stripped output: %w", err)
	}
	return nil
}
