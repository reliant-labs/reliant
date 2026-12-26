/**
 * The Projects prompt for deploys held on billing: names what waits, sends an
 * admin to billing in that org, never a member, and asks nothing about billing
 * while nothing waits.
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { DeployHoldKind } from "@/gen/controlplane/controlplane/v1/deploy_pb";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { toCloudEnv, type CloudEnv } from "@/services/forge/cloudEnvs";
import { billingHandlers } from "@/test/billingTransport";

const world = vi.hoisted(() => ({ envs: [] as unknown[], goToBilling: vi.fn(), read: vi.fn() }));
vi.mock("@/hooks/apps-queries", () => ({ useOrgEnvironments: () => ({ data: { availability: "available", envs: world.envs, detail: "" } }) }));
vi.mock("@/lib/orgScope", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  useOrgScope: () => ({ ready: true, orgId: "org-a", error: null, retry: () => {} }),
}));
vi.mock("@/hooks/useGoToBilling", () => ({
  useGoToBilling: (from: string, options: object) => () => world.goToBilling(from, options),
}));

import { WaitingOnBillingCard } from "../WaitingOnBillingCard";

const env = (project: string, waiting?: { callerCanResolve: boolean }): CloudEnv => ({
  id: `env-${project}`,
  name: "prod",
  project,
  kind: "persistent",
  ...(waiting ? { waitingOnBilling: waiting } : {}),
});

const show = () =>
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <WaitingOnBillingCard />
    </QueryClientProvider>,
  );

beforeEach(() => {
  vi.clearAllMocks();
  world.read.mockResolvedValue({ enabled: true, launchCredit: { offerCents: 1000n } });
  setTransport(mockTransport(billingHandlers({ getCurrentUserUsageBilling: (request) => world.read(request) })));
});
afterEach(() => setTransport(null));

describe("deploys waiting for billing, on Projects", () => {
  it("is nothing, and reads no billing, while nothing waits", () => {
    world.envs = [env("shop")];
    const { container } = show();
    expect(container).toBeEmptyDOMElement();
    expect(world.read).not.toHaveBeenCalled();
  });

  it("names the app, offers the server's credit and takes an admin to billing in this org", async () => {
    world.envs = [env("shop", { callerCanResolve: true }), env("blog")];
    show();
    expect(screen.getByRole("region", { name: "shop is waiting for billing" })).toBeInTheDocument();
    expect(await screen.findByTestId("waiting-on-billing-credit")).toHaveTextContent("one-time $10 credit");
    await userEvent.click(screen.getByTestId("waiting-on-billing-turn-on"));
    expect(world.goToBilling).toHaveBeenCalledWith("forge", { orgId: "org-a" });
  });

  it("lists several", () => {
    world.envs = [env("shop", { callerCanResolve: true }), env("blog", { callerCanResolve: true })];
    show();
    expect(screen.getByRole("region", { name: "2 deploys are waiting for billing" })).toHaveTextContent("shop · prodblog · prod");
  });

  it("sends a member to an admin, not to a checkout they cannot make", () => {
    world.envs = [env("shop", { callerCanResolve: false })];
    show();
    expect(screen.queryByTestId("waiting-on-billing-turn-on")).toBeNull();
    expect(screen.getByTestId("waiting-on-billing")).toHaveTextContent("Only an organization owner or admin can turn billing on");
    expect(world.read).not.toHaveBeenCalled();
  });
});

describe("toCloudEnv", () => {
  const wire = (holds: object[]) => ({ id: "e", name: "prod", project: "shop", holds }) as never;
  it("keeps a billing hold, and only a billing hold", () => {
    expect(toCloudEnv(wire([{ kind: DeployHoldKind.BILLING, callerCanResolve: true }])).waitingOnBilling).toEqual({ callerCanResolve: true });
    expect(toCloudEnv(wire([{ kind: DeployHoldKind.UNSPECIFIED, callerCanResolve: true }])).waitingOnBilling).toBeUndefined();
    expect(toCloudEnv(wire([])).waitingOnBilling).toBeUndefined();
  });
});
