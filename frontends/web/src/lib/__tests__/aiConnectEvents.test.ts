/** The connect and blocked-send events: what goes out, and only values from fixed lists. */
import { Code, ConnectError } from "@connectrpc/connect";
import { beforeEach, describe, expect, it, vi } from "vitest";

const trackEvent = vi.hoisted(() => vi.fn());
vi.mock("@/lib/analytics", () => ({ trackEvent }));

import { trackAiKeyFailed, trackSubscriptionConnect } from "@/lib/aiConnectEvents";
import { trackRefusedSend } from "@/lib/sendBlocked";

beforeEach(() => vi.clearAllMocks());

describe("connecting an AI", () => {
  it("a sign-in that works: started, then connected", async () => {
    await trackSubscriptionConnect("claude", async () => ({ ok: true }));

    expect(trackEvent.mock.calls).toEqual([
      ["ai_connect_started", { provider: "claude", method: "subscription" }],
      ["ai_connected", { provider: "claude", method: "subscription" }],
    ]);
  });

  it("a sign-in that fails sends a code from the closed list, never the hook's text", async () => {
    await trackSubscriptionConnect("codex", async () => ({ ok: false, errorCode: "secret@example.com" }));

    expect(trackEvent).toHaveBeenLastCalledWith("ai_connect_failed", {
      provider: "codex",
      method: "subscription",
      code: "oauth_unknown",
    });
  });

  it("a cancelled sign-in did not fail", async () => {
    await trackSubscriptionConnect("claude", async () => ({ ok: false, errorCode: "cancelled" }));

    expect(trackEvent.mock.calls.map(([name]) => name)).toEqual(["ai_connect_started"]);
  });

  it("a sign-in that throws is counted and still thrown", async () => {
    await expect(
      trackSubscriptionConnect("claude", async () => {
        throw new Error("boom sk-ant-abc");
      }),
    ).rejects.toThrow("boom");

    expect(trackEvent).toHaveBeenLastCalledWith("ai_connect_failed", {
      provider: "claude",
      method: "subscription",
      code: "oauth_exception",
    });
  });

  it("a refused key is classified, and its text and an unlisted provider are not sent", () => {
    trackAiKeyFailed("my-proxy sk-ant-abc", new Error("401 unauthorized for sk-ant-abc"));

    expect(trackEvent).toHaveBeenCalledWith("ai_connect_failed", { provider: "other", method: "key", code: "key_invalid" });
  });
});

describe("a send the server refused", () => {
  it("for want of an AI is counted", () => {
    trackRefusedSend(new ConnectError("input 'model': no API keys configured - please add an API key in Settings", Code.InvalidArgument));

    expect(trackEvent).toHaveBeenCalledWith("message_send_blocked", { reason: "no_ai" });
  });

  it("for anything else is not", () => {
    trackRefusedSend(new ConnectError("chat not found", Code.NotFound));

    expect(trackEvent).not.toHaveBeenCalled();
  });
});
