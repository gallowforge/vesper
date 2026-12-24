#!/usr/bin/env bash
# Runs the mutation run where a changed step cannot reach your files.
#
#     scripts/mutation-sandbox.sh [--read FOLDER]... COMMAND [ARGUMENT]...
#
# Mutation testing runs the code with one step changed at a time, and nobody has read the changed code. A step that
# deletes a folder of its own can become one that deletes /tmp. So the command runs in a bubblewrap sandbox:
#
#   - the file system is read-only. The one folder it can change is .mutation/tree/, a copy of this repository that
#     stands in the place of the repository itself, so not even your clone can be damaged;
#   - /tmp, /var/tmp, /run, /root and every home folder are private and start empty. Nothing of yours is in them.
#     --read shows it one folder in there, read-only: the tool, or the language it runs on;
#   - it has no network, sees no process but its own, gets none of your environment variables but PATH and TERM, and
#     ends when this script ends.
#
# Without such a sandbox it refuses. macOS has none. On a machine of GitHub's the command runs as it is, because that
# machine is thrown away afterwards.
set -euo pipefail

repo=$(cd "$(dirname "$0")/.." && pwd -P)
cd "$repo"

show=()
keep=(! -name .mutation ! -name mutants)  # what an update of the copy leaves alone
while [ "${1:-}" = --read ]; do
  folder=$(cd "$2" && pwd -L)
  show+=(--ro-bind "$folder" "$folder")
  case $folder in "$repo"/*) inside=${folder#"$repo"/}; keep+=(! -name "${inside%%/*}") ;; esac
  shift 2
done
[ $# -gt 0 ] || { echo "usage: $0 [--read FOLDER]... COMMAND [ARGUMENT]..." >&2; exit 2; }

if [ "${GITHUB_ACTIONS:-}" = true ] && [ "${RUNNER_ENVIRONMENT:-}" = github-hosted ]; then
  exec "$@"
fi

refuse() {
  cat >&2 <<EOF
The mutation run was not started: $1

It runs the code with one step changed at a time, and a changed step can delete files anywhere your account may.
So it runs only in a bubblewrap sandbox on Linux, or on a machine of GitHub's that is thrown away afterwards:
    gh workflow run mutation.yml      in your fork
EOF
  exit 1
}
[ "$(uname -s)" = Linux ] || refuse "there is no sandbox for it on $(uname -s)."
command -v bwrap >/dev/null || refuse "bubblewrap is not installed (the package is called bubblewrap, the command bwrap)."

box=(--ro-bind / / --dev /dev --proc /proc)
for folder in /tmp /var/tmp /run /root /home "${HOME:-/root}"; do
  folder=$(readlink -f "$folder") || continue
  if [ -d "$folder" ] && [ "$folder" != / ]; then box+=(--tmpfs "$folder"); fi
done
mkdir -p .mutation/tree
box+=(
  --dir /tmp/home
  --bind "$repo/.mutation/tree" "$repo" "${show[@]}"
  --unshare-all --die-with-parent --new-session --cap-drop ALL
  --clearenv --setenv PATH "$PATH" --setenv TERM "${TERM:-dumb}" --setenv LANG C.UTF-8 --setenv HOME /tmp/home
  --chdir "$repo"
)
said=$(bwrap "${box[@]}" true 2>&1) || refuse "bubblewrap is here but cannot make the sandbox. It says: $said"

# The files that git knows, and new ones it does not ignore, go in as a stream: the clone itself stays out of sight.
# In the sandbox the copy is brought up to date, except for what an earlier run found, so that it can carry on.
# shellcheck disable=SC2016  # the sandbox's own shell fills these in
git ls-files -z --cached --others --exclude-standard | while IFS= read -r -d '' file; do
  if [ -e "$file" ] || [ -L "$file" ]; then printf '%s\0' "$file"; fi
done | tar --null --files-from=- -cf - | bwrap "${box[@]}" bash -c '
  set -euo pipefail
  find . -mindepth 1 -maxdepth 1 "${@:2:$1}" -exec rm -rf {} +
  tar -xf -
  shift $(($1 + 1))
  exec "$@" </dev/null
' mutation-sandbox "${#keep[@]}" "${keep[@]}" "$@"
