// Copyright (c) 2026 Reliant Labs

/**
 * Restoring a member's database over the group Storefront acts on that
 * member (review of reliant#4623, missing tests 5): on the group's Data page
 * (the URL's app is shop), billing's `ledger` restores as billing's, in
 * billing's staging, and the step-up it needs is billing's staging
 * environment's (its own id, never the set's synthetic `appset:staging`).
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { fireEvent, screen, within } from "@testing-library/react";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import { openConsole, stubResizeObserver } from "./groupHarness";
import { answer, expectNoSyntheticIds, resetWire, sentTo } from "./groupWrites";

vi.mock("uplot", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.uplot());
vi.mock("@/services/controlPlane/config", async (o) => ({ ...(await o<typeof import("@/services/controlPlane/config")>()), CONTROL_PLANE_API_URL: "https://cp.test.invalid" }));
vi.mock("@/services/controlPlane/orgs", async (o) => ({ ...(await o<typeof import("@/services/controlPlane/orgs")>()), currentOrgId: async () => (await import("@/fixtures/shop/shopStory")).DEMO_ORG }));
vi.mock("@/lib/connect", async (o) => (await import("./groupWrites")).recordingConnect(await o<typeof import("@/lib/connect")>()));

const WAIT = { timeout: 20_000 };
const stepUpRequired = () => new ConnectError("step-up required", Code.FailedPrecondition, new Headers({ "x-forge-error-reason": "step_up_required" }));

describe("Data over a group: a database's restore is its own app's", () => {
  beforeAll(stubResizeObserver);
  beforeEach(resetWire);
  afterEach(expectNoSyntheticIds);

  it("billing's ledger: the restore and its step-up name billing and billing's staging", async () => {
    let granted = false;
    answer("DeployService/ListDatabaseRestores", () => ({ restores: [] }));
    answer("DeployService/RestoreManagedDatabase", (req) => (granted ? { restore: { id: "rst-1", project: String(req.project), environment: String(req.environment), sourceDatabase: String(req.sourceDatabase), targetDatabase: String(req.targetDatabase) } } : stepUpRequired()));
    answer("SecretStoreService/BeginStepUp", () => ({ sentTo: "a***@example.com", expiresAt: timestampFromMs(Date.now() + 600_000) }));
    answer("SecretStoreService/CompleteStepUp", () => {
      granted = true;
      return { validUntil: timestampFromMs(Date.now() + 900_000) };
    });

    const group = openConsole("data", "group", { env: "staging" });
    await screen.findByTestId("console-data", {}, WAIT);
    fireEvent.click(await screen.findByTestId("data-db-ledger", {}, WAIT));
    const card = await screen.findByTestId("data-database-staging-ledger", {}, WAIT);
    fireEvent.click(await within(card).findByTestId("restore-open", {}, WAIT));
    await screen.findByTestId("restore-dialog", {}, WAIT);
    const target = (screen.getByTestId("restore-name") as HTMLInputElement).value;
    fireEvent.click(screen.getByTestId("restore-submit"));

    fireEvent.click(await screen.findByTestId("step-up-send", {}, WAIT));
    await screen.findByTestId("step-up-sent", {}, WAIT);
    fireEvent.change(screen.getByTestId("step-up-code"), { target: { value: "ABCDE-FGHIJ" } });
    fireEvent.click(screen.getByTestId("step-up-confirm"));
    await screen.findByTestId("restore-sent", {}, WAIT);

    const restore = { project: "billing", environment: "staging", sourceDatabase: "ledger", targetDatabase: target };
    // Validated first (refused for a step-up), then sent again unchanged once confirmed.
    expect(sentTo("DeployService/RestoreManagedDatabase")).toEqual([expect.objectContaining(restore), expect.objectContaining(restore)]);
    expect(sentTo("SecretStoreService/BeginStepUp")).toEqual([expect.objectContaining({ environmentId: "billing_env-staging" })]);
    expect(sentTo("SecretStoreService/CompleteStepUp")).toEqual([expect.objectContaining({ environmentId: "billing_env-staging" })]);
    // The ledger card's restored copies are billing's staging's (shop's card, shown first, read shop's own).
    expect(sentTo("DeployService/ListDatabaseRestores")).toContainEqual(expect.objectContaining({ project: "billing", environment: "staging" }));
    expect(sentTo("DeployService/ListDatabaseRestores").every((req) => req.environment === "staging" && (req.project === "billing" || req.project === "shop"))).toBe(true);
    group.unmount();
  }, 90_000);
});
