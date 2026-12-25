#!/usr/bin/env bash
# Wait until the demo runs a commit of main, and stop as soon as the outcome is known: use this
# instead of a hand-written ssh/sleep loop.
#
#   scripts/wait-deploy.sh [COMMIT]   default: the newest non-docs commit on origin/main
#
# Exit status: 0 the demo runs COMMIT or a later main commit, 1 its build failed for good,
# 2 still not deployed after AGENTHOLD_WAIT_SECONDS (default 540, below the usual 10 minute limit
# of an agent's tool call).
set -euo pipefail

URL="${AGENTHOLD_DEMO_URL:-https://demo.agenthold.dev}"
LIMIT="${AGENTHOLD_WAIT_SECONDS:-540}"
INTERVAL="${AGENTHOLD_WAIT_INTERVAL:-3}"
# Runs a command on the machine that builds the demo.
BUILDER="${AGENTHOLD_WAIT_BUILDER:-ssh -o BatchMode=yes -o ConnectTimeout=5 scarif.local /opt/homebrew/bin/limactl shell agenthold -- sudo}"
MAX_ATTEMPTS="${AGENTHOLD_BUILD_MAX_ATTEMPTS:-3}"

cd "$(dirname "${BASH_SOURCE[0]}")/.."
git fetch --quiet origin main
if (($#)); then
  want="$(git rev-parse --verify "$1^{commit}")"
else
  want="$(git rev-list -n 1 origin/main -- . ':(exclude)docs' ':(exclude)*.md')"
fi
git merge-base --is-ancestor "$want" origin/main || { echo "$want is not on origin/main" >&2; exit 1; }

echo "waiting for $URL to run ${want:0:12}"
checks=0
last=""
while :; do
  live="$(curl -fsS --max-time 5 "$URL/api/v1/version" 2>/dev/null | sed -n 's/.*"version":"sha-\([0-9a-f]\{40\}\)".*/\1/p')" || live=""
  if [[ -n "$live" && "$live" != "$last" ]]; then
    echo "${SECONDS}s: demo runs ${live:0:12}"
    last="$live"
    git cat-file -e "$live^{commit}" 2>/dev/null || git fetch --quiet origin main
    if git merge-base --is-ancestor "$want" "$live" 2>/dev/null; then exit 0; fi
  fi
  # Every fifth check: did the builder give up on it?
  if ((++checks % 5 == 0)); then
    # shellcheck disable=SC2086 # BUILDER is a command with arguments
    attempts="$($BUILDER cat "/srv/agenthold/failed/$want.attempts" 2>/dev/null </dev/null || true)"
    if [[ "$attempts" =~ ^[0-9]+$ ]] && ((attempts >= MAX_ATTEMPTS)); then
      echo "the build of $want failed $attempts times:" >&2
      # shellcheck disable=SC2086
      $BUILDER tail -n 40 "/srv/agenthold/failed/$want.log" >&2 </dev/null || true
      exit 1
    fi
  fi
  if ((SECONDS >= LIMIT)); then
    echo "still not deployed after ${SECONDS}s; run this again, or look at the builder's log" >&2
    exit 2
  fi
  sleep "$INTERVAL"
done
