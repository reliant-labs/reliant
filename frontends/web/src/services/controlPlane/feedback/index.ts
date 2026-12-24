/**
 * Feedback service (the Help menu's Send feedback). Picks the cloud or local
 * implementation at module load from whether a control plane is configured,
 * as services/controlPlane/onboarding does: components read
 * `feedbackService.available` and never `hasControlPlane`.
 */

import { hasControlPlane } from "../config";
import * as cloud from "./cloud";
import * as local from "./local";

// Compile-time parity check: `local.ts` must structurally match `cloud.ts`.
const _localMatchesCloud: { available: boolean; sendFeedback: typeof cloud.sendFeedback } = local;
void _localMatchesCloud;

export const feedbackService: { available: boolean; sendFeedback: typeof cloud.sendFeedback } = hasControlPlane ? cloud : local;
export type { FeedbackSubmission } from "./types";
