// Copyright (c) 2025 Reliant Labs

/**
 * Who is told before a stop that a start needs an email. The rule asks for the
 * org owner's address, so only an owner's own missing one is worth saying.
 */

import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { cleanup, screen, waitFor } from "@testing-library/react";

const listMyOrganizations = vi.fn();
vi.mock("@/services/controlPlane/config", () => ({ CONTROL_PLANE_API_URL: "https://cp.test", hasControlPlane: true }));

import { useActiveOrg } from "@/hooks/useOrgs";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { useActiveOrgStore } from "@/store/activeOrgStore";
import { useAuthStore } from "@/store/authStore";
import { myOrgsHandlers } from "@/test/orgsTransport";
import { renderWithQuery } from "@/test/renderWithQuery";

import { useStartNeedsEmail } from "../orgAuthority";

const org = (id: string, role: string) => ({ id, name: id, slug: id, role, isOwner: role === "owner", isDefault: id === "org-a" });
const guest = { id: "u1", is_anonymous: true };

function Probe() {
  const { active, error } = useActiveOrg();
  return (
    <p data-testid="probe" data-role={active?.role ?? (error ? "failed" : "loading")}>
      {useStartNeedsEmail()}
    </p>
  );
}

async function told(user: object, state: string) {
  useAuthStore.setState({ user: user as never });
  renderWithQuery(<Probe />);
  await waitFor(() => expect(listMyOrganizations).toHaveBeenCalled());
  await waitFor(() => expect(screen.getByTestId("probe")).toHaveAttribute("data-role", state));
  return screen.getByTestId("probe").textContent !== "";
}

beforeEach(() => {
  listMyOrganizations.mockReset();
  setTransport(mockTransport(myOrgsHandlers({ listMyOrganizations })));
  useActiveOrgStore.setState({ userId: "u1", chosenId: null, effectiveId: null });
});
afterEach(() => {
  cleanup();
  setTransport(null);
  useAuthStore.setState({ user: null });
  useActiveOrgStore.setState({ userId: null, chosenId: null, effectiveId: null });
});

it.each([
  ["owner", guest, true],
  ["owner", { id: "u1", email: "ada@example.test" }, false],
  ["admin", guest, false],
  ["member", guest, false],
])("an %s (%o): %s", async (role, user, want) => {
  listMyOrganizations.mockResolvedValue({ orgs: [org("org-a", role)], defaultOrgId: "org-a" });
  expect(await told(user, role)).toBe(want);
});

it("goes by the role in the active org, not in another one", async () => {
  listMyOrganizations.mockResolvedValue({ orgs: [org("org-a", "owner"), org("org-b", "member")], defaultOrgId: "org-a" });
  useActiveOrgStore.setState({ chosenId: "org-b" });
  expect(await told(guest, "member")).toBe(false);
});

it("says nothing while the role is unknown", async () => {
  listMyOrganizations.mockReturnValue(new Promise(() => {}));
  expect(await told(guest, "loading")).toBe(false);
});

it("says nothing when the role cannot be read", async () => {
  listMyOrganizations.mockRejectedValue(new Error("unavailable"));
  expect(await told(guest, "failed")).toBe(false);
});
