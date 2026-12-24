/**
 * Local (self-hosted) fallback for the feedback service: there is no control
 * plane to receive a message, so the Help menu offers no Send feedback and
 * nothing calls this. It refuses rather than pretending to send.
 */

import type { FeedbackSubmission } from "./types";

export const available = false;

export async function sendFeedback(_submission: FeedbackSubmission): Promise<void> {
  throw new Error("Feedback needs Reliant's managed service; this deployment has none.");
}
