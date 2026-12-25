// Copyright (c) 2025 Reliant Labs

/**
 * A stored Reliant Cloud trigger's events view: the recent platform events of
 * its types, each with what the trigger did when it received it (the run, or
 * the skip and why), or why it never reached it. The transport is the only
 * mock.
 */

import { beforeEach, describe, expect, it, vi } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import { create } from "@bufbuild/protobuf";

import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { serviceHandlers } from "@/test/serviceTransport";
import { SearchCatalogResponseSchema } from "@/gen/reliant/v1/catalog_pb";
import {
  IntegrationSourceSchema,
  PreviewTriggerMatchesResponseSchema,
  TriggerEventOutcome,
  TriggerEventSchema,
  TriggerMatchSchema,
  TriggerMatchStage,
  TriggerSchema,
  type PreviewTriggerMatchesRequest,
} from "@/gen/reliant/v1/trigger_pb";
import { triggerFromProto } from "@/hooks/trigger-model";
import { renderAtRoute } from "./automationTestUtils";

const previewTriggerMatches = vi.fn();
const searchCatalog = vi.fn(async () => create(SearchCatalogResponseSchema, { entries: [] }));
setTransport(
  mockTransport({
    ...serviceHandlers("TriggerService", { previewTriggerMatches }),
    ...serviceHandlers("CatalogService", { searchCatalog }),
  }),
);

import { hasTriggerEvents, TriggerEvents } from "../TriggerEvents";

const stored = (integration: string) =>
  triggerFromProto(
    create(TriggerSchema, {
      id: "trg-1", name: "prod verdicts", projectId: "proj-1", enabled: true, message: "Look into it.",
      source: { case: "integration", value: create(IntegrationSourceSchema, { integration, events: ["release.health_verdict"] }) },
    }),
  );

beforeEach(() => {
  previewTriggerMatches.mockReset();
  previewTriggerMatches.mockResolvedValue(
    create(PreviewTriggerMatchesResponseSchema, {
      matched: 1,
      events: [
        create(TriggerMatchSchema, {
          deliveryId: "release.health_verdict:e3", event: "release.health_verdict", outcome: TriggerEventOutcome.LAUNCHED,
          recorded: create(TriggerEventSchema, { id: "ev-3", outcome: TriggerEventOutcome.LAUNCHED, chatId: "chat-9" }),
        }),
        create(TriggerMatchSchema, {
          deliveryId: "release.health_verdict:e2", event: "release.health_verdict", outcome: TriggerEventOutcome.SKIPPED,
          stage: TriggerMatchStage.FILTER, reason: 'filter did not match: trigger.payload.data.verdict == "fail"',
          recorded: create(TriggerEventSchema, { id: "ev-2", outcome: TriggerEventOutcome.SKIPPED, outcomeDetail: 'filter did not match: trigger.payload.data.verdict == "fail"' }),
        }),
        create(TriggerMatchSchema, {
          deliveryId: "release.health_verdict:e1", event: "release.health_verdict",
          stage: TriggerMatchStage.MATCH, reason: 'environment is "staging", not "prod"',
        }),
      ],
    }),
  );
});

describe("a trigger's events", () => {
  it("is offered for Reliant Cloud's platform events, whose history can be read", () => {
    expect(hasTriggerEvents(stored("reliant_cloud"))).toBe(true);
    expect(hasTriggerEvents(stored("github"))).toBe(false);
  });

  it("says, for each recent event, what the trigger did with it", async () => {
    renderAtRoute(<TriggerEvents trigger={stored("reliant_cloud")} />);
    await waitFor(() => expect(previewTriggerMatches).toHaveBeenCalledTimes(1));
    expect((previewTriggerMatches.mock.calls[0]![0] as PreviewTriggerMatchesRequest).triggerId).toBe("trg-1");

    const launched = await screen.findByTestId("trigger-match-release.health_verdict:e3");
    expect(launched).toHaveTextContent("This trigger:");
    expect(launched).toHaveTextContent("Started a run");
    expect(within(launched).getByRole("link", { name: "Open the run" })).toHaveAttribute("href", "/c/chat-9");

    const skipped = screen.getByTestId("trigger-match-release.health_verdict:e2");
    expect(skipped).toHaveTextContent("Skipped");
    expect(skipped).toHaveTextContent("Filter: filter did not match");

    const missed = screen.getByTestId("trigger-match-release.health_verdict:e1");
    expect(missed).toHaveTextContent('Not delivered — Only when: environment is "staging", not "prod"');
    expect(missed).not.toHaveTextContent("This trigger:");
    expect(screen.getByTestId("trigger-match-summary")).toHaveTextContent("Matches 1 of the last 3 events");
  });
});
