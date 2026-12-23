package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnmigratedReportedAndUntouched(t *testing.T) {
	w := tempWorkDir(t)
	dir := filepath.Join(w, "cloud", "old")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(dir, legacyPlanFileName)
	data := []byte("title = 'old'\nstatus = 'working'\n")
	if err := os.WriteFile(legacy, data, 0o644); err != nil {
		t.Fatal(err)
	}
	wts, err := listWorktrees()
	if err != nil || len(wts) != 1 || !wts[0].Unmigrated {
		t.Fatalf("listWorktrees = %+v, %v", wts, err)
	}
	items, err := loadInventory(true, true)
	if err != nil || len(items) != 0 {
		t.Errorf("unmigrated dir in inventory: %+v, %v", items, err)
	}
	var out bytes.Buffer
	reportUnmigrated(&out, wts)
	if !strings.Contains(out.String(), "cloud:old: unmigrated: run ~/w/.work-migrate.sh") {
		t.Errorf("report = %q", out.String())
	}
	if broken, err := findBrokenPlans(); err != nil || len(broken) != 0 {
		t.Errorf("findBrokenPlans read the legacy plan: %+v, %v", broken, err)
	}
	noGitHub(t, nil)
	if _, err := footerFetch(&out, []string{dir}, newFakeStore(nil), nil); err != nil {
		t.Fatal(err)
	}
	if after, err := os.ReadFile(legacy); err != nil || !bytes.Equal(after, data) {
		t.Errorf("legacy plan changed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, workDirName)); !os.IsNotExist(err) {
		t.Errorf(".work created: %v", err)
	}
}

func TestTaskDirNeverRead(t *testing.T) {
	w := tempWorkDir(t)
	tasks := filepath.Join(w, legacyTaskDirName, "open")
	if err := os.MkdirAll(tasks, 0o755); err != nil {
		t.Fatal(err)
	}
	// Unreadable: any open of it fails, and garbage: any parse fails.
	task := filepath.Join(tasks, "1.toml")
	if err := os.WriteFile(task, []byte("[[not toml"), 0o000); err != nil {
		t.Fatal(err)
	}
	wts, err := listWorktrees()
	if err != nil || len(wts) != 0 {
		t.Errorf("listWorktrees = %+v, %v", wts, err)
	}
	if broken, err := findBrokenPlans(); err != nil || len(broken) != 0 {
		t.Errorf("findBrokenPlans = %+v, %v", broken, err)
	}
	if tracked, err := trackedPlans(); err != nil || len(tracked) != 0 {
		t.Errorf("trackedPlans = %+v, %v", tracked, err)
	}
	if paths, err := planGlob(); err != nil || len(paths) != 0 {
		t.Errorf("planGlob = %v, %v", paths, err)
	}
}
