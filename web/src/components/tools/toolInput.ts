import {
  type CLIPreset,
  type CLIToolConfig,
  type CLIToolInput,
} from '@/api/queries';

export type ToolKind = 'cli' | 'mcp';

export type KVRow = { key: string; value: string };

export function mapToRows(m?: Record<string, string>): KVRow[] {
  if (!m) return [];
  return Object.entries(m).map(([key, value]) => ({ key, value }));
}

export function rowsToMap(rows: KVRow[]): Record<string, string> | undefined {
  const out: Record<string, string> = {};
  for (const r of rows) {
    const k = r.key.trim();
    if (k) out[k] = r.value;
  }
  return Object.keys(out).length ? out : undefined;
}

export function splitList(raw: string): string[] {
  return raw
    .split(/[\s,\n]+/)
    .map((s) => s.trim())
    .filter(Boolean);
}

export function splitLines(raw: string): string[] {
  return raw
    .split(/\r?\n/)
    .map((s) => s.trim())
    .filter(Boolean);
}

export function slugify(raw: string): string {
  return raw
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 40);
}

export function hostFromUrl(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return '';
  try {
    return new URL(trimmed).hostname;
  } catch {
    return '';
  }
}

export function authModeLabel(mode: string): string {
  switch (mode) {
    case 'token':
      return 'API token';
    case 'oauth2':
      return 'OAuth2 / OIDC';
    case 'cli_login':
      return 'Interactive login';
    case 'file':
      return 'Credential file';
    default:
      return 'No auth';
  }
}

export function pickAuthExtras(a: CLIToolConfig['auth']) {
  return {
    mode: a.mode,
    label: a.label,
    env: a.env,
    file: a.file,
    alternatives: a.alternatives,
  };
}

export function presetToToolInput(
  p: CLIPreset,
  scope: 'org' | 'personal',
): CLIToolInput {
  const cfg = structuredClone(p.config);
  if (scope === 'personal') {
    if (cfg.install?.aptPackages) {
      delete cfg.install.aptPackages;
    }
    cfg.auth.allowOrgFallback = false;
  }
  return {
    slug: p.slug,
    name: p.toolName,
    description: p.toolDescription,
    ...(scope === 'org' ? { allowedRoles: ['admin', 'user'] } : {}),
    enabled: true,
    config: cfg,
  };
}

export function isQuickInstallable(
  p: CLIPreset,
  scope: 'org' | 'personal',
): boolean {
  if (p.category === 'Custom' || p.config.mcp) return false;
  const serialized = JSON.stringify(p.config);
  if (serialized.includes('example.com') || serialized.includes('myorg.')) {
    return false;
  }
  if (scope === 'personal') {
    if ((p.config.install?.aptPackages?.length ?? 0) > 0) return false;
    const sc = p.config.install?.script ?? '';
    if (sc.includes('/usr/local/bin') && !sc.includes('.local/bin')) {
      return false;
    }
    if (sc.includes('sentry.io/get-cli')) return false;
  }
  return true;
}

export function defaultCLIInput(): CLIToolInput {
  return {
    slug: '',
    name: '',
    description: '',
    allowedRoles: ['admin', 'user'],
    enabled: true,
    config: {
      auth: {
        mode: 'none',
        allowOrgFallback: false,
      },
    },
  };
}

export function defaultMCPInput(
  transport: 'http' | 'stdio' = 'http',
): CLIToolInput {
  if (transport === 'stdio') {
    return {
      slug: '',
      name: '',
      description: '',
      allowedRoles: ['admin', 'user'],
      enabled: true,
      config: {
        mcp: {
          transport: 'stdio',
          command: 'npx',
          args: [],
        },
        auth: {
          mode: 'none',
          allowOrgFallback: false,
        },
      },
    };
  }
  return {
    slug: '',
    name: '',
    description: '',
    allowedRoles: ['admin', 'user'],
    enabled: true,
    config: {
      mcp: {
        transport: 'http',
        url: '',
      },
      auth: {
        mode: 'token',
        allowOrgFallback: false,
        fields: [
          {
            name: 'token',
            label: 'API Token',
            secret: true,
            required: true,
          },
        ],
      },
    },
  };
}
