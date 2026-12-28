package footer

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
)

// MergeResult is the outcome of a three-way merge of checked state.
// Local is the merged state to apply locally; Import reports that the
// local list must be replaced by GitHub's (see Merge); PushFooter
// reports that the merged footer differs from GitHub's; PullChanges lists
// keys taken from GitHub; Conflict, when set, means nothing may be
// written for this URL.
type MergeResult struct {
	Local       CheckState
	Import      bool
	PushFooter  bool
	PullChanges []string
	Conflict    string
}

// Merge merges checked state between base (the last footer sync
// agreed on with GitHub, "" when never synced), local (rendered from the
// plan), and remote (the footer on GitHub, "" when absent).
//
// Structure (items and confirmations): when remote and local
// differ, a change on one side only wins. Local changed: it is pushed.
// GitHub changed: its list is imported. Both changed, or GitHub's footer
// removed: a conflict. Checks: per item, a change on one side wins;
// differing values with no base to tell which side changed are a
// conflict. An imported item new to the list takes GitHub's value. A
// remote footer still holding old job lines is pushed to drop them.
func Merge(base, local, remote string) MergeResult {
	lp, rp, bp := Parse(local), Parse(remote), Parse(base)
	lc, rc, bc := lp.checks(), rp.checks(), bp.checks()
	ls, rs := lp.keys(), rp.keys()
	if remote == "" && base == "" {
		return MergeResult{Local: lc, PushFooter: local != ""}
	}
	ll, rl, bl := lp.layout(), rp.layout(), bp.layout()
	structural, importing := ll != rl, false
	switch {
	case !structural, rl == bl:
	case ll == bl && remote == "":
		return MergeResult{Conflict: "footer removed on GitHub"}
	case ll == bl:
		importing = true
	default:
		return MergeResult{Conflict: shapeConflict(ls, rs)}
	}
	keys := ls
	if importing {
		keys = rs
	}
	merged := CheckState{}
	var pulled, clashes []string
	for _, k := range keys {
		l, inLocal := lc[k]
		r, inRemote := rc[k]
		b, inBase := bc[k]
		switch {
		case !inRemote || inLocal && l == r:
			merged[k] = l
		case !inLocal:
			merged[k] = r
		case !inBase:
			clashes = append(clashes, fmt.Sprintf(
				"%s (local %s, GitHub %s, no earlier sync)",
				KeyLabel(k), Checkbox(l), Checkbox(r)))
		case l == b:
			merged[k] = r
			pulled = append(pulled, k)
		default:
			merged[k] = l
		}
	}
	if len(clashes) > 0 {
		return MergeResult{Conflict: "checked state differs: " + strings.Join(clashes, "; ")}
	}
	push := structural && !importing || rp.stale
	for _, k := range keys {
		if merged[k] != rc[k] {
			push = true
		}
	}
	return MergeResult{Local: merged, Import: importing, PushFooter: push, PullChanges: pulled}
}

// shapeConflict describes items present on only one side.
func shapeConflict(local, remote []string) string {
	var parts []string
	for _, k := range remote {
		if !slices.Contains(local, k) {
			parts = append(parts, "only on GitHub: "+KeyLabel(k))
		}
	}
	for _, k := range local {
		if !slices.Contains(remote, k) {
			parts = append(parts, "only local: "+KeyLabel(k))
		}
	}
	if len(parts) == 0 {
		parts = append(parts, "items reordered, or confirmations changed")
	}
	return "footer items changed on both sides: " + strings.Join(parts, "; ")
}

// KeyLabel renders a CheckState key as "Section: text".
func KeyLabel(k string) string {
	return strings.Replace(k, "\x00", ": ", 1)
}

// LineDiff is a minimal unified-style diff of two footers: unchanged lines
// prefixed with a space, removed with -, added with +.
func LineDiff(a, b string) string {
	al, bl := splitLines(a), splitLines(b)
	// Longest common subsequence table.
	lcs := make([][]int, len(al)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(bl)+1)
	}
	for i := len(al) - 1; i >= 0; i-- {
		for j := len(bl) - 1; j >= 0; j-- {
			if al[i] == bl[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var out bytes.Buffer
	i, j := 0, 0
	for i < len(al) || j < len(bl) {
		switch {
		case i < len(al) && j < len(bl) && al[i] == bl[j]:
			out.WriteString(" " + al[i] + "\n")
			i++
			j++
		case j < len(bl) && (i == len(al) || lcs[i][j+1] >= lcs[i+1][j]):
			out.WriteString("+" + bl[j] + "\n")
			j++
		default:
			out.WriteString("-" + al[i] + "\n")
			i++
		}
	}
	return out.String()
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}
