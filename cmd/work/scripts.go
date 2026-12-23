package main

import (
	"embed"
	"errors"
	"fmt"
	"os"
	"path"
)

// scripts holds the bash files `work run` writes into .work/.
// They are the source of truth; edit them, not Go strings.
//
//go:embed scripts/*.sh
var scripts embed.FS

// writeLib writes lib.sh and template.sh into dir, replacing both. Each
// is written to a temp file in dir and renamed into place, so a symlink
// at the destination is replaced, never followed. A destination that
// exists as anything else but a regular file is refused.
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
		if err := writeReplacing(dst, b, f.mode); err != nil {
			return err
		}
	}
	return nil
}

// writeReplacing writes data to dst via a temp file and rename.
func writeReplacing(dst string, data []byte, mode os.FileMode) error {
	fi, err := os.Lstat(dst)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return fmt.Errorf("checking %s: %w", dst, err)
	case !fi.Mode().IsRegular() && fi.Mode()&os.ModeSymlink == 0:
		return fmt.Errorf("%s exists and is not a regular file; refusing", dst)
	}
	tmp, err := os.CreateTemp(path.Dir(dst), "."+path.Base(dst)+".tmp-*")
	if err != nil {
		return fmt.Errorf("writing %s: %w", dst, err)
	}
	name := tmp.Name()
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr, os.Chmod(name, mode)); err != nil {
		os.Remove(name)
		return fmt.Errorf("writing %s: %w", dst, err)
	}
	if err := os.Rename(name, dst); err != nil {
		os.Remove(name)
		return fmt.Errorf("writing %s: %w", dst, err)
	}
	return nil
}
