import { controlPlaneRead } from "./control-plane-read";
import type { Memberships } from "./organizations";

export type ForgeApps = { orgId: string; apps: readonly string[] };
export type ForgeEnvironment = { id: string; name: string };

function rows(body: unknown, key: string): unknown[] {
  if (!body || typeof body !== "object" || Array.isArray(body)) throw new Error("Invalid roster");
  const value = (body as Record<string, unknown>)[key];
  if (value === undefined) return [];
  if (!Array.isArray(value)) throw new Error("Invalid roster");
  return value;
}

function record(row: unknown): Record<string, unknown> {
  if (!row || typeof row !== "object" || Array.isArray(row)) throw new Error("Invalid roster row");
  return row as Record<string, unknown>;
}

/** Registered live apps, including apps without environments. Requires deploy:read. */
export async function listForgeApps(
  memberships: Memberships,
  orgId: string,
  signal: AbortSignal,
): Promise<ForgeApps> {
  if (!orgId.trim() || !memberships.organizations.some((org) => org.id === orgId))
    throw new Error("Unresolved organization");
  const body = await controlPlaneRead({ appsForOrg: orgId }, signal);
  const apps = rows(body, "apps").map((row) => {
    const app = record(row);
    if (typeof app.name !== "string" || !app.name.trim()) throw new Error("Invalid app");
    return app.name;
  });
  if (new Set(apps).size !== apps.length) throw new Error("Invalid apps");
  return { orgId, apps };
}

/** Live environments for an explicitly selected registered app, never an org-wide fallback. */
export async function listForgeEnvironments(
  roster: ForgeApps,
  project: string,
  signal: AbortSignal,
): Promise<ForgeEnvironment[]> {
  if (!roster.orgId.trim() || !project.trim() || !roster.apps.includes(project))
    throw new Error("Unresolved app");
  const body = await controlPlaneRead(
    { environmentsForApp: { orgId: roster.orgId, project } },
    signal,
  );
  const environments = rows(body, "environments").map((row) => {
    const env = record(row);
    if (
      typeof env.id !== "string" ||
      !env.id.trim() ||
      typeof env.name !== "string" ||
      !env.name.trim() ||
      env.project !== project
    )
      throw new Error("Invalid environment");
    return { id: env.id, name: env.name };
  });
  if (new Set(environments.map((env) => env.id)).size !== environments.length)
    throw new Error("Invalid environments");
  return environments;
}
