package main

import (
	"embed"
	"fmt"
	"os"
	"path"
)

// scripts holds the bash files `work run` writes into .work/.
// They are the source of truth; edit them, not Go strings.
//
//go:embed scripts/*.sh
var scripts embed.FS

// writeLib writes lib.sh and template.sh into dir, overwriting both.
func writeLib(dir string) error {
	files := []struct {
		name string
		mode os.FileMode
	}{
		{"lib.sh", 0o644},
		{"template.sh", 0o755},
	}
	for _, f := range files {
		b, err := scripts.ReadFile("scripts/" + f.name)
		if err != nil {
			return fmt.Errorf("reading embedded %s: %w", f.name, err)
		}
		dst := path.Join(dir, f.name)
		if err := os.WriteFile(dst, b, f.mode); err != nil {
			return fmt.Errorf("writing %s: %w", dst, err)
		}
		// WriteFile leaves an existing file's mode alone.
		if err := os.Chmod(dst, f.mode); err != nil {
			return fmt.Errorf("chmod %s: %w", dst, err)
		}
	}
	return nil
}
