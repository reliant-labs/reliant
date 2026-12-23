// Copyright (c) 2026 Reliant Labs

/**
 * The visibility card's state table (publication.ts), row by row: what
 * GetStatusPage's publication means, what may be offered in each state, what
 * visitors of a live page see as it ages, which addresses are shown, and what
 * each publish or unpublish refusal means (and where its billing link may go).
 */

import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";

import { StatusPageVisibility } from "@/gen/controlplane/services/status/v1/status_pb";

import {
  canOfferPublish,
  canOfferUnpublish,
  canPreview,
  canTargetDomain,
  isLive,
  isTransitional,
  mayBeSeenOutside,
  pageAddresses,
  publicationRefusal,
  publicationRefusalText,
  publicationState,
  STALE_AFTER_MS,
  visitorView,
} from "../publication";
import { fakePublication, livePublication, NOW, reasonError } from "./statusFake";

const MIN = 60_000;

describe("publicationState: one row per state", () => {
  it("absent publication (an older control plane): unavailable, and no Preview (that rpc came with it)", () => {
    const state = publicationState(undefined, NOW);
    expect(state).toMatchObject({ kind: "unavailable", supported: false });
    expect(canPreview(state)).toBe(false);
    expect(canOfferPublish(state)).toBe(false);
    expect(canOfferUnpublish(state)).toBe(false);
  });

  it("private with publishing off: unavailable, Preview still works, no Publish", () => {
    const state = publicationState(fakePublication({ publishingAvailable: false }), NOW);
    expect(state).toMatchObject({ kind: "unavailable", supported: true, neverPublished: true });
    expect(canPreview(state)).toBe(true);
    expect(canOfferPublish(state)).toBe(false);
  });

  it("private, never written: private, Publish offered; revision 0 is never published", () => {
    const state = publicationState(fakePublication(), NOW);
    expect(state).toMatchObject({ kind: "private", neverPublished: true, revision: 0n });
    expect(canOfferPublish(state)).toBe(true);
    expect(canOfferUnpublish(state)).toBe(false);
    expect(publicationState(fakePublication({ revision: 4n }), NOW)).toMatchObject({ kind: "private", neverPublished: false });
  });

  it("private with last_written_at SET: being taken offline, never plain Private; Publish offered to undo it", () => {
    const state = publicationState(livePublication({ visibility: StatusPageVisibility.PRIVATE, publishedAt: undefined, revision: 4n }), NOW);
    expect(state.kind).toBe("going-offline");
    expect(canOfferPublish(state)).toBe(true);
    expect(isTransitional(state)).toBe(true);
    expect(mayBeSeenOutside(state)).toBe(true);
    // Publishing switched off meanwhile: no Publish button that can only fail.
    expect(canOfferPublish(publicationState(livePublication({ visibility: StatusPageVisibility.PRIVATE, publishingAvailable: false }), NOW))).toBe(false);
  });

  it("public, last_written_at unset: publishing, not live, even with a url", () => {
    const state = publicationState(livePublication({ lastWrittenAt: undefined }), NOW);
    expect(state).toMatchObject({ kind: "publishing", stuck: false });
    expect(isLive(state)).toBe(false);
    expect(isTransitional(state)).toBe(true);
    expect(canOfferUnpublish(state)).toBe(true);
    expect(publicationState(livePublication({ lastWrittenAt: undefined, publishingAvailable: false }), NOW)).toMatchObject({ kind: "publishing", stuck: true });
  });

  it("public and written: public, the first custom hostname shown, the others under Also at", () => {
    const state = publicationState(livePublication({ customHostnames: ["status.shop.example.com", "status.shop.example.co.uk"] }), NOW);
    expect(state.kind).toBe("public");
    if (state.kind !== "public") return;
    expect(state.address?.host).toBe("status.shop.example.com");
    expect(state.alsoAt.map((a) => a.host)).toEqual(["status.shop.example.co.uk", "shop-status-7f3k2q.sites.reliantlabs.dev"]);
    expect(state.visitors).toEqual({ kind: "current" });
    expect(isLive(state)).toBe(true);
    expect(isTransitional(state)).toBe(false);
  });

  it("public without a custom domain: the platform url is the address", () => {
    const state = publicationState(livePublication({ customHostnames: [] }), NOW);
    expect(state.kind === "public" && state.address?.host).toBe("shop-status-7f3k2q.sites.reliantlabs.dev");
    expect(state.kind === "public" && state.alsoAt).toEqual([]);
  });

  it("public with last_error: the server's sentence, and the page ageing towards Status unavailable", () => {
    const state = publicationState(livePublication({ lastError: "  The page couldn't be written.  ", lastWrittenAt: timestampFromMs(NOW - 5 * MIN) }), NOW);
    expect(state).toMatchObject({ kind: "public", lastError: "The page couldn't be written.", visitors: { kind: "aging", unavailableAtMs: NOW - 5 * MIN + STALE_AFTER_MS } });
  });

  it("public, written over 12 minutes ago: visitors see Status unavailable", () => {
    const state = publicationState(livePublication({ lastWrittenAt: timestampFromMs(NOW - 13 * MIN) }), NOW);
    expect(state).toMatchObject({ kind: "public", visitors: { kind: "unavailable" } });
    expect(isLive(state)).toBe(false);
  });

  it("public with publishing off: the page ages, and says so", () => {
    expect(publicationState(livePublication({ publishingAvailable: false }), NOW)).toMatchObject({ kind: "public", publishingAvailable: false, visitors: { kind: "aging" } });
  });

  it("public, declaration missing: still public, flagged", () => {
    expect(publicationState(livePublication({ declarationMissing: true }), NOW)).toMatchObject({ kind: "public", declarationMissing: true });
  });

  it("visibility unspecified: unknown, never Private or Public; Unpublish stays possible", () => {
    const state = publicationState(fakePublication({ visibility: StatusPageVisibility.UNSPECIFIED }), NOW);
    expect(state.kind).toBe("unknown");
    expect(canOfferPublish(state)).toBe(false);
    expect(canOfferUnpublish(state)).toBe(true);
    expect(mayBeSeenOutside(state)).toBe(true);
  });
});

describe("mayBeSeenOutside: the incident and maintenance wording", () => {
  it("is false only for a page known to be private", () => {
    expect(mayBeSeenOutside(publicationState(fakePublication(), NOW))).toBe(false);
    expect(mayBeSeenOutside(publicationState(fakePublication({ publishingAvailable: false }), NOW))).toBe(false);
    // An older control plane, and every public or moving state, keep the public wording.
    expect(mayBeSeenOutside(publicationState(undefined, NOW))).toBe(true);
    expect(mayBeSeenOutside(publicationState(livePublication({ lastWrittenAt: undefined }), NOW))).toBe(true);
    expect(mayBeSeenOutside(publicationState(livePublication(), NOW))).toBe(true);
  });
});

describe("visitorView", () => {
  it("is current, ageing or unavailable by the 12-minute rule", () => {
    expect(visitorView(NOW - MIN, true, "", NOW)).toEqual({ kind: "current" });
    expect(visitorView(NOW - MIN, false, "", NOW)).toEqual({ kind: "aging", unavailableAtMs: NOW - MIN + STALE_AFTER_MS });
    expect(visitorView(NOW - MIN, true, "failed", NOW)).toEqual({ kind: "aging", unavailableAtMs: NOW - MIN + STALE_AFTER_MS });
    expect(visitorView(NOW - STALE_AFTER_MS, true, "", NOW)).toEqual({ kind: "unavailable" });
    expect(visitorView(NOW - STALE_AFTER_MS + 1, true, "", NOW)).toEqual({ kind: "current" });
  });

  it("turns into Status unavailable exactly 12 minutes after the last write, as the public page does", () => {
    expect(visitorView(NOW - 12 * MIN, true, "", NOW)).toEqual({ kind: "unavailable" });
    expect(visitorView(NOW - 12 * MIN + 1, true, "", NOW)).toEqual({ kind: "current" });
  });
});

describe("pageAddresses", () => {
  it("lists custom domains first, then the platform address, without duplicates or junk", () => {
    expect(pageAddresses(livePublication({ customHostnames: ["status.shop.example.com", "status.shop.example.com", ""] })).map((a) => a.href)).toEqual([
      "https://status.shop.example.com/",
      "https://shop-status-7f3k2q.sites.reliantlabs.dev/",
    ]);
    expect(pageAddresses(fakePublication({ hostname: "x.sites.reliantlabs.dev" })).map((a) => a.host)).toEqual(["x.sites.reliantlabs.dev"]);
    expect(pageAddresses(fakePublication({ url: "javascript:alert(1)" }))).toEqual([]);
  });
});

describe("canTargetDomain", () => {
  it("offers @status only with publication and publishing on", () => {
    expect(canTargetDomain(undefined)).toBe(false);
    expect(canTargetDomain(fakePublication({ publishingAvailable: false }))).toBe(false);
    expect(canTargetDomain(fakePublication())).toBe(true);
  });
});

describe("publicationRefusal", () => {
  const ORIGINS = ["https://app.reliantlabs.io"];
  const limit = (message: string, link?: string) =>
    new ConnectError(message, Code.FailedPrecondition, { "x-forge-error-reason": "status_page_limit", ...(link ? { "x-forge-error-action-url": link } : {}) });

  it("reads the page limit's billing link from the header first, else the message, only on a trusted origin", () => {
    expect(publicationRefusal(limit("no", "https://app.reliantlabs.io/forge/p/shop/environments/prod"), ORIGINS)).toEqual({
      kind: "page-limit",
      billingUrl: "https://app.reliantlabs.io/forge/p/shop/environments/prod",
    });
    expect(publicationRefusal(limit("needs billing: set it up from https://app.reliantlabs.io/forge/p/shop/environments/prod."), ORIGINS)).toEqual({
      kind: "page-limit",
      billingUrl: "https://app.reliantlabs.io/forge/p/shop/environments/prod",
    });
    // An untrusted origin, in the header or the text, is never a link.
    expect(publicationRefusal(limit("set it up from https://evil.example/pay", "https://evil.example/pay"), ORIGINS)).toEqual({ kind: "page-limit", billingUrl: null });
    expect(publicationRefusal(limit("set it up from https://user:pw@app.reliantlabs.io/x"), ORIGINS)).toEqual({ kind: "page-limit", billingUrl: null });
  });

  it("names each refusal by its reason, never its prose", () => {
    expect(publicationRefusal(reasonError(Code.FailedPrecondition, "status_revision_conflict"), ORIGINS)).toEqual({ kind: "conflict" });
    expect(publicationRefusal(reasonError(Code.PermissionDenied, "console_session_required"), ORIGINS)).toEqual({ kind: "session-required" });
    expect(publicationRefusal(reasonError(Code.FailedPrecondition, "status_publishing_unavailable"), ORIGINS)).toEqual({ kind: "publishing-unavailable" });
    expect(publicationRefusal(reasonError(Code.FailedPrecondition, "claimable_ineligible"), ORIGINS)).toEqual({ kind: "claim-first" });
    expect(publicationRefusal(reasonError(Code.FailedPrecondition, "status_page_taken_down"), ORIGINS)).toEqual({ kind: "taken-down" });
    expect(publicationRefusal(reasonError(Code.FailedPrecondition, "status_page_app_moved"), ORIGINS)).toEqual({ kind: "app-moved" });
    expect(publicationRefusal(reasonError(Code.NotFound, "status_page_not_declared"), ORIGINS)).toEqual({ kind: "not-declared" });
    expect(publicationRefusal(new ConnectError("no", Code.PermissionDenied), ORIGINS)).toEqual({ kind: "denied" });
    expect(publicationRefusal(new ConnectError("no", Code.Unimplemented), ORIGINS)).toEqual({ kind: "not-served" });
    expect(publicationRefusal(new ConnectError("storage returned 503 Service Unavailable", Code.Internal), ORIGINS)).toEqual({ kind: "failed" });
  });

  it("never shows a raw storage error, and never claims which way an unanswered request went", () => {
    const text = publicationRefusalText({ kind: "failed" }, "publish");
    expect(text).not.toMatch(/503|storage/i);
    expect(text).toContain("may or may not have changed");
    expect(publicationRefusalText({ kind: "page-limit", billingUrl: null }, "publish")).toContain("one public status page free");
  });
});
