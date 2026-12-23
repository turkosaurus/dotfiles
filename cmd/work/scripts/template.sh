#!/usr/bin/env bash
# <job>: one line on what this job does.
# confirm: how a human verifies it worked.
# shellcheck source=lib.sh
source "${WORK_LIB:?run with: work run <job>}"

# Inputs are explicit; nothing is read from the environment silently.
target=${1:-staging}

info "starting against $target"

if ! command -v gh >/dev/null; then
  fail "gh: not installed"
fi

# Every step names what it does; failures stop here with a reason.
gh api "repos/getlantern/engineering" >/dev/null || fail "gh api unreachable"

info "done"
