/**
 * The org permissions Settings › Members › Permissions shows, in the words a
 * person reads, and the LEVELS it offers over them.
 *
 * ── WHAT A LEVEL IS ────────────────────────────────────────────────────
 *
 * A named set of ORG-WIDE scopes the page recognises and writes. The server
 * stores scopes only: a level is never sent, never stored, and never
 * consulted by a check. Someone holds a level when they hold all of its
 * scopes org-wide; whatever else they hold org-wide is an extra ("Also
 * allowed"). Changing level swaps the old level's scopes for the new one's
 * and keeps the extras.
 *
 *   No org-wide access  none of them
 *   Viewer              the read-only standard scopes
 *   Developer           the org-permission part of forge's developer bundle
 *   Custom              something org-wide, but no whole level
 *
 * Admin and Owner are ROLES (OrganizationService.UpdateMemberRole), not scope
 * sets, so they are not levels: the page shows them read-only.
 *
 * ── KEPT IN STEP WITH FORGE ───────────────────────────────────────────
 *
 * The scope lists live in orgPermissionCatalog.json, which Go's
 * internal/orgpermcontract holds to forge's catalog at the pinned forge:
 * Developer is exactly ExpandBundle(developer) ∩ the org permissions, no level
 * holds a sensitive scope, and every org permission forge has is either
 * offered here or named as not offered. A forge bump that moves any of that
 * fails there, not on someone's grants.
 *
 * The words are forgeTokens.ts's (the Tokens page's), so a scope reads the
 * same wherever it is granted.
 */

import catalogJson from "./orgPermissionCatalog.json?raw";
import {
  FORGE_TOKEN_SCOPE_GROUPS,
  ORG_PERMISSION_ONLY_SCOPES,
  type ForgeTokenScope,
} from "./forgeTokens";
import type { GrantEnvironment, MemberPermissions } from "./memberPermissions";

interface Catalog {
  offered: string[];
  notOffered: Record<string, string>;
  sensitive: string[];
  levels: { viewer: string[]; developer: string[] };
}

const catalog = JSON.parse(catalogJson) as Catalog;

export interface OrgPermission {
  scope: string;
  /** The full statement (forgeTokens.ts `label`). */
  label: string;
  /** A few words, for a chip or a column. */
  short: string;
  /** Its family's title (forgeTokens.ts group). */
  group: string;
  /** Reveals secrets or users' data: granted with care, never by a level. */
  sensitive: boolean;
}

export interface OrgPermissionGroup {
  id: string;
  title: string;
  permissions: OrgPermission[];
}

const SENSITIVE = new Set(catalog.sensitive);
const OFFERED = new Set(catalog.offered);

function toPermission(s: ForgeTokenScope, group: string): OrgPermission {
  return { scope: s.scope, label: s.label, short: s.short ?? s.label, group, sensitive: SENSITIVE.has(s.scope) };
}

/** The offered org permissions by family, in the Tokens page's order. */
export const ORG_PERMISSION_GROUPS: readonly OrgPermissionGroup[] = FORGE_TOKEN_SCOPE_GROUPS.map((g) => ({
  id: g.id,
  title: g.title,
  permissions: [
    ...g.scopes.filter((s) => OFFERED.has(s.scope)),
    ...ORG_PERMISSION_ONLY_SCOPES.filter((s) => s.group === g.id && OFFERED.has(s.scope)),
  ].map((s) => toPermission(s, g.title)),
})).filter((g) => g.permissions.length > 0);

/** Every offered org permission, in display order. */
export const ORG_PERMISSIONS: readonly OrgPermission[] = ORG_PERMISSION_GROUPS.flatMap((g) => g.permissions);

const BY_SCOPE = new Map(ORG_PERMISSIONS.map((p) => [p.scope, p]));

export function orgPermission(scope: string): OrgPermission | undefined {
  return BY_SCOPE.get(scope);
}

/** A scope in a few words; a scope this page does not know reads as itself. */
export function shortLabel(scope: string): string {
  return BY_SCOPE.get(scope)?.short ?? scope;
}

export function isSensitive(scope: string): boolean {
  return SENSITIVE.has(scope);
}

/** Display order, unknown scopes last and alphabetical. */
export function byDisplayOrder(scopes: readonly string[]): string[] {
  const rank = (s: string) => {
    const i = ORG_PERMISSIONS.findIndex((p) => p.scope === s);
    return i === -1 ? ORG_PERMISSIONS.length : i;
  };
  return [...scopes].sort((a, b) => rank(a) - rank(b) || a.localeCompare(b));
}

// ── Levels ──────────────────────────────────────────────────────────────

export type LevelId = "none" | "viewer" | "developer";

export interface Level {
  id: LevelId;
  name: string;
  /** What it lets someone do, in a sentence. */
  description: string;
  scopes: readonly string[];
}

/** Least authority first. */
export const LEVELS: readonly Level[] = [
  {
    id: "none",
    name: "No org-wide access",
    description: "Only what every member has: the org's telemetry, issues and runbooks.",
    scopes: [],
  },
  {
    id: "viewer",
    name: "Viewer",
    description: "Sees every app's deploys, domains, tests, vulnerabilities, changes and events. Cannot deploy or change anything.",
    scopes: catalog.levels.viewer,
  },
  {
    id: "developer",
    name: "Developer",
    description:
      "Deploys and promotes, drafts changes and status updates, edits dashboards and reads what the org runs. No secrets, data access or launches.",
    scopes: catalog.levels.developer,
  },
];

export function levelById(id: LevelId): Level {
  return LEVELS.find((l) => l.id === id)!;
}

/** Where someone's org-wide set stands: a level and its extras, or custom. */
export interface LevelStanding {
  id: LevelId | "custom";
  name: string;
  description: string;
  /** Held org-wide beyond the level, in display order. All of them when custom. */
  extras: string[];
}

export function levelOf(scopes: readonly string[]): LevelStanding {
  const held = new Set(scopes);
  // The widest level held whole. Each level contains the one below it.
  const level = [...LEVELS].reverse().find((l) => l.scopes.length > 0 && l.scopes.every((s) => held.has(s)));
  if (level) {
    return { ...level, extras: byDisplayOrder(scopes.filter((s) => !level.scopes.includes(s))) };
  }
  if (scopes.length === 0) {
    const none = levelById("none");
    return { ...none, extras: [] };
  }
  return {
    id: "custom",
    name: "Custom",
    description: "Permissions picked one at a time, matching no level.",
    extras: byDisplayOrder(scopes),
  };
}

export interface LevelChange {
  next: string[];
  added: string[];
  removed: string[];
}

/**
 * Swap the current level's scopes for `to`'s, keeping the extras. From
 * custom (no level held), nothing is swapped out: the extras are everything.
 */
export function changeLevel(scopes: readonly string[], to: LevelId): LevelChange {
  const current = levelOf(scopes);
  const out = current.id === "custom" ? [] : levelById(current.id).scopes;
  const kept = scopes.filter((s) => !out.includes(s));
  const next = [...kept, ...levelById(to).scopes.filter((s) => !kept.includes(s))];
  return {
    next,
    added: byDisplayOrder(next.filter((s) => !scopes.includes(s))),
    removed: byDisplayOrder(scopes.filter((s) => !next.includes(s))),
  };
}

// ── Environments ────────────────────────────────────────────────────────

/** What an environment's row calls an environment recorded with no app. */
export const NO_APP = "No app recorded";

export function appName(env: GrantEnvironment): string {
  return env.project || NO_APP;
}

/** "control-plane/prod": an environment named so four `dev`s are told apart. */
export function envLabel(env: GrantEnvironment): string {
  return env.project ? `${env.project}/${env.name}` : env.name;
}

export function isLocal(env: GrantEnvironment): boolean {
  return env.kind === "local";
}

export function boundScopes(member: MemberPermissions, envId: string): string[] {
  return member.environmentGrants.find((g) => g.environmentId === envId)?.scopes ?? [];
}

/** Held on this environment beyond what the member holds org-wide. */
export function envExtras(member: MemberPermissions, envId: string): string[] {
  return byDisplayOrder(boundScopes(member, envId).filter((s) => !member.scopes.includes(s)));
}

/** The apps in which the member holds something beyond org-wide. */
export function appsWithExtraAccess(member: MemberPermissions, environments: readonly GrantEnvironment[]): string[] {
  const apps = new Set<string>();
  for (const env of environments) {
    if (envExtras(member, env.id).length > 0) apps.add(appName(env));
  }
  return [...apps];
}

// ── Roles ───────────────────────────────────────────────────────────────

/** Roles whose org-wide set follows the role: changed on the Members tab. */
export const PRESET_ROLES = new Set(["owner", "admin"]);

export function isPresetRole(member: Pick<MemberPermissions, "role">): boolean {
  return PRESET_ROLES.has(member.role);
}

/** What an owner or admin should hold by role and does not, in display order. */
export function missingFromRole(member: MemberPermissions): string[] {
  return ORG_PERMISSIONS.map((p) => p.scope).filter((s) => !member.scopes.includes(s));
}

export function roleName(role: string): string {
  return role ? role[0]!.toUpperCase() + role.slice(1) : "Member";
}

/** The one-line summary under a member's name in the list. */
export function memberSummary(member: MemberPermissions, environments: readonly GrantEnvironment[]): string {
  const parts = [roleName(member.role)];
  if (isPresetRole(member)) {
    const missing = missingFromRole(member).length;
    parts.push(missing === 0 ? "every permission" : `missing ${missing} ${missing === 1 ? "permission" : "permissions"}`);
  } else {
    const standing = levelOf(member.scopes);
    parts.push(standing.id === "custom" || standing.extras.length === 0 ? standing.name : `${standing.name} + ${standing.extras.length}`);
  }
  const apps = appsWithExtraAccess(member, environments).length;
  if (apps > 0) parts.push(`extra access in ${apps} ${apps === 1 ? "app" : "apps"}`);
  return parts.join(" · ");
}
