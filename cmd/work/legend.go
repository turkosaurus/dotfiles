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
		{roleWorktree.Sprint(iconMain), "main checkout outside ~/w, off its default branch"},
	}
	for _, s := range []struct {
		state
		meaning string
	}{
		{stateOpen, "open"},
		{stateWaiting, "waiting"},
		{stateWorking, "working"},
		{stateCompleted, "completed: PR merged or issue completed"},
		{stateNotPlanned, "not planned: PR closed unmerged, issue not planned or duplicate"},
		{stateBroken, "broken: .work/meta.toml won't parse"},
		{stateUnknown, "unknown: no .work/meta.toml"},
	} {
		rows = append(rows, []string{stateStyle(s.state).Sprint(stateIcon(s.state)), s.meaning})
	}
	return pterm.DefaultTable.WithHasHeader().WithData(rows).Render()
}
