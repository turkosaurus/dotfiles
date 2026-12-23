package main

import (
	"bytes"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/alexflint/go-arg"
)

func TestAgentsPrintsDoc(t *testing.T) {
	want, err := os.ReadFile("docs/agents.md")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := printAgents(&out); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), want) {
		t.Errorf("work agents output differs from docs/agents.md")
	}
	if !knownSubcommands["agents"] {
		t.Errorf("agents not a known subcommand")
	}
	a := parseWork(t, []string{"work", "agents"})
	if a.Agents == nil {
		t.Errorf("work agents did not parse to the agents subcommand")
	}
}

// placeholderValues stands in for <...> placeholders in documented
// commands.
var placeholderValues = map[string]string{
	"dir":       "/tmp/w/cloud/probe",
	"stub-dir":  "/tmp/w/engineering/4400",
	"job":       "staging-apply",
	"issue-url": "https://github.com/o/engineering/issues/4400",
	"pr-url":    "https://github.com/o/cloud/pull/12",
	"branch":    "feat-x",
}

var placeholderRe = regexp.MustCompile(`<([a-z-]+)>`)

// docCommands returns every `work ...` command in md: each pipeline stage
// that starts with work, in fenced bash blocks and in inline code spans
// that start with work.
func docCommands(md string) []string {
	var cmds []string
	var block strings.Builder
	inBash, inFence := false, false
	for _, line := range strings.Split(md, "\n") {
		if strings.HasPrefix(line, "```") {
			if inFence {
				if inBash {
					cmds = append(cmds, bashCommands(block.String())...)
				}
				inFence, inBash = false, false
				block.Reset()
				continue
			}
			inFence, inBash = true, strings.TrimPrefix(line, "```") == "bash"
			continue
		}
		if inFence {
			block.WriteString(line + "\n")
			continue
		}
		for _, m := range regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(line, -1) {
			if strings.HasPrefix(m[1], "work ") {
				cmds = append(cmds, bashCommands(m[1])...)
			}
		}
	}
	return cmds
}

// bashCommands splits a bash block into simple commands on unquoted |,
// newlines, and ;, joining backslash continuations and dropping
// comments, and keeps those that start with work.
func bashCommands(src string) []string {
	var cmds []string
	var cur strings.Builder
	var quote rune
	flush := func() {
		if c := strings.TrimSpace(cur.String()); strings.HasPrefix(c, "work ") || c == "work" {
			cmds = append(cmds, c)
		}
		cur.Reset()
	}
	rs := []rune(src)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
			cur.WriteRune(r)
		case r == '\'' || r == '"':
			quote = r
			cur.WriteRune(r)
		case r == '\\' && i+1 < len(rs) && rs[i+1] == '\n':
			i++
		case r == '#' && (i == 0 || rs[i-1] == ' ' || rs[i-1] == '\n'):
			for i < len(rs) && rs[i] != '\n' {
				i++
			}
			flush()
		case r == '|' || r == '\n' || r == ';':
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return cmds
}

// shellWords splits a command into words, honoring single and double
// quotes.
func shellWords(cmd string) []string {
	var words []string
	var cur strings.Builder
	var quote rune
	in := false
	for _, r := range cmd {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, in = r, true
		case r == ' ' || r == '\t':
			if in {
				words = append(words, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteRune(r)
			in = true
		}
	}
	if in {
		words = append(words, cur.String())
	}
	return words
}

// parseWork parses argv with main's preprocessing and the real parser.
func parseWork(t *testing.T, argv []string) args {
	t.Helper()
	a, err := tryParseWork(argv)
	if err != nil {
		t.Errorf("%q: %v", strings.Join(argv, " "), err)
	}
	return a
}

// tryParseWork parses argv as main does. A word that preprocessArgs turns
// into `pick <word>` is an error unless argv says pick: in documented
// commands it is a misspelled or removed subcommand, not a branch name.
func tryParseWork(argv []string) (args, error) {
	saved := os.Args
	defer func() { os.Args = saved }()
	os.Args = slices.Clone(argv)
	splitBundledShorts()
	hoistGlobals()
	preprocessArgs()
	var a args
	p, err := arg.NewParser(arg.Config{Program: "work"}, &a)
	if err != nil {
		return a, err
	}
	if err := p.Parse(os.Args[1:]); err != nil {
		return a, err
	}
	if a.Pick != nil && a.Pick.Name != "" && !slices.Contains(argv, "pick") {
		return a, fmt.Errorf("%q is not a subcommand", a.Pick.Name)
	}
	return a, nil
}

func TestAgentsDocCommandsParse(t *testing.T) {
	cmds := docCommands(agentsDoc)
	if len(cmds) < 10 {
		t.Fatalf("found only %d commands: %q", len(cmds), cmds)
	}
	for _, c := range cmds {
		filled := placeholderRe.ReplaceAllStringFunc(c, func(p string) string {
			v, ok := placeholderValues[placeholderRe.FindStringSubmatch(p)[1]]
			if !ok {
				t.Errorf("%q: unknown placeholder %s", c, p)
			}
			return v
		})
		parseWork(t, shellWords(filled))
	}
}

func TestDocCommandExtraction(t *testing.T) {
	md := "Run `work run -n <job>`, `ls`, and `work a | jq . | work b`.\n\n```bash\n" +
		"work meta get -C x \\\n  | jq '.a | .b' \\\n  | work meta put -C x  # note\n" +
		"work status; work list\n```\n\n```\nwork not-bash\n```\n"
	got := docCommands(md)
	want := []string{"work run -n <job>", "work a", "work b", "work meta get -C x", "work meta put -C x", "work status", "work list"}
	if !slices.Equal(got, want) {
		t.Errorf("docCommands = %q, want %q", got, want)
	}
	if _, err := tryParseWork([]string{"work", "meta", "get", "--bogus"}); err == nil {
		t.Errorf("unknown flag parsed")
	}
	if _, err := tryParseWork([]string{"work", "push"}); err == nil {
		t.Errorf("removed subcommand parsed")
	}
}

func TestAgentsDocMentionsSubcommands(t *testing.T) {
	cmds := docCommands(agentsDoc)
	for _, sub := range []string{"meta", "list", "status", "sync", "run", "new", "agents", "validate"} {
		found := slices.ContainsFunc(cmds, func(c string) bool {
			w := shellWords(c)
			return len(w) > 1 && w[1] == sub
		})
		if !found {
			t.Errorf("docs/agents.md never shows `work %s`", sub)
		}
	}
}
