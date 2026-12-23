package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBackupToTrashSameSecond(t *testing.T) {
	tempWorkDir(t)
	stamp := fixedTrashTime(t)
	wt := removalFixture(t, "probe", false)
	first, err := backupToTrash(wt)
	if err != nil {
		t.Fatalf("first backup: %v", err)
	}
	second, err := backupToTrash(wt)
	if err != nil {
		t.Fatalf("second backup: %v", err)
	}
	base := filepath.Join(defaultWorkDir, trashDirName, "cloud", "probe-"+stamp)
	if first != base || second != base+"-2" {
		t.Errorf("dirs = %q, %q; want %q and its -2", first, second, base)
	}
	for _, d := range []string{first, second} {
		if _, err := os.Stat(metaPath(d)); err != nil {
			t.Errorf("%s: no copy: %v", d, err)
		}
	}
}

func TestFoldThenAutoClose(t *testing.T) {
	tempWorkDir(t)
	fixedTrashTime(t)
	noGitHub(t, nil)
	wt := removalFixture(t, "done", false)
	writeMeta(t, wt.Path, plan{Title: "done", Status: statusClosed,
		Issues: []Issue{{URL: fsIssue, Deliverable: []deliverable{{Text: "runbook"}}}},
		PRs:    []PR{{URL: fsPR, State: "MERGED"}}})
	saved := removeWorktree
	t.Cleanup(func() { removeWorktree = saved })
	removed := 0
	removeWorktree = func(worktree) error { removed++; return nil }

	var out bytes.Buffer
	if err := footerSync(&out, []string{wt.Path}, newFakeStore(map[string]string{fsIssue: ""}), nil); err != nil {
		t.Fatalf("footerSync: %v", err)
	}
	if !strings.Contains(out.String(), "folded "+fsIssue) {
		t.Errorf("not folded: %q", out.String())
	}
	if err := closeMergedWorktree(wt, "merged"); err != nil {
		t.Fatalf("closeMergedWorktree after fold: %v", err)
	}
	if removed != 1 {
		t.Errorf("removed = %d", removed)
	}
}

func TestFoldHomesContentAddedDuringFold(t *testing.T) {
	tempWorkDir(t)
	wt := filepath.Join(defaultWorkDir, "cloud", "probe")
	writeMeta(t, wt, plan{Title: "probe", Status: statusWorking,
		Issues: []Issue{{URL: homeIssueA, Deliverable: []deliverable{{Text: "first"}}}}})
	// The trash copy runs between the first read and the fold's re-read;
	// the user adds a deliverable then.
	saved := trashNow
	t.Cleanup(func() { trashNow = saved })
	trashNow = func() time.Time {
		p, err := readPlan(metaPath(wt))
		if err != nil {
			t.Error(err)
		} else {
			p.Issues[0].Deliverable = append(p.Issues[0].Deliverable, deliverable{Text: "late"})
			if err := writePlan(p); err != nil {
				t.Error(err)
			}
		}
		return time.Date(2026, 12, 22, 9, 30, 5, 0, time.UTC)
	}
	if _, err := foldChecklists(wt); err != nil {
		t.Fatal(err)
	}
	sd, _ := stubDir(homeIssueA)
	sp, err := readPlan(metaPath(sd))
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, d := range sp.Issues[0].Deliverable {
		texts = append(texts, d.Text)
	}
	if strings.Join(texts, ",") != "first,late" {
		t.Errorf("stub deliverables = %v; late content lost", texts)
	}
	wp, err := readPlan(metaPath(wt))
	if err != nil || hasChecklist(wp.Issues[0]) {
		t.Errorf("worktree = %+v, %v", wp.Issues, err)
	}
}

func TestHomeChecklistsKeepsStubOwn(t *testing.T) {
	tempWorkDir(t)
	_, p := stubWith(t, deliverable{Text: "runbook"})
	if err := homeChecklists(&p); err != nil {
		t.Fatal(err)
	}
	if len(p.Issues[0].Deliverable) != 1 {
		t.Errorf("stub's own checklist stripped: %+v", p.Issues[0])
	}
}

func TestHomeWarnings(t *testing.T) {
	tempWorkDir(t)
	stub, _ := stubWith(t, deliverable{Text: "runbook"})
	wt := filepath.Join(defaultWorkDir, "cloud", "probe")
	writeMeta(t, wt, plan{Title: "probe", Status: statusWorking,
		Issues: []Issue{{URL: fsIssue, Deliverable: []deliverable{{Text: "hand edit"}}}}})
	var out bytes.Buffer
	homeWarnings(&out, metaPath(wt))
	if !strings.Contains(out.String(), "checklist lives in its stub") || !strings.Contains(out.String(), stub) {
		t.Errorf("warning = %q", out.String())
	}
	out.Reset()
	homeWarnings(&out, metaPath(stub))
	if out.Len() != 0 {
		t.Errorf("stub warned: %q", out.String())
	}
}

func TestPendingLinePlural(t *testing.T) {
	if got := pendingLine(1); got != "1 footer push pending: work push" {
		t.Errorf("pendingLine(1) = %q", got)
	}
	if got := pendingLine(3); got != "3 footer pushes pending: work push" {
		t.Errorf("pendingLine(3) = %q", got)
	}
}
