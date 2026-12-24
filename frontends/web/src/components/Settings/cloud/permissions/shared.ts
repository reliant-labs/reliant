import type {
  EnvironmentGrant,
  GrantEnvironment,
  MemberPermissions as Member,
} from "@/services/controlPlane/memberPermissions";
import { envLabel } from "@/services/controlPlane/orgPermissions";

/** A member's COMPLETE new set: org-wide and every environment's. */
export interface Edit {
  scopes: string[];
  environmentGrants: EnvironmentGrant[];
}

/** What every part of one member's panel needs. */
export interface MemberPanelProps {
  member: Member;
  environments: GrantEnvironment[];
  /** The permissions that may be bound to one environment. */
  environmentScopes: string[];
  /** What the CALLER may grant org-wide. */
  grantable: string[];
  /** Why nothing of this member's can be changed, or null when it can. */
  locked: string | null;
  onSave: (edit: Edit) => void;
}

export function toggled(scopes: string[], scope: string): string[] {
  return scopes.includes(scope) ? scopes.filter((s) => s !== scope) : [...scopes, scope];
}

export function withEnvScopes(member: Member, envId: string, scopes: string[]): EnvironmentGrant[] {
  const rest = member.environmentGrants.filter((g) => g.environmentId !== envId);
  return scopes.length > 0 ? [...rest, { environmentId: envId, scopes }] : rest;
}

/** Why an org-wide permission cannot be changed, or null. */
export function orgWideBlock(p: Pick<MemberPanelProps, "locked" | "grantable">, scope: string): string | null {
  return p.locked ?? (p.grantable.includes(scope) ? null : `You can't grant ${scope}: you can only grant what you hold yourself.`);
}

/** Why a permission on one environment cannot be changed, or null. */
export function envBlock(p: Pick<MemberPanelProps, "locked" | "member">, env: GrantEnvironment, scope: string): string | null {
  const where = envLabel(env);
  if (p.member.scopes.includes(scope)) {
    return `Held org-wide, which covers ${where}. Clear it under Everywhere in the org to grant it on chosen environments only.`;
  }
  return (
    p.locked ??
    (env.grantable.includes(scope) ? null : `You can't grant ${scope} on ${where}: you hold it neither org-wide nor on ${where}.`)
  );
}
