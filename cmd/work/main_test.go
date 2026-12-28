package main

import (
	"os"
	"testing"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/gh"
)

// TestMain makes any unswapped GitHub lookup a test failure: a test that
// reaches one without a fake would otherwise call GitHub for real.
// It also drops an inherited $WORK_NEXT so no test writes the caller's file.
func TestMain(m *testing.M) {
	if err := os.Unsetenv(nextEnv); err != nil {
		panic(err)
	}
	openPRsLookup = func() ([]gh.PRRef, error) {
		panic("openPRsLookup called without a fake; swap it (see noGitHub)")
	}
	os.Exit(m.Run())
}
