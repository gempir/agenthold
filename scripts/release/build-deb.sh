#!/usr/bin/env bash
# Build a Debian (.deb) package for a release binary of agenthold.
#
#   scripts/release/build-deb.sh \
#     --version v0.14.0 \
#     --arch amd64 \
#     --binary path/to/agenthold-linux-amd64 \
#     [--manifest path/to/runtime-linux-amd64.manifest.json] \
#     [--out build/deb]
#
# Output: <out>/agenthold_<deb-version>_<arch>.deb
# Semver prereleases (v0.15.0-rc.1) map to Debian tilde versions (0.15.0~rc.1) so the final
# release (0.15.0) always sorts newer. Archives use xz compression (-Zxz) for compatibility
# across Debian 11/12/13 and Ubuntu 20.04/22.04/24.04.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
SEMVER_RE='^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$'

VERSION=""
ARCH=""
BINARY=""
MANIFEST=""
OUT="$REPO_ROOT/build/deb"

while (($#)); do
  case "$1" in
    --version) VERSION="$2"; shift 2 ;;
    --arch) ARCH="$2"; shift 2 ;;
    --binary) BINARY="$2"; shift 2 ;;
    --manifest) MANIFEST="$2"; shift 2 ;;
    --out) OUT="$2"; shift 2 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done

[[ -n "$VERSION" && -n "$ARCH" && -n "$BINARY" ]] || {
  echo "usage: build-deb.sh --version vX.Y.Z --arch amd64|arm64 --binary PATH [--manifest PATH] [--out DIR]" >&2
  exit 2
}
[[ "$VERSION" =~ $SEMVER_RE ]] || {
  echo "version '$VERSION' is not a semver release tag (expected vMAJOR.MINOR.PATCH[-PRERELEASE])" >&2
  exit 2
}
[[ "$ARCH" == amd64 || "$ARCH" == arm64 ]] || {
  echo "unsupported architecture '$ARCH' (expected amd64 or arm64)" >&2
  exit 2
}
[[ -f "$BINARY" ]] || { echo "binary not found: $BINARY" >&2; exit 1; }
if [[ -n "$MANIFEST" && ! -f "$MANIFEST" ]]; then
  echo "manifest not found: $MANIFEST" >&2
  exit 1
fi
command -v dpkg-deb >/dev/null || { echo "dpkg-deb is required" >&2; exit 1; }

# Convert vMAJOR.MINOR.PATCH[-PRERELEASE] to Debian version MAJOR.MINOR.PATCH[~PRERELEASE].
deb_version="${VERSION#v}"
if [[ "$deb_version" == *-* ]]; then
  base="${deb_version%%-*}"
  pre="${deb_version#*-}"
  pre="${pre//-/.}"
  deb_version="${base}~${pre}"
fi
if command -v dpkg >/dev/null; then
  dpkg --validate-version "$deb_version"
fi

mkdir -p "$OUT"
OUT="$(cd "$OUT" && pwd)"

WORK="$(mktemp -d "${TMPDIR:-/tmp}/agenthold-deb.XXXXXXXX")"
cleanup() { rm -rf -- "$WORK"; }
trap cleanup EXIT

STAGE="$WORK/pkg"
install -d -m 0755 \
  "$STAGE/DEBIAN" \
  "$STAGE/usr/bin" \
  "$STAGE/usr/lib/systemd/system" \
  "$STAGE/usr/share/doc/agenthold"

install -m 0755 "$BINARY" "$STAGE/usr/bin/agenthold"

if [[ -n "$MANIFEST" ]]; then
  install -d -m 0755 "$STAGE/usr/share/agenthold"
  install -m 0644 "$MANIFEST" "$STAGE/usr/share/agenthold/runtime-linux-$ARCH.manifest.json"
fi

cat > "$STAGE/usr/lib/systemd/system/agenthold.service" <<'EOF'
[Unit]
Description=agenthold controller and sandbox node
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=root
ExecStart=/usr/bin/agenthold
Environment=AGENTHOLD_CONFIG=/etc/agenthold/agenthold.yaml
WorkingDirectory=/
Restart=on-failure
RestartSec=3s
TimeoutStopSec=20s
KillMode=process
Delegate=yes
UMask=0077

[Install]
WantedBy=multi-user.target
EOF
chmod 0644 "$STAGE/usr/lib/systemd/system/agenthold.service"

cat > "$STAGE/usr/lib/systemd/system/agenthold-node.service" <<'EOF'
[Unit]
Description=agenthold edge node (dials its controller, runs its agents)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=root
ExecStart=/usr/bin/agenthold node
Environment=AGENTHOLD_CONFIG=/etc/agenthold/node.yaml
WorkingDirectory=/
Restart=on-failure
RestartSec=5s
TimeoutStopSec=20s
KillMode=process
Delegate=yes
UMask=0077

[Install]
WantedBy=multi-user.target
EOF
chmod 0644 "$STAGE/usr/lib/systemd/system/agenthold-node.service"

if [[ -f "$REPO_ROOT/LICENSE" ]]; then
  install -m 0644 "$REPO_ROOT/LICENSE" "$STAGE/usr/share/doc/agenthold/copyright"
fi

installed_size="$(du -sk "$STAGE/usr" | cut -f1)"

cat > "$STAGE/DEBIAN/control" <<EOF
Package: agenthold
Version: $deb_version
Architecture: $ARCH
Maintainer: gempir <gempir.dev@gmail.com>
Homepage: https://agenthold.dev
Section: admin
Priority: optional
Depends: ca-certificates
Recommends: e2fsprogs
Installed-Size: $installed_size
Description: Self-hosted AI agent orchestrator running in Firecracker microVMs
 agenthold runs persistent AI coding agents inside isolated Firecracker
 microVMs with per-agent disks, encrypted credentials, and an egress proxy.
 This package installs the static agenthold binary (embedding Firecracker,
 the jailer, and sandboxd) along with systemd units for the controller
 (agenthold.service) and edge nodes (agenthold-node.service).
EOF
chmod 0644 "$STAGE/DEBIAN/control"

cat > "$STAGE/DEBIAN/postinst" <<'EOF'
#!/bin/sh
set -e

if [ "$1" = "configure" ]; then
    if [ ! -d /etc/agenthold ]; then
        install -d -m 0700 /etc/agenthold
    fi
    if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then
        systemctl daemon-reload >/dev/null 2>&1 || true
        # On upgrade, restart whichever agenthold unit is currently running so
        # unattended-upgrades picks up the new binary automatically. Both units
        # set KillMode=process so running microVMs survive the restart.
        if [ -n "${2:-}" ]; then
            systemctl try-restart agenthold.service >/dev/null 2>&1 || true
            systemctl try-restart agenthold-node.service >/dev/null 2>&1 || true
        fi
    fi
fi

exit 0
EOF
chmod 0755 "$STAGE/DEBIAN/postinst"

cat > "$STAGE/DEBIAN/prerm" <<'EOF'
#!/bin/sh
set -e

if [ "$1" = "remove" ]; then
    if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then
        systemctl stop agenthold.service >/dev/null 2>&1 || true
        systemctl stop agenthold-node.service >/dev/null 2>&1 || true
    fi
fi

exit 0
EOF
chmod 0755 "$STAGE/DEBIAN/prerm"

cat > "$STAGE/DEBIAN/postrm" <<'EOF'
#!/bin/sh
set -e

if [ "$1" = "remove" ] || [ "$1" = "purge" ]; then
    if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then
        systemctl daemon-reload >/dev/null 2>&1 || true
    fi
fi

exit 0
EOF
chmod 0755 "$STAGE/DEBIAN/postrm"

deb_name="agenthold_${deb_version}_${ARCH}.deb"
deb_path="$OUT/$deb_name"
dpkg-deb --root-owner-group -Zxz --build "$STAGE" "$deb_path" >/dev/null
printf 'Debian package: %s\n' "$deb_path"
ls -lh "$deb_path"
