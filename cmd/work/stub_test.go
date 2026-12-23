package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// tempWorkDir points defaultWorkDir at a fresh temp
// dir for the test and restores them afterwards.
func tempWorkDir(t *testing.T) string {
	t.Helper()
	saved := defaultWorkDir
	t.Cleanup(func() { defaultWorkDir = saved })
	defaultWorkDir = t.TempDir()
	return defaultWorkDir
}

func TestStubDir(t *testing.T) {
	w := tempWorkDir(t)
	got, err := stubDir("https://github.com/getlantern/engineering/issues/4400")
	if err != nil || got != filepath.Join(w, "engineering", "4400") {
		t.Errorf("stubDir(issue) = %q, %v", got, err)
	}
	if _, err := stubDir("https://github.com/getlantern/engineering/pull/4400"); err == nil {
		t.Errorf("stubDir(pr) succeeded")
	}
}

func TestNewStub(t *testing.T) {
	w := tempWorkDir(t)
	due := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	iss := Issue{
		URL:     "https://github.com/getlantern/engineering/issues/4400",
		Title:   "Staging returns 419",
		Project: IssueProject{URL: "https://github.com/orgs/o/projects/1", Status: "Todo"},
	}
	p, err := newStub(iss, statusOpen, due)
	if err != nil {
		t.Fatalf("newStub: %v", err)
	}
	dir := filepath.Join(w, "engineering", "4400")
	if p.Path != metaPath(dir) {
		t.Errorf("path = %s", p.Path)
	}
	got, err := readPlan(metaPath(dir))
	if err != nil {
		t.Fatalf("read stub: %v", err)
	}
	if got.Title != iss.Title || got.Status != statusOpen || !got.Due.Equal(due) ||
		!reflect.DeepEqual(got.Issues, []Issue{iss}) {
		t.Errorf("stub plan = %+v", got)
	}

	before, err := os.ReadFile(metaPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	_, err = newStub(Issue{URL: iss.URL, Title: "other"}, statusWorking, time.Time{})
	if !errors.Is(err, os.ErrExist) {
		t.Errorf("second newStub err = %v, want ErrExist", err)
	}
	if after, _ := os.ReadFile(metaPath(dir)); string(after) != string(before) {
		t.Errorf("existing stub changed")
	}
}

func TestNewIssueStub(t *testing.T) {
	w := tempWorkDir(t)
	saved := fetchIssue
	t.Cleanup(func() { fetchIssue = saved })
	calls := 0
	fetchIssue = func(url string) (Issue, error) {
		calls++
		return Issue{URL: url, Title: "fetched"}, nil
	}
	url := "https://github.com/getlantern/lab/issues/7"
	dir, err := newIssueStub(url)
	if err != nil || dir != filepath.Join(w, "lab", "7") {
		t.Fatalf("newIssueStub = %q, %v", dir, err)
	}
	p, err := readPlan(metaPath(dir))
	if err != nil || p.Title != "fetched" || p.Status != statusOpen {
		t.Errorf("stub = %+v, %v", p, err)
	}
	// An existing stub is reused without fetching.
	if _, err := newIssueStub(url); err != nil || calls != 1 {
		t.Errorf("second newIssueStub err = %v, fetches = %d", err, calls)
	}
}

func TestListWorktreesStubs(t *testing.T) {
	w := tempWorkDir(t)
	mkdir := func(parts ...string) string {
		d := filepath.Join(append([]string{w}, parts...)...)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		return d
	}
	wt := mkdir("repo", "feature")
	if out, err := exec.Command("git", "init", "-q", wt).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	if _, err := newStub(Issue{URL: "https://github.com/o/repo/issues/4400"}, statusOpen, time.Time{}); err != nil {
		t.Fatalf("newStub: %v", err)
	}
	mkdir("repo", "old-branch", ".claude")
	wrong := mkdir("repo", "99")
	p := defaultPlan("wrong")
	p.Issues = []Issue{{URL: "https://github.com/o/repo/issues/98"}}
	p.Path = metaPath(wrong)
	if err := writePlan(p); err != nil {
		t.Fatal(err)
	}
	mkdir(".trash", "repo", "x")
	mkdir("repo", ".hidden")

	wts, err := listWorktrees()
	if err != nil {
		t.Fatalf("listWorktrees: %v", err)
	}
	seen := map[string]bool{}
	for _, x := range wts {
		rel, _ := filepath.Rel(w, x.Path)
		seen[rel] = x.Stub
	}
	want := map[string]bool{
		"repo/feature":    false,
		"repo/4400":       true,
		"repo/old-branch": false,
		"repo/99":         false,
	}
	if len(seen) != len(want) {
		t.Errorf("listWorktrees = %v, want %v", seen, want)
	}
	for rel, stub := range want {
		if got, ok := seen[rel]; !ok || got != stub {
			t.Errorf("%s: present=%v stub=%v, want stub=%v", rel, ok, got, stub)
		}
	}
}

func TestSyncAllLeavesStubs(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	p, err := newStub(Issue{URL: "https://github.com/o/lab/issues/7"}, statusOpen, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	p.Slug = "keep-me"
	if err := writePlan(p); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(p.Path)
	if err != nil {
		t.Fatal(err)
	}
	var pushes []pendingPush
	if err := fetchAll(false, &pushes); err != nil {
		t.Fatalf("fetchAll: %v", err)
	}
	after, err := os.ReadFile(p.Path)
	if err != nil {
		t.Fatalf("stub meta gone: %v", err)
	}
	if string(after) != string(before) {
		t.Errorf("stub meta changed:\n%s", after)
	}
	if _, err := os.Stat(filepath.Join(defaultWorkDir, legacyTaskDirName)); !os.IsNotExist(err) {
		t.Errorf("task dir created from stub: %v", err)
	}
}

func TestNewStubWriteFailureCleansUp(t *testing.T) {
	w := tempWorkDir(t)
	saved := stubWritePlan
	t.Cleanup(func() { stubWritePlan = saved })
	stubWritePlan = func(p plan) error {
		if err := os.MkdirAll(filepath.Dir(p.Path), 0o755); err != nil {
			return err
		}
		return errors.New("disk full")
	}
	_, err := newStub(Issue{URL: "https://github.com/o/lab/issues/7"}, statusOpen, time.Time{})
	if err == nil {
		t.Fatal("newStub succeeded despite write failure")
	}
	if _, err := os.Stat(filepath.Join(w, "lab", "7")); !os.IsNotExist(err) {
		t.Errorf("stub dir left behind: %v", err)
	}
}

func TestNewIssueStubRejectsNonStubDir(t *testing.T) {
	w := tempWorkDir(t)
	saved := fetchIssue
	t.Cleanup(func() { fetchIssue = saved })
	fetchIssue = func(url string) (Issue, error) {
		t.Errorf("fetched for an existing dir")
		return Issue{URL: url}, nil
	}
	dir := filepath.Join(w, "lab", "7")
	if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := newIssueStub("https://github.com/o/lab/issues/7")
	if err == nil || !strings.Contains(err.Error(), dir) {
		t.Errorf("err = %v, want error naming %s", err, dir)
	}
	if _, err := os.Stat(metaPath(dir)); !os.IsNotExist(err) {
		t.Errorf("meta written into non-stub dir: %v", err)
	}
}

func TestIsStubInsideGitRepo(t *testing.T) {
	outer := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", outer).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	saved := defaultWorkDir
	t.Cleanup(func() { defaultWorkDir = saved })
	defaultWorkDir = filepath.Join(outer, "w")

	p, err := newStub(Issue{URL: "https://github.com/o/lab/issues/7"}, statusOpen, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(filepath.Dir(p.Path))
	if !isStub(dir) {
		t.Errorf("stub nested in a git repo not detected")
	}
	if isGitCheckout(dir) {
		t.Errorf("isGitCheckout(stub) = true")
	}
	if !isGitCheckout(outer) {
		t.Errorf("isGitCheckout(repo) = false")
	}
	wts, err := listWorktrees()
	if err != nil || len(wts) != 1 || !wts[0].Stub {
		t.Errorf("listWorktrees = %+v, %v; want one stub", wts, err)
	}
}
