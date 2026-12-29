package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/turkosaurus/dotfiles/cmd/work/internal/plan"
)

type metaCmd struct {
	Get *metaGetCmd `arg:"subcommand:get" help:"print the plan as JSON"`
	Put *metaPutCmd `arg:"subcommand:put" help:"replace the plan with JSON from stdin"`
}

type metaGetCmd struct {
	Dir string `arg:"-C,--dir" help:"worktree dir (default: current)"`
}

type metaPutCmd struct {
	Dir string `arg:"-C,--dir" help:"worktree dir (default: current)"`
}

func runMeta(c *metaCmd) error {
	switch {
	case c.Get != nil:
		dir, err := metaDir(c.Get.Dir)
		if err != nil {
			return err
		}
		return metaGet(dir, os.Stdout)
	case c.Put != nil:
		dir, err := metaDir(c.Put.Dir)
		if err != nil {
			fmt.Fprintf(os.Stdout, "status=error\nreason=%s\n", oneLine(err))
			return exitWith(1)
		}
		return metaPut(dir, os.Stdin, os.Stdout)
	}
	return fmt.Errorf("meta: want get or put")
}

// metaDir resolves --dir, defaulting to the current directory.
func metaDir(dir string) (string, error) {
	if dir != "" {
		return dir, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("meta: %w", err)
	}
	return cwd, nil
}

// metaGet prints dir's plan, review comments included, as indented JSON.
func metaGet(dir string, out io.Writer) error {
	p, err := plan.Read(plan.PathFor(dir))
	if err != nil {
		return fmt.Errorf("meta get: %w", err)
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return fmt.Errorf("meta get: marshal: %w", err)
	}
	if _, err := fmt.Fprintf(out, "%s\n", data); err != nil {
		return fmt.Errorf("meta get: %w", err)
	}
	return nil
}

// metaPut replaces dir's plan with one JSON plan read from in. It prints
// one receipt per changed leaf then status=ok, or status=error with a
// reason and returns exit code 1 without writing anything.
func metaPut(dir string, in io.Reader, out io.Writer) error {
	recs, err := applyMetaPut(dir, in)
	if err != nil {
		fmt.Fprintf(out, "status=error\nreason=%s\n", oneLine(err))
		return exitWith(1)
	}
	for _, r := range recs {
		fmt.Fprintln(out, r)
	}
	fmt.Fprintln(out, "status=ok")
	return nil
}

// applyMetaPut decodes, validates, and writes the plan, returning the
// receipts. Review comments survive omission; see plan.KeepComments.
// The target is the path `meta get` reads.
// Writing needs an existing meta.toml; seeding belongs to work new and
// ensurePlanFile, so an unmigrated dir is refused.
func applyMetaPut(dir string, in io.Reader) (_ []string, err error) {
	unlock, err := plan.Lock(dir)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	planPath := plan.PathFor(dir)
	old, err := plan.Read(planPath)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(in)
	dec.DisallowUnknownFields()
	var p plan.Plan
	if err := dec.Decode(&p); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("decode: trailing data after plan")
	}
	if err := plan.Validate(dir, p); err != nil {
		return nil, err
	}
	if err := plan.KeepComments(old, &p); err != nil {
		return nil, err
	}
	recs := receipts(old, p)
	if len(recs) == 0 {
		return nil, nil
	}
	p.Path = planPath
	if err := plan.Write(p); err != nil {
		return nil, err
	}
	return recs, nil
}

// receipts compares old and new as generic JSON trees and returns one
// `target=<path>\naction=set|add|remove` block per changed leaf, sorted by
// object key and array index. A null and an empty array are the same.
func receipts(old, new plan.Plan) []string {
	var out []string
	diffJSON("", jsonTree(old), jsonTree(new), &out)
	return out
}

// jsonTree round-trips v through encoding/json into maps, slices, and
// scalars. The plan types always marshal, so errors cannot occur.
func jsonTree(v any) any {
	data, _ := json.Marshal(v)
	var tree any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	_ = dec.Decode(&tree)
	return tree
}

func diffJSON(path string, a, b any, out *[]string) {
	am, aObj := a.(map[string]any)
	bm, bObj := b.(map[string]any)
	if aObj && bObj {
		keys := make([]string, 0, len(am)+len(bm))
		for k := range am {
			keys = append(keys, k)
		}
		for k := range bm {
			if _, ok := am[k]; !ok {
				keys = append(keys, k)
			}
		}
		slices.Sort(keys)
		for _, k := range keys {
			child := k
			if path != "" {
				child = path + "." + k
			}
			av, aok := am[k]
			bv, bok := bm[k]
			switch {
			case !aok && !isEmpty(bv):
				*out = append(*out, receipt(child, "add"))
			case !bok && !isEmpty(av):
				*out = append(*out, receipt(child, "remove"))
			case aok && bok:
				diffJSON(child, av, bv, out)
			}
		}
		return
	}
	as, aArr := asArray(a)
	bs, bArr := asArray(b)
	if aArr && bArr {
		for i := range max(len(as), len(bs)) {
			child := fmt.Sprintf("%s[%d]", path, i)
			switch {
			case i >= len(as):
				*out = append(*out, receipt(child, "add"))
			case i >= len(bs):
				*out = append(*out, receipt(child, "remove"))
			default:
				diffJSON(child, as[i], bs[i], out)
			}
		}
		return
	}
	if !jsonEqual(a, b) {
		*out = append(*out, receipt(path, "set"))
	}
}

// asArray treats null as an empty array so `[]` and null compare equal.
func asArray(v any) ([]any, bool) {
	if v == nil {
		return nil, true
	}
	s, ok := v.([]any)
	return s, ok
}

func isEmpty(v any) bool {
	s, ok := asArray(v)
	return ok && len(s) == 0
}

func jsonEqual(a, b any) bool {
	ad, _ := json.Marshal(a)
	bd, _ := json.Marshal(b)
	return bytes.Equal(ad, bd)
}

func receipt(target, action string) string {
	return "target=" + target + "\naction=" + action
}

// oneLine flattens err so a reason= value stays on one line.
func oneLine(err error) string {
	return strings.ReplaceAll(err.Error(), "\n", " ")
}
