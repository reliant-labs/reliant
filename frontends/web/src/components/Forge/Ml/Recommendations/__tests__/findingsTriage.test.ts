// Copyright (c) 2026 Reliant Labs

/**
 * The findings fixture's in-memory triage (fixtures/shop/model/ml/findings.ts):
 * the four writes change the finding a later ListMlFindings reads and append
 * one history event each, and refuse what the rpcs refuse. Served through the
 * MlEarlyAccessService handlers (handlers/ml.ts answerMl), the wire path.
 */

import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, describe, expect, it } from "vitest";

import { MlEarlyAccessService, MlFindingEventKind, MlFindingState, type ListMlFindingHistoryResponse, type ListMlFindingsResponse, type MlFinding } from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";
import { answerMl } from "@/fixtures/shop/handlers/ml";
import { resetFindingsTriage } from "@/fixtures/shop/model/ml/findings";
import { FINDINGS } from "@/fixtures/shop/model/ml/world";

const NOW = Date.UTC(2026, 10, 26, 15, 0);
const now = () => NOW;
const M = MlEarlyAccessService.method;
const call = <T>(m: (typeof M)[keyof typeof M], req: object) => answerMl(m, create(m.input, req as never), now) as unknown as T;
const find = (id: string) => call<ListMlFindingsResponse>(M.listMlFindings, { orgId: "o", includeClosed: true }).findings.find((f) => f.id === id)!;
const history = (id: string) => call<ListMlFindingHistoryResponse>(M.listMlFindingHistory, { orgId: "o", findingId: id }).events;
const codeOf = (fn: () => unknown) => {
  try {
    fn();
  } catch (e) {
    return ConnectError.from(e).code;
  }
  return undefined;
};

afterEach(() => resetFindingsTriage());

describe("findings fixture triage", () => {
  it("history follows the fixture's state: opened, then assigned / resolved / cleared", () => {
    expect(history(FINDINGS.xid79).map((e) => e.kind)).toEqual([MlFindingEventKind.OPENED]);
    expect(history(FINDINGS.straggler).map((e) => e.kind)).toEqual([MlFindingEventKind.ASSIGNED, MlFindingEventKind.OPENED]);
    expect(history(FINDINGS.ncclTimeout)[0]).toMatchObject({ kind: MlFindingEventKind.RESOLVED, actorId: "user-maya", toState: MlFindingState.RESOLVED });
    expect(history(FINDINGS.dataloaderShm)[0]).toMatchObject({ kind: MlFindingEventKind.CLEARED, actorId: "system", reason: "cleared" });
    expect(codeOf(() => history("nope"))).toBe(Code.NotFound);
  });

  it("assign, snooze, resolve and reopen change what ListMlFindings reads and record who and why", () => {
    const id = FINDINGS.xid79;
    const assigned = call<{ finding: MlFinding }>(M.assignMlFinding, { orgId: "o", findingId: id, assignee: "user-priya", reason: "on call" }).finding;
    expect(assigned).toMatchObject({ state: MlFindingState.ASSIGNED, assignee: "user-priya" });
    expect(find(id).state).toBe(MlFindingState.ASSIGNED);

    call(M.snoozeMlFinding, { orgId: "o", findingId: id, until: timestampFromMs(NOW + 86_400_000), reason: "waiting on the vendor" });
    expect(find(id).state).toBe(MlFindingState.SNOOZED);

    call(M.reopenMlFinding, { orgId: "o", findingId: id, reason: "vendor answered" });
    expect(find(id).state).toBe(MlFindingState.ASSIGNED);
    expect(find(id).snoozedUntil).toBeUndefined();

    call(M.resolveMlFinding, { orgId: "o", findingId: id, reason: "card replaced" });
    expect(find(id)).toMatchObject({ state: MlFindingState.RESOLVED, resolveReason: "card replaced" });
    expect(call<ListMlFindingsResponse>(M.listMlFindings, { orgId: "o" }).findings.some((f) => f.id === id)).toBe(false);

    const events = history(id);
    expect(events.map((e) => e.kind)).toEqual([MlFindingEventKind.RESOLVED, MlFindingEventKind.REOPENED, MlFindingEventKind.SNOOZED, MlFindingEventKind.ASSIGNED, MlFindingEventKind.OPENED]);
    expect(events[0]).toMatchObject({ reason: "card replaced", fromState: MlFindingState.ASSIGNED, toState: MlFindingState.RESOLVED });
    expect(events[3]).toMatchObject({ assignee: "user-priya", reason: "on call" });
  });

  it("refuses what the rpcs refuse", () => {
    const id = FINDINGS.xid79;
    expect(codeOf(() => call(M.resolveMlFinding, { orgId: "o", findingId: "nope", reason: "x" }))).toBe(Code.NotFound);
    expect(codeOf(() => call(M.assignMlFinding, { orgId: "o", findingId: id, assignee: "user-stranger", reason: "x" }))).toBe(Code.InvalidArgument);
    expect(codeOf(() => call(M.snoozeMlFinding, { orgId: "o", findingId: id, until: timestampFromMs(NOW - 1000), reason: "x" }))).toBe(Code.InvalidArgument);
    expect(codeOf(() => call(M.reopenMlFinding, { orgId: "o", findingId: id, reason: "x" }))).toBe(Code.FailedPrecondition);
    expect(codeOf(() => call(M.resolveMlFinding, { orgId: "o", findingId: FINDINGS.dataloaderShm, reason: "x" }))).toBe(Code.FailedPrecondition);
    expect(codeOf(() => call(M.snoozeMlFinding, { orgId: "o", findingId: FINDINGS.ncclTimeout, until: timestampFromMs(NOW + 1000), reason: "x" }))).toBe(Code.FailedPrecondition);
  });
});
