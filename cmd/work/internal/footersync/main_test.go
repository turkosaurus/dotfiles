package footersync

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/gh"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
)

// TestMain makes any GitHub call that a test did not fake fail loudly,
// and points the work dir away from ~/w for a test that forgets to.
func TestMain(m *testing.M) {
	gh.Block(func(entry string) {
		panic("gh: " + entry + " reached GitHub without a fake; use syncer or noGitHub")
	})
	tmp, err := os.MkdirTemp("", "footersync-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "TestMain:", err)
		os.Exit(1)
	}
	plan.WorkDir = tmp
	os.Exit(m.Run())
}

func TestDefaultsBlocked(t *testing.T) {
	const issue = "https://github.com/o/r/issues/1"
	s := Syncer{}.withDefaults()
	for entry, call := range map[string]func(){
		"gh: graphql client": func() { _, _, _ = s.Issue(issue) },
		"gh: gh issue view":  func() { _, _ = s.Store.Body(issue) },
		"gh: gh issue edit":  func() { _ = s.Store.SetBody(issue, "x") },
	} {
		v := func() (v any) {
			defer func() { v = recover() }()
			call()
			return nil
		}()
		assert.True(t, strings.HasPrefix(fmt.Sprint(v), entry+" reached GitHub"),
			"%s: guard fired as %v", entry, v)
	}
}
