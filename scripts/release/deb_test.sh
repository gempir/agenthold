#!/usr/bin/env bash
# End-to-end test for build-deb.sh and build-apt-repo.sh.
# Builds dummy amd64/arm64 .deb packages, creates a GPG-signed APT repository, verifies
# package contents/compression/metadata, validates Release signatures with both gpg and sqv
# (when available), and runs an isolated rootless apt-get update + apt-cache policy check.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/agenthold-deb-test.XXXXXXXX")"
cleanup() { rm -rf -- "$WORK"; }
trap cleanup EXIT

fail() { echo "FAIL: $*" >&2; exit 1; }
pass() { echo "PASS: $*"; }

# 1. Create an ephemeral RSA-4096 GPG key with a passphrase.
export GNUPGHOME="$WORK/gnupg"
mkdir -p "$GNUPGHOME"
chmod 0700 "$GNUPGHOME"
PASS_FILE="$WORK/passphrase"
printf 'test-apt-passphrase-12345' > "$PASS_FILE"
chmod 0600 "$PASS_FILE"

gpg --batch --pinentry-mode loopback --passphrase-file "$PASS_FILE" --gen-key >/dev/null 2>&1 <<'EOF'
Key-Type: RSA
Key-Length: 4096
Key-Usage: sign,cert
Name-Real: agenthold Test Signing Key
Name-Email: test@agenthold.dev
Expire-Date: 0
%commit
EOF

KEY_ID="$(gpg --batch --with-colons --list-secret-keys | awk -F: '$1 == "fpr" {print $10; exit}')"
[[ -n "$KEY_ID" ]] || fail "could not read generated GPG key fingerprint"
pass "generated ephemeral RSA-4096 signing key ($KEY_ID)"

# 2. Build dummy release binaries and manifests for amd64 and arm64.
mkdir -p "$WORK/bin" "$WORK/debs" "$WORK/pre-debs"
for arch in amd64 arm64; do
  printf '#!/bin/sh\necho "agenthold v0.14.0 (test)"\n' > "$WORK/bin/agenthold-linux-$arch"
  chmod 0755 "$WORK/bin/agenthold-linux-$arch"
  printf '{"format":2,"version":"v0.14.0","arch":"%s"}\n' "$arch" > "$WORK/bin/runtime-linux-$arch.manifest.json"

  bash "$REPO_ROOT/scripts/release/build-deb.sh" \
    --version v0.14.0 \
    --arch "$arch" \
    --binary "$WORK/bin/agenthold-linux-$arch" \
    --manifest "$WORK/bin/runtime-linux-$arch.manifest.json" \
    --out "$WORK/debs" >/dev/null
done

# Also verify prerelease semver -> Debian tilde version conversion.
bash "$REPO_ROOT/scripts/release/build-deb.sh" \
  --version v0.15.0-rc.1 \
  --arch amd64 \
  --binary "$WORK/bin/agenthold-linux-amd64" \
  --out "$WORK/pre-debs" >/dev/null
[[ -f "$WORK/pre-debs/agenthold_0.15.0~rc.1_amd64.deb" ]] || fail "prerelease .deb filename mismatch"
if command -v dpkg >/dev/null; then
  dpkg --compare-versions "0.15.0~rc.1" lt "0.15.0" || fail "prerelease version did not sort before final release"
fi
pass "semver prerelease maps to Debian tilde version (0.15.0~rc.1 < 0.15.0)"

# 3. Verify .deb archive format, compression, files, and maintainer scripts.
for arch in amd64 arm64; do
  deb="$WORK/debs/agenthold_0.14.0_${arch}.deb"
  [[ -f "$deb" ]] || fail "missing $deb"
  ar t "$deb" | grep -qx 'data.tar.xz' || fail "$deb does not use xz data compression"
  [[ "$(dpkg-deb -f "$deb" Package)" == "agenthold" ]] || fail "unexpected Package field"
  [[ "$(dpkg-deb -f "$deb" Version)" == "0.14.0" ]] || fail "unexpected Version field"
  [[ "$(dpkg-deb -f "$deb" Architecture)" == "$arch" ]] || fail "unexpected Architecture field"
  contents="$(dpkg-deb -c "$deb")"
  for expected in \
    './usr/bin/agenthold' \
    './usr/lib/systemd/system/agenthold.service' \
    './usr/lib/systemd/system/agenthold-node.service' \
    "./usr/share/agenthold/runtime-linux-${arch}.manifest.json" \
    './usr/share/doc/agenthold/copyright'; do
    grep -qF "$expected" <<<"$contents" || fail "$deb missing $expected"
  done
  # Check maintainer scripts exist and pass sh -n syntax check.
  ctrl_dir="$WORK/ctrl-$arch"
  dpkg-deb -e "$deb" "$ctrl_dir"
  for script in postinst prerm postrm; do
    [[ -x "$ctrl_dir/$script" ]] || fail "$deb missing executable $script"
    sh -n "$ctrl_dir/$script" || fail "$script failed syntax check"
  done
  grep -q 'try-restart agenthold.service' "$ctrl_dir/postinst" || fail "postinst missing try-restart for agenthold.service"
  grep -q 'try-restart agenthold-node.service' "$ctrl_dir/postinst" || fail "postinst missing try-restart for agenthold-node.service"
done
pass "verified amd64 and arm64 .deb structure, xz compression, and maintainer scripts"

# 4. Build the signed APT repository.
REPO_DIR="$WORK/site"
bash "$REPO_ROOT/scripts/release/build-apt-repo.sh" \
  --debs-dir "$WORK/debs" \
  --out "$REPO_DIR" \
  --gpg-key-id "$KEY_ID" \
  --gpg-passphrase-file "$PASS_FILE" \
  --repo-url "https://gempir.github.io/agenthold" >/dev/null

# 5. Verify Release headers, indexes, and public key exports.
RELEASE="$REPO_DIR/dists/stable/Release"
for header in \
  "Origin: agenthold" \
  "Label: agenthold" \
  "Suite: stable" \
  "Codename: stable" \
  "Architectures: amd64 arm64" \
  "Components: main"; do
  grep -qxF "$header" "$RELEASE" || fail "Release missing header: $header"
done
! grep -q '^Valid-Until:' "$RELEASE" || fail "Release should not set Valid-Until"

for arch in amd64 arm64; do
  pkg_idx="$REPO_DIR/dists/stable/main/binary-$arch/Packages"
  [[ -s "$pkg_idx" && -s "$pkg_idx.gz" && -s "$pkg_idx.xz" ]] || fail "missing Packages index for $arch"
  grep -qx "Filename: pool/main/a/agenthold/agenthold_0.14.0_${arch}.deb" "$pkg_idx" || fail "Packages index missing Filename for $arch"
done
[[ -s "$REPO_DIR/gpg.key" && -s "$REPO_DIR/agenthold-archive-keyring.gpg" && -f "$REPO_DIR/.nojekyll" && -s "$REPO_DIR/index.html" ]] || fail "missing repo root files"
pass "verified APT repository layout, Release metadata, and public key exports"

# 6. Verify signatures using isolated gpg and (when present) Debian 13's sqv.
VERIFY_GNUPG="$WORK/verify-gnupg"
mkdir -p "$VERIFY_GNUPG"
chmod 0700 "$VERIFY_GNUPG"
gpg --homedir "$VERIFY_GNUPG" --batch --import "$REPO_DIR/gpg.key" >/dev/null 2>&1
gpg --homedir "$VERIFY_GNUPG" --batch --verify "$REPO_DIR/dists/stable/Release.gpg" "$RELEASE" >/dev/null 2>&1 || fail "gpg failed to verify Release.gpg"
gpg --homedir "$VERIFY_GNUPG" --batch --verify "$REPO_DIR/dists/stable/InRelease" >/dev/null 2>&1 || fail "gpg failed to verify InRelease"
pass "gpg verified Release.gpg and InRelease"

if command -v sqv >/dev/null; then
  sqv --keyring "$REPO_DIR/gpg.key" "$REPO_DIR/dists/stable/Release.gpg" "$RELEASE" >/dev/null || fail "sqv failed to verify Release.gpg with gpg.key"
  sqv --keyring "$REPO_DIR/agenthold-archive-keyring.gpg" "$REPO_DIR/dists/stable/Release.gpg" "$RELEASE" >/dev/null || fail "sqv failed to verify Release.gpg with binary keyring"
  sqv --keyring "$REPO_DIR/gpg.key" --cleartext --output "$WORK/inrelease.verified" "$REPO_DIR/dists/stable/InRelease" >/dev/null || fail "sqv failed to verify InRelease with gpg.key"
  pass "sqv verified signatures against both ASCII-armored and binary keyrings"
fi

# 7. Run an isolated rootless apt-get update against file:// repo when apt-get is available.
if command -v apt-get >/dev/null && command -v apt-cache >/dev/null; then
  APT_DIR="$WORK/apt"
  mkdir -p "$APT_DIR/lists/partial" "$APT_DIR/cache/archives/partial" "$APT_DIR/sources.list.d" "$APT_DIR/keyrings" "$APT_DIR/preferences.d" "$APT_DIR/apt.conf.d"
  : > "$APT_DIR/status"
  cp "$REPO_DIR/gpg.key" "$APT_DIR/keyrings/agenthold.asc"

  cat > "$APT_DIR/sources.list.d/agenthold.sources" <<EOF
Types: deb
URIs: file://$REPO_DIR
Suites: stable
Components: main
Signed-By: $APT_DIR/keyrings/agenthold.asc
EOF

  apt_opts=(
    -o "Dir::Etc::sourcelist=/dev/null"
    -o "Dir::Etc::sourceparts=$APT_DIR/sources.list.d"
    -o "Dir::Etc::parts=$APT_DIR/apt.conf.d"
    -o "Dir::Etc::preferences=/dev/null"
    -o "Dir::Etc::preferencesparts=$APT_DIR/preferences.d"
    -o "Dir::State::lists=$APT_DIR/lists"
    -o "Dir::State::status=$APT_DIR/status"
    -o "Dir::Cache=$APT_DIR/cache"
    -o "APT::Sandbox::User=root"
  )

  apt-get "${apt_opts[@]}" update >/dev/null || fail "apt-get update failed against generated repository"
  policy="$(apt-cache "${apt_opts[@]}" policy agenthold)"
  grep -q 'Candidate: 0.14.0' <<<"$policy" || fail "apt-cache policy did not find agenthold 0.14.0:\n$policy"

  # Also verify apt-get update works with the binary keyring format.
  cp "$REPO_DIR/agenthold-archive-keyring.gpg" "$APT_DIR/keyrings/agenthold.gpg"
  sed -i "s|agenthold.asc|agenthold.gpg|" "$APT_DIR/sources.list.d/agenthold.sources"
  rm -rf "$APT_DIR/lists" && mkdir -p "$APT_DIR/lists/partial"
  apt-get "${apt_opts[@]}" update >/dev/null || fail "apt-get update failed with binary keyring"
  pass "rootless apt-get update and apt-cache policy succeeded (both .asc and .gpg keyrings)"
fi

echo "ALL TESTS PASSED"
