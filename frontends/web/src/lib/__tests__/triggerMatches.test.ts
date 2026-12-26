// Copyright (c) 2025 Reliant Labs

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import {
  PreviewTriggerMatchesResponseSchema,
  TriggerEventOutcome,
  TriggerEventSchema,
  TriggerMatchSchema,
  TriggerMatchStage,
} from "@/gen/reliant/v1/trigger_pb";
import { matchPreviewFromProto, matchSummary } from "../triggerMatches";

const response = (overrides: MessageInitShape<typeof PreviewTriggerMatchesResponseSchema> = {}) =>
  create(PreviewTriggerMatchesResponseSchema, {
    matched: 1,
    events: [
      create(TriggerMatchSchema, {
        deliveryId: "release.health_verdict:e3",
        event: "release.health_verdict",
        occurredAt: "2026-12-17T09:02:00Z",
        attributes: { environment: "prod" },
        outcome: TriggerEventOutcome.SKIPPED,
        stage: TriggerMatchStage.FILTER,
        reason: 'filter did not match: trigger.payload.data.verdict == "fail"',
        payload: { data: { subject: { label: "v1.7.44" } } },
      }),
      create(TriggerMatchSchema, {
        deliveryId: "release.health_verdict:e2",
        event: "release.health_verdict",
        stage: TriggerMatchStage.MATCH,
        reason: 'environment is "staging", not "prod"',
      }),
      create(TriggerMatchSchema, {
        deliveryId: "release.health_verdict:e1",
        event: "release.health_verdict",
        outcome: TriggerEventOutcome.LAUNCHED,
        recorded: create(TriggerEventSchema, { id: "ev-1", outcome: TriggerEventOutcome.LAUNCHED, chatId: "chat-9" }),
      }),
    ],
    ...overrides,
  });

describe("a match preview", () => {
  it("says what a delivery of each event would do, and the step that stopped the others", () => {
    const view = matchPreviewFromProto(response());
    expect(view.events.map((m) => [m.fate, m.stage])).toEqual([
      ["skipped", "Filter"],
      ["not-delivered", "Only when"],
      ["starts", ""],
    ]);
    expect(view.events[0]!.subject).toBe("v1.7.44");
    expect(view.events[2]!.recorded).toMatchObject({ outcome: "launched", chatId: "chat-9" });
  });

  it("counts against the last N, or against every event kept when there are fewer", () => {
    expect(matchSummary(matchPreviewFromProto(response()))).toBe("Matches 1 of the last 3 events");
    expect(matchSummary(matchPreviewFromProto(response({ complete: true })))).toBe("Matches 1 of all 3 events kept");
    expect(matchSummary(matchPreviewFromProto(response({ events: [], matched: 0 })))).toBe("No recent events of these types");
    expect(matchSummary(matchPreviewFromProto(response({ unavailable: "Connect Reliant Cloud" })))).toBe("No preview");
  });
});
