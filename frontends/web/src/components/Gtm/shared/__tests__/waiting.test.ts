// Copyright (c) 2026 Reliant Labs

import { describe, expect, it } from "vitest";

import { gtmWaitingAnnouncement } from "../waiting";

describe("gtmWaitingAnnouncement", () => {
  it("adds up what the nav's GTM number does, and says nothing for none or no answer", () => {
    expect(gtmWaitingAnnouncement({ inReview: 3, needsResponse: 2, sendsInDoubt: 1 })).toBe("6 GTM items waiting for you");
    expect(gtmWaitingAnnouncement({ inReview: 0, needsResponse: 1, sendsInDoubt: 0 })).toBe("1 GTM item waiting for you");
    expect(gtmWaitingAnnouncement({ inReview: 0, needsResponse: 0, sendsInDoubt: 0 })).toBe("");
    expect(gtmWaitingAnnouncement(undefined)).toBe("");
  });
});
