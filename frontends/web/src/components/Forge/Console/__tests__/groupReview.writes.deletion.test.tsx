// Copyright (c) 2026 Reliant Labs

/**
 * Deleting an app over the group Storefront acts on the app PICKED (review of
 * reliant#4623, missing tests 5): from the group's Environments page (the
 * URL's app is shop), pick billing, type its name, and the app step-up
 * (BeginAppStepUp, CompleteAppStepUp) and the deletion name billing alone;
 * when the server asks for an environment step-up as well, the protected
 * environments listed are billing's. No request may carry a synthetic
 * `appset:` environment id.
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import { forgetAppGrants } from "@/hooks/forge-app-deletion-queries";

import { openConsole, stubResizeObserver } from "./groupHarness";
import { answer, expectNoSyntheticIds, resetWire, sentTo } from "./groupWrites";

vi.mock("uplot", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.uplot());
vi.mock("@/services/controlPlane/config", async (o) => ({ ...(await o<typeof import("@/services/controlPlane/config")>()), CONTROL_PLANE_API_URL: "https://cp.test.invalid" }));
vi.mock("@/services/controlPlane/orgs", async (o) => ({ ...(await o<typeof import("@/services/controlPlane/orgs")>()), currentOrgId: async () => (await import("@/fixtures/shop/shopStory")).DEMO_ORG }));
vi.mock("@/lib/connect", async (o) => (await import("./groupWrites")).recordingConnect(await o<typeof import("@/lib/connect")>()));

const WAIT = { timeout: 20_000 };
const CODE = "ABCDE-12345";
const soon = () => ({ seconds: BigInt(Math.floor(Date.now() / 1000) + 600), nanos: 0 });

/** The step-up refusal a protected environment's write meets (services/forge/stepUp.ts isStepUpRequired). */
const stepUpRequired = () => new ConnectError("this environment is protected", Code.FailedPrecondition, new Headers({ "x-forge-error-reason": "step_up_required" }));

/** Open Delete app on the group's Environments page, pick billing and type its name. */
async function pickBilling() {
  fireEvent.click(await screen.findByTestId("delete-app-open", {}, WAIT));
  const dialog = await screen.findByTestId("delete-app-dialog", {}, WAIT);
  const picker = within(dialog).getByLabelText("App") as HTMLSelectElement;
  fireEvent.change(picker, { target: { value: "billing" } });
  await waitFor(() => expect(screen.getByRole("dialog")).toHaveTextContent("Delete billing?"), WAIT);
  fireEvent.change(within(dialog).getByTestId("delete-app-confirm-input"), { target: { value: "billing" } });
  fireEvent.click(within(dialog).getByTestId("delete-app-proceed"));
  fireEvent.click(await screen.findByTestId("app-step-up-send", {}, WAIT));
  fireEvent.change(await screen.findByTestId("app-step-up-code", {}, WAIT), { target: { value: CODE } });
  fireEvent.click(screen.getByTestId("app-step-up-confirm"));
}

describe("Delete app over a group deletes the app picked", () => {
  beforeAll(stubResizeObserver);
  beforeEach(() => {
    resetWire();
    forgetAppGrants();
    answer("DeployService/BeginAppStepUp", () => ({ sentTo: "a***@example.com", expiresAt: soon() }));
    answer("DeployService/CompleteAppStepUp", () => ({ validUntil: soon() }));
  });
  afterEach(expectNoSyntheticIds);

  it("the confirmation, the app step-up and the deletion are billing's", async () => {
    answer("DeployService/ScheduleAppDeletion", () => ({}));
    const group = openConsole("environments", "group");
    await pickBilling();
    await waitFor(() => expect(sentTo("DeployService/ScheduleAppDeletion")).toHaveLength(1), WAIT);
    expect(sentTo("DeployService/BeginAppStepUp")).toEqual([expect.objectContaining({ project: "billing" })]);
    expect(sentTo("DeployService/CompleteAppStepUp")).toEqual([expect.objectContaining({ project: "billing", code: CODE })]);
    expect(sentTo("DeployService/ScheduleAppDeletion")).toEqual([expect.objectContaining({ project: "billing" })]);
    group.unmount();
  }, 90_000);

  it("an environment step-up: billing's protected environments, and the retry is billing's", async () => {
    answer("DeployService/ScheduleAppDeletion", stepUpRequired);
    const group = openConsole("environments", "group");
    await pickBilling();
    const refusal = await screen.findByTestId("app-deletion-refusal", {}, WAIT);
    expect(refusal).toHaveAttribute("data-kind", "environment-step-up");
    expect(within(refusal).getByTestId("app-deletion-protected-lead")).toHaveTextContent("billing has protected environments");
    await waitFor(() => expect(sentTo("DeployService/ListEnvironments").some((req) => req.project === "billing")).toBe(true), WAIT);
    // Only billing's environments are asked about while billing's deletion is refused.
    expect(sentTo("DeployService/ListEnvironments").filter((req) => req.project && req.project !== "billing")).toEqual([]);
    // Each protected environment's own step-up is billing's prod, on billing's Secrets page (not the URL's app, shop).
    const secrets = await within(refusal).findByTestId("app-deletion-protected-secrets-prod", {}, WAIT);
    const link = new URL(secrets.getAttribute("href") ?? "", "http://harness.invalid");
    expect(link.pathname).toBe("/forge/p/billing/secrets");
    expect(link.searchParams.get("env")).toBe("prod");

    // The app's grant holds: the retry needs no second code, and is billing's.
    answer("DeployService/ScheduleAppDeletion", () => ({}));
    fireEvent.click(within(refusal).getByTestId("app-deletion-retry"));
    await waitFor(() => expect(sentTo("DeployService/ScheduleAppDeletion")).toHaveLength(2), WAIT);
    expect(sentTo("DeployService/ScheduleAppDeletion").map((req) => req.project)).toEqual(["billing", "billing"]);
    expect(sentTo("DeployService/BeginAppStepUp")).toHaveLength(1);
    group.unmount();
  }, 90_000);
});
