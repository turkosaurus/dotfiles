package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestAutoCloseGate(t *testing.T) {
	cands := []autoCloseCandidate{
		{wt: worktree{Path: "/w/a/one"}, reason: "merged"},
		{wt: worktree{Path: "/w/a/two"}, reason: "closed"},
	}
	for _, terminal := range []bool{false, true} {
		var out bytes.Buffer
		var removed []string
		remove := func(wt worktree, reason string) error {
			removed = append(removed, wt.Path+" "+reason)
			return nil
		}
		autoCloseWorktrees(&out, cands, func() bool { return terminal }, remove)
		if !terminal {
			if len(removed) != 0 {
				t.Errorf("without a terminal removed %q", removed)
			}
			if !strings.Contains(out.String(), "non-tty prohibited from removing worktrees (2 merged left in place)") {
				t.Errorf("warning = %q", out.String())
			}
			continue
		}
		if want := []string{"/w/a/one merged", "/w/a/two closed"}; strings.Join(removed, ",") != strings.Join(want, ",") {
			t.Errorf("with a terminal removed %q, want %q", removed, want)
		}
		if strings.Contains(out.String(), "non-tty") {
			t.Errorf("warned with a terminal: %q", out.String())
		}
	}
}
