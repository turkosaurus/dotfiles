package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/pelletier/go-toml/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
)

func TestApplyPathConfigCleans(t *testing.T) {
	saved := defaultWorkDir
	t.Cleanup(func() { setWorkDir(saved) })

	cases := []struct {
		name      string
		worktrees string
		wantWork  string
	}{
		{"set", "/a//b/", "/a/b"},
		{"default kept", "", "/h/w"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defaultWorkDir = "/h//w/"
			var c config
			c.Path.Worktrees = tc.worktrees
			applyPathConfig(c)
			assert.Equal(t, tc.wantWork, defaultWorkDir, "defaultWorkDir")
			assert.Equal(t, tc.wantWork, plan.WorkDir, "plan.WorkDir")
		})
	}
}

func TestConfigBranchPrefix(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "xdg"))
	cfg := filepath.Join(tmp, "config.toml")
	t.Setenv("WORK_CONFIG", cfg)
	require.NoError(t, os.WriteFile(cfg, []byte("[path]\nbranch_prefix = 'jay-'\n"), 0o644))
	c, err := loadConfig()
	require.NoError(t, err)
	assert.Equal(t, "jay-", c.Path.BranchPrefix)
	var tmpl config
	require.NoError(t, toml.Unmarshal([]byte(defaultConfigTemplate), &tmpl), "template")
	assert.Contains(t, defaultConfigTemplate, "branch_prefix")
}
