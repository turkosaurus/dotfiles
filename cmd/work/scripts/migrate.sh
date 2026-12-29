#!/usr/bin/env bash
# migrate.sh converts legacy plan.toml files to the .work/ layout.
#
# Usage: migrate.sh [-n] [-o REPO/BRANCH] [WORKDIR]
#
#   -n       dry run: convert and validate in a temp dir, print what
#            would change, and touch nothing under WORKDIR.
#   -o       only migrate WORKDIR/REPO/BRANCH; error when it isn't there.
#   WORKDIR  the root holding <repo>/<branch> worktrees (default ~/w).
#
# For every WORKDIR/<repo>/<branch>/plan.toml with no .work/meta.toml:
#   1. convert it with yq and jq: a singular [pr] becomes [[pr]], blank
#      issues and PRs are dropped, and tasks[] become checklist items
#      (each task's first non-empty line, footnote marker stripped and
#      duplicates dropped, becomes an unchecked deliverable on the first
#      issue, or a change item on the first PR when there is no issue;
#      a task's later lines, and duplicates, stay only in the backup,
#      and each shortened task gets a note),
#   2. stage .work/meta.toml and .work/review.toml in a temp tree and
#      check them with the work binary (meta get, validate),
#   3. copy plan.toml byte-for-byte to .work/plan.toml.bak,
#   4. copy the staged files into .work/ and check them again in place,
#   5. only then remove plan.toml.
# plan.toml is read once into a private snapshot; steps 1 and 3 use the
# snapshot, and step 5 runs only if plan.toml still matches it.
# A worktree whose dir, .work, plan.toml or .work/meta.toml is a symlink,
# or whose .work/ already holds review.toml or plan.toml.bak, fails before
# anything is written.
# Any failure undoes steps 3-4 for that worktree and leaves plan.toml
# untouched. Tasks in a plan with no issue or PR are reported and kept
# only in the backup. Legacy task files under WORKDIR/t are left alone.
#
# Needs yq (mikefarah v4), jq, and go: the script builds work from the
# checkout it sits in, so the binary matches the script. Set $WORK_BIN
# to use a binary you built from this same commit instead. Afterwards
# run `work sync -a`, which moves issue checklists from worktrees into
# each issue's stub.

usage() {
  echo "usage: $(basename "$0") [-n] [-o REPO/BRANCH] [WORKDIR]" >&2
}

die() {
  echo "migrate: $*" >&2
  exit 1
}

dry=0
only=""
while getopts ":no:h" opt; do
  case $opt in
    n) dry=1 ;;
    o) only=${OPTARG%/} ;;
    h)
      usage
      exit 0
      ;;
    *)
      usage
      exit 2
      ;;
  esac
done
shift $((OPTIND - 1))
if (($# > 1)); then
  usage
  exit 2
fi

if ! command -v jq >/dev/null 2>&1; then
  die "jq not found on PATH"
fi
if ! command -v yq >/dev/null 2>&1; then
  die "yq not found on PATH (want mikefarah yq v4)"
fi
if ! yq --version 2>&1 | grep -q 'mikefarah.*version v4'; then
  die "yq is not mikefarah yq v4: $(yq --version 2>&1)"
fi
workdir=${1:-$HOME/w}
if ! workdir=$(cd "$workdir" 2>/dev/null && pwd -P); then
  die "no such dir: ${1:-$HOME/w}"
fi

if ! tmp=$(mktemp -d "${TMPDIR:-/tmp}/work-migrate.XXXXXX"); then
  die "cannot create temp dir"
fi
trap 'rm -rf "$tmp"' EXIT
if ! tmp=$(cd "$tmp" && pwd -P); then
  die "cannot resolve temp dir"
fi
stage=$tmp/w
if ! mkdir -p "$stage" "$tmp/xdg"; then
  die "cannot create $stage"
fi

# The work binary must match this script, so without WORK_BIN it is
# built from the module the script sits in. go runs from the temp dir,
# so a mise.toml in the checkout is never read (or needs trusting).
if [[ -n ${WORK_BIN:-} ]]; then
  if ! bin=$(command -v "$WORK_BIN"); then
    die "work binary not found: $WORK_BIN"
  fi
else
  if ! command -v go >/dev/null 2>&1; then
    die "go not found on PATH; install it or set WORK_BIN"
  fi
  if ! module=$(cd "$(dirname "$0")/.." && pwd -P); then
    die "cannot find the work module beside $0"
  fi
  if [[ ! -f $module/go.mod ]]; then
    die "no go.mod in $module; set WORK_BIN"
  fi
  bin=$tmp/work
  echo "migrate: building work from $module" >&2
  if ! (cd "$tmp" && go -C "$module" build -o "$bin" .); then
    die "go build failed in $module"
  fi
fi

# safe prints $1 as a JSON string body: control characters and non-ASCII
# show as visible escapes, so plan data cannot drive the terminal.
safe() {
  local s
  if ! s=$(printf %s "$1" | jq -Rsa .); then
    printf '%q' "$1"
    return
  fi
  s=${s#\"}
  printf %s "${s%\"}"
}

# writecfg writes a work config whose worktree root is $2, so the binary
# looks only at that tree.
writecfg() {
  local q
  if ! q=$(jq -rn --arg p "$2" '$p | @json'); then
    return 1
  fi
  printf '[path]\nworktrees = %s\n' "$q" >"$1"
}
if ! writecfg "$tmp/stage.toml" "$stage" ||
  ! writecfg "$tmp/real.toml" "$workdir"; then
  die "cannot write temp config"
fi

# wk runs the work binary against the config in $1.
wk() {
  local cfg=$1
  shift
  WORK_CONFIG=$cfg XDG_CONFIG_HOME=$tmp/xdg "$bin" "$@"
}

# convert: legacy plan JSON -> {plan, texts, tasks, dest}. plan is the
# full new plan (review comments included); texts are the converted
# tasks; tasks holds, per text, how many of its tasks' non-empty lines
# did not make it into the text (lines after the first, and every line
# of a task merged into it as a duplicate); dest says where they went.
read -r -d '' convert <<'JQ'
def lines:
  split("\n") | map(gsub("^\\s+|\\s+$"; "")) | map(select(length > 0));
def clean:
  if test("\\[\\^[^\\]]*\\]\\s*$")
  then sub("\\s*\\[\\^[^\\]]*\\]\\s*$"; "") | clean
  else gsub("\\s+$"; "") end;
(if (.pr | type) == "object" then [.pr] else (.pr // []) end) as $prs
| if any($prs[]; (.url // "") == "" and ((.comment // []) | length) > 0)
  then error("a PR with no url has review comments") else . end
| .pr = ($prs | map(select((.url // "") != "")))
| .issue = ((.issue // []) | map(select((.url // "") != "")))
| ((.tasks // []) | map(lines | {text: ((.[0] // "") | clean), n: length})
  | map(select(.text | length > 0))
  | reduce .[] as $t ([];
      if any(.[]; .text == $t.text)
      then map(if .text == $t.text then .lost += $t.n else . end)
      else . + [{text: $t.text, lost: ($t.n - 1)}] end)) as $tasks
| ($tasks | map(.text)) as $texts
| if any($texts[]; contains("<!-- work:footer -->")
    or contains("<!-- /work:footer -->"))
  then error("a task contains a footer delimiter") else . end
| (if ($texts | length) == 0 then ""
   elif (.issue | length) > 0 then "deliverables on \(.issue[0].url)"
   elif (.pr | length) > 0 then "change items on \(.pr[0].url)"
   else "" end) as $dest
| if ($texts | length) == 0 then .
  elif (.issue | length) > 0 then
    (.issue[0].deliverable // []) as $have
    | .issue[0].deliverable = $have + ($texts
      | map(select(. as $t | $have | map(.text) | index([$t]) | not))
      | map({text: ., done: false}))
  elif (.pr | length) > 0 then
    (.pr[0].change // []) as $have
    | .pr[0].change = $have + ($texts
      | map(select(. as $t | $have | map(.action) | index([$t]) | not))
      | map({action: ., confirmation: "", jobs: [], done: false}))
  else . end
| del(.tasks)
| if (.due // "") == "" then del(.due) else . end
| .path = $rel + "/.work/meta.toml"
| {plan: ., texts: $texts, tasks: $tasks, dest: $dest}
JQ

# norm: drop the stored path and empty values, so nil and [] (and ""
# and false) compare equal.
read -r -d '' norm <<'JQ'
del(.path)
| walk(if type == "object" then with_entries(select(.value != null
    and .value != [] and .value != "" and .value != false
    and .value != {})) else . end)
JQ

# dtag keeps due a TOML datetime: from JSON, yq would write a string.
dtag='with(select(has("due")); .due tag = "!!timestamp")'

# verify checks dir's .work/ plan with the binary under config $1: it
# must read back equal to the expected JSON in $3 and pass validate.
verify() {
  local cfg=$1 dir=$2 want=$3 got
  if ! got=$(wk "$cfg" meta get -C "$dir" 2>&1); then
    reason="meta get failed: $(head -1 <<<"$got")"
    return 1
  fi
  if [[ "$(jq -S "$norm" <<<"$got")" != "$(jq -S "$norm" "$want")" ]]; then
    reason="read back differs from conversion"
    diff <(jq -Sa "$norm" "$want") <(jq -Sa "$norm" <<<"$got") |
      head -20 >&2
    return 1
  fi
  if ! (cd "$dir" || exit 1; wk "$cfg" validate >/dev/null 2>&1); then
    reason="work validate failed"
    return 1
  fi
}

# stage converts $1 (a plan.toml snapshot) into $stage/<rel>/.work and
# verifies it there. It leaves the converted wrapper JSON at $tmp/<rel>.json.
stage_one() {
  local legacy=$1 rel=$2 s=$stage/$2 out=$tmp/$2
  if ! mkdir -p "$s/.work" "$(dirname "$out")"; then
    reason="cannot create stage dir"
    return 1
  fi
  if ! yq -p toml -o json "$legacy" >"$out.raw.json" 2>"$out.err"; then
    reason="plan.toml does not parse: $(head -1 "$out.err")"
    return 1
  fi
  if ! jq --arg rel "$rel" "$convert" "$out.raw.json" >"$out.json" \
    2>"$out.err"; then
    reason="conversion failed: $(head -1 "$out.err")"
    return 1
  fi
  if ! jq '.plan' "$out.json" >"$out.plan.json" ||
    ! jq '.plan | .pr |= map(del(.comment))' "$out.json" \
      >"$out.meta.json" ||
    ! jq '{pr: [.plan.pr[] | select((.comment // []) | length > 0)
      | {url, comment}]}' "$out.json" >"$out.review.json"; then
    reason="split failed"
    return 1
  fi
  if ! yq -p json -o toml "$dtag" "$out.meta.json" >"$s/.work/meta.toml" \
    2>"$out.err"; then
    reason="cannot encode meta.toml: $(head -1 "$out.err")"
    return 1
  fi
  if jq -e '.pr | length > 0' "$out.review.json" >/dev/null; then
    if ! yq -p json -o toml "$out.review.json" >"$s/.work/review.toml" \
      2>"$out.err"; then
      reason="cannot encode review.toml: $(head -1 "$out.err")"
      return 1
    fi
  fi
  verify "$tmp/stage.toml" "$s" "$out.plan.json"
}

# undo removes the files install wrote (listed in wrote), and $1/.work
# itself when install created it.
undo() {
  local w=$1/.work
  if ((${#wrote[@]} > 0)); then
    rm -f "${wrote[@]}"
  fi
  if ((made)); then
    rmdir "$w" 2>/dev/null
  fi
}

# put copies $1 to the new file $2, refusing to replace anything there,
# and records $2 in wrote.
put() {
  if ! (set -C && cat "$1" >"$2") 2>/dev/null; then
    return 1
  fi
  wrote+=("$2")
}

# install backs up the snapshot of dir's plan.toml, copies the staged
# files in, checks them in place, and only then removes plan.toml, if it
# still matches the snapshot.
install_one() {
  local dir=$1 rel=$2 snap=$3 w=$1/.work s=$stage/$2/.work f
  made=0
  wrote=()
  if [[ -L $w ]]; then
    reason=".work is a symlink"
    return 1
  fi
  if ! [[ -d $w ]]; then
    if ! mkdir "$w"; then
      reason="cannot create .work/"
      return 1
    fi
    made=1
  fi
  if ! put "$snap" "$w/plan.toml.bak" ||
    ! cmp -s "$snap" "$w/plan.toml.bak" ||
    ! touch -r "$snap" "$w/plan.toml.bak"; then
    reason="backup failed"
    undo "$dir"
    return 1
  fi
  for f in meta.toml review.toml; do
    if [[ -f $s/$f ]] && ! put "$s/$f" "$w/$f"; then
      reason="cannot write .work/$f"
      undo "$dir"
      return 1
    fi
  done
  if ! verify "$tmp/real.toml" "$dir" "$tmp/$rel.plan.json"; then
    reason="in place: $reason"
    undo "$dir"
    return 1
  fi
  if [[ -L $dir/plan.toml ]] || ! cmp -s "$snap" "$dir/plan.toml"; then
    reason="plan.toml changed during migration"
    undo "$dir"
    return 1
  fi
  if ! rm "$dir/plan.toml"; then
    reason="migrated, but plan.toml could not be removed; remove it by hand"
    return 1
  fi
}

migrated=0
skipped=0
shortened=0
failed=()
kept=()
found=0
for dir in "$workdir"/*/*/; do
  dir=${dir%/}
  rel=${dir#"$workdir/"}
  if [[ -n $only && $rel != "$only" ]]; then
    continue
  fi
  found=1
  legacy=$dir/plan.toml
  if [[ $rel == t/* ]]; then
    continue
  fi
  srel=$(safe "$rel")
  w=$dir/.work
  reason=""
  if [[ -L $dir || -L ${dir%/*} ]]; then
    reason="worktree or repo dir is a symlink"
  elif [[ -L $w ]]; then
    reason=".work is a symlink"
  elif [[ -L $w/meta.toml ]]; then
    reason=".work/meta.toml is a symlink"
  elif [[ -f $w/meta.toml ]]; then
    echo "$srel: already has .work/meta.toml; skipped"
    skipped=$((skipped + 1))
    continue
  elif [[ -e $w/meta.toml ]]; then
    reason=".work/meta.toml is not a regular file"
  elif ! [[ -e $legacy || -L $legacy ]]; then
    continue
  elif [[ -L $legacy ]]; then
    reason="plan.toml is a symlink"
  elif ! [[ -f $legacy ]]; then
    reason="plan.toml is not a regular file"
  else
    for f in review.toml plan.toml.bak; do
      if [[ -e $w/$f || -L $w/$f ]]; then
        reason=".work/$f already exists but .work/meta.toml does not"
        break
      fi
    done
  fi
  if [[ -n $reason ]]; then
    failed+=("$srel: $reason")
    echo "$srel: FAILED: $reason; nothing written"
    continue
  fi

  # Read plan.toml once; everything after works from this snapshot.
  snap=$tmp/$rel.snap
  if ! mkdir -p "$(dirname "$snap")" ||
    ! cp -p "$legacy" "$snap" 2>/dev/null; then
    failed+=("$srel: cannot read plan.toml")
    echo "$srel: FAILED: cannot read plan.toml"
    continue
  fi

  if ! stage_one "$snap" "$rel"; then
    reason=$(safe "$reason")
    failed+=("$srel: $reason")
    echo "$srel: FAILED: $reason"
    continue
  fi

  wrap=$tmp/$rel.json
  n=$(jq '.texts | length' "$wrap")
  if ((n > 0)); then
    placed=1
    if jq -e '.dest == ""' "$wrap" >/dev/null; then
      echo "$srel: $n task(s) with no issue or PR; kept only in .work/plan.toml.bak"
      kept+=("$srel: $n task(s)")
      placed=0
    else
      echo "$srel: $n task(s) -> $(jq -a '.dest' "$wrap")"
    fi
    # Each text is one JSON string line (-a escapes the rest), then
    # the count of its task lines the conversion left out.
    while IFS= read -r text && IFS= read -r lost; do
      echo "    $text"
      if ((placed && lost > 0)); then
        echo "    note: $lost line(s) of this task kept only in .work/plan.toml.bak"
        shortened=$((shortened + 1))
      fi
    done < <(jq -a '.tasks[] | .text, .lost' "$wrap")
  fi

  if ((dry)); then
    echo "$srel: would migrate"
    migrated=$((migrated + 1))
    continue
  fi
  if ! install_one "$dir" "$rel" "$snap"; then
    reason=$(safe "$reason")
    failed+=("$srel: $reason")
    echo "$srel: FAILED: $reason; plan.toml left as it was"
    continue
  fi
  echo "$srel: migrated"
  migrated=$((migrated + 1))
done
if [[ -n $only ]] && ((!found)); then
  die "no worktree $(safe "$only") under $(safe "$workdir")"
fi

legacy_tasks=0
if [[ -d $workdir/t ]]; then
  legacy_tasks=$(find "$workdir/t" -type f -name '*.toml' | wc -l | tr -d ' ')
fi

echo
if ((dry)); then
  echo "dry run: nothing written"
  echo "would migrate: $migrated"
else
  echo "migrated: $migrated"
fi
echo "skipped:  $skipped"
echo "failed:   ${#failed[@]}"
for f in "${failed[@]}"; do
  echo "  $f"
done
echo "tasks shortened, the rest kept only in .work/plan.toml.bak: $shortened"
echo "tasks kept only in .work/plan.toml.bak: ${#kept[@]} plan(s)"
for k in "${kept[@]}"; do
  echo "  $k"
done
echo "left alone: $legacy_tasks legacy task file(s) in $workdir/t"
if ((dry)); then
  echo "next: run without -n, then run \`work sync -a\`"
else
  echo "next: run \`work sync -a\` to move issue checklists into stubs"
fi
if ((${#failed[@]} > 0)); then
  exit 1
fi
