package plan_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/plantest"
)

// TestMain points HOME and plan.WorkDir at a temp dir,
// so no test in this package can read or write the real ~/w.
func TestMain(m *testing.M) {
	if err := plantest.IsolateHome(); err != nil {
		fmt.Fprintln(os.Stderr, "TestMain:", err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}
