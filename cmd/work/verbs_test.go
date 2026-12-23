package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// --- A: work sync fetches, then offers updates ---

func TestFetchNeverUpdates(t *testing.T) {
	tempWorkDir(t)
	noGitHub(t, nil)
	withYes(t)
	stub, _ := stubWith(t, deliverable{Text: "runbook"})
	store := newFakeStore(map[string]string{fsIssue: "body"})
	var out bytes.Buffer
	pushes, err := footerFetch(&out, []string{stub}, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(store.sets) != 0 || len(pushes) != 1 {
		t.Errorf("sets=%v pushes=%d", store.sets, len(pushes))
	}
}

func pendingStub(t *testing.T) (string, *fakeStore) {
	t.Helper()
	tempWorkDir(t)
	noGitHub(t, nil)
	stub, _ := stubWith(t, deliverable{Text: "runbook"})
	return stub, newFakeStore(map[string]string{fsIssue: "body"})
}

func noConfirm(t *testing.T) func(string) bool {
	return func(string) bool {
		t.Errorf("confirm called")
		return true
	}
}

func TestSyncUpdateStepWarns(t *testing.T) {
	for _, tc := range []struct {
		name          string
		terminal, yes bool
		want          string
	}{
		{"non-tty", false, false, "non-tty prohibited from updating github (1 pending)"},
		{"non-tty and yes", false, true, "non-tty prohibited from updating github (1 pending)"},
		{"yes", true, true, "--yes cannot approve github updates (1 pending)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub, store := pendingStub(t)
			var out bytes.Buffer
			pushes, err := footerFetch(&out, []string{stub}, store, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := offerUpdates(&out, pushes, store, tc.terminal, tc.yes, noConfirm(t)); err != nil {
				t.Errorf("update step failed: %v", err)
			}
			if !strings.Contains(out.String(), tc.want) || len(store.sets) != 0 {
				t.Errorf("out=%q sets=%v", out.String(), store.sets)
			}
		})
	}
}

func TestSyncUpdateStepAsks(t *testing.T) {
	for _, approve := range []bool{true, false} {
		stub, store := pendingStub(t)
		var out bytes.Buffer
		pushes, err := footerFetch(&out, []string{stub}, store, nil)
		if err != nil {
			t.Fatal(err)
		}
		var summary string
		if err := offerUpdates(&out, pushes, store, true, false, func(s string) bool {
			summary = s
			return approve
		}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(summary, "+- [ ] runbook") {
			t.Errorf("summary lacks diff: %q", summary)
		}
		if approve && len(store.sets) != 1 || !approve && len(store.sets) != 0 {
			t.Errorf("approve=%v sets=%v", approve, store.sets)
		}
	}
}

func TestSyncUpdateStepNothing(t *testing.T) {
	var out bytes.Buffer
	if err := offerUpdates(&out, nil, newFakeStore(nil), false, true, noConfirm(t)); err != nil || out.Len() != 0 {
		t.Errorf("err=%v out=%q", err, out.String())
	}
}

func TestLivePushesDropsRemovedDirs(t *testing.T) {
	tempWorkDir(t)
	kept := filepath.Join(defaultWorkDir, "cloud", "kept")
	writeMeta(t, kept, plan{Title: "k", Status: statusOpen})
	gone := filepath.Join(defaultWorkDir, "cloud", "gone")
	got := livePushes([]pendingPush{{dir: kept, url: "a"}, {dir: gone, url: "b"}})
	if len(got) != 1 || got[0].url != "a" {
		t.Errorf("livePushes = %+v", got)
	}
	if _, err := os.Stat(gone); !os.IsNotExist(err) {
		t.Errorf("removed dir recreated")
	}
}

func TestVerbSubcommands(t *testing.T) {
	if !knownSubcommands["sync"] {
		t.Errorf("sync not a known subcommand")
	}
	for _, v := range []string{"push", "fetch", "update"} {
		if knownSubcommands[v] {
			t.Errorf("%s is a subcommand", v)
		}
	}
}

// --- B: job names ---

func TestValidJobName(t *testing.T) {
	for _, ok := range []string{"deploy", "staging-plan", "a.b_c", "9lives"} {
		if err := validJobName(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"", ".", "..", ".hidden", "a/b", "../x", "two\nlines",
		"tick`s", "has space", "-flag", footerOpen, "x" + footerClose} {
		if err := validJobName(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// --- C: footer markers ---

func TestFooterRefusesMarkerInJob(t *testing.T) {
	for _, marker := range []string{footerOpen, footerClose} {
		t.Run(marker, func(t *testing.T) {
			tempWorkDir(t)
			noGitHub(t, nil)
			dir, p := stubWith(t)
			script := "#!/usr/bin/env bash\necho '" + marker + "'\n"
			if err := os.WriteFile(filepath.Join(dir, workDirName, "evil.sh"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			p.Issues[0].Change = []item{{Action: "deploy", Jobs: []string{"evil"}}}
			store := newFakeStore(map[string]string{fsIssue: ""})
			rep, err := syncFooters(dir, &p, store, true, yes)
			if err != nil {
				t.Fatal(err)
			}
			if len(store.sets) != 0 || len(rep.Conflicts) != 1 || !strings.Contains(rep.Conflicts[0], "cannot render footer") {
				t.Errorf("sets=%v report=%+v", store.sets, rep)
			}
		})
	}
}

func TestSplicedFooterCheck(t *testing.T) {
	good := footerOpen + "\n### Deliverables\n- [ ] a\n" + footerClose
	if err := splicedFooterError("intro", good); err != nil {
		t.Errorf("good footer refused: %v", err)
	}
	// A rendered footer smuggling a second block.
	two := good + "\n" + good
	if err := splicedFooterError("intro", two); err == nil {
		t.Errorf("two blocks accepted")
	}
	// An unterminated fence inside the block.
	fenced := footerOpen + "\n### Deploy\n- [ ] x\n\n  ```sh\n  echo\n" + footerClose
	if err := splicedFooterError("intro", fenced); err == nil {
		t.Errorf("open fence accepted")
	}
}
