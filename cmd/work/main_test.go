package main

import (
	"os"
	"testing"
)

// TestMain makes any unswapped GitHub lookup a test failure: a test that
// reaches one without a fake would otherwise call GitHub for real.
func TestMain(m *testing.M) {
	openPRsLookup = func() ([]ghPR, error) {
		panic("openPRsLookup called without a fake; swap it (see noGitHub)")
	}
	os.Exit(m.Run())
}
