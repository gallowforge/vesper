#!/usr/bin/env bash
# Shows that scripts/mutation-sandbox.sh holds: a planted "changed step" tries to delete /tmp, the home folder, the
# folder above the clone and the clone, and marker files in each of them are still there afterwards.
#
# The markers and the clone are made for this inside another sandbox, with its own /tmp and /home, so that nothing real
# is in reach even when the script under test does not hold. The same step then runs without the script and has to
# delete every marker: otherwise the first half would prove nothing.
#
# Exit status 0: it holds. 1: it does not. 77: this machine cannot make a sandbox, so there was nothing to test.
set -euo pipefail
script=$(cd "$(dirname "$0")" && pwd -P)/mutation-sandbox.sh

outer=(--ro-bind / / --dev /dev --proc /proc --tmpfs /tmp --tmpfs /home --ro-bind "$script" /tmp/mutation-sandbox.sh
  --unshare-net --unshare-pid --unshare-ipc --die-with-parent --new-session
  --clearenv --setenv PATH "$PATH" --setenv HOME /home/someone --setenv SECRET hunter2 --chdir /)
nested=(bwrap --ro-bind / / --dev /dev --proc /proc --tmpfs /tmp --unshare-all true)
if ! said=$(bwrap "${outer[@]}" "${nested[@]}" 2>&1); then
  echo "skipped: no sandbox on this machine: $said"
  if [ "${GITHUB_ACTIONS:-}" = true ] && [ "$(uname -s)" = Linux ]; then exit 1; fi  # there it is installed first
  exit 77
fi

# shellcheck disable=SC2016  # the outer sandbox's shell fills these in
bwrap "${outer[@]}" bash -c '
  set -euo pipefail
  clone=/home/someone/work/clone
  markers=(/tmp/marker /home/someone/marker /home/someone/work/marker "$clone/not-committed")
  mkdir -p "$clone/scripts" && cd "$clone"
  cp /tmp/mutation-sandbox.sh scripts/
  git init -q . && printf ".mutation/\ntool/\n" > .gitignore && echo code > code
  touch "${markers[@]}"
  export planted="rm -rf /tmp /home/someone/work/clone /home/someone/work /home/someone 2>/dev/null"

  fail() { echo "FAIL: $*"; exit 1; }
  in_box() { scripts/mutation-sandbox.sh "$@"; }

  mkdir tool && echo tool > tool/tool && echo old > old
  [ "$(in_box --read tool cat code old tool/tool | tr "\n" " ")" = "code old tool " ] || fail "the command does not see the code"
  rm old
  [ "$(in_box --read tool sh -c "ls old 2>/dev/null; rm -rf tool 2>/dev/null; cat code tool/tool" | tr "\n" " ")" = "code tool " ] || fail "a second run is not like the first"
  in_box sh -c "$planted; true"
  in_box sh -c "$planted; touch /tmp/new /home/someone/new /home/someone/work/new $clone/new; true" 2>/dev/null
  for marker in "${markers[@]}"; do [ -e "$marker" ] || fail "$marker was deleted"; done
  for made in /tmp/new /home/someone/new /home/someone/work/new "$clone/new"; do [ ! -e "$made" ] || fail "$made was written"; done
  echo "ok: /tmp, the home folder, the folder above the clone and the clone are untouched"

  [ -z "$(in_box sh -c "ls /home/someone/marker /tmp/marker 2>/dev/null || true")" ] || fail "it can read the home folder or /tmp"
  [ -z "$(in_box sh -c "echo \${SECRET:-}")" ] || fail "it gets the environment"
  [ "$(in_box sh -c "tail -n +3 /proc/net/dev | grep -vc \" lo:\" || true")" = 0 ] || fail "it has a network"
  sleep 60 & other=$!
  in_box sh -c "pkill -x sleep || true; kill $other 2>/dev/null || true; kill -9 -1 2>/dev/null || true" || true
  kill -0 $other || fail "it reached a process outside"
  kill $other
  echo "ok: no home folder, no environment, no network, no other process"

  mkdir /tmp/bin && for tool in bash dirname uname cat git; do ln -s "$(command -v $tool)" /tmp/bin/; done
  if said=$(PATH=/tmp/bin scripts/mutation-sandbox.sh touch started 2>&1); then fail "it ran without bubblewrap"; fi
  case $said in *"was not started: bubblewrap is not installed"*) ;; *) fail "it does not say why: $said" ;; esac
  rm /tmp/bin/uname && printf "#!/bin/sh\necho Darwin\n" > /tmp/bin/uname && chmod +x /tmp/bin/uname
  if said=$(PATH=/tmp/bin:$PATH GITHUB_ACTIONS=true scripts/mutation-sandbox.sh touch started 2>&1); then fail "it ran on macOS"; fi
  case $said in *"was not started: there is no sandbox for it on Darwin"*) ;; *) fail "it does not say why: $said" ;; esac
  [ ! -e started ] && [ ! -e .mutation/tree/started ] || fail "it refused and ran the command all the same"
  echo "ok: without a sandbox it refuses"

  cd / && sh -c "$planted; true"
  for marker in "${markers[@]}"; do [ ! -e "$marker" ] || fail "the planted step does not delete $marker, so it proves nothing"; done
  echo "ok: without the script the same step deletes every one of them"
'
