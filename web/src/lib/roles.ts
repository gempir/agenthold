import type { components } from '@/api/schema';

export type Me = components['schemas']['Me'];
export type Permission = components['schemas']['Permission'];
export type AgentQuota = components['schemas']['AgentQuota'];

/** Whether me has permission p (a user who is not active has none). */
export function can(me: Me | undefined, p: Permission): boolean {
  return !!me && me.active !== false && !!me.permissions?.includes(p);
}

/** A role name for display: "admin" → "Admin". */
export function roleLabel(name: string): string {
  return name ? name.charAt(0).toUpperCase() + name.slice(1) : name;
}

/** The user's roles for display, or "No access". */
export function rolesText(me: Me | undefined): string | undefined {
  if (!me) return undefined;
  if (me.active === false) return 'No access';
  // Older servers (and partial test fixtures) send no roles.
  const roles = (me.roles as string[] | undefined) ?? [];
  return roles.length ? roles.map(roleLabel).join(', ') : undefined;
}

/** "2 of 2 agents used", or undefined without a limit. */
export function quotaText(q: AgentQuota | undefined): string | undefined {
  if (!q || q.max === undefined) return undefined;
  return `${q.used} of ${q.max} agent${q.max === 1 ? '' : 's'} used`;
}

/** Whether the quota allows no further agent. */
export function quotaFull(q: AgentQuota | undefined): boolean {
  return !!q && q.max !== undefined && q.used >= q.max;
}
