package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plantest"
)

// metaFixture writes the stub of one issue with a deliverable, a PR with
// a change item, and a second PR with review comments, and returns the
// JSON `work meta get` prints.
func metaFixture(t *testing.T) (string, []byte) {
	t.Helper()
	tempWorkDir(t)
	const issue = "https://github.com/o/r/issues/1"
	dir, err := plan.StubDir(issue)
	require.NoError(t, err)
	plantest.WriteMeta(t, dir, plan.Plan{
		Title:  "t",
		Status: plan.StatusWorking,
		Issues: []plan.Issue{{URL: issue, Title: "i",
			Deliverable: []plan.Deliverable{{Text: "runbook"}}}},
		PRs: []plan.PR{
			{URL: "https://github.com/o/r/pull/1", Title: "one",
				Change: []plan.Item{{Action: "retry", Jobs: []string{"test"}}}},
			{URL: "https://github.com/o/r/pull/2", Title: "two", Comments: []plan.Comment{
				{Title: "a", Status: plan.StatusOpen, Thread: "T1", Comment: "fix a"},
				{Title: "b", Status: plan.StatusClosed, Thread: "T2", Comment: "fix b"},
			}},
		},
	})
	var out bytes.Buffer
	require.NoError(t, metaGet(dir, &out), "metaGet")
	return dir, out.Bytes()
}

// planFiles returns the bytes of meta.toml and review.toml under dir.
func planFiles(t *testing.T, dir string) string {
	t.Helper()
	meta, err := os.ReadFile(plan.MetaPath(dir))
	require.NoError(t, err, "read meta")
	review, _ := os.ReadFile(plan.ReviewPath(plan.MetaPath(dir)))
	return string(meta) + "\x00" + string(review)
}

// assertExitCode1 checks err is an exitError with code 1.
func assertExitCode1(t *testing.T, err error) {
	t.Helper()
	var ee exitError
	if assert.ErrorAs(t, err, &ee, "want exitError{1}") {
		assert.Equal(t, 1, ee.code, "exit code")
	}
}

// assertRefusal checks out is a status=error receipt mentioning want.
func assertRefusal(t *testing.T, out, want string) {
	t.Helper()
	assert.True(t, strings.HasPrefix(out, "status=error\nreason="),
		"output = %q, want status=error with reason", out)
	assert.Contains(t, out, want)
}

func TestMetaPutUnchanged(t *testing.T) {
	dir, js := metaFixture(t)
	before := planFiles(t, dir)
	var out bytes.Buffer
	require.NoError(t, metaPut(dir, bytes.NewReader(js), &out), "metaPut: %s", &out)
	assert.Equal(t, "status=ok\n", out.String(), "want only status=ok")
	assert.Equal(t, before, planFiles(t, dir), "files changed on no-op put")
}

func TestMetaPutFlipDone(t *testing.T) {
	dir, js := metaFixture(t)
	// The first "done" in the JSON is the issue deliverable; target the
	// PR change item instead by editing after the "retry" action.
	i := bytes.Index(js, []byte(`"retry"`))
	require.GreaterOrEqual(t, i, 0, "fixture JSON lacks retry item:\n%s", js)
	edited := append(append([]byte{}, js[:i]...),
		bytes.Replace(js[i:], []byte(`"done": false`), []byte(`"done": true`), 1)...)
	var out bytes.Buffer
	require.NoError(t, metaPut(dir, bytes.NewReader(edited), &out), "metaPut: %s", &out)
	assert.Equal(t, "target=pr[0].change[0].done\naction=set\nstatus=ok\n", out.String())
	p, err := plan.Read(plan.MetaPath(dir))
	require.NoError(t, err, "read")
	assert.True(t, p.PRs[0].Change[0].Done, "done not written")
	assert.Len(t, p.PRs[1].Comments, 2, "comments lost")
}

func TestMetaPutAddDeliverable(t *testing.T) {
	dir, js := metaFixture(t)
	edited := bytes.Replace(js,
		[]byte(`"text": "runbook",`),
		[]byte(`"text": "runbook", "done": false}, {"text": "closes https://github.com/o/r/pull/2",`), 1)
	var out bytes.Buffer
	require.NoError(t, metaPut(dir, bytes.NewReader(edited), &out), "metaPut: %s", &out)
	assert.Equal(t, "target=issue[0].deliverable[1]\naction=add\nstatus=ok\n", out.String())
	p, err := plan.Read(plan.MetaPath(dir))
	require.NoError(t, err, "read")
	assert.Len(t, p.Issues[0].Deliverable, 2, "deliverables")
}

func TestMetaPutRejects(t *testing.T) {
	cases := []struct {
		name     string
		old, new string
		reason   string
	}{
		{"unknown field", `"title": "t",`, `"title": "t", "bogus": 1,`, "bogus"},
		{"bad status", `"status": "working"`, `"status": "busy"`, "status"},
		{"empty action", `"action": "retry"`, `"action": ""`, "action"},
		{"malformed", `"title": "t",`, `"title": "t"`, "status=error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir, js := metaFixture(t)
			before := planFiles(t, dir)
			edited := strings.Replace(string(js), tc.old, tc.new, 1)
			require.NotEqual(t, string(js), edited, "fixture JSON lacks %q:\n%s", tc.old, js)
			var out bytes.Buffer
			err := metaPut(dir, strings.NewReader(edited), &out)
			assertExitCode1(t, err)
			assertRefusal(t, out.String(), tc.reason)
			assert.Equal(t, before, planFiles(t, dir), "files changed on rejected put")
		})
	}
}

func TestReceiptsRemove(t *testing.T) {
	old := plan.Plan{Issues: []plan.Issue{{URL: "a"}, {URL: "b"}}}
	got := receipts(old, plan.Plan{Issues: []plan.Issue{{URL: "a"}}})
	assert.Equal(t, []string{"target=issue[1]\naction=remove"}, got)
}

// putJSON runs metaPut on payload, which is built from the decoded `get`
// output after edit mutates it as a generic JSON tree.
func putJSON(t *testing.T, dir string, js []byte, edit func(map[string]any)) (string, error) {
	t.Helper()
	var tree map[string]any
	require.NoError(t, json.Unmarshal(js, &tree), "decode get output")
	edit(tree)
	payload, err := json.Marshal(tree)
	require.NoError(t, err, "encode payload")
	var out bytes.Buffer
	err = metaPut(dir, bytes.NewReader(payload), &out)
	return out.String(), err
}

// prTree returns pr[i] of a decoded plan tree.
func prTree(tree map[string]any, i int) map[string]any {
	return tree["pr"].([]any)[i].(map[string]any)
}

func TestMetaPutOmittedCommentsKept(t *testing.T) {
	dir, js := metaFixture(t)
	review := plan.ReviewPath(plan.MetaPath(dir))
	before, err := os.ReadFile(review)
	require.NoError(t, err, "read review")
	out, err := putJSON(t, dir, js, func(tree map[string]any) {
		tree["title"] = "renamed"
		for i := range tree["pr"].([]any) {
			delete(prTree(tree, i), "comment")
		}
	})
	require.NoError(t, err, "metaPut: %s", out)
	assert.Equal(t, "target=title\naction=set\nstatus=ok\n", out)
	after, err := os.ReadFile(review)
	require.NoError(t, err, "reread review")
	assert.Equal(t, string(before), string(after), "review.toml changed")
}

func TestMetaPutDropPRWithComments(t *testing.T) {
	dir, js := metaFixture(t)
	before := planFiles(t, dir)
	out, err := putJSON(t, dir, js, func(tree map[string]any) {
		tree["pr"] = tree["pr"].([]any)[:1]
	})
	assertExitCode1(t, err)
	// The refusal names the PR.
	assertRefusal(t, out, "https://github.com/o/r/pull/2")
	assert.Equal(t, before, planFiles(t, dir), "files changed on refused put")
}

func TestMetaPutCommentStatus(t *testing.T) {
	dir, js := metaFixture(t)
	out, err := putJSON(t, dir, js, func(tree map[string]any) {
		c := prTree(tree, 1)["comment"].([]any)[0].(map[string]any)
		c["status"] = "done"
		c["reply"] = "fixed in abc123"
	})
	require.NoError(t, err, "metaPut: %s", out)
	want := "target=pr[1].comment[0].reply\naction=set\n" +
		"target=pr[1].comment[0].status\naction=set\nstatus=ok\n"
	assert.Equal(t, want, out)
	p, err := plan.Read(plan.MetaPath(dir))
	require.NoError(t, err, "read")
	require.Len(t, p.PRs[1].Comments, 2, "comments")
	c := p.PRs[1].Comments[0]
	assert.Equal(t, plan.Status("done"), c.Status)
	assert.Equal(t, "fixed in abc123", c.Reply)
}

func TestMetaPutBadCommentStatus(t *testing.T) {
	dir, js := metaFixture(t)
	before := planFiles(t, dir)
	out, err := putJSON(t, dir, js, func(tree map[string]any) {
		c := prTree(tree, 1)["comment"].([]any)[0].(map[string]any)
		c["status"] = "working"
	})
	require.Error(t, err, "want status rejection")
	assert.Contains(t, out, "pr[1].comment[0].status")
	assert.Equal(t, before, planFiles(t, dir), "files changed on rejected put")
}

func TestMetaPutExplicitEmptyComments(t *testing.T) {
	dir, js := metaFixture(t)
	out, err := putJSON(t, dir, js, func(tree map[string]any) {
		prTree(tree, 1)["comment"] = []any{}
	})
	require.NoError(t, err, "metaPut: %s", out)
	p, err := plan.Read(plan.MetaPath(dir))
	require.NoError(t, err, "read")
	assert.Empty(t, p.PRs[1].Comments, "explicit empty comment list not applied")
}

func TestMetaPutRejectsJobPath(t *testing.T) {
	tempWorkDir(t)
	dir, _ := plantest.Stub(t, fsIssue)
	// plan.ValidJobName has the full rules; this checks put enforces them.
	payload := `{"title":"probe","status":"working","issue":[{"url":"` + fsIssue +
		`","change":[{"action":"retry","jobs":["../x"]}]}]}`
	var out bytes.Buffer
	err := metaPut(dir, strings.NewReader(payload), &out)
	assert.Error(t, err, "job ../x accepted:\n%s", &out)
}
