#!/usr/bin/env bash
# <job>: one line on what this job does.
# confirm: how a human verifies it worked.
# shellcheck source=/dev/null
source "${WORK_LIB:?run with: work exec <job>}"

# Inputs are explicit; nothing is read from the environment silently.
target=${1:-staging}

if ! command -v gh >/dev/null; then
  fail "gh: not installed"
fi

# Say what is about to happen, do it, then say how it went.
info "checking the GitHub API for $target"
gh api "repos/example-org/engineering" >/dev/null || fail "gh api unreachable"
info "GitHub API reachable"

# A wait states its bound first and reports progress while it waits,
# so a quiet stretch never looks like a hang.
limit=120
info "waiting up to ${limit}s for $target to answer"
start=$SECONDS
until curl -fsS -o /dev/null "https://$target.example/health"; do
  elapsed=$((SECONDS - start))
  if ((elapsed >= limit)); then
    fail "$target not answering after ${elapsed}s"
  fi
  info "waiting for $target: ${elapsed}s of ${limit}s"
  sleep 10
done
info "$target answering after $((SECONDS - start))s"

info "done"
