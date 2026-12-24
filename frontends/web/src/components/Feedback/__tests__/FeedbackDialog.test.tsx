/**
 * The Send feedback window, state by state: writing, sending, sent, not sent
 * (and over the limit), closing during a send, a failure after closing, Try
 * again's client id, an account change, a temporary account. The rpc is a
 * controlled promise, so every step is explicit and nothing waits on a timer.
 */
import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { FeedbackApp, FeedbackPage } from "@/gen/controlplane/services/user/v1/user_pb";
import type { AuthIdentity } from "@/lib/auth/identity";
import { resetAccountScopedStateSync } from "@/lib/auth/accountScopedState";
import type { FeedbackSubmission } from "@/services/controlPlane/feedback";

const route = vi.hoisted(() => ({ pathname: "/c/chat-91b2" }));
vi.mock("@tanstack/react-router", () => ({
  useRouterState: ({ select }: { select: (s: { location: { pathname: string } }) => unknown }) => select({ location: { pathname: route.pathname } }),
}));

const auth = vi.hoisted(() => ({ identity: null as AuthIdentity | null }));
vi.mock("@/lib/auth/use-auth", () => ({ useAuthIdentity: () => auth.identity }));

vi.mock("@/lib/clientVersion", () => ({ clientIdentity: () => ({ kind: "web", version: "1.83.0" }) }));

const rpc = vi.hoisted(() => ({ calls: [] as { submission: FeedbackSubmission; resolve: () => void; reject: (err: unknown) => void }[] }));
vi.mock("@/services/controlPlane/feedback", () => ({
  feedbackService: {
    available: true,
    sendFeedback: (submission: FeedbackSubmission) =>
      new Promise<void>((resolve, reject) => {
        rpc.calls.push({ submission, resolve, reject });
      }),
  },
}));

const toastSpy = vi.hoisted(() => ({ notify: vi.fn(), dismiss: vi.fn() }));
vi.mock("@/lib/toast-manager", () => ({ toast: toastSpy }));

const analytics = vi.hoisted(() => ({ trackEvent: vi.fn() }));
vi.mock("@/lib/analytics", () => analytics);

import { FeedbackDialog } from "../FeedbackDialog";
import { FEEDBACK_SENT_EVENT, closeFeedback, openFeedback, useFeedbackStore } from "../feedbackStore";

const person = (over: Partial<AuthIdentity> = {}): AuthIdentity => ({
  id: "user-1",
  email: "sam@example.com",
  name: "Sam Rivera",
  avatarUrl: null,
  isAnonymous: false,
  emailVerified: true,
  createdAtMs: null,
  isApiKey: false,
  provider: "supabase",
  ...over,
});

const MESSAGE = "When I rename a chat, the old name stays in the sidebar until I reload the page.";

function renderOpen() {
  render(<FeedbackDialog />);
  act(() => openFeedback());
  return screen.getByRole("dialog");
}

const field = () => screen.getByRole("textbox", { name: "What would you like us to know?" });
const sendButton = () => screen.getByTestId("feedback-send");

async function settle(fn: () => void) {
  await act(async () => {
    fn();
    await Promise.resolve();
  });
}

describe("Send feedback window", () => {
  beforeEach(() => {
    route.pathname = "/c/chat-91b2";
    auth.identity = person();
    rpc.calls = [];
    // The same reset an account change runs: no text, no attempt, closed.
    resetAccountScopedStateSync();
    vi.clearAllMocks();
  });
  afterEach(() => {
    act(() => resetAccountScopedStateSync());
  });

  it("opens with the cursor in the message, the note naming the version and page, and Send off until there is text", async () => {
    const dialog = renderOpen();
    expect(within(dialog).getByRole("heading", { name: "Send feedback" })).toBeInTheDocument();
    expect(field()).toHaveFocus();
    expect(screen.getByTestId("feedback-note")).toHaveTextContent(
      "We also send your name and email, the app version (web 1.83.0) and the kind of page you are on (Chat). We do not send your chats, code or file names.",
    );
    expect(field()).toHaveAccessibleDescription(expect.stringContaining("the kind of page you are on (Chat)"));
    expect(screen.getByTestId("feedback-support-email")).toHaveAttribute("href", "mailto:support@reliantlabs.io");
    expect(sendButton()).toBeDisabled();
    await userEvent.type(field(), "   ");
    expect(sendButton()).toBeDisabled();
    await userEvent.type(field(), "x");
    expect(sendButton()).toBeEnabled();
  });

  it("tabs from the message to the support email, Send, then Close", async () => {
    renderOpen();
    await userEvent.type(field(), "hello");
    await userEvent.tab();
    expect(screen.getByTestId("feedback-support-email")).toHaveFocus();
    await userEvent.tab();
    expect(sendButton()).toHaveFocus();
    await userEvent.tab();
    expect(screen.getByRole("button", { name: "Close" })).toHaveFocus();
  });

  it("starts a new line on Enter and sends on Ctrl+Enter what the note says, and never the route's ids", async () => {
    renderOpen();
    await userEvent.type(field(), "  first line{Enter}second line  ");
    expect(rpc.calls).toHaveLength(0);
    expect(field()).toHaveValue("  first line\nsecond line  ");
    await userEvent.keyboard("{Control>}{Enter}{/Control}");
    expect(rpc.calls).toHaveLength(1);
    const sent = rpc.calls[0].submission;
    expect(sent).toEqual({ clientId: expect.stringMatching(/^[0-9a-f-]{36}$/), message: "first line\nsecond line", app: FeedbackApp.WEB, appVersion: "1.83.0", page: FeedbackPage.CHAT });
    expect(JSON.stringify(sent)).not.toContain("chat-91b2");
    expect(document.body.textContent).not.toContain("chat-91b2");
  });

  it("sends on ⌘+Enter too", async () => {
    renderOpen();
    await userEvent.type(field(), MESSAGE);
    await userEvent.keyboard("{Meta>}{Enter}{/Meta}");
    expect(rpc.calls).toHaveLength(1);
  });

  it("keeps the text in view while sending, never sends twice at once, and shows Feedback sent until closed", async () => {
    renderOpen();
    await userEvent.type(field(), MESSAGE);
    await userEvent.click(sendButton());
    expect(sendButton()).toHaveTextContent("Sending…");
    expect(sendButton()).toBeDisabled();
    expect(field()).toHaveValue(MESSAGE);
    expect(field()).toHaveAttribute("readonly");
    expect(screen.getByTestId("feedback-status")).toHaveTextContent("Sending your feedback.");
    // Ctrl+Enter during the send does nothing.
    await userEvent.keyboard("{Control>}{Enter}{/Control}");
    expect(rpc.calls).toHaveLength(1);

    await settle(() => rpc.calls[0].resolve());
    expect(screen.getByRole("heading", { name: "Feedback sent" })).toBeInTheDocument();
    expect(screen.getByTestId("feedback-sent")).toHaveTextContent("Thank you. Your message was sent to our team.");
    expect(screen.getByTestId("feedback-reply")).toHaveTextContent("If we reply, it will be by email to sam@example.com.");
    expect(screen.getByTestId("feedback-status")).toHaveTextContent("Feedback sent.");
    expect(screen.getByTestId("feedback-done")).toHaveFocus();
    // Only the fact that it was sent, nothing about it.
    expect(analytics.trackEvent).toHaveBeenCalledWith(FEEDBACK_SENT_EVENT, {});

    await userEvent.click(screen.getByTestId("feedback-done"));
    expect(screen.queryByRole("dialog")).toBeNull();
    act(() => openFeedback());
    expect(screen.getByRole("heading", { name: "Send feedback" })).toBeInTheDocument();
    expect(field()).toHaveValue("");
  });

  it("keeps the text when it is not sent, without the server's words, and Try again sends the same message under the same id", async () => {
    renderOpen();
    await userEvent.type(field(), MESSAGE);
    await userEvent.click(sendButton());
    await settle(() => rpc.calls[0].reject(new ConnectError("feedback_messages insert failed: deadlock", Code.Internal)));

    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent("Your message was not sent");
    expect(alert).toHaveTextContent("It is still here. Try again, or use the email address below.");
    expect(document.body.textContent).not.toContain("deadlock");
    expect(field()).toHaveValue(MESSAGE);
    expect(sendButton()).toHaveTextContent("Try again");
    expect(sendButton()).toHaveFocus();

    await userEvent.click(sendButton());
    expect(rpc.calls).toHaveLength(2);
    expect(rpc.calls[1].submission.clientId).toBe(rpc.calls[0].submission.clientId);
    expect(rpc.calls[1].submission.message).toBe(MESSAGE);
  });

  it("gives an edited message a new id after a failure, so the edit is never dropped as a repeat", async () => {
    renderOpen();
    await userEvent.type(field(), MESSAGE);
    await userEvent.click(sendButton());
    await settle(() => rpc.calls[0].reject(new ConnectError("unavailable", Code.Unavailable)));

    // Space at the ends is no edit: the server trims it.
    await userEvent.type(field(), "  ");
    await userEvent.click(sendButton());
    expect(rpc.calls[1].submission.clientId).toBe(rpc.calls[0].submission.clientId);
    await settle(() => rpc.calls[1].reject(new ConnectError("unavailable", Code.Unavailable)));

    await userEvent.type(field(), " It happens in Firefox too.");
    await userEvent.click(sendButton());
    expect(rpc.calls[2].submission.message).toBe(`${MESSAGE}   It happens in Firefox too.`);
    expect(rpc.calls[2].submission.clientId).not.toBe(rpc.calls[0].submission.clientId);
  });

  it("says plainly when the person is over the limit", async () => {
    renderOpen();
    await userEvent.type(field(), MESSAGE);
    await userEvent.click(sendButton());
    await settle(() => rpc.calls[0].reject(new ConnectError("you have sent a lot of feedback recently; try again later", Code.ResourceExhausted)));
    expect(screen.getByRole("alert")).toHaveTextContent("You have sent a lot of feedback recently. Try again later, or use the email address below.");
    expect(field()).toHaveValue(MESSAGE);
  });

  it("keeps the text when closed, by Escape or the X, until it is sent", async () => {
    renderOpen();
    await userEvent.type(field(), MESSAGE);
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("dialog")).toBeNull();
    act(() => openFeedback());
    expect(field()).toHaveValue(MESSAGE);
    await userEvent.click(screen.getByRole("button", { name: "Close" }));
    expect(screen.queryByRole("dialog")).toBeNull();
    act(() => openFeedback());
    expect(field()).toHaveValue(MESSAGE);
  });

  it("lets a send finish after the window is closed: sent, the field is empty next time and no notice shows", async () => {
    renderOpen();
    await userEvent.type(field(), MESSAGE);
    await userEvent.click(sendButton());
    act(() => closeFeedback());
    expect(screen.queryByRole("dialog")).toBeNull();
    await settle(() => rpc.calls[0].resolve());
    expect(toastSpy.notify).not.toHaveBeenCalled();
    act(() => openFeedback());
    expect(screen.getByRole("heading", { name: "Send feedback" })).toBeInTheDocument();
    expect(field()).toHaveValue("");
  });

  it("shows the sending state again when reopened mid-send, and still sends only once", async () => {
    renderOpen();
    await userEvent.type(field(), MESSAGE);
    await userEvent.click(sendButton());
    act(() => closeFeedback());
    act(() => openFeedback());
    expect(sendButton()).toHaveTextContent("Sending…");
    expect(field()).toHaveValue(MESSAGE);
    await userEvent.keyboard("{Control>}{Enter}{/Control}");
    expect(rpc.calls).toHaveLength(1);
  });

  it("after a failure behind a closed window, shows a notice that opens it again with the text intact", async () => {
    renderOpen();
    await userEvent.type(field(), MESSAGE);
    await userEvent.click(sendButton());
    act(() => closeFeedback());
    await settle(() => rpc.calls[0].reject(new ConnectError("unavailable", Code.Unavailable)));

    expect(toastSpy.notify).toHaveBeenCalledTimes(1);
    const [title, options] = toastSpy.notify.mock.calls[0] as [string, { description: string; action: { label: string; onClick: () => void } }];
    expect(title).toBe("Your feedback was not sent");
    expect(options.description).toBe("Your message is still in the Send feedback window.");
    expect(`${title} ${options.description}`).not.toContain(MESSAGE);

    act(() => options.action.onClick());
    expect(screen.getByRole("alert")).toHaveTextContent("Your message was not sent");
    expect(field()).toHaveValue(MESSAGE);
    expect(toastSpy.dismiss).toHaveBeenCalledWith("feedback-not-sent");
  });

  it("forgets the text, the window and a send in flight when the account changes (sign-out)", async () => {
    renderOpen();
    await userEvent.type(field(), MESSAGE);
    await userEvent.click(sendButton());
    act(() => resetAccountScopedStateSync());
    expect(screen.queryByRole("dialog")).toBeNull();
    // The old account's answer arrives late: it changes nothing for the next one.
    await settle(() => rpc.calls[0].reject(new ConnectError("unauthenticated", Code.Unauthenticated)));
    expect(toastSpy.notify).not.toHaveBeenCalled();
    expect(useFeedbackStore.getState()).toMatchObject({ open: false, text: "", phase: "writing", failure: null });

    act(() => openFeedback());
    expect(field()).toHaveValue("");
    expect(sendButton()).toHaveTextContent("Send");
    await userEvent.type(field(), "A new message");
    await userEvent.click(sendButton());
    // A new message under a new id: nothing carried over from the other account.
    expect(rpc.calls[1].submission.clientId).not.toBe(rpc.calls[0].submission.clientId);
  });

  it("does not claim an email for a temporary account, and says it cannot reply", async () => {
    auth.identity = person({ isAnonymous: true, email: null, name: null });
    renderOpen();
    const note = screen.getByTestId("feedback-note");
    expect(note).not.toHaveTextContent(/name and email/);
    expect(note).toHaveTextContent("Your temporary account has no email address, so none is sent.");
    await userEvent.type(field(), MESSAGE);
    await userEvent.click(sendButton());
    await settle(() => rpc.calls[0].resolve());
    const reply = screen.getByTestId("feedback-reply");
    expect(reply).toHaveTextContent("Your temporary account has no email address, so we can't reply. For an answer, email support@reliantlabs.io.");
    expect(reply).not.toHaveTextContent("If we reply");
  });

  it("never shows a made-up or blank address when the account's email is not known", async () => {
    auth.identity = person({ isApiKey: true, email: "apikey@localhost" });
    renderOpen();
    await userEvent.type(field(), MESSAGE);
    await userEvent.click(sendButton());
    await settle(() => rpc.calls[0].resolve());
    expect(screen.getByTestId("feedback-reply")).toHaveTextContent("If we reply, it will be by email to the address on your account.");
    expect(screen.getByTestId("feedback-reply")).not.toHaveTextContent("apikey@localhost");
  });

  it("captures the page when the window opens, and shows the name it sends", async () => {
    route.pathname = "/o/acme/apps/shop/observability/errors";
    renderOpen();
    expect(screen.getByTestId("feedback-note")).toHaveTextContent("the kind of page you are on (Observability)");
    expect(screen.getByTestId("feedback-note")).not.toHaveTextContent(/shop|acme/);
    await userEvent.type(field(), MESSAGE);
    await userEvent.click(sendButton());
    expect(rpc.calls[0].submission.page).toBe(FeedbackPage.OBSERVABILITY);
  });

  it("refuses more than 5,000 characters with a sentence, not a silent cut", async () => {
    renderOpen();
    act(() => useFeedbackStore.setState({ text: "a".repeat(5001) }));
    expect(sendButton()).toBeDisabled();
    expect(screen.getByTestId("feedback-too-long")).toHaveTextContent("This is 1 character over the 5,000 a message can have.");
    expect(field()).toHaveValue("a".repeat(5001));
  });
});
