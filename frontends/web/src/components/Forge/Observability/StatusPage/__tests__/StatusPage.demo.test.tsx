// Copyright (c) 2026 Reliant Labs

/**
 * The Uptime & Status page on the public demo: the route's page over the
 * shop fixture transport, which serves the shop pack's StatusService
 * (fixtures/shop/handlers/status.ts). prod shows shop's page with maya's
 * override and the story's incident (an agent's draft waiting); staging
 * declares no page; every write control is off, as the demo's read-only
 * shell says.
 */

import type { ReactNode } from "react";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

const scope = vi.hoisted(() => ({ env: "prod", search: {} as Record<string, unknown> }));

vi.mock("@/services/controlPlane/config", () => ({ CONTROL_PLANE_API_URL: "https://cp.test", hasControlPlane: true }));
vi.mock("../../../Console/consoleContext", () => ({
  useForgeConsole: () => ({
    forgeProject: "shop",
    env: scope.env,
    roster: {
      isLoading: false,
      envs: [
        { name: "dev", lifecycle: "deployed", live: { id: "env-dev", name: "dev", kind: "hosted" }, forge: null, source: "backend" },
        { name: "staging", lifecycle: "deployed", live: { id: "env-staging", name: "staging", kind: "hosted" }, forge: null, source: "backend" },
        { name: "prod", lifecycle: "deployed", live: { id: "env-prod", name: "prod", kind: "hosted" }, forge: null, source: "backend" },
      ],
    },
    setEnv: vi.fn(),
    href: (target: { kind: string }, search?: Record<string, unknown>) =>
      `/forge/p/shop/${target.kind === "status-page" ? "observability/status-page" : "observability/dashboards"}${search?.incident ? `?incident=${String(search.incident)}` : ""}`,
  }),
}));
vi.mock("@/components/forge-ui/link", () => ({
  default: ({ href, children, ...rest }: { href: string; children: ReactNode }) => (
    <a href={href} {...rest}>
      {children}
    </a>
  ),
}));
vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => vi.fn(),
  useSearch: () => scope.search,
}));

import { screen, within } from "@testing-library/react";

import { resetDemoNowForTests } from "@/fixtures/shop/shopStory";
import { createShopTransport } from "@/fixtures/shop";
import { installShellTransport, setTransport } from "@/lib/connect";
import { renderWithQuery } from "@/test/renderWithQuery";

import { ObsReadOnlyProvider } from "../../obsReadOnly";
import { StatusPagePage } from "../StatusPagePage";

const demo = () =>
  renderWithQuery(
    <ObsReadOnlyProvider value={{ readOnly: true, reason: "Read-only demo" }}>
      <StatusPagePage />
    </ObsReadOnlyProvider>
  );

beforeAll(() => resetDemoNowForTests(Date.UTC(2026, 10, 10, 15, 0, 0)));
afterAll(() => resetDemoNowForTests());

beforeEach(() => {
  scope.env = "prod";
  scope.search = {};
  setTransport(null);
  installShellTransport(createShopTransport());
});

afterEach(() => {
  installShellTransport(null as never);
});

describe("the Uptime & Status page on the demo", () => {
  it("shows prod's page: Checkout overridden to Degraded by the story's incident, which is open", async () => {
    demo();
    const checkout = await screen.findByTestId("status-component-checkout");
    expect(within(checkout).getAllByRole("cell").map((cell) => cell.textContent)).toEqual(["CheckoutPlacing orders and paying", "Operational", "DegradedOverridden"]);
    const incident = await screen.findByTestId("status-incident-si-checkout-failing");
    expect(incident).toHaveTextContent("Some checkouts are failing");
    expect(incident).toHaveTextContent("Identified");
    expect(incident).toHaveTextContent("1 draft to publish");
    expect(screen.getByRole("button", { name: /Open incident/ })).toBeDisabled();
  });

  it("opens the incident: published updates, the agent's draft, and no write that works", async () => {
    scope.search = { incident: "si-checkout-failing" };
    demo();
    const draft = await screen.findByTestId("status-update-su-checkout-3");
    expect(draft).toHaveAttribute("data-phase", "draft");
    expect(within(draft).getByTestId("status-update-author")).toHaveTextContent("Agent");
    expect(within(draft).getByTestId("status-publish")).toBeDisabled();
    expect(screen.getByTestId("status-update-su-checkout-1")).toHaveAttribute("data-phase", "published");
  });

  it("shows last week's incident with its hidden and discarded updates", async () => {
    scope.search = { incident: "si-order-emails" };
    demo();
    expect(await screen.findByTestId("status-update-su-emails-2")).toHaveAttribute("data-phase", "hidden");
    expect(screen.getByTestId("status-update-hidden-reason")).toHaveTextContent("Named the internal mail relay");
    expect(screen.getByTestId("status-update-su-emails-3")).toHaveAttribute("data-phase", "discarded");
  });

  it("says staging declares no page, with the declaration to add", async () => {
    scope.env = "staging";
    demo();
    expect(await screen.findByTestId("status-not-declared")).toHaveTextContent("staging has no status page");
  });

  it("asks for one environment when the scope is all of them", async () => {
    scope.env = "all";
    demo();
    expect(await screen.findByTestId("status-pick-env")).toHaveTextContent("A status page belongs to one environment");
    expect(within(screen.getByTestId("status-pick-env")).getAllByRole("button").map((b) => b.textContent)).toEqual(["dev", "staging", "prod"]);
  });
});
