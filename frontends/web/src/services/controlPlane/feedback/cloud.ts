/**
 * Cloud implementation of the feedback service: control-plane's
 * `UserService.SendFeedback`. Success means the message is stored; delivery to
 * the team happens later, on the server.
 */

import { UserService } from "@/gen/controlplane/services/user/v1/user_pb";
import { getControlPlaneClient } from "../client";
import type { FeedbackSubmission } from "./types";

/** Whether this deployment can take feedback at all (the Help menu's item shows only when it can). */
export const available = true;

/** Stores one message. Throws the rpc's ConnectError (resource_exhausted over the limit). */
export async function sendFeedback(submission: FeedbackSubmission): Promise<void> {
  await getControlPlaneClient(UserService).sendFeedback(submission);
}
