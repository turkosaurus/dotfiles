package plan_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plantest"
)

func TestLockPlanContention(t *testing.T) {
	plantest.ShortLock(t)
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, plan.DirName), plan.DirMode))
	plantest.Lock(t, dir)
	start := time.Now()
	unlock, err := plan.Lock(dir)
	if err == nil {
		_ = unlock()
	}
	require.Error(t, err, "second Lock succeeded while the first was held")
	assert.ErrorIs(t, err, plan.ErrLocked)
	assert.GreaterOrEqual(t, time.Since(start), plan.LockTimeout,
		"gave up before the lock timeout")
}

func TestLockPlanUnlock(t *testing.T) {
	plantest.ShortLock(t)
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, plan.DirName), plan.DirMode))
	unlock, err := plan.Lock(dir)
	require.NoError(t, err, "Lock")
	require.NoError(t, unlock(), "unlock")
	again, err := plan.Lock(dir)
	require.NoError(t, err, "Lock after unlock")
	require.NoError(t, again(), "unlock")
	assert.FileExists(t, filepath.Join(dir, plan.DirName, plan.LockFile),
		"lock file not kept")
}
