// Copyright (c) 2026 Reliant Labs

/**
 * The status page's pure rules: an update's place in its life, paragraphs,
 * the public preview's allowlist, which read of an incident is newer, and
 * what each StatusService refusal means.
 */

import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";

import { StatusIncidentStatus, StatusPageComponentSchema, StatusUpdateState } from "@/gen/controlplane/services/status/v1/status_pb";

import { describeStatusError, incidentStatusLabel, newerIncident, paragraphs, publicPreview, statusErrorKind, updatePhase } from "../statusModel";
import { fakeIncident, reasonError } from "./statusFake";

describe("updatePhase", () => {
  it("tells a draft, a published, a hidden and a discarded update apart", () => {
    expect(updatePhase({ state: StatusUpdateState.DRAFT })).toBe("draft");
    expect(updatePhase({ state: StatusUpdateState.PUBLISHED })).toBe("published");
    expect(updatePhase({ state: StatusUpdateState.PUBLISHED, hiddenAt: timestampFromMs(1) })).toBe("hidden");
    expect(updatePhase({ state: StatusUpdateState.DISCARDED })).toBe("discarded");
  });
});

describe("paragraphs", () => {
  it("splits plain text on blank lines and never keeps an empty one", () => {
    expect(paragraphs("One.\r\n\r\nTwo,\nstill two.\n\n\n  \nThree.  ")).toEqual(["One.", "Two,\nstill two.", "Three."]);
    expect(paragraphs("   ")).toEqual([]);
  });
});

describe("incidentStatusLabel", () => {
  it("calls an incident a draft until its first update is published", () => {
    expect(incidentStatusLabel({ status: StatusIncidentStatus.UNSPECIFIED })).toBe("Draft");
    expect(incidentStatusLabel({ status: StatusIncidentStatus.MONITORING, publishedAt: timestampFromMs(1) })).toBe("Monitoring");
  });
});

describe("publicPreview", () => {
  const components = [create(StatusPageComponentSchema, { id: "checkout", name: "Checkout" })];

  it("holds only what the public page shows: title, impact and component names on a first publish, then the update", () => {
    const incident = fakeIncident();
    const preview = publicPreview(incident, incident.updates[0], "First.\n\nSecond.", components);
    expect(preview).toEqual({
      kind: "incident",
      firstPublish: true,
      title: "Checkout is failing",
      detail: "Major impact",
      components: ["Checkout"],
      status: "Investigating",
      paragraphs: ["First.", "Second."],
    });
    // Nothing private rides along: no author, no ids.
    expect(JSON.stringify(preview)).not.toMatch(/tok-autopilot|agent|si-1|su-1|env-prod/);
  });

  it("is not a first publish once the incident is public", () => {
    const incident = fakeIncident({ publishedAt: timestampFromMs(1) });
    expect(publicPreview(incident, incident.updates[0], "x", components).firstPublish).toBe(false);
  });
});

describe("newerIncident", () => {
  it("keeps a write's answer until the refetch catches up, by revision", () => {
    const read = fakeIncident({ revision: 3n });
    const written = fakeIncident({ revision: 4n, title: "after the write" });
    expect(newerIncident(read, written)?.title).toBe("after the write");
    expect(newerIncident(fakeIncident({ revision: 5n, title: "refetched" }), written)?.title).toBe("refetched");
    expect(newerIncident(read, fakeIncident({ id: "si-other", revision: 9n }))).toBe(read);
    expect(newerIncident(read, undefined)).toBe(read);
  });
});

describe("statusErrorKind", () => {
  it("reads the server's reasons before its codes", () => {
    expect(statusErrorKind(reasonError(Code.NotFound, "status_page_not_declared"))).toBe("not-declared");
    expect(statusErrorKind(reasonError(Code.FailedPrecondition, "status_revision_conflict"))).toBe("conflict");
    expect(statusErrorKind(reasonError(Code.PermissionDenied, "console_session_required"))).toBe("session-required");
    expect(statusErrorKind(reasonError(Code.InvalidArgument, "component_not_declared"))).toBe("component");
    expect(statusErrorKind(new ConnectError("no", Code.PermissionDenied))).toBe("denied");
    expect(statusErrorKind(new ConnectError("no", Code.NotFound))).toBe("not-found");
    expect(statusErrorKind(new ConnectError("no", Code.Unimplemented))).toBe("not-available");
    expect(statusErrorKind(new Error("boom"))).toBe("unavailable");
  });

  it("shows the server's words for a refusal of the input", () => {
    expect(describeStatusError(new ConnectError("a resolved incident takes only RESOLVED updates", Code.FailedPrecondition))).toBe("a resolved incident takes only RESOLVED updates");
  });
});
