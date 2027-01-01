import { controlPlaneRead } from "./control-plane-read";
import { formatDestination } from "./destinations";
import type { Organization } from "./organizations";

export type Alert = {
  rule: string;
  fingerprint: string;
  state: "pending" | "firing";
  envId: string;
};

export async function listAlerts(orgId: string, signal: AbortSignal): Promise<Alert[]> {
  const body = await controlPlaneRead({ alertsForOrg: orgId }, signal);
  if (!body || typeof body !== "object" || Array.isArray(body)) throw new Error("Invalid alerts");
  const rows = (body as Record<string, unknown>).alerts;
  if (rows === undefined) return [];
  if (!Array.isArray(rows)) throw new Error("Invalid alerts");
  return rows.map((row: unknown) => {
    if (!row || typeof row !== "object" || Array.isArray(row)) throw new Error("Invalid alert");
    const value = row as Record<string, unknown>;
    if (
      typeof value.rule !== "string" ||
      !value.rule ||
      typeof value.fingerprint !== "string" ||
      !value.fingerprint ||
      (value.state !== "pending" && value.state !== "firing") ||
      (value.envId !== undefined && typeof value.envId !== "string")
    )
      throw new Error("Invalid alert");
    return {
      rule: value.rule,
      fingerprint: value.fingerprint,
      state: value.state,
      envId: (value.envId as string | undefined) ?? "",
    };
  });
}

/** Only membership-provided, single-segment org names can form a browser route. */
export function alertsBrowserUrl(org: Organization): string | undefined {
  const segment = org.id;
  if (!/^[a-zA-Z0-9_-]{1,192}$/.test(segment)) return undefined;
  return `https://app.reliantlabs.io${formatDestination({ kind: "alerts", orgSegment: segment })}`;
}
