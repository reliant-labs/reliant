// Copyright (c) 2026 Reliant Labs

/** The Voice page's small conversions: a guide's format ref, an angle's lines, its key, a proof fact's status. */

import { GtmClaimStatus, GtmItemFormat } from "@/gen/reliant/v1/gtm_pb";
import type { GtmStyleGuide } from "@/gen/reliant/v1/gtm_voice_pb";

/** The longest style guide the service takes (guide_md), in characters. */
export const GUIDE_MAX = 20000;

/** A length as the service counts it: characters, so an emoji is one. */
export const lengthOf = (text: string) => [...text].length;

/** A FORMAT guide's scope_ref: the format's value name. */
export const formatRef = (format: GtmItemFormat) => `GTM_ITEM_FORMAT_${GtmItemFormat[format]}`;

/** A guide that says something: one that was cleared stays as an empty row, and reads as none. */
export const isWritten = (guide: GtmStyleGuide | undefined) => !!guide?.guideMd.trim();

/** A textarea's lines as a list: one entry per line, blank ones dropped. */
export const linesOf = (text: string) =>
  text
    .split("\n")
    .map((l) => l.trim())
    .filter(Boolean);

/** A proof fact's status, which the wire carries as the enum's value name. */
export const proofStatusOf = (name: string): GtmClaimStatus =>
  (GtmClaimStatus as unknown as Record<string, GtmClaimStatus | undefined>)[name.replace(/^GTM_CLAIM_STATUS_/, "")] ?? GtmClaimStatus.UNSPECIFIED;

/**
 * A new angle's key, from its name: a slug of at most 64 that none of the
 * org's angles holds. The key is fixed at creation and only agents name it,
 * so the form never asks a person for one.
 */
export function angleKeyOf(name: string, taken: readonly string[]): string {
  const slug = (max: number) =>
    name
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, "-")
      .replace(/^-+/, "")
      .slice(0, max)
      .replace(/-+$/, "") || "angle";
  let key = slug(64);
  for (let n = 2; taken.includes(key); n++) key = `${slug(60)}-${n}`;
  return key;
}
