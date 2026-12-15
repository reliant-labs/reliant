// Copyright (c) 2025 Reliant Labs

/**
 * The person's approval of an agent's prod change, from the card in a chat.
 *
 * An agent's manage_change call that widens a Forge Change (a launch, a ramp
 * up, a roll-out) in an environment that needs a person's approval (prod)
 * raises a card carrying what it will do (`approval.changeApproval`). Before
 * the app approves such a card it asks the control plane, with the person's
 * own browser session, for a single-use grant of exactly that action
 * (ChangesService.GrantChangeApproval), and sends the grant's id with the
 * approval. The agent's call may widen the change only with that grant; the
 * control plane checks it itself. Every Approve surface (the card, the
 * permissions panel, the shortcut, the Inbox) goes through here.
 *
 * - A card without `changeApproval` needs no grant: it is approved as before.
 * - A control plane that cannot grant answers Unimplemented (it predates the
 *   rpc) or reason approval_unavailable (no grant store): the card is
 *   approved without a grant, and the agent's call is then refused until the
 *   person approves it with an emailed code (as before this existed).
 * - Any other failure stops the approval: the card stays pending and the
 *   error says why.
 */

import { Code, ConnectError } from "@connectrpc/connect";

import type { ChangeApprovalCard } from "@/gen/reliant/v1/approval_pb";
import { ChangesService } from "@/gen/controlplane/services/changes/v1/changes_pb";
import { connectClient } from "@/lib/connect";
import { hasErrorReason } from "@/lib/errorReasons";
import { hasControlPlane } from "@/services/controlPlane/config";

/** Asks the control plane for one card's grant; resolves to the grant's id. */
export type GrantChangeApproval = (card: ChangeApprovalCard) => Promise<string>;

/** The control plane's grant, as the signed-in person's browser session. */
export const grantFromControlPlane: GrantChangeApproval = async (card) => {
  const resp = await connectClient(ChangesService).grantChangeApproval({
    changeId: card.changeId,
    action: card.action,
    expectedRevision: card.expectedRevision,
    percentBp: card.percentBp,
    variant: card.variant,
    everyone: card.everyone,
  });
  return resp.grantId;
};

/** The grant for a card could not be made, so the card was not approved. */
export class ChangeApprovalGrantError extends Error {
  readonly cause: unknown;
  constructor(card: ChangeApprovalCard, cause: unknown) {
    const why = cause instanceof ConnectError ? cause.rawMessage : cause instanceof Error ? cause.message : String(cause);
    super(`The control plane did not grant ${describeCard(card)}, so the card was not approved: ${why}`);
    this.name = "ChangeApprovalGrantError";
    this.cause = cause;
  }
}

/** The control plane cannot make grants at all: approve without one. */
function cannotGrant(err: unknown): boolean {
  return err instanceof ConnectError && (err.code === Code.Unimplemented || hasErrorReason(err, "approval_unavailable"));
}

function describeCard(card: ChangeApprovalCard): string {
  const verb = card.action === "roll_out" ? "the roll-out" : card.action === "ramp" ? "the ramp" : "the launch";
  return card.environment ? `${verb} in ${card.environment}` : verb;
}

/**
 * The control plane's grant for each listed approval that is a Forge Change
 * approval, by approval id. Approvals without one are left out; so is a card
 * a control plane that cannot grant (cannotGrant). Rejects with
 * ChangeApprovalGrantError on any other failure: approve nothing then.
 */
export async function changeApprovalGrants(
  approvals: readonly { id: string; changeApproval?: ChangeApprovalCard }[],
  grant: GrantChangeApproval = grantFromControlPlane,
): Promise<Record<string, string>> {
  const cards = approvals.filter((a): a is { id: string; changeApproval: ChangeApprovalCard } => Boolean(a.changeApproval?.changeId));
  // A server without a control plane runs no Forge Changes: nothing to grant.
  if (cards.length === 0 || (grant === grantFromControlPlane && !hasControlPlane)) return {};
  const granted = await Promise.all(
    cards.map(async ({ id, changeApproval }) => {
      try {
        return [id, await grant(changeApproval)] as const;
      } catch (err) {
        if (cannotGrant(err)) return [id, ""] as const;
        throw new ChangeApprovalGrantError(changeApproval, err);
      }
    }),
  );
  return Object.fromEntries(granted.filter(([, grantId]) => grantId));
}
