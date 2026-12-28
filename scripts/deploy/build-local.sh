#!/usr/bin/env bash
# Test and publish an agenthold release on this host, for this host's architecture (arm64 or
# amd64): the demo VM for arm64, korriban for amd64. For main commits (sha-<commit>), the binary is
# built locally by default (scripts/release/build.sh); for semver release tags (--tag v0.1.0, or
# when following a controller running a v* tag), the binary is downloaded from GitHub Releases by
# default (.github/workflows/release.yml). The guest kernel, base image and harnesses layer are
# always built here, natively, and cached by their keys. GitHub never hosts guest assets.
#
#   build-local.sh                 publish main's newest non-docs commit if it is new (the timer),
#                                  or with AGENTHOLD_BUILD_FOLLOW=<controller URL> the release that
#                                  controller runs (an edge node of another architecture)
#   build-local.sh --commit SHA    publish that commit as sha-<SHA> (it must be reachable from main)
#   build-local.sh --tag TAG       publish a semver release tag (for example v0.1.0)
#   build-local.sh --force         rebuild even if the release was built, deployed or failed before
#                                  (ignores the failure record and the wait; a failure still counts)
#
# Every phase runs as its own transient systemd unit in agenthold-build.slice (memory and CPU
# limits, nice, idle I/O), as the unprivileged build user except the asset build, which needs root
# for the base image's mmdebstrap. systemd reports each phase's
# runtime and memory peak; they end up in the log and in $STATE/last-build.json.
#
# A release is published only when everything passed: its assets into $STORE/assets/<arch>/, then
# atomically $STORE/<version>/ and $STORE/channel.json (written last). A failed release is retried
# automatically: up to MAX_ATTEMPTS attempts in total (default 3), at least RETRY_DELAY seconds apart
# (default 2 minutes). Each failure writes $FAILED/<release>.attempt-N.log, copies it to
# $FAILED/<release>.log (the latest) and records the count in $FAILED/<release>.attempts. After the
# last failed attempt the release is not built again until --force; a new commit on main is built
# normally. When following a controller running a tagged release whose GitHub release binary is not
# published yet, that is not a failure: it is looked at again next time.
# pull.sh deploys from $STORE.
set -euo pipefail
umask 022

REPO_URL="${AGENTHOLD_BUILD_REPO:-https://github.com/gempir/agenthold.git}"
BRANCH="${AGENTHOLD_BUILD_BRANCH:-main}"
STORE="${AGENTHOLD_BUILD_STORE:-/srv/agenthold/releases}"
FAILED="${AGENTHOLD_BUILD_FAILED:-/srv/agenthold/failed}"
STATE="${AGENTHOLD_BUILD_STATE:-/var/lib/agenthold-build}"
CACHE="${AGENTHOLD_BUILD_CACHE:-/var/cache/agenthold-build}"
LOGS="${AGENTHOLD_BUILD_LOGS:-/var/log/agenthold-build}"
BUILD_USER="${AGENTHOLD_BUILD_USER:-agenthold-build}"
DEPLOY_ROOT="${AGENTHOLD_DEPLOY_ROOT:-/opt/agenthold}"
SLICE="${AGENTHOLD_BUILD_SLICE:-agenthold-build.slice}"
LOCK="${AGENTHOLD_BUILD_LOCK:-/run/agenthold-build.lock}"
MIN_FREE_GB="${AGENTHOLD_BUILD_MIN_FREE_GB:-12}"
MAX_ATTEMPTS="${AGENTHOLD_BUILD_MAX_ATTEMPTS:-3}"
RETRY_DELAY="${AGENTHOLD_BUILD_RETRY_DELAY:-120}"
KEEP_LOGS=20
GOMAXPROCS_BUILD="${AGENTHOLD_BUILD_GOMAXPROCS:-4}"
# Follow the controller's version by default. Parallel mode prepares main in advance and
# requires the node puller to gate activation on the same controller.
FOLLOW="${AGENTHOLD_BUILD_FOLLOW:-}"
PARALLEL="${AGENTHOLD_BUILD_PARALLEL:-0}"
CI_REPO="${AGENTHOLD_BUILD_CI_REPO:-gempir/agenthold}"
CI_TOKEN_FILE="${AGENTHOLD_BUILD_CI_TOKEN_FILE:-/etc/agenthold/build-ci.token}"
# Where release binaries come from:
#   "local"                  build the binary here (scripts/release/build.sh) — default for main
#   ci                     consume an exact-SHA artifact from a successful main CI run
#   https://... or file://.. download <RELEASES>/<version>/<file> — default GitHub Releases for v*
DEFAULT_GITHUB_RELEASES="https://github.com/gempir/agenthold/releases/download"
RELEASES="${AGENTHOLD_BUILD_RELEASES:-}"
RELEASES_SET=0
[[ -n "$RELEASES" ]] && RELEASES_SET=1
# Where guest assets (kernel, base, harnesses) come from when not already in the local store:
#   "auto"   try GitHub Releases (asset-<kind>-<key>) first, fall back to building locally
#   "github" require prebuilt assets from GitHub Releases (never run local kernel/rootfs builds)
#   "local"  always build missing assets locally
ASSETS_MODE="${AGENTHOLD_BUILD_ASSETS:-auto}"
GITHUB_ASSETS_BASE="${AGENTHOLD_BUILD_ASSETS_URL:-$DEFAULT_GITHUB_RELEASES}"
GITHUB_ASSETS_BASE="${GITHUB_ASSETS_BASE%/}"
# How far back from main's head to look when AGENTHOLD_BUILD_RELEASES is a URL for sha-<commit> builds.
LOOKBACK="${AGENTHOLD_BUILD_LOOKBACK:-20}"
SEMVER_RE='v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?'

explicit_target=0
commit=""
tag=""
force=0
while (($#)); do
  case "$1" in
    --commit) (($# >= 2)) || { echo '--commit requires a full 40-hex commit' >&2; exit 2; }; commit="$2"; explicit_target=1; shift 2 ;;
    --tag) (($# >= 2)) || { echo '--tag requires a semver tag (for example v0.1.0)' >&2; exit 2; }; tag="$2"; explicit_target=1; shift 2 ;;
    --force) force=1; shift ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done
[[ -z "$commit" || -z "$tag" ]] || { echo '--commit and --tag cannot be used together' >&2; exit 2; }
[[ $EUID -eq 0 ]] || { echo 'build-local.sh runs as root (the rootfs build needs it)' >&2; exit 1; }
case "$(uname -m)" in
  aarch64) ARCH=arm64 ;;
  x86_64) ARCH=amd64 ;;
  *) echo 'the builder runs on arm64 or amd64 Linux' >&2; exit 1 ;;
esac
[[ -z "$FOLLOW" || "$FOLLOW" =~ ^https?://[A-Za-z0-9.-]+(:[0-9]+)?/?$ ]] || { echo "invalid AGENTHOLD_BUILD_FOLLOW $FOLLOW: a controller base URL" >&2; exit 2; }
[[ "$STORE" == /* && "$FAILED" == /* && "$STATE" == /* && "$CACHE" == /* && "$LOGS" == /* && "$LOCK" == /* ]] || { echo 'paths must be absolute' >&2; exit 2; }
[[ "$MIN_FREE_GB" =~ ^[0-9]+$ && "$GOMAXPROCS_BUILD" =~ ^[1-9][0-9]*$ && "$LOOKBACK" =~ ^[1-9][0-9]*$ ]] || { echo 'invalid limits' >&2; exit 2; }
if ((RELEASES_SET)); then
  [[ "$RELEASES" == local || "$RELEASES" == ci || "$RELEASES" =~ ^(https://[A-Za-z0-9.-]+(:[0-9]+)?|file://)(/[A-Za-z0-9._~-]+)*$ ]] || { echo "invalid AGENTHOLD_BUILD_RELEASES $RELEASES" >&2; exit 2; }
fi
[[ "$ASSETS_MODE" == auto || "$ASSETS_MODE" == github || "$ASSETS_MODE" == local ]] || { echo "invalid AGENTHOLD_BUILD_ASSETS $ASSETS_MODE (want auto, github, or local)" >&2; exit 2; }
[[ "$GITHUB_ASSETS_BASE" =~ ^(https://[A-Za-z0-9.-]+(:[0-9]+)?|file://)(/[A-Za-z0-9._~-]+)*$ ]] || { echo "invalid AGENTHOLD_BUILD_ASSETS_URL $GITHUB_ASSETS_BASE" >&2; exit 2; }
[[ "$PARALLEL" == 0 || ( "$PARALLEL" == 1 && -n "$FOLLOW" ) ]] || { echo 'parallel edge builds require AGENTHOLD_BUILD_FOLLOW' >&2; exit 2; }
[[ "$CI_REPO" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || { echo 'invalid CI repository' >&2; exit 2; }
[[ "$MAX_ATTEMPTS" =~ ^[1-9][0-9]*$ && "$RETRY_DELAY" =~ ^[0-9]+$ ]] || { echo 'invalid retry limits' >&2; exit 2; }
id -u "$BUILD_USER" >/dev/null 2>&1 || { echo "build user $BUILD_USER does not exist" >&2; exit 1; }
for tool in git go jq zstd sha256sum flock systemd-run make curl unzip; do
  command -v "$tool" >/dev/null || { echo "$tool is required" >&2; exit 1; }
done

install -d -m 0755 "$STORE" "$FAILED" "$LOGS"
install -d -m 0755 -o "$BUILD_USER" -g "$BUILD_USER" "$STATE" "$STATE/work" "$CACHE" "$CACHE/user" "$CACHE/kernel"
install -d -m 0700 "$CACHE/root"
exec 9>"$LOCK"
flock -n 9 || { echo 'another build is running'; exit 0; }

as_user() { setpriv --reuid="$BUILD_USER" --regid="$BUILD_USER" --init-groups env -i PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin HOME="$STATE" "$@"; }
mirror="$STATE/agenthold.git"
if [[ ! -d "$mirror" ]]; then
  as_user git clone --quiet --bare --single-branch --branch "$BRANCH" "$REPO_URL" "$mirror"
fi
as_user git -C "$mirror" fetch --quiet --prune "$REPO_URL" "+refs/heads/$BRANCH:refs/heads/$BRANCH"
head="$(as_user git -C "$mirror" rev-parse --verify "refs/heads/$BRANCH^{commit}")"
followed_commit=""
followed_version=""
if [[ -z "$commit" && -z "$tag" && -n "$FOLLOW" ]]; then
  if follow_json="$(curl -fsS --proto =https,http --max-time 10 "${FOLLOW%/}/api/v1/version")" &&
     followed_version="$(jq -er --arg re "^(sha-[0-9a-f]{40}|$SEMVER_RE)$" '.version | select(type == "string" and test($re))' <<<"$follow_json")"; then
    followed_commit="$(jq -r '.commit // empty' <<<"$follow_json")"
    if [[ "$followed_version" == v* ]]; then
      tag="$followed_version"
    elif [[ "$PARALLEL" == 0 ]]; then
      commit="${followed_version#sha-}"
    fi
    echo "${FOLLOW%/} runs $followed_version"
  elif [[ "$PARALLEL" == 0 ]]; then
    echo "cannot read the release ${FOLLOW%/} runs; nothing to build"
    exit 0
  fi
fi
live_commit="${followed_version#sha-}"
needs_controller_build() {
  [[ "$PARALLEL" == 1 && "$followed_version" == sha-* && "$live_commit" != "$commit" &&
     ! -f "$STORE/$followed_version/SHA256SUMS" &&
     "$(basename "$(readlink -f "$DEPLOY_ROOT/current" 2>/dev/null || true)")" != "$live_commit" ]] &&
    as_user git -C "$mirror" merge-base --is-ancestor "$live_commit" "$head"
}
# released <version>: whether the release source has this architecture's binary.
released() { [[ "$RELEASES" == local ]] && return 0; curl -fsS --proto "$proto" --head --location --max-time 20 -o /dev/null "$RELEASES/$1/agenthold-linux-$ARCH"; }
if [[ -n "$tag" ]]; then
  [[ "$tag" =~ ^${SEMVER_RE}$ ]] || { echo "--tag takes a semver release tag (for example v0.1.0)" >&2; exit 2; }
  as_user git -C "$mirror" fetch --quiet "$REPO_URL" "+refs/tags/$tag:refs/tags/$tag"
  commit="$(as_user git -C "$mirror" rev-parse --verify "refs/tags/$tag^{commit}")"
  if [[ -n "$followed_commit" && "$followed_commit" =~ ^[0-9a-f]{7,40}$ && "$commit" != "$followed_commit"* ]]; then
    echo "tag $tag resolves to $commit, which does not match ${FOLLOW%/} commit $followed_commit" >&2
    exit 1
  fi
  version="$tag"
  release_id="$tag"
  if ((!RELEASES_SET)) || [[ "$RELEASES" == ci ]]; then RELEASES="$DEFAULT_GITHUB_RELEASES"; fi
  proto='=https'; [[ "$RELEASES" == file://* ]] && proto='=file'
elif [[ -n "$commit" ]]; then
  [[ "$commit" =~ ^[0-9a-f]{40}$ ]] || { echo '--commit takes a full 40-hex commit' >&2; exit 2; }
  as_user git -C "$mirror" merge-base --is-ancestor "$commit" "$head" || { echo "$commit is not on $BRANCH" >&2; exit 1; }
  version="sha-$commit"
  release_id="$commit"
  ((RELEASES_SET)) || RELEASES="local"
  proto='=https'; [[ "$RELEASES" == file://* ]] && proto='=file'
else
  ((RELEASES_SET)) || RELEASES="local"
  proto='=https'; [[ "$RELEASES" == file://* ]] && proto='=file'
  if [[ "$RELEASES" == local || "$RELEASES" == ci ]]; then
    # Docs-only commits skip CI and do not change the runtime or web UI.
    commit="$(as_user git -C "$mirror" rev-list -n 1 "$head" -- . ':(exclude)docs' ':(exclude)*.md' || true)"
    [[ -n "$commit" ]] || commit="$head"
    [[ "$commit" == "$head" ]] || echo "newest non-docs commit is $commit ($BRANCH head $head)"
    # If main is prepared already, backfill the live controller version when the edge
    # skipped it (e.g. main advanced while the controller was deploying).
    if [[ -f "$STORE/sha-$commit/channel.json" || -f "$FAILED/$commit.log" ]] &&
       needs_controller_build; then
      commit="$live_commit"
    fi
  else
    while read -r c; do
      if released "sha-$c"; then commit="$c"; break; fi
    done < <(as_user git -C "$mirror" rev-list --max-count="$LOOKBACK" "$head")
    [[ -n "$commit" ]] || { echo "none of the newest $LOOKBACK commits on $BRANCH has a release yet; nothing to build"; exit 0; }
    [[ "$commit" == "$head" ]] || echo "newest released commit is $commit ($BRANCH head $head)"
  fi
  version="sha-$commit"
  release_id="$commit"
fi
[[ "$commit" =~ ^[0-9a-f]{40}$ ]] || { echo 'unexpected commit id' >&2; exit 1; }
# A tagged build of this main commit already serves the desired code. Keep its
# public version when the regular main timer runs after an explicit release.
if ((!explicit_target && !force)) && [[ -z "$FOLLOW" && -f "$STORE/channel.json" ]] &&
   jq -e --arg sha "$commit" --arg re "^$SEMVER_RE$" '.commit == $sha and (.version | test($re))' "$STORE/channel.json" >/dev/null; then
  echo "already published a tagged release for $commit"
  exit 0
fi
if [[ "$RELEASES" != local && "$RELEASES" != ci ]] && ! released "$version"; then
  if [[ -n "$FOLLOW" ]]; then
    echo "$version has no release for $ARCH yet; nothing to build"
    exit 0
  fi
  echo "$version has no release for $ARCH at $RELEASES" >&2
  exit 1
fi

# Failed attempts of a release. A record from before attempts were counted holds one attempt.
failed_attempts() {
  local n=""
  [[ -f "$FAILED/$1.attempts" ]] && n="$(cat -- "$FAILED/$1.attempts")"
  if [[ "$n" =~ ^[0-9]+$ ]]; then echo "$n"
  elif [[ -f "$FAILED/$1.log" ]]; then echo 1
  else echo 0
  fi
}

publish_channel() {
  install -m 0644 -- "$STORE/$version/channel.json" "$STORE/.channel.json.tmp"
  mv -f -- "$STORE/.channel.json.tmp" "$STORE/channel.json"
}

deployed="$(basename "$(readlink -f "$DEPLOY_ROOT/current" 2>/dev/null || true)")"
if ((!force)); then
  if [[ -f "$STORE/$version/SHA256SUMS" ]]; then
    # Recover if the version directory was committed before an interrupted
    # channel update. An edge can select prepared versions directly.
    if [[ -f "$STORE/$version/channel.json" ]] &&
       { [[ "$PARALLEL" == 0 ]] || [[ ! -f "$STORE/channel.json" ]]; } &&
       ! cmp -s "$STORE/$version/channel.json" "$STORE/channel.json"; then
      exec 8>"$STORE/.publish.lock"
      flock 8
      publish_channel
    fi
    echo "$version is already built"
    exit 0
  fi
  if [[ "$deployed" == "$release_id" ]]; then echo "$version is already deployed"; exit 0; fi
  if [[ -f "$FAILED/$release_id.log" ]]; then
    attempts="$(failed_attempts "$release_id")"
    if ((attempts >= MAX_ATTEMPTS)); then echo "$version failed before (see $FAILED/$release_id.log); waiting for a new release"; exit 0; fi
    wait_s=$(( $(stat -c %Y -- "$FAILED/$release_id.log" 2>/dev/null || echo 0) + RETRY_DELAY - $(date +%s) ))
    if ((wait_s > 0)); then echo "$version failed $attempts of $MAX_ATTEMPTS time(s); next attempt in ${wait_s}s"; exit 0; fi
    echo "$version failed $attempts of $MAX_ATTEMPTS time(s); retrying"
  fi
fi
# A CI artifact is eligible only after the entire CI workflow for this branch push
# succeeded. GitHub's ZIP digest and the inner release checksums are verified separately.
ci_api() {
  printf 'Authorization: Bearer %s\n' "$ci_token" |
    curl -fsS --proto '=https' --connect-timeout 10 --max-time 25 \
      --header @- --header 'Accept: application/vnd.github+json' "$@"
}
if [[ "$RELEASES" == ci ]]; then
  [[ -r "$CI_TOKEN_FILE" ]] || { echo "CI artifact mode needs an Actions read token in $CI_TOKEN_FILE" >&2; exit 2; }
  ci_token="$(<"$CI_TOKEN_FILE")"
  [[ "$ci_token" =~ ^[A-Za-z0-9_]+$ ]] || { echo 'invalid CI token file' >&2; exit 2; }
  ci_url="https://api.github.com/repos/$CI_REPO/actions"
  runs="$(ci_api --get --data-urlencode "branch=$BRANCH" --data-urlencode "head_sha=$commit" \
    --data 'event=push' --data 'status=success' --data 'per_page=10' "$ci_url/workflows/ci.yml/runs")" || exit 1
  ci_run="$(jq -r --arg sha "$commit" --arg branch "$BRANCH" '
    [.workflow_runs[] | select(.head_sha == $sha and .head_branch == $branch and .event == "push"
        and .status == "completed" and .conclusion == "success" and (.id | type == "number"))][0].id // empty
  ' <<<"$runs")"
  if [[ -z "$ci_run" ]]; then
    echo "$version is waiting for successful CI"
    if needs_controller_build; then
      # A newer main push can be red or pending while the controller remains on
      # a release this node skipped. Try that exact SHA without retaining the lock.
      exec bash "$0" --commit "$live_commit" 9>&-
    fi
    exit 0
  fi
  artifacts="$(ci_api "$ci_url/runs/$ci_run/artifacts?name=release-$ARCH")" || exit 1
  ci_artifact="$(jq -r --arg name "release-$ARCH" '
    [.artifacts[] | select(.name == $name and .expired == false and (.id | type == "number")
       and (.digest | type == "string" and test("^sha256:[0-9a-f]{64}$")))][0] |
    if . == null then empty else "\(.id) \(.digest | sub("^sha256:"; ""))" end
  ' <<<"$artifacts")"
  if [[ -z "$ci_artifact" ]]; then echo "$version has no verified CI artifact for $ARCH"; exit 0; fi
  read -r ci_id ci_digest <<<"$ci_artifact"
fi
free_kb="$(df -Pk / | awk 'END {print $4}')"
if ! [[ "$free_kb" =~ ^[0-9]+$ ]] || ((free_kb < MIN_FREE_GB * 1024 * 1024)); then
  echo "less than $MIN_FREE_GB GB free on /; not building $version" >&2
  exit 1
fi

log="$LOGS/$release_id.log"
: > "$log"
exec > >(exec 9>&-; exec tee -a "$log") 2>&1
wt="$STATE/work/$commit"
rel=""
phases="$(mktemp)"
current_unit=""
started="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
finish() {
  local status=$?
  trap - EXIT INT TERM
  set +e
  [[ -z "$current_unit" ]] || systemctl stop "$current_unit" 2>/dev/null
  [[ -z "${stage:-}" ]] || rm -rf -- "$stage"
  [[ -z "${rel:-}" ]] || rm -rf -- "$rel"
  if [[ -d "$wt" ]]; then rm -rf -- "$wt"; fi
  as_user git -C "$mirror" worktree prune
  if ((status != 0)); then
    echo "build of $version ($commit) FAILED (status $status)"
    # Count before writing anything: a record from before counting is read through its latest log.
    failed_n=$(( $(failed_attempts "$release_id") + 1 ))
    cp -- "$log" "$FAILED/$release_id.attempt-$failed_n.log"
    printf '%s\n' "$failed_n" > "$FAILED/.$release_id.attempts.tmp" && mv -f -- "$FAILED/.$release_id.attempts.tmp" "$FAILED/$release_id.attempts"
    # The latest log goes last: its existence and mtime are what the next run waits on.
    cp -- "$log" "$FAILED/.$release_id.log.tmp" && mv -f -- "$FAILED/.$release_id.log.tmp" "$FAILED/$release_id.log"
    echo "failed attempt $failed_n of $MAX_ATTEMPTS for $version"
  fi
  jq -n --arg commit "$commit" --arg version "$version" --arg started "$started" --arg finished "$(date -u +%Y-%m-%dT%H:%M:%SZ)" --argjson status "$status" \
    --slurpfile phases <(jq -s . "$phases" 2>/dev/null || echo '[]') \
    '{commit: $commit, version: $version, started: $started, finished: $finished, status: $status, phases: $phases[0]}' > "$STATE/last-build.json.tmp" &&
    mv -f "$STATE/last-build.json.tmp" "$STATE/last-build.json"
  rm -f -- "$phases"
  # Keep the newest logs only; failure records stay (they stop rebuild loops).
  ls -1t "$LOGS"/*.log 2>/dev/null | tail -n +$((KEEP_LOGS + 1)) | xargs -r rm -f --
  # Failure records age out together (latest log, attempt logs, counter); a commit still at main's head
  # is then built again, as before. Attempt logs of a release that later passed age out the same way.
  find "$FAILED" -maxdepth 1 \( -name '*.log' -o -name '*.attempts' \) -mtime +60 -delete 2>/dev/null
  exit "$status"
}
trap finish EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

echo "==> building $version ($commit, $BRANCH head $head, binary source: $RELEASES) at $started"
rm -rf -- "$wt"
as_user git -C "$mirror" worktree prune
as_user git -C "$mirror" worktree add --quiet --detach "$wt" "$commit"

# phase <name> <user|root> <command...>: one transient unit per phase. Root phases get their own
# caches so nothing root-owned lands in the build user's caches.
phase() {
  local name="$1" who="$2" unit out rc runtime peak t0
  shift 2
  unit="agenthold-build-$name-${commit:0:12}.service"
  local -a props=(
    --wait --pipe --collect --unit="$unit" --slice="$SLICE" --service-type=exec
    -p Nice=10 -p IOSchedulingClass=idle -p CPUWeight=20 -p IOWeight=20 -p MemoryAccounting=yes
    -p WorkingDirectory="$wt" -p TimeoutStopSec=60s
    -E PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin -E GOMAXPROCS="$GOMAXPROCS_BUILD" -E GOTOOLCHAIN=local
    -E CI=1 -E VERSION="$version" -E BASE_URL= -E GOFLAGS=-buildvcs=false
  )
  if [[ "$who" == user ]]; then
    # The unit tests derive cgroup paths under /sys/fs/cgroup/agenthold, where the live service
    # keeps its microVMs: give unprivileged phases an empty private view of that directory.
    [[ ! -d /sys/fs/cgroup/agenthold ]] || props+=(-p TemporaryFileSystem=/sys/fs/cgroup/agenthold:ro)
    props+=(-p User="$BUILD_USER" -p Group="$BUILD_USER" -E HOME="$STATE"
      -E GOCACHE="$CACHE/user/go-build" -E GOMODCACHE="$CACHE/user/go-mod"
      -E XDG_CACHE_HOME="$CACHE/user/xdg-cache" -E XDG_DATA_HOME="$CACHE/user/xdg-data")
  else
    props+=(-E HOME="$CACHE/root" -E GOCACHE="$CACHE/root/go-build" -E GOMODCACHE="$CACHE/root/go-mod"
      -E XDG_CACHE_HOME="$CACHE/root/xdg-cache"
      -E GIT_CONFIG_COUNT=1 -E GIT_CONFIG_KEY_0=safe.directory -E GIT_CONFIG_VALUE_0="*")
  fi
  echo "==> phase $name ($who)"
  t0=$SECONDS
  current_unit="$unit"
  out="$(mktemp)"
  # The phase's own output goes to stdout as it happens; systemd-run's stderr carries only its
  # summary (runtime, CPU time, memory peak), read once the unit is gone.
  # systemd-run's own "Memory peak" line is not reliable here; sample the phase cgroup's
  # memory.peak (monotonic for the cgroup's lifetime) until the unit is gone.
  local peakfile="$out.peak"
  # memory.peak includes page cache (writing the image fills it); the anonymous memory peak is what
  # actually competes with the live service, so both are recorded.
  (cg=""; anon_max=0; while sleep 1; do
    [[ -n "$cg" ]] || cg="$(systemctl show -P ControlGroup "$unit" 2>/dev/null)"
    [[ -n "$cg" && -r "/sys/fs/cgroup$cg/memory.peak" ]] || continue
    anon="$(awk '$1 == "anon" {print $2}' "/sys/fs/cgroup$cg/memory.stat" 2>/dev/null)"
    [[ "$anon" =~ ^[0-9]+$ ]] && ((anon > anon_max)) && anon_max=$anon
    echo "$(cat "/sys/fs/cgroup$cg/memory.peak" 2>/dev/null) $anon_max" > "$peakfile.tmp" && mv -f "$peakfile.tmp" "$peakfile"
  done) 9>&- &
  local sampler=$!
  set +e
  systemd-run "${props[@]}" -- bash -c 'exec "$@" 2>&1' phase "$@" 9>&- 2>"$out"
  rc=$?
  set -e
  kill "$sampler" 2>/dev/null; wait "$sampler" 2>/dev/null || true
  cat -- "$out"
  current_unit=""
  runtime=$((SECONDS - t0))
  peak=""
  anon=""
  if [[ -s "$peakfile" ]]; then
    read -r peak anon < "$peakfile"
    peak="$((peak / 1048576))M"
    anon="$((anon / 1048576))M"
  fi
  rm -f -- "$out" "$peakfile" "$peakfile.tmp"
  jq -nc --arg name "$name" --arg who "$who" --argjson seconds "$runtime" --arg peak "${peak:-unknown}" --arg anon "${anon:-unknown}" --argjson rc "$rc" \
    '{name: $name, as: $who, seconds: $seconds, memory_peak: $peak, anon_peak: $anon, status: $rc}' >> "$phases"
  echo "==> phase $name: status $rc, ${runtime}s, memory peak ${peak:-unknown} (anonymous ${anon:-unknown})"
  return "$rc"
}

# --- the release binary -------------------------------------------------------------------------
# Downloaded before anything is built: its embedded manifest names the kernel and base this commit
# needs. It must be the binary of this commit (version) for this architecture.
rel="$STATE/work/$commit.release"
rm -rf -- "$rel"
install -d -m 0755 "$rel"
if [[ "$RELEASES" == local ]]; then
  # Built as the build user right after the web phase; checked there.
  chown "$BUILD_USER:$BUILD_USER" "$rel"
fi
release_files=(SHA256SUMS "agenthold-linux-$ARCH" "runtime-linux-$ARCH.manifest.json")
if [[ "$RELEASES" == ci ]]; then
  # Look up the short-lived signed download URL separately, so the token never
  # reaches the archive server or appears in process arguments.
  archive_url="$(ci_api --output /dev/null --write-out '%{redirect_url}' "$ci_url/artifacts/$ci_id/zip")"
  [[ "$archive_url" == https://* ]] || { echo 'CI artifact has no HTTPS download URL' >&2; exit 1; }
  curl -fsSL --proto '=https' --proto-redir '=https' --connect-timeout 15 --max-time 300 \
    --max-filesize 550000000 -o "$rel/artifact.zip" "$archive_url"
  echo "$ci_digest  $rel/artifact.zip" | sha256sum --check --status ||
    { echo 'CI artifact digest mismatch' >&2; exit 1; }
  for f in "${release_files[@]}"; do unzip -p "$rel/artifact.zip" "$f" > "$rel/$f"; done
  rm -- "$rel/artifact.zip"
  unset ci_token
elif [[ "$RELEASES" != local ]]; then
  for f in "${release_files[@]}"; do
    curl -fsSL --proto "$proto" --proto-redir "$proto" --retry 3 --max-time 600 -o "$rel/$f" "$RELEASES/$version/$f"
  done
fi
check_release() {
(cd "$rel" && grep -E "  (agenthold-linux-$ARCH|runtime-linux-$ARCH\.manifest\.json)\$" SHA256SUMS | sha256sum --check --strict --quiet) ||
  { echo 'release files do not match their SHA256SUMS' >&2; exit 1; }
[[ "$(grep -cE "  (agenthold-linux-$ARCH|runtime-linux-$ARCH\.manifest\.json)\$" "$rel/SHA256SUMS")" == 2 ]] || { echo 'SHA256SUMS does not cover the release files' >&2; exit 1; }
chmod 0755 "$rel/agenthold-linux-$ARCH"
[[ "$("$rel/agenthold-linux-$ARCH" --version)" == "agenthold $version ("* ]] || { echo 'release binary version does not match' >&2; exit 1; }
want_kernel="$(jq -er --arg v "$version" --arg arch "$ARCH" 'select(.format == 2 and .version == $v and .arch == $arch) | .kernel.key' "$rel/runtime-linux-$ARCH.manifest.json")" &&
want_base="$(jq -er '.base.key' "$rel/runtime-linux-$ARCH.manifest.json")" ||
  { echo 'release runtime manifest does not describe this commit' >&2; exit 1; }
want_harnesses="$(jq -r '.harnesses.key // empty' "$rel/runtime-linux-$ARCH.manifest.json")"
kernel_key="$(cd "$wt" && bash scripts/guest/kernel-key.sh)"
base_key="$(cd "$wt" && bash scripts/guest/base-key.sh)"
harnesses_key=""
if [[ -n "$want_harnesses" ]]; then
  harnesses_key="$(cd "$wt" && bash scripts/guest/harnesses-key.sh)"
fi
[[ "$kernel_key" == "$want_kernel" && "$base_key" == "$want_base" && "$harnesses_key" == "$want_harnesses" ]] ||
  { echo "release names kernel $want_kernel, base $want_base, harnesses ${want_harnesses:-none}; source has $kernel_key, $base_key, ${harnesses_key:-none}" >&2; exit 1; }
echo "==> release $version: kernel $kernel_key, base $base_key${harnesses_key:+, harnesses $harnesses_key}"
}
[[ "$RELEASES" == local ]] || check_release

# CI artifacts already passed the deploy, Go and native build checks for this SHA.
if [[ "$RELEASES" != ci ]]; then
  # These tests read nothing but scripts/deploy, so one pass counts for that exact tree. The stamps
  # are root's (the build user cannot write them) and expire, so a changed host is noticed too.
  deploy_tree="$(as_user git -C "$mirror" rev-parse --verify "$commit:scripts/deploy")"
  install -d -m 0755 -o root -g root "$CACHE/deploy-tests"
  find "$CACHE/deploy-tests" -type f -mtime +7 -delete
  if ((!force)) && [[ -f "$CACHE/deploy-tests/$deploy_tree" ]]; then
    echo "==> phase deploy-tests: skipped, scripts/deploy ($deploy_tree) already passed"
  else
    phase deploy-tests user bash -c 'bash scripts/deploy/pull_test.sh && bash scripts/deploy/bootstrap_test.sh'
    : > "$CACHE/deploy-tests/$deploy_tree"
  fi
  phase test-go user make test-go
  if [[ -f "$wt/web/bun.lock" ]]; then
    bun_dir="$CACHE/user/bun/$(sed -n 's/^BUN_VERSION=//p' "$wt/images/base/versions.env")"
    if [[ ! -x "$bun_dir/bun" ]]; then
      phase bun user bash scripts/guest/install-bun.sh "$bun_dir" "$CACHE/user/bun-downloads"
    fi
    phase web user bash -c 'export PATH="$1:$PATH"; exec make web' _ "$bun_dir"
  else
    phase web user make web
  fi
fi
if [[ "$RELEASES" == local ]]; then
  phase binary user env VERSION="$version" bash scripts/release/build.sh --out "$rel"
  check_release
fi

# Protect the shared store from pruning while reusing or publishing assets.
exec 8>"$STORE/.publish.lock"
flock 8
asset_kinds=(kernel base)
[[ -z "$harnesses_key" ]] || asset_kinds+=(harnesses)
key_for() {
  case "$1" in
    kernel) echo "$kernel_key" ;;
    base) echo "$base_key" ;;
    harnesses) echo "$harnesses_key" ;;
  esac
}
store_assets="$STORE/assets/$ARCH"
install -d -m 0755 "$STORE/assets" "$store_assets"
stored_asset() {
  local kind="$1" key="$2" prefix size
  prefix="$store_assets/$kind-$key"
  [[ -f "$prefix.json" && ! -L "$prefix.json" && -f "$prefix.zst" && ! -L "$prefix.zst" ]] || return 1
  size="$(stat -c %s -- "$prefix.zst")" || return 1
  jq -e --arg kind "$kind" --arg key "$key" --arg arch "$ARCH" --argjson size "$size" '
    .format == 1 and .kind == $kind and .key == $key and .arch == $arch and .compressed.size == $size
    and (.compressed.sha256 | type == "string" and test("^[0-9a-f]{64}$"))
    and (.sha256 | type == "string" and test("^[0-9a-f]{64}$"))
  ' "$prefix.json" >/dev/null
}
missing_assets=0
for kind in "${asset_kinds[@]}"; do
  stored_asset "$kind" "$(key_for "$kind")" || missing_assets=1
done
fetch_github_asset() {
  local kind="$1" key="$2" tag base_url tmp_json tmp_zst csha csize asset_proto='=https'
  [[ "$GITHUB_ASSETS_BASE" == file://* ]] && asset_proto='=file'
  tag="asset-$kind-$key"
  base_url="$GITHUB_ASSETS_BASE/$tag/$kind-$ARCH-$key"
  tmp_json="$(mktemp "$store_assets/.$kind-$key.json.XXXXXX")"
  tmp_zst="$(mktemp "$store_assets/.$kind-$key.zst.XXXXXX")"
  if ! curl -fsSL --proto "$asset_proto" --proto-redir "$asset_proto" --connect-timeout 15 --max-time 60 -o "$tmp_json" "$base_url.json" 2>/dev/null; then
    rm -f -- "$tmp_json" "$tmp_zst"
    return 1
  fi
  if ! jq -e --arg kind "$kind" --arg arch "$ARCH" --arg key "$key" '
      .format == 1 and .kind == $kind and .arch == $arch and .key == $key
      and (.sha256 | type == "string" and test("^[0-9a-f]{64}$"))
      and (.compressed.sha256 | type == "string" and test("^[0-9a-f]{64}$"))
      and (.size | type == "number" and . == floor and . > 0)
      and (.compressed.size | type == "number" and . == floor and . > 0 and . <= 2000000000)
    ' "$tmp_json" >/dev/null 2>&1; then
    rm -f -- "$tmp_json" "$tmp_zst"
    return 1
  fi
  csha="$(jq -er .compressed.sha256 "$tmp_json")"
  csize="$(jq -er .compressed.size "$tmp_json")"
  echo "==> fetching $kind $key ($ARCH) from $GITHUB_ASSETS_BASE/$tag"
  if ! curl -fsSL --proto "$asset_proto" --proto-redir "$asset_proto" --retry 3 --connect-timeout 15 --max-time 1800 \
      --max-filesize "$csize" -o "$tmp_zst" "$base_url.zst"; then
    rm -f -- "$tmp_json" "$tmp_zst"
    return 1
  fi
  if [[ "$(stat -c %s -- "$tmp_zst")" != "$csize" ]] || ! printf '%s  %s\n' "$csha" "$tmp_zst" | sha256sum --check --status; then
    echo "downloaded $kind $key from $GITHUB_ASSETS_BASE failed verification" >&2
    rm -f -- "$tmp_json" "$tmp_zst"
    return 1
  fi
  chown root:root "$tmp_zst" "$tmp_json"
  chmod 0644 "$tmp_zst" "$tmp_json"
  mv -f -- "$tmp_zst" "$store_assets/$kind-$key.zst"
  mv -f -- "$tmp_json" "$store_assets/$kind-$key.json"
  return 0
}
if ((missing_assets)) && [[ "$ASSETS_MODE" != local ]]; then
  missing_assets=0
  for kind in "${asset_kinds[@]}"; do
    key="$(key_for "$kind")"
    stored_asset "$kind" "$key" && continue
    if ! fetch_github_asset "$kind" "$key"; then
      missing_assets=1
    fi
  done
  if ((missing_assets)) && [[ "$ASSETS_MODE" == github ]]; then
    echo "required guest assets are not published at $GITHUB_ASSETS_BASE (AGENTHOLD_BUILD_ASSETS=github)" >&2
    exit 1
  fi
fi
prepare_assets() {
  # The guest kernel only changes with its inputs: cache it by its key.
  kernel_cache="$CACHE/kernel/$kernel_key"
  guest="$wt/build/guest/$ARCH"
  install -d -o "$BUILD_USER" -g "$BUILD_USER" "$wt/build" "$wt/build/guest" "$guest"
  if [[ ! -f "$kernel_cache/kernel.manifest.json" ]]; then
    phase kernel user bash scripts/guest/build-kernel.sh
    tmpk="$(mktemp -d "$CACHE/kernel/.tmp.XXXXXX")"
    cp -- "$guest/kernel.manifest.json" "$guest/$(jq -er .file "$guest/kernel.manifest.json")" "$tmpk/"
    chmod 0755 "$tmpk"
    rm -rf -- "$kernel_cache"
    mv -- "$tmpk" "$kernel_cache"
    find "$CACHE/kernel" -mindepth 1 -maxdepth 1 -type d ! -name "$kernel_key" -mtime +30 -exec rm -rf -- {} +
  else
    echo "==> kernel: cached ($kernel_key)"
    cp -- "$kernel_cache"/* "$guest/"
  fi
  printf '%s\n' "$kernel_key" > "$guest/kernel.key"

  # The base image only changes with its own inputs: cache its compressed image and manifest by key.
  # The cached .zst is hard-linked into the store, and pull.sh hard-links the store's copy into the
  # service's base cache, so releases with the same base share one copy on disk.
  # Root's own cache (0700): the build user must not be able to swap the base a release ships.
  base_cache="$CACHE/root/base/$base_key"
  if [[ -f "$base_cache/base-$ARCH.manifest.json" && -f "$base_cache/base-$ARCH.ext4.zst" ]]; then
    echo "==> base: cached ($base_key)"
    jq -e --arg key "$base_key" '.inputs.baseKey == $key' "$base_cache/base-$ARCH.manifest.json" >/dev/null || { echo 'cached base manifest has another key' >&2; exit 1; }
    cp -- "$base_cache/base-$ARCH.manifest.json" "$guest/"
    ln -f -- "$base_cache/base-$ARCH.ext4.zst" "$guest/base-$ARCH.ext4.zst" 2>/dev/null || cp -- "$base_cache/base-$ARCH.ext4.zst" "$guest/"
    zstd -d -q -f --long=27 --sparse "$guest/base-$ARCH.ext4.zst" -o "$guest/base-$ARCH.ext4"
  fi

  harnesses_cache=""
  if [[ -n "$harnesses_key" ]]; then
    harnesses_cache="$CACHE/root/harnesses/$harnesses_key"
    if [[ -f "$harnesses_cache/harnesses-$ARCH.manifest.json" && -f "$harnesses_cache/harnesses-$ARCH.ext4.zst" ]]; then
      echo "==> harnesses: cached ($harnesses_key)"
      jq -e --arg key "$harnesses_key" '.inputs.harnessesKey == $key' "$harnesses_cache/harnesses-$ARCH.manifest.json" >/dev/null || { echo 'cached harnesses manifest has another key' >&2; exit 1; }
      cp -- "$harnesses_cache/harnesses-$ARCH.manifest.json" "$guest/"
      ln -f -- "$harnesses_cache/harnesses-$ARCH.ext4.zst" "$guest/harnesses-$ARCH.ext4.zst" 2>/dev/null || cp -- "$harnesses_cache/harnesses-$ARCH.ext4.zst" "$guest/"
      zstd -d -q -f --long=27 --sparse "$guest/harnesses-$ARCH.ext4.zst" -o "$guest/harnesses-$ARCH.ext4"
    fi
  fi

  phase assets root bash scripts/release/build-assets.sh

  if [[ ! -f "$base_cache/base-$ARCH.ext4.zst" ]]; then
    install -d -m 0700 "$CACHE/root/base"
    tmpb="$(mktemp -d "$CACHE/root/base/.tmp.XXXXXX")"
    cp -- "$guest/base-$ARCH.manifest.json" "$tmpb/"
    ln -f -- "$guest/base-$ARCH.ext4.zst" "$tmpb/base-$ARCH.ext4.zst" 2>/dev/null || cp -- "$guest/base-$ARCH.ext4.zst" "$tmpb/"
    chown -R root:root "$tmpb"
    chmod 0755 "$tmpb"
    chmod 0644 "$tmpb"/*
    rm -rf -- "$base_cache"
    mv -T -- "$tmpb" "$base_cache"
  fi
  if [[ -n "$harnesses_key" && ! -f "$harnesses_cache/harnesses-$ARCH.ext4.zst" ]]; then
    install -d -m 0700 "$CACHE/root/harnesses"
    tmph="$(mktemp -d "$CACHE/root/harnesses/.tmp.XXXXXX")"
    cp -- "$guest/harnesses-$ARCH.manifest.json" "$tmph/"
    ln -f -- "$guest/harnesses-$ARCH.ext4.zst" "$tmph/harnesses-$ARCH.ext4.zst" 2>/dev/null || cp -- "$guest/harnesses-$ARCH.ext4.zst" "$tmph/"
    chown -R root:root "$tmph"
    chmod 0755 "$tmph"
    chmod 0644 "$tmph"/*
    rm -rf -- "$harnesses_cache"
    mv -T -- "$tmph" "$harnesses_cache"
  fi
}
if ((missing_assets)); then prepare_assets; fi
# --- publish ----------------------------------------------------------------------------------
assets="$wt/build/assets/$ARCH"
for kind in "${asset_kinds[@]}"; do
  key="$(key_for "$kind")"
  stored_asset "$kind" "$key" && continue
  jq -e --arg kind "$kind" --arg arch "$ARCH" --arg key "$key" '.format == 1 and .kind == $kind and .arch == $arch and .key == $key' \
    "$assets/$kind-$key.json" >/dev/null || { echo "$kind asset manifest does not describe this build" >&2; exit 1; }
  echo "$(jq -er .compressed.sha256 "$assets/$kind-$key.json")  $assets/$kind-$key.zst" | sha256sum --check --status ||
    { echo "$kind asset does not match its manifest" >&2; exit 1; }
done
# Assets are named by key and shared by every release that names them: an existing one stays (a
# rebuild of the same inputs must not change bytes that deployed nodes already verified).
for kind in "${asset_kinds[@]}"; do
  key="$(key_for "$kind")"
  stored_asset "$kind" "$key" && { echo "==> $kind $key: already in the store"; continue; }
  ln -f -- "$assets/$kind-$key.zst" "$store_assets/.$kind-$key.zst.tmp" 2>/dev/null || cp -- "$assets/$kind-$key.zst" "$store_assets/.$kind-$key.zst.tmp"
  cp -- "$assets/$kind-$key.json" "$store_assets/.$kind-$key.json.tmp"
  chown root:root "$store_assets/.$kind-$key.zst.tmp" "$store_assets/.$kind-$key.json.tmp"
  chmod 0644 "$store_assets/.$kind-$key.zst.tmp" "$store_assets/.$kind-$key.json.tmp"
  mv -f -- "$store_assets/.$kind-$key.zst.tmp" "$store_assets/$kind-$key.zst"
  mv -f -- "$store_assets/.$kind-$key.json.tmp" "$store_assets/$kind-$key.json"
done
stage="$(mktemp -d "$STORE/.stage.XXXXXX")"
cp -- "$rel/agenthold-linux-$ARCH" "$rel/runtime-linux-$ARCH.manifest.json" "$stage/"
(cd "$stage" && sha256sum "agenthold-linux-$ARCH" "runtime-linux-$ARCH.manifest.json" > SHA256SUMS)
chown -R root:root "$stage"
chmod 0644 "$stage"/*
chmod 0755 "$stage" "$stage/agenthold-linux-$ARCH"
sha() { sha256sum "$1" | cut -d' ' -f1; }
hsha=""
[[ -z "$harnesses_key" ]] || hsha="$(sha "$store_assets/harnesses-$harnesses_key.json")"
jq -n --arg commit "$commit" --arg version "$version" --arg built "$(date -u +%Y-%m-%dT%H:%M:%SZ)" --arg arch "$ARCH" \
  --arg binary "$(sha "$stage/agenthold-linux-$ARCH")" --arg manifest "$(sha "$stage/runtime-linux-$ARCH.manifest.json")" \
  --arg sums "$(sha "$stage/SHA256SUMS")" \
  --arg kkey "$kernel_key" --arg ksha "$(sha "$store_assets/kernel-$kernel_key.json")" \
  --arg bkey "$base_key" --arg bsha "$(sha "$store_assets/base-$base_key.json")" \
  --arg hkey "$harnesses_key" --arg hsha "$hsha" \
  '{format: 3, arch: $arch, commit: $commit, version: $version, built_at: $built,
    binary: {path: ($version + "/agenthold-linux-" + $arch), sha256: $binary},
    runtime_manifest: {path: ($version + "/runtime-linux-" + $arch + ".manifest.json"), sha256: $manifest},
    sums: {path: ($version + "/SHA256SUMS"), sha256: $sums},
    kernel: {key: $kkey, manifest: {path: ("assets/" + $arch + "/kernel-" + $kkey + ".json"), sha256: $ksha}},
    base: {key: $bkey, manifest: {path: ("assets/" + $arch + "/base-" + $bkey + ".json"), sha256: $bsha}}}
   + (if $hkey != "" then {harnesses: {key: $hkey, manifest: {path: ("assets/" + $arch + "/harnesses-" + $hkey + ".json"), sha256: $hsha}}} else {} end)' > "$stage/channel.json"
chmod 0644 "$stage/channel.json"
if [[ -e "$STORE/$version" ]]; then
  # Only reached with --force: the old directory goes, the new one takes its name.
  rm -rf -- "$STORE/$version"
fi
mv -T -- "$stage" "$STORE/$version"
stage=""
sync -f "$STORE/$version/SHA256SUMS" 2>/dev/null || sync
publish_channel
flock -u 8
# A release that passed on a retry keeps its attempt logs (flaky tests show up there) until they age out.
rm -f -- "$FAILED/$release_id.log" "$FAILED/$release_id.attempts"
rm -rf -- "$rel"
rel=""
echo "==> published $version to $STORE"
# One cached base and harnesses layer, cleaned only after a successful publish: older keys stay
# reachable through the store (hard links), which pull.sh prunes.
if [[ -d "$CACHE/root/base" ]]; then
  find "$CACHE/root/base" -mindepth 1 -maxdepth 1 -type d ! -name "$base_key" -exec rm -rf -- {} +
fi
if [[ -n "$harnesses_key" && -d "$CACHE/root/harnesses" ]]; then
  find "$CACHE/root/harnesses" -mindepth 1 -maxdepth 1 -type d ! -name "$harnesses_key" -exec rm -rf -- {} +
fi
cat "$phases"
# Deploy right away instead of waiting for the next pull timer run.
if systemctl is-enabled --quiet agenthold-pull.timer 2>/dev/null; then
  systemctl start --no-block agenthold-pull.service || true
fi
