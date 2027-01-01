import { controlPlaneRead } from "./control-plane-read";
import { validTimestamp } from "./timestamp";
import type { Organization } from "./organizations";

export type Promotion = {
  id: string;
  version: string;
  environment: string;
  environmentId: string;
  promotedAt: string;
  kind: "promote" | "rollback";
  targets: string[];
};
export type PromotionPage = { promotions: Promotion[]; truncated: boolean };

function record(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== "object" || Array.isArray(value))
    throw new Error("Invalid promotions response");
  return value as Record<string, unknown>;
}

function decodePromotion(value: unknown): Promotion {
  const row = record(value);
  const targets = row.targets === undefined ? [] : row.targets;
  if (
    typeof row.promotionId !== "string" ||
    !row.promotionId.trim() ||
    typeof row.version !== "string" ||
    !row.version.trim() ||
    typeof row.environmentId !== "string" ||
    !row.environmentId.trim() ||
    (row.environmentName !== undefined && typeof row.environmentName !== "string") ||
    !validTimestamp(row.promotedAt) ||
    (row.kind !== "promote" && row.kind !== "rollback") ||
    !Array.isArray(targets) ||
    !targets.every((target) => typeof target === "string" && !!target.trim())
  )
    throw new Error("Invalid promotion");
  return {
    id: row.promotionId,
    version: row.version,
    environment: (row.environmentName as string | undefined) || row.environmentId,
    environmentId: row.environmentId,
    promotedAt: row.promotedAt,
    kind: row.kind,
    targets,
  };
}

/** Only a membership-resolved organization may select the ledger scope. */
export async function listOrganizationPromotions(
  org: Organization | null,
  signal: AbortSignal,
): Promise<PromotionPage> {
  if (!org || typeof org.id !== "string" || !org.id.trim())
    throw new Error("Organization not ready");
  const body = record(await controlPlaneRead({ promotionsForOrg: org.id }, signal));
  const rows = body.releases === undefined ? [] : body.releases;
  if (
    !Array.isArray(rows) ||
    rows.length > 50 ||
    (body.truncated !== undefined && typeof body.truncated !== "boolean")
  )
    throw new Error("Invalid promotions response");
  return { promotions: rows.map(decodePromotion).reverse(), truncated: body.truncated === true };
}
