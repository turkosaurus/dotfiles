package main

import (
	"fmt"
	"os"

	"github.com/pterm/pterm"
)

// setupDirs applies the [path] config to the runtime defaults, then
// ensures defaultWorkDir exists, prompting first unless --yes.
func setupDirs() error {
	if c, err := loadConfig(); err == nil {
		applyPathConfig(c)
	}
	_, err := os.Stat(defaultWorkDir)
	switch {
	case err == nil:
		log.Debug("directory exists", log.Args("path", defaultWorkDir))
		return nil
	case !os.IsNotExist(err):
		return fmt.Errorf("stat %s: %w", defaultWorkDir, err)
	}
	pterm.Warning.Printfln("missing: %s", defaultWorkDir)
	if !confirm("create this directory?") {
		return fmt.Errorf("setup cancelled")
	}
	if err := os.MkdirAll(defaultWorkDir, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", defaultWorkDir, err)
	}
	pterm.Success.Printfln("created %s", defaultWorkDir)
	return nil
}
