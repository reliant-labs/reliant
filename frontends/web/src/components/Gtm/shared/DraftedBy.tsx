// Copyright (c) 2026 Reliant Labs

/**
 * Which agent drafted an item (GetItem's drafted_by): the workflow, which its
 * owner can adjust so the next draft comes out better, and the run, where the
 * person may open it. The server leaves out what they may not see. A draft
 * from a chat that ran no saved workflow links to that chat.
 */

import Link from "@/components/forge-ui/link";
import type { GtmItemDraftedBy } from "@/gen/reliant/v1/gtm_pb";
import { useAuthUserId } from "@/lib/auth/use-auth";
import { chatPath, runPath, workflowBuilderPath } from "@/lib/paths";

import { useReviewerName } from "./Reviewer";

const LINK = "underline underline-offset-2";

export function DraftedBy({ by }: { by: GtmItemDraftedBy }) {
  const me = useAuthUserId();
  const nameOf = useReviewerName();
  const mine = !!me && by.workflowOwnerId === me;
  return (
    <span className="flex flex-wrap items-center gap-x-3 gap-y-1" data-testid="gtm-item-drafted-by">
      <span className="min-w-0 break-words">{by.workflowId ? by.workflowName : "An agent in a chat"}</span>
      {by.workflowId && !mine && <span className="text-ink-muted">Owner: {nameOf(by.workflowOwnerId)}</span>}
      {by.workflowId && mine && (
        <Link href={workflowBuilderPath(by.workflowSlug)} className={LINK} aria-label={`Adjust ${by.workflowName}`}>
          Adjust
        </Link>
      )}
      {by.chatId && (
        <Link href={by.workflowId ? runPath(by.chatId) : chatPath(by.chatId)} className={LINK}>
          {by.workflowId ? "Open run" : "Open chat"}
        </Link>
      )}
    </span>
  );
}
