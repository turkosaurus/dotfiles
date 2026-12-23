package main

import (
	"bytes"
	"encoding/json"
	"io"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// ruleDecision is what a permission rule set does with one command.
type ruleDecision string

const (
	decideAllow ruleDecision = "allow"
	decideAsk   ruleDecision = "ask"
	decideDeny  ruleDecision = "deny"
	decideNone  ruleDecision = "none"
)

// bashRuleMatches implements Claude Code's Bash rule matching for the
// shapes we emit: `X *` and the legacy `X:*` match X itself and X followed
// by a space and anything; `X*` matches X followed by anything; any other
// rule matches the command exactly.
func bashRuleMatches(rule, cmd string) bool {
	body, ok := strings.CutPrefix(rule, "Bash(")
	if !ok || !strings.HasSuffix(body, ")") {
		return false
	}
	body = strings.TrimSuffix(body, ")")
	for _, suffix := range []string{" *", ":*"} {
		if p, ok := strings.CutSuffix(body, suffix); ok {
			return cmd == p || strings.HasPrefix(cmd, p+" ")
		}
	}
	if p, ok := strings.CutSuffix(body, "*"); ok {
		return strings.HasPrefix(cmd, p)
	}
	return cmd == body
}

// decide applies deny, then ask, then allow to one simple command.
// Specificity never changes that order.
func decide(perms permissionRules, cmd string) ruleDecision {
	for _, list := range []struct {
		rules []string
		d     ruleDecision
	}{{perms.Deny, decideDeny}, {perms.Ask, decideAsk}, {perms.Allow, decideAllow}} {
		if slices.ContainsFunc(list.rules, func(r string) bool { return bashRuleMatches(r, cmd) }) {
			return list.d
		}
	}
	return decideNone
}

// decideLine decides a whole command line: every pipeline segment must be
// allowed; the strictest segment wins.
func decideLine(perms permissionRules, line string) ruleDecision {
	rank := map[ruleDecision]int{decideAllow: 0, decideNone: 1, decideAsk: 2, decideDeny: 3}
	worst := decideAllow
	for _, seg := range pipelineSegments(line) {
		if d := decide(perms, seg); rank[d] > rank[worst] {
			worst = d
		}
	}
	return worst
}

// pipelineSegments splits line into its simple commands with the doc
// test's shell splitter, keeping all of them, not only work commands.
func pipelineSegments(line string) []string {
	var segs []string
	for _, s := range strings.Split(line, "|") {
		if s = strings.TrimSpace(s); s != "" {
			segs = append(segs, s)
		}
	}
	return segs
}

func testPermissions(t *testing.T) permissionRules {
	t.Helper()
	var out bytes.Buffer
	if err := printPermissions(&out, io.Discard, "/home/u/w", "/home/u"); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Permissions permissionRules `json:"permissions"`
		Sandbox     *sandboxRules   `json:"sandbox"`
	}
	dec := json.NewDecoder(&out)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("permissions JSON: %v", err)
	}
	return doc.Permissions
}

func TestEverySubcommandClassified(t *testing.T) {
	typ := reflect.TypeOf(args{})
	for i := range typ.NumField() {
		tag := typ.Field(i).Tag.Get("arg")
		name, ok := strings.CutPrefix(tag, "subcommand:")
		if !ok {
			continue
		}
		if _, ok := subcommandClass[name]; !ok {
			t.Errorf("subcommand %q has no permission class", name)
		}
	}
	for name := range subcommandClass {
		if name == "ls" {
			continue // alias rewritten to list by preprocessArgs
		}
		if !slices.ContainsFunc(subcommandNames(), func(n string) bool { return n == name }) {
			t.Errorf("class for unknown subcommand %q", name)
		}
	}
}

func TestPermissionsShape(t *testing.T) {
	p := testPermissions(t)
	for _, l := range [][]string{p.Allow, p.Ask, p.Deny} {
		if !slices.IsSorted(l) {
			t.Errorf("not sorted: %q", l)
		}
	}
	for _, want := range []string{"Bash(work agents *)", "Bash(work ls *)", "Bash(work meta *)", "Bash(work run *)", "Bash(work sync *)"} {
		if !slices.Contains(p.Allow, want) {
			t.Errorf("allow lacks %s", want)
		}
	}
	for _, want := range []string{"Bash(work -*)", "Bash(work .)", "Bash(work . *)", "Bash(work rm *)",
		"Bash(script *)", "Bash(expect *)", "Bash(unbuffer *)"} {
		if !slices.Contains(p.Ask, want) {
			t.Errorf("ask lacks %s", want)
		}
	}
	// No ask rule may catch anything an allow rule is meant for.
	for _, a := range p.Allow {
		cmd := strings.TrimSuffix(strings.TrimPrefix(a, "Bash("), " *)")
		if d := decide(p, cmd+" x"); d != decideAllow {
			t.Errorf("%s: %q decides %s", a, cmd+" x", d)
		}
	}
}

func TestAgentsDocCommandsAllowed(t *testing.T) {
	p := testPermissions(t)
	cmds := docCommands(agentsDoc)
	if len(cmds) < 10 {
		t.Fatalf("only %d doc commands", len(cmds))
	}
	// Commands the doc names for the user, not for agents: Layout says how
	// stubs and worktrees get created, and Never says agents create them
	// only when asked; a job is the user's to run. Creating asks; work
	// run <job> is allowed because it refuses without a terminal.
	userOnly := map[string]ruleDecision{
		"work new <issue-url>": decideAsk,
		"work new <pr-url>":    decideAsk,
		"work new -b <branch>": decideAsk,
		"work .":               decideAsk,
		"work run <job>":       decideAllow,
	}
	for _, c := range cmds {
		filled := placeholderRe.ReplaceAllStringFunc(c, func(s string) string {
			return placeholderValues[placeholderRe.FindStringSubmatch(s)[1]]
		})
		want, ok := userOnly[c]
		if !ok {
			want = decideAllow
		}
		if d := decideLine(p, filled); d != want {
			t.Errorf("%q from docs/agents.md decides %s, want %s", filled, d, want)
		}
	}
	// Whole documented pipelines: every work segment allowed, the rest
	// (jq) left to the user's own rules.
	line := "work meta get -C /tmp/x | jq '.a' | work meta put -C /tmp/x"
	for _, seg := range pipelineSegments(line) {
		if strings.HasPrefix(seg, "work ") && decide(p, seg) != decideAllow {
			t.Errorf("pipeline segment %q not allowed", seg)
		}
	}
}

func TestPermissionsAsk(t *testing.T) {
	p := testPermissions(t)
	for _, cmd := range []string{
		"work rm x",
		"work -y rm x",
		"work -vy sync",
		"work -",
		"work .",
		"work . -r cloud",
		"work new https://github.com/o/engineering/issues/4400",
		"work edit .",
		"work install",
		"script -q /dev/null work run j",
		"expect -c 'spawn work run j'",
		"unbuffer work run j",
	} {
		if d := decideLine(p, cmd); d != decideAsk {
			t.Errorf("%q decides %s, want ask", cmd, d)
		}
	}
}

func TestPermissionsNoLooseMatch(t *testing.T) {
	p := testPermissions(t)
	for _, cmd := range []string{"work running", "work metadata", "workx sync", "scripted"} {
		if d := decide(p, cmd); d != decideNone {
			t.Errorf("%q decides %s, want none", cmd, d)
		}
	}
	if !bashRuleMatches("Bash(work run:*)", "work run j") || bashRuleMatches("Bash(work run:*)", "work running") {
		t.Errorf("legacy :* semantics wrong")
	}
}

func TestPermissionsNoExclusionNoWorkDeny(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		withGOOS(t, goos)
		var out bytes.Buffer
		if err := printPermissions(&out, io.Discard, "/home/u/w", "/home/u"); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), "excludedCommands") {
			t.Errorf("%s: excludedCommands emitted:\n%s", goos, out.String())
		}
		for _, r := range testPermissions(t).Deny {
			if strings.Contains(r, ".work") {
				t.Errorf("%s: deny rule names .work: %s", goos, r)
			}
		}
	}
}

// withGOOS sets permissionsGOOS for the test.
func withGOOS(t *testing.T, goos string) {
	t.Helper()
	saved := permissionsGOOS
	t.Cleanup(func() { permissionsGOOS = saved })
	permissionsGOOS = goos
}

func TestPermissionsSandboxDarwin(t *testing.T) {
	withGOOS(t, "darwin")
	cases := []struct{ work, home, want string }{
		{"/home/u/w", "/home/u", "~/w/*/*/.work"},
		{"/home/u/src/w", "/home/u/", "~/src/w/*/*/.work"},
		{"/srv/w", "/home/u", "//srv/w/*/*/.work"},
	}
	for _, tc := range cases {
		var out, errw bytes.Buffer
		if err := printPermissions(&out, &errw, tc.work, tc.home); err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Sandbox struct {
				Filesystem struct {
					AllowWrite []string `json:"allowWrite"`
				} `json:"filesystem"`
			} `json:"sandbox"`
		}
		if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		if got := doc.Sandbox.Filesystem.AllowWrite; !reflect.DeepEqual(got, []string{tc.want}) {
			t.Errorf("%s under %s: allowWrite = %q, want %q", tc.work, tc.home, got, tc.want)
		}
		if errw.Len() != 0 {
			t.Errorf("darwin printed a note: %q", errw.String())
		}
	}
}

func TestPermissionsSandboxOtherOS(t *testing.T) {
	withGOOS(t, "linux")
	var out, errw bytes.Buffer
	if err := printPermissions(&out, &errw, "/srv/w", "/home/u"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "sandbox") || strings.Contains(out.String(), "allowWrite") {
		t.Errorf("sandbox emitted off macOS:\n%s", out.String())
	}
	want := "note: sandbox allowWrite globs need macOS; add //srv/w to sandbox.filesystem.allowWrite " +
		"by hand if agents must write stub plans from other directories\n"
	if errw.String() != want {
		t.Errorf("note = %q\nwant %q", errw.String(), want)
	}
}

func TestAgentsPermissionsFlagParses(t *testing.T) {
	a := parseWork(t, []string{"work", "agents", "--permissions"})
	if a.Agents == nil || !a.Agents.Permissions {
		t.Errorf("parsed %+v", a.Agents)
	}
	if !strings.Contains(agentsDoc, "`work agents --permissions` prints the Claude Code permission rules that match these instructions.") {
		t.Errorf("docs/agents.md lacks the --permissions line")
	}
}

func TestPermissionsAskTerminalTyping(t *testing.T) {
	p := testPermissions(t)
	for _, cmd := range []string{
		"herdr pane run p1 'work run j'",
		"herdr pane send-text p1 y",
		"herdr pane send-keys p1 Enter",
		"herdr agent prompt a1 'answer y'",
		"herdr agent send-keys a1 y",
		"herdr agent start a1",
		"herdr --session s pane send-text p1 y",
		"herdr -s s agent prompt a1 y",
		"tmux send-keys -t 1 y Enter",
		"tmux send -t 1 y",
		"tmux -L x send-keys y",
		"tmux paste-buffer -t 1",
		"tmux list-panes",
	} {
		if d := decideLine(p, cmd); d != decideAsk {
			t.Errorf("%q decides %s, want ask", cmd, d)
		}
	}
	if !slices.Contains(p.Ask, "Bash(tmux *)") || slices.Contains(p.Ask, "Bash(tmux send-keys *)") {
		t.Errorf("tmux rules = %q", p.Ask)
	}
	for _, cmd := range []string{
		"herdr pane read p1",
		"herdr pane list",
		"herdr pane layout",
		"herdr pane current",
		"herdr pane wait-output p1 done",
		"herdr agent list",
		"herdr agent get a1",
		"herdr agent read a1",
		"herdr agent wait a1",
	} {
		if d := decide(p, cmd); d != decideNone {
			t.Errorf("%q decides %s, want none", cmd, d)
		}
	}
}
