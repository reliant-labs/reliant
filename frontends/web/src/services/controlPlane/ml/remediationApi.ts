// Copyright (c) 2026 Reliant Labs

/**
 * The decisions on an ML remediation proposal (MlRemediationService,
 * forge docs/proposals/ml-remediation.md §3.2 R4, §7.4), as the Inbox makes
 * them. RECOMMEND MODE: approving records the decision and answers the
 * commands to run, each kubectl with an explicit --context; nothing runs in
 * the cluster. Declining takes a reason and puts the finding back to open.
 *
 * Errors reject unchanged: FailedPrecondition and NotFound mean someone
 * already decided it, or it expired (the row's "Already handled").
 */

import type { Transport } from "@connectrpc/connect";

import { MlRemediationService } from "@/gen/controlplane/services/ml_remediation/v1/ml_remediation_pb";

import { client } from "./mlApi";

/** What an approval answers: the commands to run now. */
export interface MlRemediationApproval {
  commands: string[];
}

export async function approveMlRemediation(orgId: string, remediationId: string, transport?: Transport): Promise<MlRemediationApproval> {
  const res = await client(MlRemediationService, transport).approveMlRemediation({ orgId, remediationId, reason: "" });
  const commands = res.commands.length > 0 ? res.commands : (res.remediation?.commands ?? []);
  return { commands: [...commands] };
}

export async function declineMlRemediation(orgId: string, remediationId: string, reason: string, transport?: Transport): Promise<void> {
  await client(MlRemediationService, transport).declineMlRemediation({ orgId, remediationId, reason });
}
