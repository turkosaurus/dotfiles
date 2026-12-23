package main

import "testing"

func TestApplyPathConfigCleans(t *testing.T) {
	saved := defaultWorkDir
	t.Cleanup(func() { defaultWorkDir = saved })

	cases := []struct {
		name             string
		worktrees, tasks string
		wantWork         string
	}{
		{"set", "/a//b/", "", "/a/b"},
		{"tasks key ignored", "/a//b/", "/x//t/", "/a/b"},
		{"default kept", "", "", "/h/w"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defaultWorkDir = "/h//w/"
			var c config
			c.Path.Worktrees = tc.worktrees
			c.Path.Tasks = tc.tasks
			applyPathConfig(c)
			if defaultWorkDir != tc.wantWork {
				t.Errorf("work dir = %q, want %q", defaultWorkDir, tc.wantWork)
			}
		})
	}
}
