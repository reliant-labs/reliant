import { useAuthIdentity } from "@/lib/auth/use-auth";
import { feedbackService } from "@/services/controlPlane/feedback";

/**
 * Whether Send feedback is offered: only where a control plane takes it (not
 * self-hosted) and someone is signed in (the server files it under their
 * account; a temporary account counts).
 */
export function useFeedbackAvailable(): boolean {
  const identity = useAuthIdentity();
  return feedbackService.available && identity !== null;
}
