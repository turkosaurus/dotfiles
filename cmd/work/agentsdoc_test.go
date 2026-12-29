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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAgentsPrintsDoc(t *testing.T) {
	want, err := os.ReadFile("docs/agents.md")
	require.NoError(t, err)
	var out bytes.Buffer
	require.NoError(t, printAgents(&out))
	assert.True(t, bytes.HasPrefix(out.Bytes(), want),
		"work agents output does not start with docs/agents.md")
	tmpl, err := os.ReadFile("internal/job/scripts/template.sh")
	require.NoError(t, err)
	assert.Contains(t, out.String(), string(tmpl),
		"work agents output lacks internal/job/scripts/template.sh")
	a := parseWork(t, []string{"work", "agents"})
	assert.NotNil(t, a.Agents, "work agents did not parse to the agents subcommand")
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
	assert.NoError(t, err, "%q", strings.Join(argv, " "))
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
	require.GreaterOrEqual(t, len(cmds), 10, "found only %d commands: %q", len(cmds), cmds)
	for _, c := range cmds {
		filled := placeholderRe.ReplaceAllStringFunc(c, func(p string) string {
			v, ok := placeholderValues[placeholderRe.FindStringSubmatch(p)[1]]
			assert.True(t, ok, "%q: unknown placeholder %s", c, p)
			return v
		})
		parseWork(t, shellWords(filled))
	}
}

func TestDocCommandExtraction(t *testing.T) {
	md := "Run `work exec -n <job>`, `ls`, and `work a | jq . | work b`.\n\n```bash\n" +
		"work meta get -C x \\\n  | jq '.a | .b' \\\n  | work meta put -C x  # note\n" +
		"work status; work list\n```\n\n```\nwork not-bash\n```\n"
	want := []string{"work exec -n <job>", "work a", "work b", "work meta get -C x", "work meta put -C x", "work status", "work list"}
	assert.Equal(t, want, docCommands(md))
	_, err := tryParseWork([]string{"work", "meta", "get", "--bogus"})
	assert.Error(t, err, "unknown flag parsed")
	for _, gone := range []string{"push", "fetch", "update"} {
		_, err := tryParseWork([]string{"work", gone})
		assert.Error(t, err, "removed subcommand %s parsed", gone)
	}
}

func TestAgentsDocMentionsSubcommands(t *testing.T) {
	cmds := docCommands(agentsDoc)
	for _, sub := range []string{"meta", "list", "status", "sync", "exec", "new", "agents", "validate"} {
		found := slices.ContainsFunc(cmds, func(c string) bool {
			w := shellWords(c)
			return len(w) > 1 && w[1] == sub
		})
		assert.True(t, found, "docs/agents.md never shows `work %s`", sub)
	}
}
