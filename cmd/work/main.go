package main

import (
	"errors"
	"os"
	"reflect"
	"strings"

	"github.com/alexflint/go-arg"
	"github.com/pterm/pterm"
)

type args struct {
	Verbose bool `arg:"-v,--verbose" help:"verbose output"`
	Quiet   bool `arg:"-q,--quiet" help:"suppress INFO/SUCCESS; only WARN and ERROR"`
	Yes     bool `arg:"-y,--yes" help:"assume yes to all prompts"`
	Sprint  bool `arg:"-s,--sprint" help:"filter picker/list to sprint items"`

	List    *listCmd    `arg:"subcommand:list" help:"list worktrees and issue stubs (alias: ls)"`
	Pick    *pickCmd    `arg:"subcommand:pick" help:"pick a worktree (empty → fzf; name → navigate)"`
	Main    *mainCmd    `arg:"subcommand:main" help:"switch to the main worktree"`
	Prev    *prevCmd    `arg:"subcommand:-" help:"previous worktree"`
	New     *newCmd     `arg:"subcommand:new" help:"create a worktree ('.' or a PR URL) or an issue stub (issue URL)"`
	Status  *statusCmd  `arg:"subcommand:status" help:"show the plan here (no plan here → work ls -wW)"`
	Set     *setCmd     `arg:"subcommand:set" help:"multiselect + set status/due"`
	Edit    *editCmd    `arg:"subcommand:edit" help:"edit .work/meta.toml (--review, --issue; -a for batch status editor)"`
	Clean   *cleanCmd   `arg:"subcommand:clean" help:"remove worktrees with merged/closed PRs"`
	Rm      *rmCmd      `arg:"subcommand:rm" help:"remove a worktree"`
	Sync    *syncCmd    `arg:"subcommand:sync" help:"refresh plans from github, then offer pending footer updates ([y/N], terminal only)"`
	Install *installCmd `arg:"subcommand:install" help:"install the shim into your shellrc"`
	Legend   *legendCmd   `arg:"subcommand:legend" help:"print the icon legend"`
	Validate *validateCmd `arg:"subcommand:validate" help:"parse .work/meta.toml and review.toml (-a for every plan)"`
	Config   *configCmd   `arg:"subcommand:config" help:"open ~/.config/work/config.toml in $EDITOR"`
	Merge    *mergeCmd    `arg:"subcommand:merge" help:"merge multiple plans into one"`
	Run      *runCmd      `arg:"subcommand:run" help:"review and run .work/<job>.sh, logging to .work/<job>.log"`
	Agents   *agentsCmd   `arg:"subcommand:agents" help:"print instructions for agents (read before touching plans or jobs)"`
	Meta     *metaCmd     `arg:"subcommand:meta" help:"read or replace .work/meta.toml as JSON (agent edit surface)"`
}

// permClass is how `work agents --permissions` treats a subcommand.
type permClass int

const (
	// permAllow: safe for agents. Read-only, writes only .work plan files
	// through validation, or refuses without a terminal.
	permAllow permClass = iota
	// permAsk: acts without a terminal or opens an editor.
	permAsk
)

// subcommandClass classifies every subcommand in args (and the ls alias)
// for `work agents --permissions`. A subcommand missing here fails
// TestEverySubcommandClassified.
var subcommandClass = map[string]permClass{
	"agents":   permAllow,
	"list":     permAllow,
	"ls":       permAllow,
	"status":   permAllow,
	"legend":   permAllow,
	"validate": permAllow,
	"meta":     permAllow,
	"run":      permAllow,
	"sync":     permAllow,
	"pick":     permAllow,
	"main":     permAllow,
	"new":      permAsk,
	"set":      permAsk,
	"edit":     permAsk,
	"rm":       permAsk,
	"clean":    permAsk,
	"merge":    permAsk,
	"install":  permAsk,
	"config":   permAsk,
	"-":        permAsk, // work - (prev); covered by Bash(work -*)
}

// subcommandNames returns the subcommand names declared in args.
func subcommandNames() []string {
	var names []string
	typ := reflect.TypeOf(args{})
	for i := range typ.NumField() {
		if name, ok := strings.CutPrefix(typ.Field(i).Tag.Get("arg"), "subcommand:"); ok {
			names = append(names, name)
		}
	}
	return names
}

type configCmd struct{}

type mergeCmd struct{}

type syncCmd struct {
	All    bool `arg:"-a,--all" help:"sync every worktree and stub (default: current only)"`
	DryRun bool `arg:"-d,--dry-run" help:"preview sprint changes without writing; offers no github updates"`
}

func (args) Description() string {
	return "work: manage worktrees, issue stubs, and their plans under ~/w"
}

// knownSubcommands lists tokens go-arg recognizes as a subcommand name.
// Anything else in that position becomes `pick <arg>` via preprocessArgs.
var knownSubcommands = map[string]bool{
	"pick": true, "new": true, "main": true, "-": true,
	"status": true, "set": true, "edit": true, "rm": true, "clean": true, "list": true, "sync": true,
	"install": true, "legend": true, "validate": true, "config": true, "merge": true,
	"run": true, "meta": true, "agents": true,
}

// globalFlags are the top-level flags that must precede a subcommand.
var globalFlags = map[string]bool{
	"-v": true, "--verbose": true,
	"-q": true, "--quiet": true,
	"-y": true, "--yes": true,
	"-h": true, "--help": true,
	"-s": true, "--sprint": true,
}

// splitBundledShorts turns POSIX-style bundled shorts (like -bWy) into
// individual flags (-b -W -y) so go-arg can parse them. Assumes all short
// flags are boolean (safe today — we have no value-taking shorts).
// Preserves os.Args[0] and leaves long flags (--foo) and value-carrying
// arguments (--k=v, -k=v) untouched.
func splitBundledShorts() {
	out := make([]string, 0, len(os.Args))
	out = append(out, os.Args[0])
	for _, a := range os.Args[1:] {
		if len(a) > 2 && strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && !strings.ContainsRune(a, '=') {
			for _, r := range a[1:] {
				out = append(out, "-"+string(r))
			}
			continue
		}
		out = append(out, a)
	}
	os.Args = out
}

// hoistGlobals pulls any global-flag tokens to the front of os.Args so
// they land before the subcommand insertion in preprocessArgs. Lets the
// user bundle a global short with subcommand shorts (e.g. `work -wWs`
// works the same as `work -s -wW`). Preserves the relative order of both
// the hoisted globals and the remaining tokens. Only the bare-flag and
// `--flag=value` forms are recognized as globals — a globals list with
// value-following tokens would need a companion skip, which we don't
// currently have.
//
// -h/--help is deliberately NOT hoisted: keeping it after a subcommand
// (e.g. `work new -h`) lets go-arg render subcommand-specific help.
func hoistGlobals() {
	globals := []string{os.Args[0]}
	rest := []string{}
	for _, a := range os.Args[1:] {
		key := a
		if eq := strings.IndexByte(a, '='); eq > 0 {
			key = a[:eq]
		}
		if key == "-h" || key == "--help" {
			rest = append(rest, a)
			continue
		}
		if globalFlags[key] {
			globals = append(globals, a)
		} else {
			rest = append(rest, a)
		}
	}
	os.Args = append(globals, rest...)
}

// preprocessArgs rewrites terse forms so go-arg sees a real subcommand:
//   - no args              → "pick"
//   - only globals         → "pick" (e.g., `work -v`)
//   - "help"               → "-h"
//   - "ls"                 → "list"
//   - "."                  → "new ."
//   - "<branch>"           → "pick <branch>"
//   - "-c" / "-w" / etc.   → "pick -c" / "pick -w" (subcommand-scoped flag → pick)
//
// `-` (bare dash) is the `prev` subcommand; left alone.
func preprocessArgs() {
	// Skip past global flags. All current globals are bool, so no
	// value-following-token bookkeeping needed.
	i := 1
	for i < len(os.Args) {
		tok := os.Args[i]
		if eq := strings.IndexByte(tok, '='); eq > 0 {
			key := tok[:eq]
			if globalFlags[key] {
				i++
				continue
			}
			break
		}
		if !globalFlags[tok] {
			break
		}
		i++
	}
	if i >= len(os.Args) {
		os.Args = append(os.Args, "pick")
		return
	}
	tok := os.Args[i]

	switch tok {
	case "help":
		os.Args[i] = "-h"
		return
	case "ls":
		os.Args[i] = "list"
		return
	case ".":
		out := append([]string(nil), os.Args[:i]...)
		out = append(out, "new", ".")
		out = append(out, os.Args[i+1:]...)
		os.Args = out
		return
	case "-":
		return // bare dash IS the `prev` subcommand
	}
	if knownSubcommands[tok] {
		return
	}
	// Either a branch positional or a subcommand-scoped flag (e.g., -c).
	// Insert "pick" here so go-arg parses it as a pickCmd arg.
	out := append([]string(nil), os.Args[:i]...)
	out = append(out, "pick")
	out = append(out, os.Args[i:]...)
	os.Args = out
}

func main() {
	splitBundledShorts()
	hoistGlobals()
	preprocessArgs()

	var a args
	arg.MustParse(&a)

	if a.Verbose {
		log = log.WithLevel(pterm.LogLevelDebug)
		verboseMode = true
	}
	if a.Quiet {
		setQuietMode()
	}
	confirmYes = a.Yes
	if a.Sprint {
		setSprintFilter()
	}
	log.Debug("verbose mode enabled")

	if err := setupDirs(); err != nil {
		pterm.Error.Println(err)
		os.Exit(1)
	}

	if err := dispatch(&a); err != nil {
		var ee exitError
		if errors.As(err, &ee) {
			os.Exit(ee.code)
		}
		// Empty message = the subcommand already printed. Non-empty = summary
		// exit reason; print once here.
		if err.Error() != "" {
			pterm.Error.Println(err)
		}
		os.Exit(1)
	}
}

func dispatch(a *args) error {
	switch {
	case a.Pick != nil:
		return runPick(a.Pick)
	case a.New != nil:
		return runNew(a.New)
	case a.Main != nil:
		return runMain(a.Main)
	case a.Prev != nil:
		return runPrev(a.Prev)
	case a.Status != nil:
		return runStatus(a.Status)
	case a.Set != nil:
		return runSet(a.Set)
	case a.Edit != nil:
		return runEdit(a.Edit)
	case a.Rm != nil:
		return runRm(a.Rm)
	case a.Clean != nil:
		return runClean(a.Clean)
	case a.List != nil:
		return runList(a.List)
	case a.Sync != nil:
		return runSync(a.Sync)
	case a.Install != nil:
		return runInstall(a.Install)
	case a.Legend != nil:
		return runLegend(a.Legend)
	case a.Validate != nil:
		return runValidate(a.Validate)
	case a.Config != nil:
		return runConfig(a.Config)
	case a.Merge != nil:
		return runMerge(a.Merge)
	case a.Run != nil:
		return runRun(a.Run)
	case a.Meta != nil:
		return runMeta(a.Meta)
	case a.Agents != nil:
		return runAgents(a.Agents)
	}
	// Fallthrough (shouldn't happen: preprocessArgs inserts "pick" for no-args).
	return runPick(&pickCmd{})
}
