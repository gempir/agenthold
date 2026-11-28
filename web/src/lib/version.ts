/**
 * Shorten long `sha-<40 hex>` build identifiers for compact display while
 * preserving semver tags and custom labels verbatim.
 */
export function shortVersion(version: string | undefined): string {
  const v = version?.trim() ?? '';
  if (!v) return '';
  const sha = v.match(/^sha-([0-9a-f]{8,})$/i);
  if (sha) return `sha-${sha[1].slice(0, 7)}`;
  return v;
}

/** Format the server version + optional commit hash for the settings header. */
export function formatVersion(v?: {
  version?: string;
  commit?: string;
}): string {
  if (!v) return '';
  const ver = shortVersion(v.version);
  const commit = v.commit?.trim() ?? '';
  const shortCommit = commit && commit !== 'unknown' ? commit.slice(0, 7) : '';
  if (ver && shortCommit && !ver.includes(shortCommit)) {
    return `${ver} · ${shortCommit}`;
  }
  return ver || shortCommit;
}
