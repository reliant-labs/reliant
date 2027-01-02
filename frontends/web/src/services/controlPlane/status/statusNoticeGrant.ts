// Copyright (c) 2026 Reliant Labs

/**
 * The person's approval of an agent's status page notice, from its card.
 *
 * As they click, the app asks the control plane, with their own browser
 * session, for a single-use grant of exactly what the card shows
 * (StatusService.GrantStatusNotice), and sends the grant's id with the
 * approval. There is no approval without one: a refused grant leaves the card
 * open.
 */

import { ConnectError } from "@connectrpc/connect";

import { StatusService, type GrantStatusNoticeRequest } from "@/gen/controlplane/services/status/v1/status_pb";
import { connectClient } from "@/lib/connect";
import { hasErrorReason } from "@/lib/errorReasons";

/** Asks for the grant; resolves to its id. */
export async function grantStatusNotice(request: GrantStatusNoticeRequest): Promise<string> {
  const resp = await connectClient(StatusService).grantStatusNotice(request);
  return resp.grantId;
}

/** Why the grant was refused, in words for the card. */
export function grantRefusal(err: unknown): string {
  if (hasErrorReason(err, "status_notice_changed") || hasErrorReason(err, "status_revision_conflict")) {
    return "The notice or its page changed after the agent prepared this. Nothing changed on the page. Decline it and ask the agent to prepare it again.";
  }
  const why = err instanceof ConnectError ? err.rawMessage : err instanceof Error ? err.message : String(err);
  return `This couldn't be approved, so nothing changed: ${why}`;
}
