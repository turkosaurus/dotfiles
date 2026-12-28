package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/turkosaurus/dotfiles/cmd/work/internal/plantest"
)

func TestMetaPutLocked(t *testing.T) {
	plantest.ShortLock(t)
	dir, js := metaFixture(t)
	before := planFiles(t, dir)
	plantest.Lock(t, dir)
	out, err := putJSON(t, dir, js, func(tree map[string]any) {
		tree["title"] = "changed"
	})
	require.Error(t, err, "metaPut succeeded while locked:\n%s", out)
	assert.Regexp(t, `^status=error\nreason=`, out)
	assert.Contains(t, out, "locked by another work command")
	assert.Equal(t, before, planFiles(t, dir), "plan changed while locked")
}
