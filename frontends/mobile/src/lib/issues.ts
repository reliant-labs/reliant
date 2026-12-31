import { controlPlaneRead } from "./control-plane-read";
import type { Organization } from "./organizations";

/** Only fields safe and needed for an issue list; raw issue payloads never escape. */
export type Issue = {
  id: string;
  title: string;
  status: "new" | "unresolved" | "resolved" | "regressed" | "ignored";
  platform: "browser" | "server";
  service: string;
  environment: string;
  lastSeenAt: string;
};

export type IssuePage = { issues: Issue[]; hasMore: boolean };

function record(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== "object" || Array.isArray(value))
    throw new Error("Invalid issues response");
  return value as Record<string, unknown>;
}

function enumValue<T extends string>(value: unknown, values: readonly T[], prefix: string): T {
  const index =
    typeof value === "number" && Number.isInteger(value)
      ? value - 1
      : typeof value === "string"
        ? values.findIndex((v) => `${prefix}${v.toUpperCase()}` === value)
        : -1;
  if (index < 0 || index >= values.length) throw new Error("Invalid issue enum");
  return values[index];
}

function validTimestamp(value: unknown): value is string {
  if (typeof value !== "string") return false;
  const match =
    /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.\d{1,9})?(Z|[+-]\d{2}:\d{2})$/.exec(
      value,
    );
  if (!match) return false;
  const [, year, month, day, hour, minute, second, zone] = match;
  const days = new Date(Date.UTC(Number(year), Number(month), 0)).getUTCDate();
  return (
    Number(year) >= 1 &&
    Number(month) >= 1 &&
    Number(month) <= 12 &&
    Number(day) >= 1 &&
    Number(day) <= days &&
    Number(hour) <= 23 &&
    Number(minute) <= 59 &&
    Number(second) <= 59 &&
    (zone === "Z" || (Number(zone.slice(1, 3)) <= 23 && Number(zone.slice(4, 6)) <= 59)) &&
    Number.isFinite(Date.parse(value))
  );
}

function decodeIssue(input: unknown): Issue {
  const row = record(input);
  if (
    typeof row.id !== "string" ||
    !row.id.trim() ||
    typeof row.title !== "string" ||
    !row.title.trim() ||
    (row.service !== undefined && typeof row.service !== "string") ||
    (row.envName !== undefined && typeof row.envName !== "string") ||
    !validTimestamp(row.lastSeenAt)
  )
    throw new Error("Invalid issue");
  return {
    id: row.id,
    title: row.title,
    status: enumValue(
      row.status,
      ["new", "unresolved", "resolved", "regressed", "ignored"] as const,
      "ISSUE_STATUS_",
    ),
    platform: enumValue(row.platform, ["browser", "server"] as const, "ISSUE_PLATFORM_"),
    service: (row.service as string | undefined) ?? "",
    environment: (row.envName as string | undefined) ?? "",
    lastSeenAt: row.lastSeenAt,
  };
}

/** Pass only the selected, membership-resolved organization; no fallback scope. */
export async function listOrganizationIssues(
  org: Organization | null,
  signal: AbortSignal,
): Promise<IssuePage> {
  if (!org || typeof org.id !== "string" || !org.id.trim())
    throw new Error("Organization not ready");
  const body = record(await controlPlaneRead({ issuesForOrg: org.id }, signal));
  const rows = body.issues === undefined ? [] : body.issues;
  if (
    !Array.isArray(rows) ||
    rows.length > 50 ||
    (body.nextPageToken !== undefined && typeof body.nextPageToken !== "string")
  )
    throw new Error("Invalid issues response");
  return { issues: rows.map(decodeIssue), hasMore: Boolean(body.nextPageToken) };
}
