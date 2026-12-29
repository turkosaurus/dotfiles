// Package plantest holds the setup that tests of more than one package
// share: a temp work dir, plan locks, stubs, and GitHub fakes. Only
// _test.go files import it, so it is never linked into work.
package plantest

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/gh"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
)

// Swap sets *p to v for the test and restores it afterwards.
func Swap[T any](t *testing.T, p *T, v T) {
	t.Helper()
	saved := *p
	t.Cleanup(func() { *p = saved })
	*p = v
}

// WorkDir points plan.WorkDir at a fresh temp dir for the test and
// returns it.
func WorkDir(t *testing.T) string {
	t.Helper()
	Swap(t, &plan.WorkDir, t.TempDir())
	return plan.WorkDir
}

// ShortLock makes a held plan lock time out quickly.
func ShortLock(t *testing.T) {
	t.Helper()
	Swap(t, &plan.LockTimeout, 100*time.Millisecond)
}

// Lock holds dir's plan lock until the test ends.
func Lock(t *testing.T, dir string) {
	t.Helper()
	unlock, err := plan.Lock(dir)
	require.NoError(t, err, "plan.Lock")
	t.Cleanup(func() { _ = unlock() })
}

// WriteMeta writes p as dir's .work/meta.toml, creating dir.
func WriteMeta(t *testing.T, dir string, p plan.Plan) {
	t.Helper()
	p.Path = plan.MetaPath(dir)
	require.NoError(t, os.MkdirAll(dir, 0o755), "mkdir %s", dir)
	require.NoError(t, plan.Write(p), "write meta")
}

// Stub creates the working stub of issue url, titled probe, with the
// given deliverables. It returns the stub dir and its plan.
func Stub(t *testing.T, url string, ds ...plan.Deliverable) (string, plan.Plan) {
	t.Helper()
	p, err := plan.NewStub(plan.Issue{URL: url, Title: "probe"}, plan.StatusWorking, time.Time{})
	require.NoError(t, err)
	p.Issues[0].Deliverable = ds
	require.NoError(t, plan.Write(p))
	return filepath.Dir(filepath.Dir(p.Path)), p
}

// Planted makes a file outside any work dir that a planted symlink can
// point at, and returns its path and a check that it was never written.
func Planted(t *testing.T) (string, func()) {
	t.Helper()
	victim := filepath.Join(t.TempDir(), "zshrc")
	require.NoError(t, os.WriteFile(victim, []byte("keep\n"), 0o644))
	return victim, func() {
		t.Helper()
		data, err := os.ReadFile(victim)
		if assert.NoError(t, err, "read symlink target") {
			assert.Equal(t, "keep\n", string(data), "symlink target changed")
		}
	}
}

// IssueLookup is a GitHub issue lookup that finds every issue, with no
// linked PRs.
func IssueLookup(url string) (plan.Issue, []gh.PRRef, error) {
	return plan.Issue{URL: url}, nil, nil
}

// PRLookup returns a GitHub PR lookup serving prs that fails t on any
// other URL.
func PRLookup(t *testing.T, prs map[string]plan.PR) func(string) (plan.PR, []gh.IssueRef, error) {
	return func(url string) (plan.PR, []gh.IssueRef, error) {
		p, ok := prs[url]
		if !ok {
			assert.Fail(t, "unexpected PR lookup", url)
		}
		return p, nil, nil
	}
}

// IsolateHome points HOME and plan.WorkDir at a fresh temp dir, so no
// test in the calling package can read or write the real ~/w. Removing
// the dir is the OS's job; tests never delete.
func IsolateHome() error {
	dir, err := os.MkdirTemp("", "work-test-")
	if err != nil {
		return fmt.Errorf("temp home: %w", err)
	}
	if err := os.Setenv("HOME", dir); err != nil {
		return fmt.Errorf("set HOME: %w", err)
	}
	plan.WorkDir = filepath.Join(dir, "w")
	return nil
}
