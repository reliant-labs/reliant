// Copyright (c) 2026 Reliant Labs

/**
 * The state every person sees first: a control plane that serves the
 * publication fields (publication present, the publish rpcs answered) with
 * publishing switched off (publishing_available false). The card says so
 * plainly and offers no Publish, and no environment is offered as a domain's
 * `@status` target, while Preview still works.
 */

import { type ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useQuery } from "@tanstack/react-query";

import { statusServiceQueries } from "@/hooks/controlplane/status-service-hooks_gen";
import { useStatusPageTargets } from "@/hooks/status-queries";
import { mockTransport, renderWithTransport } from "@/lib/test-utils";

import { StatusPageView, type StatusPageHrefs } from "../StatusPageView";
import { fakePublication, NOW, statusFake } from "./statusFake";

vi.mock("@/components/forge-ui/link", () => ({
  default: ({ href, children, className, ...rest }: { href: string; children: ReactNode; className?: string }) => (
    <a href={href} className={className} {...rest}>
      {children}
    </a>
  ),
}));
vi.mock("@/hooks/useOrgs", () => ({ useActiveOrg: () => ({ activeOrgId: "org-1", active: { id: "org-1", role: "admin" } }) }));

const HREFS: StatusPageHrefs = {
  incident: (id) => `/forge/p/shop/observability/status-page?env=prod&incident=${id}`,
  maintenance: (id) => `/forge/p/shop/observability/status-page?env=prod&maintenance=${id}`,
  list: "/forge/p/shop/observability/status-page?env=prod",
  dashboards: "/forge/p/shop/observability/dashboards?env=prod",
  domains: "/forge/p/shop/domains?env=prod",
};

const MEMBERS = { "controlplane.v1.OrganizationService/ListMembers": () => ({ members: [], nextPageToken: "" }) };

function Targets({ ids }: { ids: string[] }) {
  const targets = useStatusPageTargets(ids);
  // The same read, so the test knows when it has landed (the hook's answer is the same whether or not it has).
  const read = useQuery({ ...statusServiceQueries.getStatusPage({ environmentId: ids[0] }), retry: false });
  return (
    <p data-testid="targets" data-read={read.isSuccess ? "yes" : "no"}>
      {JSON.stringify([...targets.keys()])}
    </p>
  );
}

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(NOW);
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

describe("publishing switched off on a control plane that has the publication fields", () => {
  it("the card says publishing isn't available, offers Preview, and no Publish or domain", async () => {
    const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
    const fake = statusFake({ incidents: [], publication: fakePublication({ publishingAvailable: false }) });
    renderWithTransport(
      <StatusPageView environmentId="env-prod" envName="prod" includeResolved={false} onIncludeResolved={() => {}} onOpened={() => {}} onScheduled={() => {}} hrefs={HREFS} />,
      { transport: mockTransport({ ...fake.handlers, ...MEMBERS }) }
    );
    const section = await screen.findByTestId("status-visibility");
    expect(within(section).getByTestId("status-visibility-heading")).toHaveTextContent("Private");
    expect(within(section).getByTestId("status-visibility-unavailable")).toHaveTextContent("Publishing isn't available on this control plane yet, so the page can't be made public.");
    expect(within(section).queryByTestId("status-visibility-publish")).toBeNull();
    expect(within(section).getByTestId("status-visibility-preview")).toBeInTheDocument();
    // The menu, if any, never points a domain at a page that can't be made public.
    const more = within(section).queryByRole("button", { name: "More actions" });
    if (more) {
      await user.click(more);
      expect(screen.queryByTestId("status-visibility-menu-domains")).toBeNull();
      expect(screen.queryByTestId("status-visibility-menu-unpublish")).toBeNull();
    }
    expect(fake.callsOf("PublishStatusPage")).toHaveLength(0);
  });

  it("no environment is offered as a domain's @status target; with publishing on, it is", async () => {
    const off = statusFake({ incidents: [], publication: fakePublication({ publishingAvailable: false }) });
    renderWithTransport(<Targets ids={["env-prod"]} />, { transport: mockTransport(off.handlers) });
    // The read has landed, and still nothing is offered.
    await waitFor(() => expect(screen.getByTestId("targets")).toHaveAttribute("data-read", "yes"));
    expect(screen.getByTestId("targets")).toHaveTextContent("[]");
    cleanup();

    const on = statusFake({ incidents: [], publication: fakePublication() });
    renderWithTransport(<Targets ids={["env-prod"]} />, { transport: mockTransport(on.handlers) });
    await waitFor(() => expect(screen.getByTestId("targets")).toHaveTextContent('["env-prod"]'));
  });
});
