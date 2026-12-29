package plan_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
)

// TestMain points HOME and plan.WorkDir at a temp dir,
// so no test in this package can read or write the real ~/w.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "work-test-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "temp home: %v\n", err)
		os.Exit(1)
	}
	if err := os.Setenv("HOME", dir); err != nil {
		fmt.Fprintf(os.Stderr, "set HOME: %v\n", err)
		os.Exit(1)
	}
	plan.WorkDir = filepath.Join(dir, "w")
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
