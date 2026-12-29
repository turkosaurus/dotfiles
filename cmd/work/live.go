package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/pterm/pterm"
	"golang.org/x/term"
)

// live draws sync's spinners and progress bars. pterm's multi printer
// draws frames to stdout but moves the cursor on stderr, so it runs only
// when both are terminals. Otherwise each spinner or bar writes to a
// finalLine, and stop prints the line each one ended on to stderr,
// keeping stdout for data.
type live struct {
	multi *pterm.MultiPrinter
	lines []*finalLine
}

// startLive starts the live area for one sync.
func startLive() *live {
	if !term.IsTerminal(int(os.Stdout.Fd())) || !term.IsTerminal(int(os.Stderr.Fd())) {
		return &live{}
	}
	m := pterm.DefaultMultiPrinter
	if _, err := m.Start(); err != nil {
		log.Debug("multi.Start", log.Args("err", err))
	}
	return &live{multi: &m}
}

// NewWriter returns the writer for one spinner or bar.
func (l *live) NewWriter() io.Writer {
	if l.multi != nil {
		return l.multi.NewWriter()
	}
	f := &finalLine{}
	l.lines = append(l.lines, f)
	return f
}

// spinner returns a spinner showing text on its own writer. Without a
// terminal it is never started: no frame would be seen, and pterm's
// spinner goroutine races with Stop. Its final line still lands.
func (l *live) spinner(text string) *pterm.SpinnerPrinter {
	sp := pterm.DefaultSpinner.WithText(text).WithWriter(l.NewWriter())
	if l.multi == nil {
		return sp
	}
	started, err := sp.Start()
	if err != nil {
		log.Debug("spinner.Start", log.Args("err", err))
		return sp
	}
	return started
}

// stop ends the live area. Without a terminal it prints each spinner's
// and bar's final line to stderr.
func (l *live) stop() {
	if l.multi != nil {
		if _, err := l.multi.Stop(); err != nil {
			log.Debug("multi.Stop", log.Args("err", err))
		}
		return
	}
	for _, f := range l.lines {
		if s := f.last(); s != "" {
			fmt.Fprintln(os.Stderr, s)
		}
	}
}

// finalLine keeps only the latest line a spinner or bar drew. Each frame
// starts with a carriage return, so the text after the last one is what
// it ended on.
type finalLine struct {
	mu  sync.Mutex
	buf []byte
}

func (f *finalLine) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.buf = append(f.buf, p...)
	if i := bytes.LastIndexByte(f.buf, '\r'); i > 0 {
		f.buf = f.buf[i:]
	}
	return len(p), nil
}

// last returns the final line without its carriage return and padding.
func (f *finalLine) last() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := string(f.buf)
	if i := strings.LastIndexByte(s, '\r'); i >= 0 {
		s = s[i+1:]
	}
	return strings.TrimSpace(s)
}
