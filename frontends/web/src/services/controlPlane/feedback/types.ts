import type { FeedbackApp, FeedbackPage } from "@/gen/controlplane/services/user/v1/user_pb";

/**
 * One message from the Help menu's Send feedback window, as the control
 * plane's UserService.SendFeedback takes it. The sender's name and email are
 * never part of it: the server reads them from the caller's own account.
 */
export interface FeedbackSubmission {
  /** A UUID made once per message; Try again sends the same one. */
  clientId: string;
  message: string;
  app: FeedbackApp;
  /** "" when the build does not know its version. */
  appVersion: string;
  page: FeedbackPage;
}
