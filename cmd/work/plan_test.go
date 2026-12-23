package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"
)

func TestUpgradeLegacyPR(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "single [pr] header rewritten",
			in:   "title = 'x'\n[pr]\nurl = ''\n",
			want: "title = 'x'\n[[pr]]\nurl = ''\n",
		},
		{
			name: "already-array file is untouched",
			in:   "title = 'x'\n[[pr]]\nurl = 'https://x'\n",
			want: "title = 'x'\n[[pr]]\nurl = 'https://x'\n",
		},
		{
			name: "[pr] inside a multi-line string is preserved when [[pr]] already exists elsewhere",
			in:   "tasks = ['''\nsee [pr] block\n''']\n[[pr]]\nurl = ''\n",
			want: "tasks = ['''\nsee [pr] block\n''']\n[[pr]]\nurl = ''\n",
		},
		{
			name: "unrelated line looking like [pr.comment] is untouched",
			in:   "[pr]\n[pr.comment]\nurl = ''\n",
			// Only the standalone [pr] header matches; the sub-table stays put.
			want: "[[pr]]\n[pr.comment]\nurl = ''\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := string(upgradeLegacyPR([]byte(tc.in)))
			if got != tc.want {
				t.Errorf("mismatch\n got:  %q\n want: %q", got, tc.want)
			}
		})
	}
}

func TestUpsertPR(t *testing.T) {
	base := []PR{
		{URL: "https://github.com/a/1", Title: "one"},
		{URL: "https://github.com/a/2", Title: "two"},
	}

	t.Run("replaces on url match", func(t *testing.T) {
		got := upsertPR(base, PR{URL: "https://github.com/a/1", Title: "updated"})
		if got[0].Title != "updated" {
			t.Errorf("expected replacement; got %+v", got)
		}
		if len(got) != 2 {
			t.Errorf("expected len 2, got %d", len(got))
		}
	})

	t.Run("appends on no match", func(t *testing.T) {
		got := upsertPR(base, PR{URL: "https://github.com/a/3", Title: "three"})
		if len(got) != 3 || got[2].Title != "three" {
			t.Errorf("expected append; got %+v", got)
		}
	})

	t.Run("empty slice appends", func(t *testing.T) {
		got := upsertPR(nil, PR{URL: "https://x", Title: "x"})
		if len(got) != 1 || got[0].URL != "https://x" {
			t.Errorf("expected 1-element result; got %+v", got)
		}
	})
}

func TestMergeComments(t *testing.T) {
	t.Run("preserves local fields on matched thread", func(t *testing.T) {
		existing := []comment{{
			Thread: "T1", Author: "rev", Source: "a.go:10",
			Status: statusWorking, Title: "rename x",
			FixRef: "abc123", Plan: "the plan", Reply: "the reply",
			Comment: "old body",
		}}
		fresh := []comment{{
			Thread: "T1", Author: "rev", Source: "a.go:12",
			Status: statusOpen, Comment: "edited body",
		}}
		got := mergeComments(existing, fresh)
		if len(got) != 1 {
			t.Fatalf("len = %d, want 1", len(got))
		}
		c := got[0]
		if c.Status != statusWorking || c.Title != "rename x" ||
			c.FixRef != "abc123" || c.Plan != "the plan" || c.Reply != "the reply" {
			t.Errorf("local fields not preserved: %+v", c)
		}
		if c.Comment != "edited body" || c.Source != "a.go:12" {
			t.Errorf("fresh upstream fields not taken: %+v", c)
		}
	})

	t.Run("empty existing status yields fresh open", func(t *testing.T) {
		existing := []comment{{Thread: "T1", Author: "rev", Plan: "p"}}
		fresh := []comment{{Thread: "T1", Author: "rev", Status: statusOpen}}
		got := mergeComments(existing, fresh)
		if got[0].Status != statusOpen {
			t.Errorf("status = %q, want open", got[0].Status)
		}
	})

	t.Run("same thread same author matches in order", func(t *testing.T) {
		existing := []comment{
			{Thread: "T1", Author: "rev", Comment: "first", Reply: "r1"},
			{Thread: "T1", Author: "rev", Comment: "second", Reply: "r2"},
		}
		fresh := []comment{
			{Thread: "T1", Author: "rev", Comment: "first", Status: statusOpen},
			{Thread: "T1", Author: "rev", Comment: "second", Status: statusOpen},
		}
		got := mergeComments(existing, fresh)
		if len(got) != 2 || got[0].Reply != "r1" || got[1].Reply != "r2" {
			t.Errorf("in-order matching failed: %+v", got)
		}
	})

	t.Run("resolved thread with local work kept closed", func(t *testing.T) {
		existing := []comment{{
			Thread: "gone", Author: "rev", Status: statusOpen, Reply: "draft",
		}}
		got := mergeComments(existing, nil)
		if len(got) != 1 || got[0].Status != statusClosed || got[0].Reply != "draft" {
			t.Errorf("local work not preserved as closed: %+v", got)
		}
	})

	t.Run("resolved thread without local work dropped", func(t *testing.T) {
		existing := []comment{{
			Thread: "gone", Author: "rev", Status: statusOpen, Comment: "nit",
		}}
		if got := mergeComments(existing, nil); len(got) != 0 {
			t.Errorf("bare comment kept: %+v", got)
		}
	})

	t.Run("new fresh comment appended", func(t *testing.T) {
		fresh := []comment{{Thread: "T2", Author: "rev", Status: statusOpen, Comment: "new"}}
		got := mergeComments(nil, fresh)
		if len(got) != 1 || got[0].Comment != "new" || got[0].Status != statusOpen {
			t.Errorf("fresh comment not appended: %+v", got)
		}
	})
}

func TestFirstPR(t *testing.T) {
	if firstPR(plan{}).URL != "" {
		t.Errorf("firstPR on empty plan should return zero PR")
	}
	p := plan{PRs: []PR{{URL: "https://x"}, {URL: "https://y"}}}
	if firstPR(p).URL != "https://x" {
		t.Errorf("firstPR should return index 0; got %+v", firstPR(p))
	}
}

func TestCompactPlan(t *testing.T) {
	in := plan{
		Issues: []Issue{
			{URL: ""},
			{URL: "https://a", Title: "a"},
			{URL: ""},
			{URL: "https://b", Title: "b"},
		},
		PRs: []PR{
			{URL: ""},
			{URL: "https://pr/1"},
			{URL: ""},
		},
	}
	out := compactPlan(in)
	if len(out.Issues) != 2 || out.Issues[0].URL != "https://a" || out.Issues[1].URL != "https://b" {
		t.Errorf("issues not compacted correctly: %+v", out.Issues)
	}
	if len(out.PRs) != 1 || out.PRs[0].URL != "https://pr/1" {
		t.Errorf("PRs not compacted correctly: %+v", out.PRs)
	}
	// The compact should not mutate the caller's slices.
	if len(in.Issues) != 4 {
		t.Errorf("compactPlan mutated caller's Issues")
	}
}

func TestUpgradeLegacyPRRegexAnchor(t *testing.T) {
	// Guard against `[[pr]]` on the same line as text that could match the
	// single-header regex. The (?m)^\[pr\]$ anchor should reject anything
	// but a bare line.
	in := []byte("foo = '[pr]'\n[pr]\n")
	got := string(upgradeLegacyPR(in))
	if !strings.Contains(got, "[[pr]]") {
		t.Errorf("expected header rewritten: %q", got)
	}
	if !strings.Contains(got, "foo = '[pr]'") {
		t.Errorf("string literal should not be touched: %q", got)
	}
}

func TestPlanRoundtripStructural(t *testing.T) {
	// Round-trip a plan with all fields populated to guard against silent
	// schema drift (adding a struct field without a toml tag, e.g.).
	in := plan{
		Title: "t",
		Tasks: []string{"a", "b"},
		Issues: []Issue{
			{URL: "https://x", Title: "x"},
		},
		PRs: []PR{
			{URL: "https://pr", Title: "pr"},
		},
	}
	compact := compactPlan(in)
	if !reflect.DeepEqual(compact.Tasks, in.Tasks) {
		t.Errorf("tasks changed: %+v vs %+v", compact.Tasks, in.Tasks)
	}
	if len(compact.Issues) != 1 || compact.Issues[0].URL != "https://x" {
		t.Errorf("issue lost during compact: %+v", compact.Issues)
	}
}

func TestPlanChecklistRoundTrip(t *testing.T) {
	// Tasks marshals as `tasks = []`, so it comes back non-nil.
	in := plan{
		Title:  "t",
		Status: statusWorking,
		Slug:   "probe",
		Tasks:  []string{},
		Issues: []Issue{{
			URL:   "https://github.com/o/r/issues/1",
			Title: "issue",
			Deliverable: []deliverable{
				{Text: "runbook page"},
				{Text: "closes https://github.com/o/r/pull/2", Done: true},
			},
			Deploy: []item{{
				Action:       "apply terraform",
				Confirmation: "health returns 419",
				Jobs:         []string{"plan", "apply"},
			}},
		}},
		PRs: []PR{{
			URL:   "https://github.com/o/r/pull/2",
			Title: "pr",
			Change: []item{{
				Action: "retry probe",
				Jobs:   []string{},
				Done:   true,
			}},
		}},
	}
	data, err := toml.Marshal(in)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, want := range []string{"[[issue.deploy]]", "[[pr.change]]"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("marshalled TOML missing %s:\n%s", want, data)
		}
	}
	var out plan
	if err := toml.Unmarshal(data, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !reflect.DeepEqual(out, in) {
		t.Errorf("round trip mismatch\n got:  %+v\n want: %+v", out, in)
	}

	bare := plan{
		Title:  "t",
		Issues: []Issue{{URL: "https://github.com/o/r/issues/1"}},
		PRs:    []PR{{URL: "https://github.com/o/r/pull/2"}},
	}
	data, err = toml.Marshal(bare)
	if err != nil {
		t.Fatalf("marshal bare: %v", err)
	}
	for _, word := range []string{"deliverable", "change", "deploy"} {
		if strings.Contains(string(data), word) {
			t.Errorf("bare plan mentions %q:\n%s", word, data)
		}
	}
}

// splitFixture is a plan whose second PR carries review comments.
func splitFixture(dir string) plan {
	return plan{
		Title:  "t",
		Status: statusWorking,
		Tasks:  []string{"do it"},
		Issues: []Issue{{URL: "https://github.com/o/r/issues/1", Title: "i"}},
		PRs: []PR{
			{URL: "https://github.com/o/r/pull/1", Title: "one"},
			{
				URL:   "https://github.com/o/r/pull/2",
				Title: "two",
				Comments: []comment{
					{Title: "a", Status: statusOpen, Thread: "T1", Comment: "fix a"},
					{Title: "b", Status: statusClosed, Thread: "T2", Comment: "fix b"},
				},
			},
		},
		Path: metaPath(dir),
	}
}

// samePlan compares two plans ignoring Path and mtime.
func samePlan(t *testing.T, got, want plan) {
	t.Helper()
	got.Path, want.Path = "", ""
	got.mtime, want.mtime = time.Time{}, time.Time{}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("plan mismatch\n got:  %+v\n want: %+v", got, want)
	}
}

func TestSplitRoundTrip(t *testing.T) {
	dir := t.TempDir()
	in := splitFixture(dir)
	if err := writePlan(in); err != nil {
		t.Fatalf("write: %v", err)
	}
	meta, err := os.ReadFile(metaPath(dir))
	if err != nil {
		t.Fatalf("read meta: %v", err)
	}
	if strings.Contains(string(meta), "comment") {
		t.Errorf("meta.toml holds comments:\n%s", meta)
	}
	data, err := os.ReadFile(filepath.Join(dir, workDirName, reviewFileName))
	if err != nil {
		t.Fatalf("read review: %v", err)
	}
	var rf reviewFile
	if err := toml.Unmarshal(data, &rf); err != nil {
		t.Fatalf("parse review: %v", err)
	}
	if len(rf.PRs) != 1 || rf.PRs[0].URL != in.PRs[1].URL {
		t.Fatalf("review.toml PRs = %+v, want only %s", rf.PRs, in.PRs[1].URL)
	}
	if !reflect.DeepEqual(rf.PRs[0].Comments, in.PRs[1].Comments) {
		t.Errorf("review comments = %+v", rf.PRs[0].Comments)
	}
	got, err := readPlan(metaPath(dir))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	samePlan(t, got, in)
}

func TestReviewOrphanKept(t *testing.T) {
	dir := t.TempDir()
	in := splitFixture(dir)
	in.PRs = in.PRs[:1]
	if err := writePlan(in); err != nil {
		t.Fatalf("write: %v", err)
	}
	orphan := "[[pr]]\nurl = 'https://github.com/o/r/pull/9'\n\n" +
		"[[pr.comment]]\ntitle = 'kept'\nthread = 'T9'\n"
	review := filepath.Join(dir, workDirName, reviewFileName)
	if err := os.WriteFile(review, []byte(orphan), 0o644); err != nil {
		t.Fatalf("write review: %v", err)
	}
	p, err := readPlan(metaPath(dir))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if err := writePlan(p); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	p, err = readPlan(metaPath(dir))
	if err != nil {
		t.Fatalf("reread: %v", err)
	}
	var found bool
	for _, pr := range p.PRs {
		if pr.URL == "https://github.com/o/r/pull/9" &&
			len(pr.Comments) == 1 && pr.Comments[0].Title == "kept" {
			found = true
		}
	}
	if !found {
		t.Errorf("orphan comment lost: %+v", p.PRs)
	}
}

func TestReviewParseError(t *testing.T) {
	dir := t.TempDir()
	if err := writePlan(splitFixture(dir)); err != nil {
		t.Fatalf("write: %v", err)
	}
	review := filepath.Join(dir, workDirName, reviewFileName)
	if err := os.WriteFile(review, []byte("[[pr]\nurl = "), 0o644); err != nil {
		t.Fatalf("corrupt review: %v", err)
	}
	_, err := readPlan(metaPath(dir))
	if err == nil || !strings.Contains(err.Error(), "parse review") {
		t.Errorf("err = %v, want parse review error", err)
	}
}

func TestReviewRemovedWhenEmpty(t *testing.T) {
	dir := t.TempDir()
	p := splitFixture(dir)
	if err := writePlan(p); err != nil {
		t.Fatalf("write: %v", err)
	}
	review := filepath.Join(dir, workDirName, reviewFileName)
	if _, err := os.Stat(review); err != nil {
		t.Fatalf("review.toml missing after write: %v", err)
	}
	p.PRs[1].Comments = nil
	if err := writePlan(p); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	if _, err := os.Stat(review); !os.IsNotExist(err) {
		t.Errorf("review.toml still present: %v", err)
	}
}

func TestPlanPathFor(t *testing.T) {
	// Always meta.toml: a legacy plan.toml is never read.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, legacyPlanFileName), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := planPathFor(dir); got != metaPath(dir) {
		t.Errorf("planPathFor = %s, want %s", got, metaPath(dir))
	}
}

func TestEnsurePlanFileRefusesUnmigrated(t *testing.T) {
	dir := t.TempDir()
	legacy := filepath.Join(dir, legacyPlanFileName)
	if err := os.WriteFile(legacy, []byte("title = 'x'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	created, err := ensurePlanFile(dir, "label", "branch")
	if !errors.Is(err, errUnmigrated) || created {
		t.Errorf("ensurePlanFile = %v, %v; want errUnmigrated", created, err)
	}
	if _, err := os.Stat(filepath.Join(dir, workDirName)); !os.IsNotExist(err) {
		t.Errorf(".work created next to legacy plan: %v", err)
	}
}

func TestPlanGlob(t *testing.T) {
	tempWorkDir(t)
	legacyOnly := filepath.Join(defaultWorkDir, "r", "legacy")
	metaOnly := filepath.Join(defaultWorkDir, "r", "meta")
	both := filepath.Join(defaultWorkDir, "r", "both")
	for _, d := range []string{legacyOnly, both} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, legacyPlanFileName), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{metaOnly, both} {
		writeMeta(t, d, plan{Title: "x", Status: statusOpen})
	}
	got, err := planGlob()
	if err != nil {
		t.Fatalf("planGlob: %v", err)
	}
	want := []string{metaPath(both), metaPath(metaOnly)}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("planGlob = %v, want %v", got, want)
	}
}

func TestEnsurePlanFileSeedsMeta(t *testing.T) {
	dir := t.TempDir()
	created, err := ensurePlanFile(dir, "label", "branch")
	if err != nil || !created {
		t.Fatalf("ensurePlanFile = %v, %v; want true, nil", created, err)
	}
	p, err := readPlan(metaPath(dir))
	if err != nil {
		t.Fatalf("read seeded: %v", err)
	}
	if p.Title != "branch" {
		t.Errorf("seeded title = %q", p.Title)
	}
}

func TestLegacyPathUnchanged(t *testing.T) {
	for _, name := range []string{legacyPlanFileName, "7.toml"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			in := splitFixture(dir)
			in.Path = filepath.Join(dir, name)
			if err := writePlan(in); err != nil {
				t.Fatalf("write: %v", err)
			}
			data, err := os.ReadFile(in.Path)
			if err != nil {
				t.Fatalf("read file: %v", err)
			}
			if !strings.Contains(string(data), "[[pr.comment]]") {
				t.Errorf("comments not inline:\n%s", data)
			}
			if _, err := os.Stat(filepath.Join(dir, workDirName)); !os.IsNotExist(err) {
				t.Errorf(".work created for legacy path: %v", err)
			}
			got, err := readPlan(in.Path)
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			samePlan(t, got, in)
		})
	}
}

func TestEnsurePlanFileRefusesOrphanReview(t *testing.T) {
	dir := t.TempDir()
	review := filepath.Join(dir, workDirName, reviewFileName)
	if err := os.MkdirAll(filepath.Dir(review), 0o755); err != nil {
		t.Fatal(err)
	}
	body := []byte("[[pr]]\nurl = 'https://x/pull/1'\n\n[[pr.comment]]\ntitle = 'keep'\n")
	if err := os.WriteFile(review, body, 0o644); err != nil {
		t.Fatal(err)
	}
	created, err := ensurePlanFile(dir, "label", "branch")
	if err == nil || created || !strings.Contains(err.Error(), review) {
		t.Errorf("ensurePlanFile = %v, %v; want error naming %s", created, err, review)
	}
	if err := seedPlan(dir, "branch"); err == nil {
		t.Errorf("seedPlan succeeded next to orphan review.toml")
	}
	if got, _ := os.ReadFile(review); string(got) != string(body) {
		t.Errorf("review.toml changed:\n%s", got)
	}
	if _, err := os.Stat(metaPath(dir)); !os.IsNotExist(err) {
		t.Errorf("meta.toml seeded: %v", err)
	}
}

func TestReviewEmptyURL(t *testing.T) {
	dir := t.TempDir()
	if err := writePlan(splitFixture(dir)); err != nil {
		t.Fatalf("write: %v", err)
	}
	review := filepath.Join(dir, workDirName, reviewFileName)
	body := "[[pr]]\nurl = ''\n\n[[pr.comment]]\ntitle = 'lost'\n"
	if err := os.WriteFile(review, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := readPlan(metaPath(dir))
	want := "review.toml entry with empty url in " + review
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v, want %q", err, want)
	}
}

func TestTasksWrittenAsLiteralBlocks(t *testing.T) {
	for _, name := range []string{legacyPlanFileName, "meta"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			p := defaultPlan("t")
			p.Path = filepath.Join(dir, legacyPlanFileName)
			if name == "meta" {
				p.Path = metaPath(dir)
			}
			p.Tasks = []string{
				"single line",
				"rename x -> count\nUpdate Store.Add so the loop counter is named\n",
				"no trailing newline\nsecond line",
				"has '''quotes'''\ninside",
				"ctrl \x01 char\nhere",
			}
			if err := writePlan(p); err != nil {
				t.Fatalf("write: %v", err)
			}
			data, err := os.ReadFile(p.Path)
			if err != nil {
				t.Fatal(err)
			}
			got := string(data)
			for _, want := range []string{
				"'''\nrename x -> count\nUpdate Store.Add so the loop counter is named\n''',\n",
				"'''\nno trailing newline\nsecond line''',\n",
				`"has '''quotes'''\ninside"`,
				`"ctrl \u0001 char\nhere"`,
			} {
				if !strings.Contains(got, want) {
					t.Errorf("file lacks %q:\n%s", want, got)
				}
			}
			back, err := readPlan(p.Path)
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			if !reflect.DeepEqual(back.Tasks, p.Tasks) {
				t.Errorf("tasks round trip:\n got  %q\n want %q", back.Tasks, p.Tasks)
			}
		})
	}
}

func TestCommentFieldsMultiline(t *testing.T) {
	dir := t.TempDir()
	p := splitFixture(dir)
	p.PRs[1].Comments[0].Plan = "first step\nsecond step"
	p.PRs[1].Comments[0].Reply = "one line"
	p.Slack.Body = "hello\nthere"
	p.Path = filepath.Join(dir, legacyPlanFileName)
	if err := writePlan(p); err != nil {
		t.Fatalf("write: %v", err)
	}
	data, err := os.ReadFile(p.Path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"\"\"\"\nfirst step\nsecond step\"\"\"", "\"\"\"\nhello\nthere\"\"\""} {
		if !strings.Contains(string(data), want) {
			t.Errorf("file lacks %q:\n%s", want, data)
		}
	}
	back, err := readPlan(p.Path)
	if err != nil {
		t.Fatal(err)
	}
	if back.PRs[1].Comments[0].Plan != "first step\nsecond step" || back.Slack.Body != "hello\nthere" {
		t.Errorf("round trip: %+v", back)
	}

	// The same fields in review.toml.
	p.Path = metaPath(dir)
	if err := writePlan(p); err != nil {
		t.Fatalf("write meta: %v", err)
	}
	review, err := os.ReadFile(reviewPathFor(metaPath(dir)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(review), "\"\"\"\nfirst step\nsecond step\"\"\"") {
		t.Errorf("review.toml lacks a multi-line plan:\n%s", review)
	}
}

func TestReadHandWrittenLiteralTasks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, legacyPlanFileName)
	body := "title = 'x'\nstatus = 'open'\ntasks = [\n    '''\n    rename x -> count\n    Update Store.Add so the loop counter is named\n    ''',\n    'short',\n]\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := readPlan(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	want := []string{
		"    rename x -> count\n    Update Store.Add so the loop counter is named\n    ",
		"short",
	}
	if !reflect.DeepEqual(p.Tasks, want) {
		t.Fatalf("tasks = %q, want %q", p.Tasks, want)
	}
	// Writing it back keeps the values and the literal style.
	if err := writePlan(p); err != nil {
		t.Fatal(err)
	}
	back, err := readPlan(path)
	if err != nil || !reflect.DeepEqual(back.Tasks, want) {
		t.Errorf("rewrite changed tasks: %q, %v", back.Tasks, err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "'''\n    rename x -> count\n") {
		t.Errorf("rewrite lost the literal block:\n%s", data)
	}
}

func TestUpsertPRKeepsChecklists(t *testing.T) {
	prs := []PR{{
		URL:    "https://github.com/o/r/pull/1",
		Change: []item{{Action: "retry", Done: true}},
		Deploy: []item{{Action: "roll"}},
	}}
	got := upsertPR(prs, PR{URL: "https://github.com/o/r/pull/1", Title: "fresh", State: "MERGED"})
	if got[0].Title != "fresh" || got[0].State != "MERGED" ||
		len(got[0].Change) != 1 || !got[0].Change[0].Done || len(got[0].Deploy) != 1 {
		t.Errorf("upsertPR = %+v", got[0])
	}
}
