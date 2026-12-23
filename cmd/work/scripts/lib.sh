#!/usr/bin/env bash
# Written by `work run` before every job. Do not edit; jobs source it.

# color reports whether output on fd (default stderr) should be
# colored: NO_COLOR disables, CLICOLOR_FORCE enables through a
# pipe, otherwise only when fd is a terminal.
color() {
  local fd=${1:-2}
  [[ -z ${NO_COLOR:-} ]] && [[ -n ${CLICOLOR_FORCE:-} || -t $fd ]]
}

# log prints a padded, optionally colored level label and a
# message to stderr: log <ansi-color> <label> <msg...>
log() {
  local c=$1 level=$2
  shift 2
  local pre="" post=""
  if color; then
    pre=$'\e['"$c"m post=$'\e[0m'
  fi
  printf '%s%-8s%s%s\n' "$pre" "$level" "$post" "$*" >&2
}

err() { log 31 error: "$@"; }
warn() { log 33 warn: "$@"; }
info() { log 34 info: "$@"; }
debug() { log 36 debug: "$@"; }

# fail prints an error and exits 1. Prefer `cmd || fail "why"`
# over set -e so every failure point is visible in the script.
fail() {
  err "$@"
  exit 1
}
