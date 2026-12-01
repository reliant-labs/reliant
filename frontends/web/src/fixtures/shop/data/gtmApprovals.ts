// Copyright (c) 2026 Reliant Labs

/**
 * The sample org's approvals settings (made up; the repo is public): three
 * auto-approve rules (social posts for the Weekly Box launch, subscriber
 * follow-up sends with "Send drafts without item review" on, and an
 * off blog-post rule for the Tasting Club), the org's caps, the suppression
 * list, and what the rules did in the last week, each row on one of the
 * sample items. Every name, address and number is invented.
 */

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate, type Timestamp } from "@bufbuild/protobuf/wkt";

import {
  GtmAutoActionKind,
  GtmAutoActionOutcome,
  GtmAutoActionSchema,
  GtmAutoRuleKind,
  GtmAutoRuleSchema,
  GtmItemFormat,
  GtmItemStatus,
  type GtmAutoAction,
  type GtmAutoRule,
} from "@/gen/reliant/v1/gtm_pb";

import { DEMO_ORG } from "../shopStory";

export interface GtmSampleApprovals {
  paused: boolean;
  hourlyCap: number;
  dailyCap: number;
  rules: GtmAutoRule[];
  /** The suppression list: an address or a bare domain, with when it was added. */
  suppressions: { entry: string; createdAt: Timestamp }[];
  /** The audit, newest first. */
  actions: GtmAutoAction[];
}

export function gtmSampleApprovals(nowMs: number, person: string): GtmSampleApprovals {
  const at = (days: number, hours = 0) => timestampFromDate(new Date(nowMs + days * 86_400_000 + hours * 3_600_000));
  const rule = (fields: MessageInitShape<typeof GtmAutoRuleSchema>) =>
    create(GtmAutoRuleSchema, { orgId: DEMO_ORG, enabled: true, createdBy: person, updatedBy: person, revision: 1, ...fields });

  const social = rule({
    id: "gtm-rule-weekly-box-social", name: "Weekly Box social posts", kind: GtmAutoRuleKind.ITEM_APPROVE,
    campaignIds: ["gtm-cmp-weekly-box"], formats: [GtmItemFormat.SHORT_POST], revision: 2, createdAt: at(-12), updatedAt: at(-9),
  });
  const followUps = rule({
    id: "gtm-rule-subscriber-follow-ups", name: "Subscriber follow-ups", kind: GtmAutoRuleKind.EMAIL_SEND,
    campaignIds: ["gtm-cmp-weekly-box"], formats: [GtmItemFormat.EMAIL], allowedDomains: ["lists.example.com"], hourlyCap: 2, dailyCap: 10,
    connectionId: "conn-sample-gmail", senderAddress: "hello@example.com", sendFromReview: true, createdAt: at(-10), updatedAt: at(-10),
  });
  const blog = rule({
    id: "gtm-rule-tasting-club-blog", name: "Tasting Club blog posts", kind: GtmAutoRuleKind.ITEM_APPROVE, enabled: false,
    campaignIds: ["gtm-cmp-tasting-club"], formats: [GtmItemFormat.LONG_POST], createdAt: at(-4), updatedAt: at(-4),
  });

  const action = (r: GtmAutoRule, fields: MessageInitShape<typeof GtmAutoActionSchema>) =>
    create(GtmAutoActionSchema, {
      ruleId: r.id, ruleRevision: r.revision, ruleName: r.name, approver: r.updatedBy, ruleCreatedBy: r.createdBy, sendFromReview: false,
      text: `auto-approved under ${r.name} (rev ${r.revision}) set by ${r.updatedBy}`, ...fields,
    });

  return {
    paused: false,
    hourlyCap: 5,
    dailyCap: 20,
    // Newest first, as the handler keeps them (a new rule goes first; GetApprovalSettings reads them oldest first).
    rules: [blog, followUps, social],
    suppressions: [
      { entry: "example.net", createdAt: at(-20) },
      { entry: "unsubscribed@lists.example.com", createdAt: at(-6) },
    ],
    actions: [
      // The held follow-up: its send started from review and its outcome is unknown.
      action(followUps, {
        id: "gtm-auto-grind-guide", itemId: "gtm-item-grind-guide-email", action: GtmAutoActionKind.SEND, outcome: GtmAutoActionOutcome.IN_DOUBT,
        sendFromReview: true, fromStatus: GtmItemStatus.REVIEW, contentHash: "sample-hash-grind-guide", createdAt: at(-1, -2),
      }),
      action(social, {
        id: "gtm-auto-show-hn", itemId: "gtm-item-show-hn", action: GtmAutoActionKind.APPROVE, outcome: GtmAutoActionOutcome.APPROVED,
        fromStatus: GtmItemStatus.REVIEW, contentHash: "sample-hash-show-hn", createdAt: at(-1, -5),
      }),
      action(social, {
        id: "gtm-auto-launch-linkedin", itemId: "gtm-item-launch-linkedin", action: GtmAutoActionKind.APPROVE, outcome: GtmAutoActionOutcome.APPROVED,
        fromStatus: GtmItemStatus.REVIEW, contentHash: "sample-hash-launch-linkedin", createdAt: at(-5, -3),
      }),
    ],
  };
}
