// @vitest-environment node
// Copyright (c) 2025 Reliant Labs

import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";

import { githubLinkErrorMessage } from "../githubLinkErrors";

const refusal = (reason: string) => new ConnectError("server prose", Code.PermissionDenied, { "x-forge-error-reason": reason });

describe("githubLinkErrorMessage", () => {
  it("names the suspended organization instead of the fallback's retry", () => {
    const msg = githubLinkErrorMessage(refusal("org_suspended"), "Acme", "Try again.");
    expect(msg).toBe("Acme is suspended, so its GitHub links can't be changed until the suspension ends.");
  });

  it("falls back for a reason it does not know", () => {
    expect(githubLinkErrorMessage(refusal("some_future_reason"), "Acme", "Try again.")).toBe("Try again.");
  });
});
