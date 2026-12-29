// Copyright (c) 2026 Reliant Labs

/**
 * Settings › Features: an owner or admin flips GTM for the org on a
 * deployment that offers the switch; a member reads it; an org the
 * deployment lists cannot turn it off here.
 */

import { fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted(() => ({
  role: "admin",
  enablement: { orgId: "org-a", selfServe: true, enabled: false, onByDeployment: false, updatedBy: "" } as Record<string, unknown>,
  mutate: vi.fn(),
}));

vi.mock("@/hooks/useOrgs", () => ({
  useActiveOrg: () => ({ active: { id: "org-a", name: "Acme", slug: "acme", role: mocks.role, isOwner: false, isDefault: true }, isLoading: false }),
}));
vi.mock("@/components/Gtm/shared/orgEnablement", () => ({
  useGtmOrgSwitch: () => ({ selfServe: mocks.enablement.selfServe === true, enablement: mocks.enablement, loading: false, error: null, orgId: "org-a" }),
}));
vi.mock("@/hooks/gtm-service-hooks_gen", () => ({ useSetGtmOrgEnabled: () => ({ mutate: mocks.mutate, isPending: false }) }));
vi.mock("@tanstack/react-router", () => ({ useNavigate: () => vi.fn() }));

import { OrgFeaturesPage } from "../OrgFeaturesPage";

describe("OrgFeaturesPage", () => {
  beforeEach(() => {
    mocks.role = "admin";
    mocks.enablement = { orgId: "org-a", selfServe: true, enabled: false, onByDeployment: false, updatedBy: "" };
    mocks.mutate.mockReset();
  });

  it("lets an admin turn GTM on", () => {
    render(<OrgFeaturesPage />);
    const sw = screen.getByRole("switch", { name: "GTM for Acme" });
    expect(sw).toHaveAttribute("aria-checked", "false");
    fireEvent.click(sw);
    expect(mocks.mutate).toHaveBeenCalledWith({ orgId: "org-a", enabled: true });
  });

  it("shows a member the switch but not the means to flip it", () => {
    mocks.role = "member";
    mocks.enablement = { ...mocks.enablement, enabled: true };
    render(<OrgFeaturesPage />);
    const sw = screen.getByRole("switch", { name: "GTM for Acme" });
    expect(sw).toHaveAttribute("aria-checked", "true");
    expect(sw).toBeDisabled();
    expect(screen.getByTestId("org-feature-gtm-note")).toHaveTextContent("Only an owner or admin of Acme can change this.");
  });

  it("says an org cannot turn GTM on itself yet, without naming a deployment", () => {
    mocks.enablement = { ...mocks.enablement, selfServe: false };
    render(<OrgFeaturesPage />);
    expect(screen.getByRole("switch", { name: "GTM for Acme" })).toBeDisabled();
    expect(screen.getByTestId("org-feature-gtm-note")).toHaveTextContent("Organizations can't turn GTM on themselves yet.");
  });

  it("says an org the deployment lists keeps GTM", () => {
    mocks.enablement = { ...mocks.enablement, selfServe: false, onByDeployment: true };
    render(<OrgFeaturesPage />);
    const sw = screen.getByRole("switch", { name: "GTM for Acme" });
    expect(sw).toHaveAttribute("aria-checked", "true");
    expect(sw).toBeDisabled();
    expect(screen.getByTestId("org-feature-gtm-note")).toHaveTextContent("cannot be turned off here");
  });
});
