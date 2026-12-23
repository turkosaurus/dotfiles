package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	homeIssueA = "https://github.com/o/engineering/issues/4400"
	homeIssueB = "https://github.com/o/engineering/issues/4401"
)

func TestValidatePlanChecklistHome(t *testing.T) {
	tempWorkDir(t)
	stub, err := stubDir(homeIssueA)
	if err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(defaultWorkDir, "cloud", "probe")
	withList := plan{Status: statusOpen, Issues: []Issue{{URL: homeIssueA,
		Deliverable: []deliverable{{Text: "runbook"}}}}}
	err = validatePlan(wt, withList)
	want := "issue " + homeIssueA + " checklist lives in its stub: work meta put -C " + stub
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("worktree checklist: err = %v, want %q", err, want)
	}
	if err := validatePlan(stub, withList); err != nil {
		t.Errorf("stub checklist refused: %v", err)
	}
	bare := plan{Status: statusOpen, Issues: []Issue{{URL: homeIssueA, Title: "t"}}}
	if err := validatePlan(wt, bare); err != nil {
		t.Errorf("bare worktree issue refused: %v", err)
	}
	// A stub holds only its own issue's checklist.
	other := plan{Status: statusOpen, Issues: []Issue{{URL: homeIssueA},
		{URL: homeIssueB, Change: []item{{Action: "x"}}}}}
	if err := validatePlan(stub, other); err == nil {
		t.Errorf("other issue's checklist accepted in stub")
	}
}

func TestMetaPutRefusesWorktreeChecklist(t *testing.T) {
	tempWorkDir(t)
	wt := filepath.Join(defaultWorkDir, "cloud", "probe")
	writeMeta(t, wt, plan{Title: "probe", Status: statusWorking,
		Issues: []Issue{{URL: homeIssueA}}})
	before, err := os.ReadFile(metaPath(wt))
	if err != nil {
		t.Fatal(err)
	}
	payload := `{"title":"probe","status":"working","issue":[{"url":"` + homeIssueA +
		`","deliverable":[{"text":"runbook"}]}]}`
	var out bytes.Buffer
	if err := metaPut(wt, strings.NewReader(payload), &out); err == nil {
		t.Fatalf("put accepted a worktree checklist:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "checklist lives in its stub") {
		t.Errorf("out = %q", out.String())
	}
	after, _ := os.ReadFile(metaPath(wt))
	if !bytes.Equal(before, after) {
		t.Errorf("meta.toml written on refusal")
	}
}

func TestFoldChecklists(t *testing.T) {
	tempWorkDir(t)
	stamp := fixedTrashTime(t)
	// B already has a stub with one item ticked and one only there.
	sb, err := newStub(Issue{URL: homeIssueB, Title: "b"}, statusWorking, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	sb.Issues[0].Deliverable = []deliverable{{Text: "shared"}, {Text: "stub only"}}
	if err := writePlan(sb); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(defaultWorkDir, "cloud", "probe")
	writeMeta(t, wt, plan{Title: "probe", Status: statusWorking, Tasks: []string{"keep"},
		Issues: []Issue{
			{URL: homeIssueA, Title: "a", Deliverable: []deliverable{{Text: "runbook", Done: true}},
				Change: []item{{Action: "retry"}}},
			{URL: homeIssueB, Title: "b", Deliverable: []deliverable{{Text: "shared", Done: true}}},
		}})
	orig, err := os.ReadFile(metaPath(wt))
	if err != nil {
		t.Fatal(err)
	}

	folded, err := foldChecklists(wt)
	if err != nil {
		t.Fatal(err)
	}
	if len(folded) != 2 {
		t.Errorf("folded = %v", folded)
	}
	sa, err := stubDir(homeIssueA)
	if err != nil {
		t.Fatal(err)
	}
	pa, err := readPlan(metaPath(sa))
	if err != nil {
		t.Fatalf("stub A not created: %v", err)
	}
	if d := pa.Issues[0].Deliverable; len(d) != 1 || !d[0].Done || len(pa.Issues[0].Change) != 1 {
		t.Errorf("stub A = %+v", pa.Issues[0])
	}
	pb, err := readPlan(sb.Path)
	if err != nil {
		t.Fatal(err)
	}
	if d := pb.Issues[0].Deliverable; len(d) != 2 || !d[0].Done || d[1].Done || d[1].Text != "stub only" {
		t.Errorf("stub B not unioned: %+v", d)
	}
	wp, err := readPlan(metaPath(wt))
	if err != nil {
		t.Fatal(err)
	}
	for _, iss := range wp.Issues {
		if hasChecklist(iss) {
			t.Errorf("worktree still holds %s's checklist: %+v", iss.URL, iss)
		}
	}
	if len(wp.Issues) != 2 || wp.Issues[0].Title != "a" || len(wp.Tasks) != 1 {
		t.Errorf("worktree lost data: %+v", wp)
	}
	trash := filepath.Join(defaultWorkDir, trashDirName, "cloud", "probe-"+stamp, workDirName, metaFileName)
	if got, err := os.ReadFile(trash); err != nil || !bytes.Equal(got, orig) {
		t.Errorf("trash copy missing or different: %v", err)
	}

	// Run again: nothing to fold, no second trash copy.
	if folded, err := foldChecklists(wt); err != nil || len(folded) != 0 {
		t.Errorf("second fold = %v, %v", folded, err)
	}
}

func TestFoldChecklistsSkipsStub(t *testing.T) {
	tempWorkDir(t)
	dir, _ := stubWith(t, deliverable{Text: "runbook"})
	if folded, err := foldChecklists(dir); err != nil || len(folded) != 0 {
		t.Errorf("stub folded: %v, %v", folded, err)
	}
	if _, err := os.Stat(filepath.Join(defaultWorkDir, trashDirName)); !os.IsNotExist(err) {
		t.Errorf("stub fold made a trash copy")
	}
}

func TestHomeChecklistsForMerge(t *testing.T) {
	tempWorkDir(t)
	p := plan{Title: "probe", Status: statusWorking, Issues: []Issue{
		{URL: homeIssueA, Change: []item{{Action: "retry", Done: true}}},
	}}
	if err := homeChecklists(&p); err != nil {
		t.Fatal(err)
	}
	if hasChecklist(p.Issues[0]) {
		t.Errorf("checklist left on the merged plan: %+v", p.Issues[0])
	}
	sa, _ := stubDir(homeIssueA)
	sp, err := readPlan(metaPath(sa))
	if err != nil || len(sp.Issues[0].Change) != 1 || !sp.Issues[0].Change[0].Done {
		t.Errorf("stub = %+v, %v", sp, err)
	}
}

func TestMergeIntoStubHomesOtherIssues(t *testing.T) {
	tempWorkDir(t)
	src := plan{Title: "t", Status: statusOpen, Issues: []Issue{
		{URL: homeIssueA, Deliverable: []deliverable{{Text: "mine"}}},
		{URL: homeIssueB, Deliverable: []deliverable{{Text: "theirs"}}},
	}}
	dir, err := mergeIntoStub(src, statusOpen)
	if err != nil {
		t.Fatal(err)
	}
	sp, err := readPlan(metaPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if err := validatePlan(dir, sp); err != nil {
		t.Errorf("stub A invalid after merge: %v", err)
	}
	sb, _ := stubDir(homeIssueB)
	bp, err := readPlan(metaPath(sb))
	if err != nil || len(bp.Issues[0].Deliverable) != 1 {
		t.Errorf("issue B's checklist not homed: %+v, %v", bp, err)
	}
}
