#!/usr/bin/env bash
# Supplied by `work exec` to every job as $WORK_LIB. Jobs source it.

# color reports whether output on fd (default stderr) should be
# colored: NO_COLOR disables, WORK_COLOR (set by work exec at a color
# terminal) enables through its pipe, otherwise only when fd is a
# terminal. WORK_COLOR is work's own, so tools the job runs never see
# a forced-color variable and keep piping plain output.
color() {
  local fd=${1:-2}
  [[ -z ${NO_COLOR:-} ]] && [[ -n ${WORK_COLOR:-} || -t $fd ]]
}

# log prints a level label and a message to stderr, styled like work's
# own output: a black-on-color badge, then the message in the badge's
# color. Without color it keeps the same layout as plain text.
# log <badge-sgr> <message-sgr> <label> <msg...>
log() {
  local badge=$1 text=$2 label=$3
  shift 3
  if color; then
    printf '%s %-5s %s %s%s%s\n' $'\e['"$badge"m "$label" $'\e[0m' \
      $'\e['"$text"m "$*" $'\e[0m' >&2
  else
    printf ' %-5s  %s\n' "$label" "$*" >&2
  fi
}

err() { log '30;101' 91 ERROR "$@"; }
warn() { log '30;43' 33 WARN "$@"; }
info() { log '30;46' 96 INFO "$@"; }
debug() { log '30;100' 90 DEBUG "$@"; }

# fail prints an error and exits 1. Prefer `cmd || fail "why"`
# over set -e so every failure point is visible in the script.
fail() {
  err "$@"
  exit 1
}
