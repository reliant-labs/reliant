/**
 * The kind of page a feedback message names comes from the route alone: the
 * main routes in both path forms (org-less and `/o/<org>/…`) and the phone's
 * own screens, anything else OTHER. Ids in a path never change the answer.
 */
import { describe, expect, it } from "vitest";

import { FeedbackPage } from "@/gen/controlplane/services/user/v1/user_pb";

import { FEEDBACK_PAGE_NAMES, feedbackPageOf } from "../feedbackPage";

const cases: [string, FeedbackPage][] = [
  // Chats
  ["/", FeedbackPage.HOME],
  ["/o/acme", FeedbackPage.HOME],
  ["/project/proj-7f3a", FeedbackPage.HOME],
  ["/c/chat-91b2", FeedbackPage.CHAT],
  ["/c/chat-91b2/t/thread-4", FeedbackPage.CHAT],
  ["/o/acme/c/chat-91b2", FeedbackPage.CHAT],
  ["/new", FeedbackPage.CHAT],
  ["/o/acme/new", FeedbackPage.CHAT],
  // Projects
  ["/projects", FeedbackPage.PROJECTS],
  ["/projects/proj-7f3a/settings", FeedbackPage.PROJECTS],
  ["/o/acme/projects/proj-7f3a", FeedbackPage.PROJECTS],
  // Inbox
  ["/inbox", FeedbackPage.INBOX],
  ["/o/acme/inbox", FeedbackPage.INBOX],
  // Workflows: runs, the library, automations, the builder
  ["/workflows/runs", FeedbackPage.WORKFLOWS],
  ["/workflows/runs/run-55", FeedbackPage.WORKFLOWS],
  ["/workflows/library/builtin%3A%2F%2Fget-it-right", FeedbackPage.WORKFLOWS],
  ["/workflows/automations/trig-2", FeedbackPage.WORKFLOWS],
  ["/workflow/new", FeedbackPage.WORKFLOWS],
  ["/workflow/my-flow", FeedbackPage.WORKFLOWS],
  ["/o/acme/workflows/library", FeedbackPage.WORKFLOWS],
  // Sandboxes
  ["/settings/machines", FeedbackPage.SANDBOXES],
  ["/settings/machines/daemon-3", FeedbackPage.SANDBOXES],
  ["/machines", FeedbackPage.SANDBOXES],
  // Connectors
  ["/connectors", FeedbackPage.CONNECTORS],
  ["/o/acme/connectors", FeedbackPage.CONNECTORS],
  // An app's console
  ["/forge/p/shop", FeedbackPage.APP],
  ["/forge/p/shop/releases/v1.8.2", FeedbackPage.APP],
  ["/forge/p/shop/services/api", FeedbackPage.APP],
  ["/o/acme/apps/shop/data", FeedbackPage.APP],
  ["/forge", FeedbackPage.APP],
  // Observability: an app's and the org's
  ["/forge/p/shop/observability", FeedbackPage.OBSERVABILITY],
  ["/forge/p/shop/observability/errors", FeedbackPage.OBSERVABILITY],
  ["/o/acme/apps/shop/observability/dashboards/release/v1", FeedbackPage.OBSERVABILITY],
  ["/forge/observability/alerts", FeedbackPage.OBSERVABILITY],
  ["/o/acme/observability", FeedbackPage.OBSERVABILITY],
  // GTM
  ["/gtm", FeedbackPage.GTM],
  ["/gtm/campaigns/camp-1", FeedbackPage.GTM],
  ["/o/acme/gtm/inbox", FeedbackPage.GTM],
  // Usage & billing
  ["/usage", FeedbackPage.BILLING],
  ["/o/acme/usage", FeedbackPage.BILLING],
  ["/settings/billing", FeedbackPage.BILLING],
  // Settings
  ["/settings", FeedbackPage.SETTINGS],
  ["/settings/shortcuts", FeedbackPage.SETTINGS],
  ["/settings/ai", FeedbackPage.SETTINGS],
  // The phone's own screens
  ["/m", FeedbackPage.HOME],
  ["/m/chats", FeedbackPage.HOME],
  ["/m/chats/chat-91b2", FeedbackPage.CHAT],
  ["/m/chats/chat-91b2/workflow", FeedbackPage.WORKFLOWS],
  ["/m/new", FeedbackPage.CHAT],
  ["/m/inbox", FeedbackPage.INBOX],
  ["/m/runs", FeedbackPage.WORKFLOWS],
  ["/m/workflows/my-flow", FeedbackPage.WORKFLOWS],
  ["/m/daemons/daemon-3", FeedbackPage.SANDBOXES],
  ["/m/projects", FeedbackPage.PROJECTS],
  ["/m/settings", FeedbackPage.SETTINGS],
  ["/m/account", FeedbackPage.SETTINGS],
  ["/m/search", FeedbackPage.OTHER],
  // Anything else
  ["/onboarding", FeedbackPage.OTHER],
  ["/accept-invite", FeedbackPage.OTHER],
  ["/forge/demo", FeedbackPage.OTHER],
  ["/somewhere/new", FeedbackPage.OTHER],
  ["/inboxes", FeedbackPage.OTHER],
  ["", FeedbackPage.HOME],
];

describe("feedbackPageOf", () => {
  it.each(cases)("%s is %s", (pathname, page) => {
    expect(feedbackPageOf(pathname)).toBe(page);
  });

  it("reads a trailing slash as the page itself", () => {
    expect(feedbackPageOf("/inbox/")).toBe(FeedbackPage.INBOX);
    expect(feedbackPageOf("/c/chat-91b2/")).toBe(FeedbackPage.CHAT);
  });

  it("names every kind it can answer, and never an id", () => {
    for (const [pathname, page] of cases) {
      const name = FEEDBACK_PAGE_NAMES[feedbackPageOf(pathname)];
      expect(name).toBe(FEEDBACK_PAGE_NAMES[page]);
      expect(name).not.toMatch(/chat-91b2|proj-7f3a|run-55|daemon-3|shop|acme/);
    }
  });
});
