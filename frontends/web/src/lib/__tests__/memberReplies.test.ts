import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";

import { memberRefusal } from "../memberReplies";

const refused = (message: string, code: Code, reason?: string) =>
  new ConnectError(message, code, reason ? new Headers({ "x-forge-error-reason": reason }) : undefined);

// What a member is told when a send or an answer did not go through.
describe("memberRefusal", () => {
  it("shows the server's words for a personally funded chat, which name the owner", () => {
    const r = memberRefusal(
      refused("this chat runs on Alex's own AI account, so only they can send to it", Code.FailedPrecondition, "chat_personally_funded"),
    );
    expect(r).toEqual({
      text: "This chat runs on Alex's own AI account, so only they can send to it.",
      accessLost: false,
      questionTaken: false,
    });
  });

  it.each(["reply_queue_full", "member_attachments_unsupported", "needs_manage", "needs_owner"])("shows the server's words for %s", (reason) => {
    const r = memberRefusal(refused("the server's sentence", Code.PermissionDenied, reason));
    expect(r.text).toBe("The server's sentence.");
    expect(r.accessLost).toBe(false);
  });

  it("reads NOT_FOUND as access lost, for a message and for an answer", () => {
    for (const about of ["message", "answer"] as const) {
      const r = memberRefusal(refused("chat not found", Code.NotFound), about);
      expect(r.accessLost).toBe(true);
      expect(r.text).toMatch(/no longer send messages in this chat/);
    }
  });

  it("reads a chat that could not take the send just now (UNAVAILABLE, no reason) as one to send again", () => {
    const busy = refused("this chat cannot take a member's message right now; try again", Code.Unavailable);
    expect(memberRefusal(busy, "message")).toEqual({
      text: "The chat couldn't take your message just now. Nothing was sent; try sending it again.",
      accessLost: false,
      questionTaken: false,
    });
    expect(memberRefusal(busy, "answer").text).toBe("The chat couldn't take your answer just now. Nothing was sent; try sending it again.");
    // A machine still waking names itself: its own words, not "busy".
    expect(memberRefusal(refused("the machine is starting", Code.Unavailable, "daemon_starting")).text).toBe("The machine is starting.");
  });

  it("reads a losing concurrent answer plainly", () => {
    const r = memberRefusal(refused("question already resolved", Code.FailedPrecondition), "answer");
    expect(r).toEqual({ text: "Someone else answered this question first.", accessLost: false, questionTaken: true });
  });

  it("shows anything else as it is", () => {
    expect(memberRefusal(new Error("network down")).text).toBe("Network down.");
  });
});
