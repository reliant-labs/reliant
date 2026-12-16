// Copyright (c) 2026 Reliant Labs

/**
 * Configure › Domains over the group Storefront WRITES to the owning member
 * (review of reliant#4623, missing tests 4): add with the App picker moved off
 * the URL's app, rebind, unbind and remove, each asserted on the request the
 * transport received. The full world (every member runs api/inventory/worker
 * and has dev/staging/prod), so environment and target names are identical
 * across members: the request must carry the member's own environment id and
 * the bare target (`api`, never `billing/api`), and no request may carry a
 * synthetic `appset:` environment id.
 */

import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import { openConsole, stubResizeObserver } from "./groupHarness";
import { answer, expectNoSyntheticIds, resetWire, sentTo } from "./groupWrites";

vi.mock("uplot", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.uplot());
vi.mock("@/services/controlPlane/config", async (o) => ({ ...(await o<typeof import("@/services/controlPlane/config")>()), CONTROL_PLANE_API_URL: "https://cp.test.invalid" }));
vi.mock("@/services/controlPlane/orgs", async (o) => ({ ...(await o<typeof import("@/services/controlPlane/orgs")>()), currentOrgId: async () => (await import("@/fixtures/shop/shopStory")).DEMO_ORG }));
vi.mock("@/lib/connect", async (o) => (await import("./groupWrites")).recordingConnect(await o<typeof import("@/lib/connect")>()));

const WAIT = { timeout: 20_000 };
/** billing's prod hostname bound to its `api` (fixtures/shop/group/configure.ts: shop's api.shop.example.com, as billing's). */
const BILLING_API = "api.billing.example.com";

function selectByText(select: HTMLSelectElement, text: RegExp) {
  const option = [...select.options].find((o) => text.test(o.textContent ?? ""));
  expect(option, `an option matching ${text} in ${[...select.options].map((o) => o.textContent).join(", ")}`).toBeDefined();
  fireEvent.change(select, { target: { value: option!.value } });
}

async function openDomain(hostname: string) {
  const row = await screen.findByTestId(`domain-row-${hostname}`, {}, WAIT);
  fireEvent.click(within(row).getByRole("button", { expanded: false }));
  await within(row).findByTestId(`domain-detail-${hostname}`, {}, WAIT);
  return row;
}

describe("Domains over a group write to the owning member", () => {
  beforeAll(stubResizeObserver);
  beforeEach(resetWire);
  afterEach(expectNoSyntheticIds);

  it("add: the App picker's member, its own prod id, the bare target", async () => {
    answer("DomainService/CreateDomain", (req) => ({ domain: { id: "dom-new", hostname: String(req.hostname) } }));
    answer("DomainService/CreateDomainBinding", (req) => ({ binding: { id: "bind-new", domainId: String(req.domainId), environmentId: String(req.environmentId), target: String(req.target) } }));
    const group = openConsole("domains", "group", { world: "full" });
    await screen.findByTestId(`domain-row-${BILLING_API}`, {}, WAIT);
    fireEvent.click(screen.getAllByRole("button", { name: /Add domain/ })[0]!);
    const dialog = await screen.findByRole("dialog", {}, WAIT);
    selectByText(within(dialog).getByLabelText("App") as HTMLSelectElement, /^billing$/);
    fireEvent.change(within(dialog).getByLabelText("Hostname"), { target: { value: "pay.example.com" } });
    selectByText(within(dialog).getByLabelText("Environment") as HTMLSelectElement, /^prod$/);
    const target = await waitFor(() => {
      const select = within(dialog).getByLabelText("Target") as HTMLSelectElement;
      expect([...select.options].map((o) => o.value)).toContain("api");
      return select;
    }, WAIT);
    // Every member runs `api`: the picker offers billing's, by its bare name.
    expect([...target.options].map((o) => o.value)).not.toContain("billing/api");
    fireEvent.change(target, { target: { value: "api" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Add domain" }));
    await waitFor(() => expect(sentTo("DomainService/CreateDomainBinding")).toHaveLength(1), WAIT);
    expect(sentTo("DomainService/CreateDomain")).toEqual([{ hostname: "pay.example.com" }]);
    expect(sentTo("DomainService/CreateDomainBinding")).toEqual([{ domainId: "dom-new", environmentId: "billing_env-prod", target: "api" }]);
    group.unmount();
  }, 90_000);

  it("rebind: billing's domain stays billing's, its own staging id, the bare target; nothing re-verifies", async () => {
    answer("DomainService/CreateDomainBinding", (req) => ({ binding: { id: "bind-re", domainId: String(req.domainId), environmentId: String(req.environmentId), target: String(req.target) } }));
    const group = openConsole("domains", "group", { world: "full" });
    const row = await openDomain(BILLING_API);
    // The colliding target is shown qualified; the verification state is the domain's own.
    expect(within(row).getByTestId("domain-binding")).toHaveTextContent("billing/api in prod");
    const stateBefore = within(row).getAllByText(/Live|Verifying|Issuing|Failed/)[0]!.textContent;
    fireEvent.click(within(row).getByRole("button", { name: "Change target" }));
    const dialog = await screen.findByRole("dialog", {}, WAIT);
    // A bound domain is rebound in the member that serves it: no App picker to move it elsewhere.
    expect(within(dialog).queryByLabelText("App")).toBeNull();
    selectByText(within(dialog).getByLabelText("Environment") as HTMLSelectElement, /^staging$/);
    const target = await waitFor(() => {
      const select = within(dialog).getByLabelText("Target") as HTMLSelectElement;
      expect([...select.options].map((o) => o.value)).toContain("api");
      return select;
    }, WAIT);
    fireEvent.change(target, { target: { value: "api" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Save target" }));
    await waitFor(() => expect(sentTo("DomainService/CreateDomainBinding")).toHaveLength(1), WAIT);
    const [bind] = sentTo("DomainService/CreateDomainBinding");
    expect(bind).toEqual({ domainId: expect.stringMatching(/^billing_/), environmentId: "billing_env-staging", target: "api" });
    // A rebind replaces the binding only: the domain (its verification and certificate) is never re-created or deleted.
    expect(sentTo("DomainService/CreateDomain")).toEqual([]);
    expect(sentTo("DomainService/DeleteDomain")).toEqual([]);
    expect(sentTo("DomainService/DeleteDomainBinding")).toEqual([]);
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull(), WAIT);
    expect(within(screen.getByTestId(`domain-row-${BILLING_API}`)).getAllByText(/Live|Verifying|Issuing|Failed/)[0]!.textContent).toBe(stateBefore);
    group.unmount();
  }, 90_000);

  it("unbind and remove: billing's domain id, nothing else", async () => {
    answer("DomainService/DeleteDomainBinding");
    answer("DomainService/DeleteDomain");
    const group = openConsole("domains", "group", { world: "full" });
    const row = await openDomain(BILLING_API);
    fireEvent.click(within(row).getByRole("button", { name: /Stop serving/ }));
    await waitFor(() => expect(sentTo("DomainService/DeleteDomainBinding")).toHaveLength(1), WAIT);
    const [unbind] = sentTo("DomainService/DeleteDomainBinding");
    expect(unbind).toEqual({ domainId: expect.stringMatching(/^billing_/) });

    fireEvent.click(within(screen.getByTestId(`domain-row-${BILLING_API}`)).getByRole("button", { name: /Remove domain/ }));
    const confirm = await screen.findByRole("dialog", {}, WAIT);
    expect(confirm).toHaveTextContent(`Remove ${BILLING_API}?`);
    fireEvent.click(within(confirm).getByRole("button", { name: "Remove domain" }));
    await waitFor(() => expect(sentTo("DomainService/DeleteDomain")).toHaveLength(1), WAIT);
    expect(sentTo("DomainService/DeleteDomain")).toEqual([{ domainId: unbind!.domainId }]);
    group.unmount();
  }, 90_000);
});
