package main

import "github.com/pterm/pterm"

type legendCmd struct{}

// runLegend prints the icon set the tool uses (type + state), in their
// colors, so the user can see which glyphs render in their terminal font.
func runLegend(_ *legendCmd) error {
	rows := pterm.TableData{
		{"glyph", "meaning"},
		{roleWorktree.Sprint(iconWorktree), "worktree"},
		{roleStub.Sprint(iconStub), "issue stub (not started)"},
	}
	for _, s := range []struct {
		state
		meaning string
	}{
		{stateOpen, "open"},
		{stateWaiting, "waiting"},
		{stateWorking, "working"},
		{stateDone, "closed: PR merged or issue completed"},
		{stateDropped, "closed: PR closed unmerged or issue not planned"},
		{stateBroken, "broken: .work/meta.toml won't parse"},
		{stateUnknown, "unknown: no .work/meta.toml"},
	} {
		rows = append(rows, []string{stateStyle(s.state).Sprint(stateIcon(s.state)), s.meaning})
	}
	return pterm.DefaultTable.WithHasHeader().WithData(rows).Render()
}
