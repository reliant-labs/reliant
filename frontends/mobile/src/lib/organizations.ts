import { fetch as expoFetch } from "expo/fetch";
import { CLOUD_ISSUER } from "./auth/cloud";
import { getSessionToken } from "./auth/session-token";
import { emitAuthExpired } from "./events";

export type Organization = { id: string; name: string; slug?: string; isDefault: boolean };
export type Memberships = { organizations: Organization[]; defaultOrgId: string };

export function organizationForSegment(
  orgs: Organization[],
  segment: string,
): Organization | undefined {
  // Match web's route resolution, including ID precedence over a matching slug.
  return (
    orgs.find((org) => org.id === segment) ??
    orgs.find((org) => org.slug === segment) ??
    orgs.find((org) => org.slug?.toLowerCase() === segment.toLowerCase())
  );
}

/** The same authenticated control-plane RPC used by the web switcher. */
export async function listMyOrganizations(signal: AbortSignal): Promise<Memberships> {
  const token = getSessionToken();
  if (!token) throw new Error("Session unavailable");
  const controller = new AbortController();
  let interrupt!: () => void;
  const stopped = new Promise<never>((_, reject) => {
    interrupt = () => {
      controller.abort();
      reject(new Error("Organization lookup interrupted"));
    };
  });
  signal.addEventListener("abort", interrupt);
  const timer = setTimeout(interrupt, 10_000);
  try {
    if (signal.aborted) throw new Error("Organization lookup interrupted");
    return await Promise.race([stopped, lookup(token, controller.signal)]);
  } finally {
    clearTimeout(timer);
    signal.removeEventListener("abort", interrupt);
  }
}

async function lookup(token: string, signal: AbortSignal): Promise<Memberships> {
  const response = await expoFetch(
    `${CLOUD_ISSUER}/controlplane.v1.OrganizationService/ListMyOrganizations`,
    {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "Connect-Protocol-Version": "1",
        Authorization: `Bearer ${token}`,
      },
      body: "{}",
      credentials: "omit",
      redirect: "error",
      signal,
    },
  );
  if (response.status === 401 && !signal.aborted && token === getSessionToken()) emitAuthExpired();
  if (!response.ok || response.redirected) throw new Error("Organizations unavailable");
  const body: unknown = await response.json();
  if (!body || typeof body !== "object" || Array.isArray(body))
    throw new Error("Invalid organizations");
  const value = body as Record<string, unknown>;
  const entries = value.organizations ?? [];
  if (
    !Array.isArray(entries) ||
    (value.defaultOrgId !== undefined && typeof value.defaultOrgId !== "string")
  )
    throw new Error("Invalid organizations");
  const organizations = entries.map((item: unknown): Organization => {
    if (!item || typeof item !== "object" || Array.isArray(item))
      throw new Error("Invalid organization");
    const org = item as Record<string, unknown>;
    if (
      typeof org.id !== "string" ||
      !org.id ||
      (org.name !== undefined && typeof org.name !== "string") ||
      (org.slug !== undefined && typeof org.slug !== "string") ||
      (org.isDefault !== undefined && typeof org.isDefault !== "boolean")
    )
      throw new Error("Invalid organization");
    return {
      id: org.id,
      name: (org.name as string | undefined) ?? "",
      ...(typeof org.slug === "string" && org.slug ? { slug: org.slug } : {}),
      isDefault: org.isDefault === true,
    };
  });
  return { organizations, defaultOrgId: (value.defaultOrgId as string | undefined) ?? "" };
}

export function defaultOrganization(result: Memberships): string | undefined {
  return (
    result.organizations.find((org) => org.id === result.defaultOrgId)?.id ??
    result.organizations.find((org) => org.isDefault)?.id
  );
}

export function movedOrganization(
  orgs: Organization[],
  active: string | undefined,
  chat: { orgId?: string; userId: string },
  me: string | undefined,
): Organization | undefined {
  if (!active || !chat.orgId || active === chat.orgId || !me || chat.userId !== me)
    return undefined;
  return orgs.find((org) => org.id === chat.orgId);
}
