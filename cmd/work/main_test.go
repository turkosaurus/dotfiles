package main

import (
	"os"
	"testing"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/gh"
)

// TestMain makes any unswapped GitHub lookup a test failure: a test that
// reaches one without a fake would otherwise call GitHub for real.
func TestMain(m *testing.M) {
	openPRsLookup = func() ([]gh.PRRef, error) {
		panic("openPRsLookup called without a fake; swap it (see noGitHub)")
	}
	os.Exit(m.Run())
}
