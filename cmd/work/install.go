package main

import (
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/pterm/pterm"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
)

type installCmd struct {
	From string `arg:"--from" help:"source dir to build from (persisted for reuse)"`
}

// resolveBinaryTarget returns the path where `go install` would write the
// binary, matching Go's own precedence: GOBIN → GOPATH/bin → $HOME/go/bin.
// If `go env` fails (unusual), falls back to $HOME/go/bin.
func resolveBinaryTarget() string {
	if out, err := exec.Command("go", "env", "GOBIN").Output(); err == nil {
		if p := strings.TrimSpace(string(out)); p != "" {
			return path.Join(p, "work")
		}
	}
	if out, err := exec.Command("go", "env", "GOPATH").Output(); err == nil {
		if p := strings.TrimSpace(string(out)); p != "" {
			return path.Join(p, "bin", "work")
		}
	}
	return path.Join(os.Getenv("HOME"), "go", "bin", "work")
}

// sourcePathFile is the pre-config.toml single-line file that used to hold
// the source directory. Kept for one-shot migration in loadConfig.
func sourcePathFile() string {
	return path.Join(xdgConfigDir("work"), "source-path")
}

// runInstall builds the binary from source into the install target.
// It never edits rc files; cd support comes from `work init <shell>`.
//
// Target-path precedence: the running binary (so a rebuild replaces it in
// place) → `go env GOBIN` → `go env GOPATH/bin` → $HOME/go/bin.
//
// If the rc still holds the block old installs wrote, it prints how to
// replace that block with the `work init` line.
func runInstall(c *installCmd) error {
	target := installTarget()
	src, err := resolveSource(c.From)
	if err != nil {
		return fmt.Errorf("install: %w", err)
	}
	if err := buildBinary(src, target); err != nil {
		return fmt.Errorf("install: build: %w", err)
	}
	if err := persistSource(src); err != nil {
		pterm.Warning.Printfln("could not persist source path: %v", err)
	}
	pterm.Success.Printfln("built %s from %s", target, src)

	shell := path.Base(os.Getenv("SHELL"))
	for _, line := range shimAdvice(shell, shellRC(shell)) {
		pterm.Info.Println(line)
	}
	return nil
}

// installTarget returns where install writes the binary: the running
// executable when it is an installed `work`, else Go's install target.
// A `go run` binary lives in a temp dir and is skipped.
func installTarget() string {
	exe, err := os.Executable()
	if err == nil {
		if p, err := filepath.EvalSymlinks(exe); err == nil {
			exe = p
		}
		_, inTmp := plan.Subpath(os.TempDir(), exe)
		if path.Base(exe) == "work" && !inTmp {
			return exe
		}
	}
	return resolveBinaryTarget()
}

// shellFuncHeader is the first line of the block old `work install` runs
// wrote into rc files. findShimBlock looks for it so install can tell the
// user to swap the block for the `work init` line.
const shellFuncHeader = "# work - git worktree wrapper with cd support"

// initLine is the rc line that loads the shell function for shell.
func initLine(shell string) string {
	return fmt.Sprintf(`eval "$(work init %s)"`, shell)
}

// shimAdvice returns the lines install prints about cd support for shell,
// whose rc file is rc ("" when unknown). An old install block in rc gets
// replacement instructions; an rc that already loads `work init` gets none.
func shimAdvice(shell, rc string) []string {
	if !initShells[shell] || rc == "" {
		return []string{
			"for cd support, add to your rc: " + initLine("zsh") +
				" (or bash)",
		}
	}
	data, err := os.ReadFile(rc)
	if err != nil && !os.IsNotExist(err) {
		return []string{fmt.Sprintf("could not read %s: %v", rc, err)}
	}
	if _, _, found := findShimBlock(string(data)); found {
		return []string{
			fmt.Sprintf("%s has the old work() block (from %q to its "+
				"closing '}');", rc, shellFuncHeader),
			"replace that block with: " + initLine(shell),
		}
	}
	if strings.Contains(string(data), "work init") {
		return nil
	}
	return []string{
		fmt.Sprintf("for cd support, add to %s: %s", rc, initLine(shell)),
	}
}

// findShimBlock locates the block old installs wrote into rc files:
// from shellFuncHeader to the next `}` line.
// Returns byte offsets and whether it was found.
func findShimBlock(rc string) (start, end int, found bool) {
	i := strings.Index(rc, shellFuncHeader)
	if i < 0 {
		return 0, 0, false
	}
	// End is the first `}` on its own line after the header.
	rest := rc[i:]
	closeIdx := strings.Index(rest, "\n}\n")
	if closeIdx < 0 {
		// Handle trailing `}` at EOF without newline.
		if strings.HasSuffix(rest, "\n}") {
			return i, i + len(rest), true
		}
		return 0, 0, false
	}
	return i, i + closeIdx + len("\n}\n"), true
}

// resolveSource decides which module directory to build from, in priority
// order: --from flag → persisted path → cwd. Each candidate is normalized to
// the module dir (containing go.mod) — the caller may pass either the repo
// root or the module dir; both work.
func resolveSource(from string) (string, error) {
	if from != "" {
		mod, err := findModule(from)
		if err != nil {
			return "", fmt.Errorf("--from %s: %w", from, err)
		}
		return mod, nil
	}
	if p := loadPersistedSource(); p != "" {
		if mod, err := findModule(p); err == nil {
			return mod, nil
		}
		pterm.Warning.Printfln("persisted source %s no longer valid; falling back", p)
	}
	if cwd, err := os.Getwd(); err == nil {
		if mod, err := findModule(cwd); err == nil {
			return mod, nil
		}
	}
	return "", fmt.Errorf("no source found: pass --from <repo-or-module-path> once (persists for next time)")
}

// findModule normalizes a user-supplied path to the module directory (the one
// containing go.mod). Accepts either the repo root (…/dotfiles/work) or the
// module dir itself (…/dotfiles/work/cmd/work).
func findModule(dir string) (string, error) {
	if _, err := os.Stat(path.Join(dir, "go.mod")); err == nil {
		return dir, nil
	}
	if p := path.Join(dir, "cmd", "work"); pathExists(path.Join(p, "go.mod")) {
		return p, nil
	}
	return "", fmt.Errorf("no go.mod at %s or %s/cmd/work", dir, dir)
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// buildBinary runs `go build -o <target> .` inside the module dir.
// Streams go's stderr through so a build failure is visible.
func buildBinary(moduleDir, target string) error {
	if err := os.MkdirAll(path.Dir(target), 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", path.Dir(target), err)
	}
	cmd := exec.Command("go", "build", "-o", target, ".")
	cmd.Dir = moduleDir
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	pterm.Info.Printfln("building %s ← %s", target, moduleDir)
	return cmd.Run()
}

// loadPersistedSource returns the previously-saved source path from the
// config file, or "" if none is set. Falls back to the legacy single-line
// source-path file when the config doesn't have a value yet.
func loadPersistedSource() string {
	c, err := loadConfig()
	if err != nil {
		return ""
	}
	return c.Path.Source
}

// persistSource stores src in config.source.path. Always writes so a missing
// config.toml is created; the legacy single-line source-path file is removed
// on best-effort basis once the config is in place.
func persistSource(src string) error {
	c, err := loadConfig()
	if err != nil {
		return err
	}
	c.Path.Source = src
	if err := saveConfig(c); err != nil {
		return err
	}
	_ = os.Remove(sourcePathFile()) // legacy file, best-effort cleanup
	return nil
}

// shellRC returns the interactive rc path for the given shell name, honoring
// zsh's ZDOTDIR and XDG_CONFIG_HOME conventions.
func shellRC(shell string) string {
	home := os.Getenv("HOME")
	xdg := os.Getenv("XDG_CONFIG_HOME")
	if xdg == "" {
		xdg = path.Join(home, ".config")
	}

	switch shell {
	case "zsh":
		// zsh's canonical override: ZDOTDIR
		if zdot := os.Getenv("ZDOTDIR"); zdot != "" {
			return path.Join(zdot, ".zshrc")
		}
		// XDG-style layout many people use
		if p := path.Join(xdg, "zsh", ".zshrc"); fileExists(p) {
			return p
		}
		return path.Join(home, ".zshrc")
	case "bash":
		// XDG-style layout (non-standard but common)
		if p := path.Join(xdg, "bash", "bashrc"); fileExists(p) {
			return p
		}
		return path.Join(home, ".bashrc")
	}
	return ""
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
