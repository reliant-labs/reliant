// Copyright (c) 2025 Reliant Labs

/**
 * The environment page's Frontends panel: the live address of each static site
 * (the platform's default hostname — no custom domain needed), its release and
 * custom domains, and the states around it (loading, unreadable, none).
 */

import { describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

import type { CloudEnvStatus } from "@/services/forge/cloudEnvs";
import type { LiveEnv } from "@/services/forge/live";

import { FIXTURE_DOMAINS, FIXTURE_HOSTED } from "../../Workloads/__fixtures__/workloadFixtures";
import { OverviewTab, type OverviewTabProps } from "../EnvTabPanels";

vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => vi.fn(),
}));

const PROD = {
  id: "env-prod",
  name: "prod",
  project: "shop",
  kind: "persistent",
  declared: false,
  declaredBy: null,
  release: "v1.7.15",
  releaseProvenance: null,
  promotedByActor: "ci",
  promotedByUserId: "",
  phase: "succeeded",
  observed: { state: "confirmed" },
  drift: { state: "in_sync" },
  driftDetail: "",
  provenance: "",
  holds: [],
} as unknown as LiveEnv;

const STATUS: CloudEnvStatus = {
  verdict: "converged",
  currentPromotion: null,
  workloads: [...FIXTURE_HOSTED.get("prod")!.values()],
};

function renderTab(over: Partial<OverviewTabProps> = {}) {
  const props: OverviewTabProps = {
    envName: "prod",
    live: PROD,
    liveLoading: false,
    forgeEnv: null,
    daemon: "offline",
    projectId: "proj-1",
    forgeProject: "shop",
    domains: { availability: "available", domains: FIXTURE_DOMAINS, detail: "" },
    domainsLoading: false,
    onManageDomains: () => {},
    workloadsHref: "/forge/p/shop?env=prod",
    cloudStatus: STATUS,
    cloudStatusLoading: false,
    domainsHref: "/forge/p/shop/domains",
    ...over,
  };
  return render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 } } })}>
      <OverviewTab {...props} />
    </QueryClientProvider>
  );
}

describe("the environment page's Frontends panel", () => {
  it("shows each site at the address it is opened at, with the release and an open link", () => {
    renderTab();
    const panel = screen.getByTestId("env-frontends");
    const web = within(panel).getByTestId("frontend-prod-web");
    // web's custom domain is live, so it leads; the generated address stays beside it.
    expect(within(web).getByTestId("frontend-url")).toHaveAttribute("href", "https://app.reliantlabs.io");
    expect(within(web).getByTestId("frontend-platform-url")).toHaveTextContent("valiant-caribou.sites.reliantlabs.dev");
    const docs = within(panel).getByTestId("frontend-prod-docs");
    expect(within(docs).getByTestId("frontend-url")).toHaveAttribute("href", "https://bright-otter.sites.reliantlabs.dev");
    expect(within(web).getByTestId("frontend-release")).toHaveTextContent("v1.7.15");
    expect(within(web).getAllByTestId("frontend-copy").length).toBeGreaterThan(0);
    // Services are not frontends.
    expect(within(panel).queryByTestId("frontend-prod-admin-server")).toBeNull();
  });

  it("lists each custom domain once, in the Domains section, and a site's row links down to it", async () => {
    const scrollIntoView = vi.fn();
    Element.prototype.scrollIntoView = scrollIntoView;
    renderTab();
    const frontends = screen.getByTestId("env-frontends");
    const domains = screen.getByTestId("env-overview-domains");
    // The Frontends section does not repeat the domains, or a second "Manage domains".
    expect(within(frontends).queryByTestId("frontend-domains")).toBeNull();
    expect(within(frontends).queryByText("Manage domains")).toBeNull();
    for (const domain of FIXTURE_DOMAINS.filter((d) => d.binding?.environmentId === "env-prod")) {
      expect(within(domains).getAllByTestId(`env-domain-${domain.hostname}`)).toHaveLength(1);
    }
    expect(screen.getAllByText("Manage domains")).toHaveLength(1);

    const below = within(within(frontends).getByTestId("frontend-prod-web")).getByTestId("frontend-domains-below");
    expect(below).toHaveTextContent(/^\d+ domains?$/);
    await userEvent.click(below);
    expect(scrollIntoView).toHaveBeenCalledTimes(1);
    expect(scrollIntoView.mock.contexts[0]).toBe(document.getElementById("env-domains"));
  });

  it("shows a domain's state as a dot and a word, not a filled pill", () => {
    renderTab();
    const live = within(screen.getByTestId("env-domain-app.reliantlabs.io")).getByTestId("domain-state-live");
    expect(live).toHaveTextContent("Live");
    expect(live.querySelector(".bg-success")).not.toBeNull();
    expect(live.className).not.toMatch(/surface|rounded-full/);
  });

  it("offers 'Add a domain' once, in the Domains section, when no domain points here", async () => {
    const onManageDomains = vi.fn();
    renderTab({ domains: { availability: "available", domains: [], detail: "" }, onManageDomains });
    expect(within(screen.getByTestId("frontend-prod-web")).queryByTestId("frontend-add-domain")).toBeNull();
    expect(within(screen.getByTestId("frontend-prod-web")).queryByTestId("frontend-domains-below")).toBeNull();
    const add = within(screen.getByTestId("env-domains-empty")).getByRole("button", { name: /add a domain/i });
    expect(screen.getAllByText("Add a domain")).toHaveLength(1);
    await userEvent.click(add);
    expect(onManageDomains).toHaveBeenCalledTimes(1);
  });

  it("shows a skeleton while the deployments load, and says so when they could not be read", () => {
    const { unmount } = renderTab({ cloudStatus: undefined, cloudStatusLoading: true });
    expect(screen.getByTestId("frontends-loading")).toBeInTheDocument();
    unmount();
    renderTab({ cloudStatus: undefined, cloudStatusLoading: false });
    expect(screen.getByTestId("env-frontends-unavailable")).toHaveTextContent("could not read");
  });

  it("explains how to ship a frontend when the environment has none", () => {
    renderTab({ cloudStatus: { ...STATUS, workloads: STATUS.workloads.filter((w) => w.tier !== "static") } });
    expect(screen.getByTestId("frontends-empty")).toHaveTextContent("No frontend deployed here yet");
  });

  it("is not offered for an environment Reliant does not run", () => {
    renderTab({ live: { ...PROD, kind: "self_managed" } as LiveEnv });
    expect(screen.queryByTestId("env-frontends")).toBeNull();
  });
});
