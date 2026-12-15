/**
 * Settings › Members › Organization name, over the real generated clients on
 * a mock transport.
 *
 * Pinned: an admin or owner renames the org being looked at, trimmed, and the
 * membership list is read again so the switcher shows the new name; the
 * current name sends nothing; a name too long never leaves the browser; a
 * refusal shows its words; a member sees the name and no way to change it.
 */
import { beforeEach, describe, expect, it, vi } from "vitest";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Code, ConnectError } from "@connectrpc/connect";

vi.mock("@/services/controlPlane/config", () => ({ CONTROL_PLANE_API_URL: "https://cp.test", hasControlPlane: true }));
const toastSuccess = vi.fn();
vi.mock("@/lib/toast-manager", () => ({ toast: { success: (m: string) => toastSuccess(m), error: vi.fn() } }));

import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { renderWithQuery } from "@/test/renderWithQuery";
import { orgKeys, type MyOrg } from "@/services/controlPlane/orgs";

import { OrganizationName } from "../OrganizationName";

const ORG = "org-a";
const org = (role: string): MyOrg => ({ id: ORG, name: "Acme", slug: "acme", role, isOwner: role === "owner", isDefault: true });

type Handlers = Parameters<typeof mockTransport>[0];

function setup(role = "owner", overrides: Handlers = {}) {
  const calls = {
    update: vi.fn((req: unknown) => ({
      organization: { id: ORG, name: (req as { name: string }).name, slug: "acme", role, isOwner: role === "owner", isDefault: true },
      changed: true,
    })),
    list: vi.fn((_req: unknown) => ({ organizations: [{ id: ORG, name: "Acme", slug: "acme", role }], defaultOrgId: ORG })),
  };
  setTransport(
    mockTransport({
      "OrganizationService.UpdateOrganization": calls.update,
      "OrganizationService.ListMyOrganizations": calls.list,
      ...overrides,
    }),
  );
  const view = renderWithQuery(<OrganizationName org={org(role)} />);
  return { ...view, calls };
}

beforeEach(() => {
  toastSuccess.mockReset();
  setTransport(null);
});

describe("OrganizationName", () => {
  it("an owner renames the org being looked at, trimmed, and the switcher's list is refreshed", async () => {
    const { calls, queryClient } = setup("owner");
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");
    expect(screen.getByTestId("org-name-value")).toHaveTextContent("Acme");

    await userEvent.click(screen.getByTestId("org-name-rename"));
    const input = screen.getByRole("textbox", { name: "Organization name" });
    expect(input).toHaveValue("Acme");
    await userEvent.clear(input);
    await userEvent.type(input, "  Acme Labs  {Enter}");

    await waitFor(() => expect(calls.update).toHaveBeenCalledWith(expect.objectContaining({ orgId: ORG, name: "Acme Labs" })));
    await waitFor(() => expect(toastSuccess).toHaveBeenCalledWith("Renamed to Acme Labs."));
    // The generated mutation invalidates a prefix of the membership list's
    // key (the one cache entry the switcher and the org routes share), so the
    // switcher reads the new name.
    const coversMyOrgs = (key: readonly unknown[] | undefined) =>
      !!key && key.every((part, i) => JSON.stringify(part) === JSON.stringify(orgKeys.mine[i]));
    await waitFor(() => expect(invalidate.mock.calls.some(([filters]) => coversMyOrgs(filters?.queryKey))).toBe(true));
    expect(screen.queryByTestId("org-name-form")).toBeNull();
  });

  it("an admin may rename too", async () => {
    const { calls } = setup("admin");
    await userEvent.click(screen.getByTestId("org-name-rename"));
    const input = screen.getByRole("textbox", { name: "Organization name" });
    await userEvent.clear(input);
    await userEvent.type(input, "Team");
    await userEvent.click(screen.getByTestId("org-name-save"));
    await waitFor(() => expect(calls.update).toHaveBeenCalledWith(expect.objectContaining({ orgId: ORG, name: "Team" })));
  });

  it("the current name sends nothing", async () => {
    const { calls } = setup("owner");
    await userEvent.click(screen.getByTestId("org-name-rename"));
    await userEvent.type(screen.getByRole("textbox", { name: "Organization name" }), " {Enter}");
    expect(screen.queryByTestId("org-name-form")).toBeNull();
    expect(calls.update).not.toHaveBeenCalled();
  });

  it("a name too long never leaves the browser", async () => {
    const { calls } = setup("owner");
    await userEvent.click(screen.getByTestId("org-name-rename"));
    const input = screen.getByRole("textbox", { name: "Organization name" });
    await userEvent.clear(input);
    await userEvent.click(input);
    await userEvent.paste("a".repeat(81));
    expect(screen.getByTestId("org-name-error")).toHaveTextContent("Use 1 to 80 characters.");
    expect(screen.getByTestId("org-name-save")).toBeDisabled();
    await userEvent.type(input, "{Enter}");
    expect(calls.update).not.toHaveBeenCalled();
  });

  it("shows the refusal's words, and keeps the field open", async () => {
    setup("admin", {
      "OrganizationService.UpdateOrganization": {
        error: new ConnectError("server prose", Code.PermissionDenied, { "x-forge-error-reason": "admin_required" }),
      },
    });
    await userEvent.click(screen.getByTestId("org-name-rename"));
    const input = screen.getByRole("textbox", { name: "Organization name" });
    await userEvent.clear(input);
    await userEvent.type(input, "Team{Enter}");
    expect(await screen.findByTestId("org-name-error")).toHaveTextContent("Only an admin or owner of this organization can rename it.");
    expect(screen.getByTestId("org-name-form")).toBeInTheDocument();
  });

  it("an older server leaves the original name and hides rename without retrying or invalidating reads", async () => {
    const update = vi.fn(() => {
      throw new ConnectError("unknown procedure", Code.Unimplemented);
    });
    const { queryClient, rerender, unmount } = setup("owner", { "OrganizationService.UpdateOrganization": update });
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");
    expect(update).not.toHaveBeenCalled();
    await userEvent.click(screen.getByTestId("org-name-rename"));
    const input = screen.getByRole("textbox", { name: "Organization name" });
    await userEvent.clear(input);
    await userEvent.type(input, "Team{Enter}");

    expect(await screen.findByRole("alert")).toHaveTextContent("Renaming organizations isn't available on this server yet.");
    expect(screen.getByTestId("org-name-value")).toHaveTextContent("Acme");
    expect(screen.queryByTestId("org-name-form")).toBeNull();
    expect(screen.queryByTestId("org-name-rename")).toBeNull();
    expect(screen.queryByText(/Try again/)).toBeNull();
    expect(toastSuccess).not.toHaveBeenCalled();
    expect(invalidate).not.toHaveBeenCalled();

    rerender(<OrganizationName org={{ ...org("owner") }} />);
    await userEvent.keyboard("{Enter}");
    expect(screen.queryByTestId("org-name-rename")).toBeNull();
    expect(update).toHaveBeenCalledTimes(1);

    // A fresh mount can rename even the same org on a newly supported server.
    unmount();
    const supported = setup("owner");
    await userEvent.click(screen.getByTestId("org-name-rename"));
    const freshInput = screen.getByRole("textbox", { name: "Organization name" });
    await userEvent.clear(freshInput);
    await userEvent.type(freshInput, "Team{Enter}");
    await waitFor(() => expect(toastSuccess).toHaveBeenCalledWith("Renamed to Team."));
    expect(supported.calls.update).toHaveBeenCalledTimes(1);
  });

  it("does not carry unsupported state into another organization", async () => {
    const { rerender } = setup("owner", {
      "OrganizationService.UpdateOrganization": { error: new ConnectError("unknown procedure", Code.Unimplemented) },
    });
    await userEvent.click(screen.getByTestId("org-name-rename"));
    await userEvent.type(screen.getByRole("textbox", { name: "Organization name" }), " Labs{Enter}");
    await screen.findByRole("alert");

    rerender(<OrganizationName org={{ ...org("owner"), id: "org-b", name: "Other" }} />);
    expect(screen.queryByRole("alert")).toBeNull();
    await userEvent.click(screen.getByTestId("org-name-rename"));
    expect(screen.getByRole("textbox", { name: "Organization name" })).toHaveValue("Other");
  });

  it("a temporary failure keeps editing and allows a user-requested retry", async () => {
    const update = vi.fn()
      .mockImplementationOnce(() => { throw new ConnectError("temporarily offline", Code.Unavailable); })
      .mockImplementation(() => ({ organization: { id: ORG, name: "Team" }, changed: true }));
    setup("owner", { "OrganizationService.UpdateOrganization": update });
    await userEvent.click(screen.getByTestId("org-name-rename"));
    const input = screen.getByRole("textbox", { name: "Organization name" });
    await userEvent.clear(input);
    await userEvent.type(input, "Team{Enter}");
    expect(await screen.findByTestId("org-name-error")).toHaveTextContent("Could not rename the organization. Try again.");
    expect(screen.getByTestId("org-name-form")).toBeInTheDocument();
    expect(input).toHaveValue("Team");
    expect(update).toHaveBeenCalledTimes(1);
    await userEvent.click(screen.getByTestId("org-name-save"));
    await waitFor(() => expect(toastSuccess).toHaveBeenCalledWith("Renamed to Team."));
    expect(update).toHaveBeenCalledTimes(2);
    expect(screen.getByTestId("org-name-rename")).toBeInTheDocument();
  });

  it("a member sees the name and no way to change it", () => {
    setup("member");
    expect(screen.getByTestId("org-name-value")).toHaveTextContent("Acme");
    expect(screen.queryByTestId("org-name-rename")).toBeNull();
    expect(screen.getByTestId("org-name")).toHaveTextContent("Only an admin or owner can rename it.");
  });
});
