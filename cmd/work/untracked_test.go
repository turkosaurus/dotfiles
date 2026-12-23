package main

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestUntrackedPRs(t *testing.T) {
	w := tempWorkDir(t)
	saved := openPRsLookup
	t.Cleanup(func() { openPRsLookup = saved })
	other := "https://github.com/o/cloud/pull/13"
	odd := "https://github.com/o/cloud/pull/14\x1b]0;x"
	calls := 0
	openPRsLookup = func() ([]ghPR, error) {
		calls++
		return []ghPR{{URL: fsPR}, {URL: other, Title: "tidy"}, {URL: odd}}, nil
	}
	writeMeta(t, filepath.Join(w, "cloud", "probe"), plan{Title: "probe", Status: statusWorking,
		PRs: []PR{{URL: fsPR, State: "OPEN"}}})
	var out bytes.Buffer
	reportUntrackedPRs(&out)
	if calls != 1 {
		t.Errorf("lookups = %d, want 1", calls)
	}
	got := out.String()
	if strings.Contains(got, fsPR) {
		t.Errorf("tracked PR listed:\n%s", got)
	}
	if !strings.Contains(got, "work new "+other) {
		t.Errorf("untracked PR missing:\n%s", got)
	}
	if strings.Contains(got, "\x1b") || strings.Contains(got, "pull/14") {
		t.Errorf("unsafe PR URL listed:\n%q", got)
	}

	openPRsLookup = func() ([]ghPR, error) { return nil, errors.New("rate limited") }
	out.Reset()
	reportUntrackedPRs(&out)
	if !strings.Contains(out.String(), "rate limited") {
		t.Errorf("lookup error not reported: %q", out.String())
	}
}
