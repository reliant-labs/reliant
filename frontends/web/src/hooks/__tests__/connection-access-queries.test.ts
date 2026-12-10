// Copyright (c) 2026 Reliant Labs

import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";

import {
  ConnectionGrantRequestSchema,
  ConnectionGrantRequestStatus,
  ConnectionGrantSchema,
  WorkflowSource,
} from "@/gen/reliant/v1/connection_pb";
import { ListWorkflowsResponseSchema } from "@/gen/reliant/v1/workflow_pb";
import { PreviewWorkflowDigestResponseSchema } from "@/gen/reliant/v1/connection_pb";
import { CONNECTION_GRANT_REASON, planApprovalBatch } from "@/lib/approvalCard";
import { ListSharedWorkflowDraftsResponseSchema } from "@/gen/reliant/v1/sharing_pb";

import {
  accountChoicesOf,
  decideRequestOf,
  previewFromProto,
  grantFromProto,
  grantRequestFromProto,
  hostAllowed,
  isPersonSession,
  isReviewedDigestChanged,
  isStaleGrantRequest,
  normalizeHost,
  projectChoicesOf,
  shortDigest,
  targetOfVersion,
  workflowLabel,
} from "../connection-access-queries";
import { hasHiddenCharacters, highlightedLines, refusedStepsMessage, revealHidden, revealHiddenText } from "@/components/Settings/connections/WorkflowDigestReview";
import { afterFor, forWhom } from "@/components/Settings/connections/ConnectionActivityTab";

describe("connection access helpers", () => {
  it("shows a digest as its scheme and six hex digits", () => {
    expect(shortDigest("wfc1:3f9a1c7e52d4b08a")).toBe("wfc1:3f9a1c…");
    expect(shortDigest("wfc1:3f9a")).toBe("wfc1:3f9a");
    expect(shortDigest("")).toBe("");
  });

  it("reads the stale and digest-changed refusals by their reason, never their message", () => {
    const stale = new ConnectError("anything", Code.FailedPrecondition, { "x-forge-error-reason": "connection_grant_request_stale" });
    const changed = new ConnectError("anything", Code.FailedPrecondition, { "x-forge-error-reason": "connection_grant_digest_changed" });
    const mismatch = new ConnectError("anything", Code.FailedPrecondition, { "x-forge-error-reason": "connection_grant_reviewed_digest_mismatch" });
    const other = new ConnectError("the workflow changed since this request", Code.FailedPrecondition);
    expect(isStaleGrantRequest(stale)).toBe(true);
    expect(isStaleGrantRequest(other)).toBe(false);
    expect(isReviewedDigestChanged(changed)).toBe(true);
    expect(isReviewedDigestChanged(mismatch)).toBe(true);
    expect(isReviewedDigestChanged(stale)).toBe(false);
    expect(isReviewedDigestChanged(other)).toBe(false);
  });

  it("compares hosts lower-cased without a trailing dot, and never guesses with the list unknown", () => {
    expect(normalizeHost(" API.Attio.com. ")).toBe("api.attio.com");
    expect(hostAllowed("API.ATTIO.COM.", ["api.attio.com"])).toBe(true);
    expect(hostAllowed("api.attio.com", ["API.attio.com."])).toBe(true);
    expect(hostAllowed("app.attio.com", ["api.attio.com"])).toBe(false);
    expect(hostAllowed("api.attio.com", [])).toBe(false);
    expect(hostAllowed("api.attio.com", null)).toBeNull();
  });

  it("decides only in a person's session", () => {
    expect(isPersonSession({ isApiKey: false })).toBe(true);
    expect(isPersonSession({ isApiKey: true })).toBe(false);
    expect(isPersonSession(null)).toBe(false);
  });

  it("maps a grant's principal, and an attended-agent grant", () => {
    const workflow = grantFromProto(
      create(ConnectionGrantSchema, {
        id: "g1",
        principal: { case: "workflow", value: { source: WorkflowSource.PROJECT, projectId: "p", path: ".reliant/workflows/x.yaml", definitionDigest: "wfc1:ab", displayName: "" } },
        grantedBy: "u1",
        createdAt: timestampFromMs(Date.UTC(2026, 11, 1)),
      }),
    );
    expect(workflow.principal).toMatchObject({ kind: "workflow", source: "project", path: ".reliant/workflows/x.yaml", digest: "wfc1:ab" });
    expect(workflow.createdAt).toBe("2026-12-01T00:00:00.000Z");
    expect(workflow.revokedAt).toBe("");
    expect(workflowLabel(workflow.principal.kind === "workflow" ? workflow.principal : null)).toBe(".reliant/workflows/x.yaml");
    expect(grantFromProto(create(ConnectionGrantSchema, { id: "g2", principal: { case: "attendedAgent", value: {} } })).principal).toEqual({ kind: "attended_agent" });
  });

  it("maps a request's status, and the workflow it names back to a target", () => {
    const request = grantRequestFromProto(
      create(ConnectionGrantRequestSchema, {
        id: "r1",
        status: ConnectionGrantRequestStatus.STALE,
        workflow: { source: WorkflowSource.ACCOUNT, workflowId: "wfd-1", definitionDigest: "wfc1:cd", displayName: "Sync" },
      }),
    );
    expect(request.status).toBe("stale");
    expect(targetOfVersion(request.workflow!)).toEqual({ source: "account", workflowId: "wfd-1" });
    expect(targetOfVersion({ ...request.workflow!, source: "project", projectId: "", path: "" })).toBeNull();
  });

  it("offers the caller's saved workflows in the org and the ones teammates shared, once each", () => {
    const own = create(ListWorkflowsResponseSchema, {
      workflows: [
        { name: "sync", title: "Sync", source: "user", draftId: "wfd-1", orgId: "org-a" },
        { name: "other-org", source: "user", draftId: "wfd-2", orgId: "org-b" },
        { name: "agent", source: "builtin" },
        { name: "report", source: "project", path: "workflows/report.yml" },
        { name: "old", source: "project" },
      ],
    });
    const shared = create(ListSharedWorkflowDraftsResponseSchema, {
      workflows: [
        { id: "wfd-1", name: "Sync", userId: "u-me" },
        { id: "wfd-9", name: "Enrich", userId: "u-maya" },
      ],
    });
    expect(accountChoicesOf(own, shared, "org-a")).toEqual([{ workflowId: "wfd-1", name: "Sync", ownerUserId: "" }]);
    const sharedInOrg = create(ListSharedWorkflowDraftsResponseSchema, {
      workflows: [
        { id: "wfd-1", name: "Sync", userId: "u-me", orgId: "org-a" },
        { id: "wfd-9", name: "Enrich", userId: "u-maya", orgId: "org-a" },
        { id: "wfd-8", name: "Elsewhere", userId: "u-x", orgId: "org-b" },
      ],
    });
    expect(accountChoicesOf(own, sharedInOrg, "org-a")).toEqual([
      { workflowId: "wfd-9", name: "Enrich", ownerUserId: "u-maya" },
      { workflowId: "wfd-1", name: "Sync", ownerUserId: "" },
    ]);
    // A personal connection: only workflows in no org.
    const noOrg = create(ListWorkflowsResponseSchema, { workflows: [{ name: "mine", source: "user", draftId: "wfd-3" }, { name: "sync", source: "user", draftId: "wfd-1", orgId: "org-a" }] });
    expect(accountChoicesOf(noOrg, sharedInOrg, undefined)).toEqual([{ workflowId: "wfd-3", name: "mine", ownerUserId: "" }]);
    // The path ListWorkflows reports, never a guess; a workflow listed without one is not offered.
    expect(projectChoicesOf(own)).toEqual([{ name: "report", path: "workflows/report.yml" }]);
  });

  it("says which steps would be refused at run time, in one line, singular or plural", () => {
    const ref = (nodeId: string, urlHosts: string[], nodeKind = "http/request@1") => ({ workflowRef: "", nodeId, nodeKind, urlHosts, line: 1, mayName: false });
    const allowed = ["api.attio.com"];
    expect(refusedStepsMessage([ref("a", ["api.attio.com"]), ref("llm", [], "call_llm")], allowed, "Attio")).toBeNull();
    expect(refusedStepsMessage([ref("a", ["app.attio.com"])], allowed, "Attio")).toBe(
      "1 step would be refused at run time: app.attio.com isn't an allowed host for Attio. Granting is still safe; fix the workflow, or use a connection that allows that host.",
    );
    expect(refusedStepsMessage([ref("a", ["app.attio.com"]), ref("b", ["files.attio.com", "API.ATTIO.COM."]), ref("c", ["app.attio.com"])], allowed, "Attio")).toBe(
      "3 steps would be refused at run time: app.attio.com and files.attio.com aren't allowed hosts for Attio. Granting is still safe; fix the workflow, or use a connection that allows those hosts.",
    );
    expect(refusedStepsMessage([ref("a", ["x.example"]), ref("b", ["y.example"]), ref("c", ["z.example"])], allowed, "Attio")).toContain("x.example, y.example and z.example aren't");
    // Never claimed while the allowed list is unknown.
    expect(refusedStepsMessage([ref("a", ["app.attio.com"])], null, "Attio")).toBeNull();
  });

  it("keeps an access request's card out of Approve all and the shortcut", () => {
    const plan = planApprovalBatch([
      { id: "a", title: "Run deploy?" },
      { id: "b", title: "Run tests?" },
      { id: "g", title: "Waiting for an org admin to grant Attio.", connectionGrant: { requestId: "r" } },
    ]);
    expect(plan.together.map((a) => a.id)).toEqual(["a", "b"]);
    expect(plan.apart).toEqual([{ approval: expect.objectContaining({ id: "g" }), reason: CONNECTION_GRANT_REASON }]);
  });

  it("maps P6's preview: definitions keyed by ref, references in their own, may_name, presets", () => {
    const preview = previewFromProto(
      create(PreviewWorkflowDigestResponseSchema, {
        definitionDigest: "wfc1:aa",
        yaml: "root",
        displayName: "Root",
        definitions: [
          { workflowRef: "project://child", source: "project", path: ".reliant/workflows/child.yaml", yaml: "child" },
          { workflowRef: "root-wf", source: "user", yaml: "root" },
        ],
        references: [
          { workflowRef: "root-wf", nodeId: "a", line: 3 },
          { workflowRef: "project://child", nodeId: "b", line: 5, mayName: true },
          { workflowRef: "", nodeId: "c", line: 7 },
        ],
        presets: [{ name: "careful", contentHash: "sha256:1234567890" }],
        presetsCovered: true,
      }),
    );
    expect(preview.definitions.map((d) => [d.workflowRef, d.label, d.references.map((r) => r.nodeId)])).toEqual([
      ["root-wf", "Root", ["a", "c"]],
      ["project://child", "project://child", ["b"]],
    ]);
    expect(preview.references.find((r) => r.nodeId === "b")?.mayName).toBe(true);
    expect(preview.presets).toEqual([{ name: "careful", contentHash: "sha256:1234567890", yaml: "" }]);
    expect(preview.presetsCovered).toBe(true);
  });

  it("names the reviewed digest on an approval only", () => {
    const connection = { id: "c", ownerKind: "org" as const, orgId: "o" };
    expect(decideRequestOf({ requestId: "r", approve: true, connection, reviewedDigest: "wfc1:aa" })).toEqual({ id: "r", approve: true, ownerOrgId: "o", reviewedDigest: "wfc1:aa" });
    expect(decideRequestOf({ requestId: "r", approve: false, connection, reviewedDigest: "wfc1:aa" })).toEqual({ id: "r", approve: false, ownerOrgId: "o" });
  });

  it("shows invisible and direction-changing characters as escapes", () => {
    const text = "name: safe\u202Eexe.cod\u200B";
    expect(hasHiddenCharacters(text)).toBe(true);
    expect(hasHiddenCharacters("name: plain")).toBe(false);
    const parts = revealHidden(text);
    expect(parts[0]).toBe("name: safe");
    expect(parts).toHaveLength(4);
    for (const ch of ["\u202A", "\u2066", "\u2069", "\u200F", "\uFEFF"]) expect(hasHiddenCharacters(ch)).toBe(true);
    // The Arabic letter mark, soft hyphen, a tag character and both ranges of variation selectors.
    for (const ch of ["\u061C", "\u00AD", "\u{E0001}", "\uFE0F", "\u{E0100}", "\u2060", "\u180E", "\u3164"]) expect(hasHiddenCharacters(`a${ch}b`), ch).toBe(true);
    // The combining grapheme joiner, the Hangul fillers, the Khmer inherent vowels, and the line and paragraph separators.
    for (const ch of ["\u034F", "\u115F", "\u1160", "\uFFA0", "\u17B4", "\u17B5", "\u2028", "\u2029"]) {
      expect(hasHiddenCharacters(`a${ch}b`), ch).toBe(true);
      expect(revealHiddenText(`a${ch}b`)).toBe(`a<U+${ch.codePointAt(0)!.toString(16).toUpperCase().padStart(4, "0")}>b`);
    }
    // A visible Khmer letter and a Hangul syllable are not hidden.
    expect(hasHiddenCharacters("\u1780 \uAC00")).toBe(false);
    expect(hasHiddenCharacters("api.attio.com é ü 名")).toBe(false);
  });

  it("escapes a hidden character outside the BMP as one code point, in markup and in plain text", () => {
    const host = "api.attio.com\u{E0041}";
    const parts = revealHidden(host);
    expect(parts).toHaveLength(2);
    expect(parts[0]).toBe("api.attio.com");
    expect(revealHiddenText(host)).toBe("api.attio.com<U+E0041>");
    expect(revealHiddenText("lead\u00ADs")).toBe("lead<U+00AD>s");
    expect(revealHiddenText("plain")).toBe("plain");
  });

  it("lower-cases only the phrases it makes, never a workflow's name", () => {
    const base = { id: "1", kind: "sent", outcome: "sent", host: "", method: "", httpStatus: 0, runId: "", actor: "", userId: "u1", at: "", reason: "" };
    const name = () => "you";
    expect(afterFor(forWhom({ ...base, principal: null }, name))).toBe("your agent chat");
    const workflow = { source: "account" as const, workflowId: "w", projectId: "", path: "", digest: "", displayName: "A/B test sync" };
    expect(afterFor(forWhom({ ...base, principal: workflow }, name))).toBe("A/B test sync");
    expect(afterFor(forWhom({ ...base, principal: null }, () => "Maya"))).toBe("Maya's agent chat");
  });

  it("highlights each referenced step's block in the YAML, and nothing else", () => {
    const yaml = ["nodes:", "  - id: a", "    uses: x", "", "  - id: b", "    with:", "      url: https://h", "  - id: c", "    uses: y"].join("\n");
    const ref = { workflowRef: "", nodeId: "b", nodeKind: "http/request@1", urlHosts: ["h"], line: 5, mayName: false };
    expect([...highlightedLines(yaml, [ref]).keys()]).toEqual([5, 6, 7]);
    expect(highlightedLines(yaml, [{ ...ref, line: 0 }]).size).toBe(0);
  });
});
