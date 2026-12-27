#!/usr/bin/env bash
# Build and GPG-sign a static Debian APT repository from a directory of .deb packages.
#
#   scripts/release/build-apt-repo.sh \
#     --debs-dir path/to/debs \
#     --out path/to/site \
#     --gpg-key-id KEY_ID \
#     [--gpg-passphrase-file PATH] \
#     [--origin agenthold] \
#     [--label agenthold] \
#     [--suite stable] \
#     [--codename stable] \
#     [--component main] \
#     [--arches "amd64 arm64"] \
#     [--repo-url https://gempir.github.io/agenthold]
#
# Produces a standard APT repository layout (pool/, dists/<suite>/InRelease, Release,
# Release.gpg, <component>/binary-<arch>/Packages{,.gz,.xz}), exports the public GPG key as
# both gpg.key (ASCII-armored) and agenthold-archive-keyring.gpg (binary keyring), and writes
# an index.html landing page with setup and unattended-upgrades instructions.
set -euo pipefail

DEBS_DIR=""
OUT=""
GPG_KEY_ID=""
GPG_PASSPHRASE_FILE=""
ORIGIN="agenthold"
LABEL="agenthold"
SUITE="stable"
CODENAME="stable"
COMPONENT="main"
ARCHES="amd64 arm64"
REPO_URL="https://gempir.github.io/agenthold"

while (($#)); do
  case "$1" in
    --debs-dir) DEBS_DIR="$2"; shift 2 ;;
    --out) OUT="$2"; shift 2 ;;
    --gpg-key-id) GPG_KEY_ID="$2"; shift 2 ;;
    --gpg-passphrase-file) GPG_PASSPHRASE_FILE="$2"; shift 2 ;;
    --origin) ORIGIN="$2"; shift 2 ;;
    --label) LABEL="$2"; shift 2 ;;
    --suite) SUITE="$2"; shift 2 ;;
    --codename) CODENAME="$2"; shift 2 ;;
    --component) COMPONENT="$2"; shift 2 ;;
    --arches) ARCHES="$2"; shift 2 ;;
    --repo-url) REPO_URL="$2"; shift 2 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done

[[ -n "$DEBS_DIR" && -n "$OUT" && -n "$GPG_KEY_ID" ]] || {
  echo "usage: build-apt-repo.sh --debs-dir DIR --out DIR --gpg-key-id ID [options]" >&2
  exit 2
}
[[ -d "$DEBS_DIR" ]] || { echo "debs directory not found: $DEBS_DIR" >&2; exit 1; }
if [[ -n "$GPG_PASSPHRASE_FILE" && ! -f "$GPG_PASSPHRASE_FILE" ]]; then
  echo "passphrase file not found: $GPG_PASSPHRASE_FILE" >&2
  exit 1
fi
for tool in dpkg-scanpackages dpkg-deb gpg gzip xz md5sum sha256sum sha512sum; do
  command -v "$tool" >/dev/null || { echo "$tool is required" >&2; exit 1; }
done

REPO_URL="${REPO_URL%/}"
shopt -s nullglob
debs=("$DEBS_DIR"/*.deb)
shopt -u nullglob
((${#debs[@]} > 0)) || { echo "no .deb files found in $DEBS_DIR" >&2; exit 1; }

rm -rf -- "$OUT"
mkdir -p "$OUT"
OUT="$(cd "$OUT" && pwd)"

POOL_DIR="$OUT/pool/$COMPONENT/a/agenthold"
DIST_DIR="$OUT/dists/$SUITE"
mkdir -p "$POOL_DIR"

# Copy .deb packages in deterministic order.
mapfile -t sorted_debs < <(printf '%s\n' "${debs[@]}" | LC_ALL=C sort)
for deb in "${sorted_debs[@]}"; do
  install -m 0644 "$deb" "$POOL_DIR/$(basename -- "$deb")"
done

# Build per-architecture Packages indexes and component Release files.
read -r -a arch_list <<< "$ARCHES"
for arch in "${arch_list[@]}"; do
  bin_dir="$DIST_DIR/$COMPONENT/binary-$arch"
  mkdir -p "$bin_dir"
  (cd "$OUT" && dpkg-scanpackages --multiversion --arch "$arch" "pool/$COMPONENT" > "dists/$SUITE/$COMPONENT/binary-$arch/Packages")
  gzip -9 -n -c "$bin_dir/Packages" > "$bin_dir/Packages.gz"
  xz -9 -c "$bin_dir/Packages" > "$bin_dir/Packages.xz"
  cat > "$bin_dir/Release" <<EOF
Archive: $SUITE
Component: $COMPONENT
Origin: $ORIGIN
Label: $LABEL
Architecture: $arch
EOF
done

# Generate dists/<suite>/Release with MD5Sum, SHA256, and SHA512 hashes.
# Omit Valid-Until so repositories that go weeks between releases never break apt-get update.
date_utc="$(LC_ALL=C date -u '+%a, %d %b %Y %H:%M:%S UTC')"
release_file="$DIST_DIR/Release"
cat > "$release_file" <<EOF
Origin: $ORIGIN
Label: $LABEL
Suite: $SUITE
Codename: $CODENAME
Date: $date_utc
Architectures: $ARCHES
Components: $COMPONENT
Description: Official Debian package repository for agenthold
EOF

mapfile -t index_files < <(
  cd "$DIST_DIR" && find "$COMPONENT" -type f | LC_ALL=C sort
)

write_hashes() {
  local header="$1" cmd="$2" rel size hash
  printf '%s:\n' "$header" >> "$release_file"
  for rel in "${index_files[@]}"; do
    size="$(stat -c %s "$DIST_DIR/$rel")"
    hash="$("$cmd" "$DIST_DIR/$rel" | awk '{print $1}')"
    printf ' %s %16d %s\n' "$hash" "$size" "$rel" >> "$release_file"
  done
}

write_hashes "MD5Sum" md5sum
write_hashes "SHA256" sha256sum
write_hashes "SHA512" sha512sum

# Sign Release -> Release.gpg (detached) and InRelease (clearsigned) using SHA-512.
gpg_args=(
  --batch --yes --no-tty
  --pinentry-mode loopback
  --digest-algo SHA512
  --local-user "$GPG_KEY_ID"
)
if [[ -n "$GPG_PASSPHRASE_FILE" ]]; then
  gpg_args+=(--passphrase-file "$GPG_PASSPHRASE_FILE")
fi

gpg "${gpg_args[@]}" --armor --detach-sign --output "$DIST_DIR/Release.gpg" "$release_file"
gpg "${gpg_args[@]}" --clearsign --output "$DIST_DIR/InRelease" "$release_file"

# Verify both signatures right away.
gpg --batch --verify "$DIST_DIR/Release.gpg" "$release_file" >/dev/null 2>&1
gpg --batch --verify "$DIST_DIR/InRelease" >/dev/null 2>&1

# Export public key in both ASCII-armored (.key/.asc) and binary keyring (.gpg) formats.
gpg --batch --yes --armor --export "$GPG_KEY_ID" > "$OUT/gpg.key"
gpg --batch --yes --export "$GPG_KEY_ID" > "$OUT/agenthold-archive-keyring.gpg"
[[ -s "$OUT/gpg.key" && -s "$OUT/agenthold-archive-keyring.gpg" ]] || {
  echo "failed to export public key for $GPG_KEY_ID" >&2
  exit 1
}

fingerprint="$(gpg --batch --with-colons --fingerprint "$GPG_KEY_ID" | awk -F: '$1 == "fpr" {print $10; exit}')"
formatted_fpr="$(sed -E 's/(.{4})/\1 /g; s/ $//' <<<"$fingerprint")"

# Collect distinct versions present in the pool for the landing page.
versions_html=""
while IFS= read -r ver; do
  [[ -n "$ver" ]] || continue
  versions_html+="<li><code>$ver</code></li>"
done < <(
  for f in "$POOL_DIR"/*.deb; do
    dpkg-deb -f "$f" Version
  done | LC_ALL=C sort -Vu -r
)

: > "$OUT/.nojekyll"
cat > "$OUT/index.html" <<EOF
<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>agenthold APT Repository</title>
  <style>
    :root { color-scheme: dark light; }
    body { font-family: system-ui, -apple-system, sans-serif; max-width: 780px; margin: 2.5rem auto; padding: 0 1.25rem; line-height: 1.55; }
    pre { overflow-x: auto; padding: 1rem; border-radius: 8px; background: rgba(127,127,127,0.12); }
    code { font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: 0.92em; }
    h1, h2 { line-height: 1.2; }
    ul { padding-left: 1.25rem; }
  </style>
</head>
<body>
  <h1>agenthold Debian / Ubuntu APT Repository</h1>
  <p>Official signed APT repository for <a href="https://agenthold.dev">agenthold</a> (<code>$ARCHES</code>).</p>

  <h2>1. Add the signing key and repository</h2>
  <pre><code>sudo install -d -m 0755 /etc/apt/keyrings
sudo curl -fsSL $REPO_URL/gpg.key -o /etc/apt/keyrings/agenthold.asc
sudo chmod 0644 /etc/apt/keyrings/agenthold.asc

sudo tee /etc/apt/sources.list.d/agenthold.sources &gt;/dev/null &lt;&lt;'EOT'
Types: deb
URIs: $REPO_URL
Suites: $SUITE
Components: $COMPONENT
Signed-By: /etc/apt/keyrings/agenthold.asc
EOT

sudo apt-get update
sudo apt-get install -y agenthold</code></pre>

  <h2>2. Enable unattended upgrades</h2>
  <pre><code>sudo apt-get install -y unattended-upgrades
sudo tee /etc/apt/apt.conf.d/51unattended-upgrades-agenthold &gt;/dev/null &lt;&lt;'EOT'
Unattended-Upgrade::Origins-Pattern {
    "origin=$ORIGIN,codename=$CODENAME";
};
EOT</code></pre>

  <h2>Key details</h2>
  <ul>
    <li>ASCII-armored key: <a href="gpg.key"><code>gpg.key</code></a></li>
    <li>Binary keyring: <a href="agenthold-archive-keyring.gpg"><code>agenthold-archive-keyring.gpg</code></a></li>
    <li>Fingerprint: <code>$formatted_fpr</code></li>
  </ul>

  <h2>Published versions</h2>
  <ul>$versions_html</ul>

  <p>Updated: $date_utc &middot; <a href="https://agenthold.dev/install/">Installation documentation</a></p>
</body>
</html>
EOF

printf 'APT repository built at %s (fingerprint %s)\n' "$OUT" "$fingerprint"
