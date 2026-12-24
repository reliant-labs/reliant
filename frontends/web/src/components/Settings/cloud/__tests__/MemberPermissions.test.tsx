import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { useActiveOrgStore } from "@/store/activeOrgStore";

// MEMBER PERMISSIONS. Who in the org may deploy, manage secrets, manage
// domains — and who may change that.
//
// The clip is the property worth pinning at this layer: a member may grant
// only what they themselves hold. The server enforces it regardless, so what
// these tests check is that the UI does not OFFER an edit it knows will be
// refused, which is the difference between a disabled checkbox and a confusing
// round trip. The wire (what UpdateOrgMemberGrants carries) is pinned in
// MemberPermissions.wire.test.tsx.

const listMemberPermissions = vi.fn();
const updateMemberPermissions = vi.fn();

vi.mock("../../../../services/controlPlane/memberPermissions", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../../../services/controlPlane/memberPermissions")>()),
  listMemberPermissions: (orgId: string) => listMemberPermissions(orgId),
  updateMemberPermissions: (userId: string, scopes: string[], orgId: string, environmentGrants: unknown[]) =>
    updateMemberPermissions(userId, scopes, orgId, environmentGrants),
}));

import { MemberPermissions } from "../MemberPermissions";

const ADMIN_SET = [
  "deploy:read",
  "deploy:write",
  "secret:read",
  "secret:write",
  "domain:read",
  "domain:write",
  "cluster:manage",
  "token:read",
  "token:write",
  "identity:read",
  "identity:manage",
  "db:query",
  "obs:write",
  "billing:read",
  "deploy:config:read",
  "storage:read",
  "vuln:read",
  "tests:read",
  "changes:read",
  "changes:write",
  "changes:launch",
  "events:read",
];

function roster(grantable: string[] = ADMIN_SET) {
  return {
    members: [
      { userId: "u-admin", email: "admin@example.test", role: "admin", scopes: ADMIN_SET, environmentGrants: [] },
      { userId: "u-dev", email: "dev@example.test", role: "member", scopes: ["deploy:read"], environmentGrants: [] },
    ],
    grantable,
    environments: [],
    environmentScopes: [],
  };
}

/** Open the individual permissions of the member shown. */
const showIndividual = () => fireEvent.click(screen.getByRole("button", { name: /Show individual permissions/ }));
const box = (name: string) => screen.getByRole("checkbox", { name });

describe("MemberPermissions", () => {
  beforeEach(() => {
    useActiveOrgStore.setState({ userId: "alice", chosenId: "org-a", effectiveId: "org-a" });
    listMemberPermissions.mockReset().mockResolvedValue(roster());
    updateMemberPermissions.mockReset().mockImplementation(
      (userId: string, scopes: string[]) =>
        Promise.resolve({ userId, email: "dev@example.test", role: "member", scopes, environmentGrants: [] })
    );
  });

  it("shows and copies the current organization ID, including after an org switch", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
    try {
      render(<MemberPermissions />);
      expect(screen.getByText("org-a")).toBeInTheDocument();
      fireEvent.click(screen.getByRole("button", { name: "Copy organization ID" }));
      await screen.findByText("Copied");
      expect(writeText).toHaveBeenLastCalledWith("org-a");
      act(() => useActiveOrgStore.setState({ effectiveId: "org-b" }));
      expect(screen.queryByText("org-a")).toBeNull();
      expect(screen.getByText("org-b")).toBeInTheDocument();
      expect(screen.queryByText("Copied")).toBeNull();
      fireEvent.click(screen.getByRole("button", { name: "Copy organization ID" }));
      await screen.findByText("Copied");
      expect(writeText).toHaveBeenLastCalledWith("org-b");
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("keeps the ID available when clipboard access fails", async () => {
    vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText: vi.fn().mockRejectedValue(new Error("denied")) } });
    try {
      render(<MemberPermissions />);
      fireEvent.click(screen.getByRole("button", { name: "Copy organization ID" }));
      expect(await screen.findByRole("status")).toHaveTextContent("Select the ID above to copy it manually");
      expect(screen.getByText("org-a")).toBeInTheDocument();
      expect(screen.queryByText("Copied")).toBeNull();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("ignores an old org roster even after switching back to the same org", async () => {
    let finish!: (value: ReturnType<typeof roster>) => void;
    listMemberPermissions.mockImplementationOnce(() => new Promise((resolve) => { finish = resolve; }));
    render(<MemberPermissions />);
    await waitFor(() => expect(listMemberPermissions).toHaveBeenCalledTimes(1));
    const current = roster();
    current.members[1].email = "current@example.test";
    listMemberPermissions.mockResolvedValue(current);
    act(() => useActiveOrgStore.setState({ effectiveId: "org-b" }));
    await screen.findAllByText("current@example.test");
    act(() => useActiveOrgStore.setState({ effectiveId: "org-a" }));
    await waitFor(() => expect(listMemberPermissions).toHaveBeenCalledTimes(3));
    await screen.findAllByText("current@example.test");
    await act(async () => finish(roster()));
    expect(screen.queryByText("dev@example.test")).toBeNull();
    expect(screen.getAllByText("current@example.test").length).toBeGreaterThan(0);
  });

  it.each(["resolve", "reject"])("ignores a previous org edit %s without overwriting the new roster", async (outcome) => {
    let finish!: (value: unknown) => void;
    let fail!: (error: Error) => void;
    updateMemberPermissions.mockImplementationOnce(() => new Promise((resolve, reject) => { finish = resolve; fail = reject; }));
    render(<MemberPermissions />);
    await screen.findAllByText("dev@example.test");
    showIndividual();
    fireEvent.click(box("dev@example.test deploy:write"));
    const current = roster();
    current.members[1].scopes = ["deploy:read", "secret:read"];
    listMemberPermissions.mockResolvedValue(current);
    act(() => useActiveOrgStore.setState({ effectiveId: "org-b" }));
    await screen.findAllByText("dev@example.test");
    showIndividual();
    await waitFor(() => expect(box("dev@example.test secret:read")).toBeChecked());
    await act(async () => {
      if (outcome === "resolve") finish({ scopes: ["deploy:write"] });
      else fail(new ConnectError("old org refused", Code.PermissionDenied));
    });
    expect(box("dev@example.test secret:read")).toBeChecked();
    expect(box("dev@example.test deploy:write")).not.toBeChecked();
    expect(screen.queryByText(/could not update/i)).toBeNull();
  });

  it.each(["resolve", "reject"])("ignores an older same-org edit %s after a newer edit", async (outcome) => {
    let finish!: (value: unknown) => void;
    let fail!: (error: Error) => void;
    updateMemberPermissions.mockImplementationOnce(() => new Promise((resolve, reject) => { finish = resolve; fail = reject; }));
    render(<MemberPermissions />);
    await screen.findAllByText("dev@example.test");
    showIndividual();
    fireEvent.click(box("dev@example.test deploy:write"));
    fireEvent.click(box("dev@example.test secret:read"));
    await waitFor(() => expect(updateMemberPermissions).toHaveBeenCalledTimes(2));
    expect(updateMemberPermissions.mock.calls[1][2]).toBe("org-a");
    // Both accepted is read back from the list (MemberPermissions.refusal.test.tsx).
    const held = roster();
    held.members[1].scopes = ["deploy:read", "deploy:write", "secret:read"];
    listMemberPermissions.mockResolvedValue(held);
    await act(async () => {
      if (outcome === "resolve") finish({ scopes: ["deploy:read", "deploy:write"] });
      else fail(new ConnectError("old edit refused", Code.PermissionDenied));
    });
    expect(box("dev@example.test secret:read")).toBeChecked();
    expect(box("dev@example.test deploy:write")).toBeChecked();
    expect(screen.queryByText(/could not update/i)).toBeNull();
  });

  it("lists every member, including one holding almost nothing, each with a summary", async () => {
    render(<MemberPermissions />);
    const nav = await screen.findByRole("navigation", { name: "Members" });
    expect(within(nav).getByTestId("permissions-row-u-dev")).toHaveTextContent("dev@example.test");
    expect(within(nav).getByTestId("permissions-row-u-dev")).toHaveTextContent("Member · Custom");
    expect(within(nav).getByTestId("permissions-row-u-admin")).toHaveTextContent("admin@example.test");
    // The member whose grants are edited here is shown first, not the admin.
    expect(screen.getByTestId("permissions-member-u-dev")).toBeInTheDocument();
  });

  it("switches the person shown, and reports the choice to whoever keeps it", async () => {
    const onSelect = vi.fn();
    const { rerender } = render(<MemberPermissions onSelect={onSelect} />);
    fireEvent.click(await screen.findByTestId("permissions-row-u-admin"));
    expect(onSelect).toHaveBeenCalledWith("u-admin");
    expect(screen.getByTestId("permissions-member-u-admin")).toBeInTheDocument();
    // A selection the caller holds (the URL) wins, and an unknown one falls back.
    rerender(<MemberPermissions onSelect={onSelect} selectedUserId="u-dev" />);
    expect(screen.getByTestId("permissions-member-u-dev")).toBeInTheDocument();
    rerender(<MemberPermissions onSelect={onSelect} selectedUserId="u-gone" />);
    expect(screen.getByTestId("permissions-member-u-dev")).toBeInTheDocument();
  });

  it("grants a permission by sending the member's complete new set", async () => {
    // The request replaces the whole set, so granting deploy:write must send
    // the existing deploy:read alongside it — sending only the new one would
    // silently revoke everything else.
    render(<MemberPermissions />);
    await screen.findAllByText("dev@example.test");
    showIndividual();

    fireEvent.click(box("dev@example.test deploy:write"));

    await waitFor(() => expect(updateMemberPermissions).toHaveBeenCalledTimes(1));
    const [userId, scopes, orgId] = updateMemberPermissions.mock.calls[0];
    expect(orgId).toBe("org-a");
    expect(listMemberPermissions).toHaveBeenCalledWith("org-a");
    expect(userId).toBe("u-dev");
    expect(scopes).toContain("deploy:write");
    expect(scopes).toContain("deploy:read");
  });

  it("offers the identity grants, which an admin hands out explicitly", async () => {
    // identity:manage is a per-org grant (control-plane orggrants.OrgScopes)
    // that deploy:write does not imply; without a box here no admin could
    // give it to a member.
    render(<MemberPermissions />);
    await screen.findAllByText("dev@example.test");
    showIndividual();

    fireEvent.click(box("dev@example.test identity:manage"));

    await waitFor(() => expect(updateMemberPermissions).toHaveBeenCalledTimes(1));
    const [, scopes] = updateMemberPermissions.mock.calls[0];
    expect(scopes).toEqual(expect.arrayContaining(["deploy:read", "identity:manage"]));
  });

  it("offers vuln:read, tests:read and changes:*, and grants vuln:read on its own", async () => {
    // Per-org grants (control-plane orggrants.OrgScopes) that deploy:read does
    // not imply: without a box an admin could not give a member vuln:read, and
    // the member's deploy:read would not show findings. tests:write is every
    // member's (forge's member class), so a grant of it would be inert: not
    // offered.
    render(<MemberPermissions />);
    await screen.findAllByText("dev@example.test");
    showIndividual();

    for (const scope of ["vuln:read", "tests:read", "changes:read", "changes:write", "changes:launch"]) {
      expect(box(`dev@example.test ${scope}`)).not.toBeChecked();
    }
    expect(screen.queryByRole("checkbox", { name: "dev@example.test tests:write" })).toBeNull();
    fireEvent.click(box("dev@example.test vuln:read"));

    await waitFor(() => expect(updateMemberPermissions).toHaveBeenCalledTimes(1));
    const [userId, scopes] = updateMemberPermissions.mock.calls[0];
    expect(userId).toBe("u-dev");
    expect([...scopes].sort()).toEqual(["deploy:read", "vuln:read"]);
  });

  it("revokes by omitting the permission from the set", async () => {
    render(<MemberPermissions />);
    await screen.findAllByText("dev@example.test");
    showIndividual();

    fireEvent.click(box("dev@example.test deploy:read"));

    await waitFor(() => expect(updateMemberPermissions).toHaveBeenCalledTimes(1));
    const [, scopes] = updateMemberPermissions.mock.calls[0];
    expect(scopes).not.toContain("deploy:read");
  });

  it("disables what the caller cannot grant", async () => {
    // A member holding token:write but not secret:write may administer
    // permissions and still not hand out secret:write. Offering it would be
    // offering a refusal.
    listMemberPermissions.mockResolvedValue(
      roster(["deploy:read", "deploy:write", "token:read", "token:write"])
    );
    render(<MemberPermissions />);
    await screen.findAllByText("dev@example.test");
    showIndividual();

    expect(box("dev@example.test secret:write")).toBeDisabled();
    expect(box("dev@example.test deploy:write")).not.toBeDisabled();
  });

  it("explains itself when the caller cannot administer permissions at all", async () => {
    listMemberPermissions.mockResolvedValue(roster(["deploy:read"]));
    render(<MemberPermissions />);
    await screen.findAllByText(/dev@example.test/);
    expect(screen.getByText(/only.*view/i)).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Org-wide level for dev@example.test" })).toBeDisabled();
  });

  it("surfaces a failed edit instead of showing the change as applied", async () => {
    updateMemberPermissions.mockRejectedValue(new ConnectError("permission denied", Code.PermissionDenied));
    render(<MemberPermissions />);
    await screen.findAllByText("dev@example.test");
    showIndividual();

    fireEvent.click(box("dev@example.test deploy:write"));

    expect(await screen.findByText(/could not update/i)).toBeInTheDocument();
    // And the checkbox must not be left looking ticked.
    await waitFor(() => expect(box("dev@example.test deploy:write")).not.toBeChecked());
  });

  it("keeps a scope this page does not know, and says so", async () => {
    const r = roster();
    r.members[1].scopes = ["deploy:read", "future:thing"];
    listMemberPermissions.mockResolvedValue(r);
    render(<MemberPermissions />);
    await screen.findAllByText("dev@example.test");
    showIndividual();
    expect(screen.getByTestId("permissions-unknown")).toHaveTextContent("future:thing");

    fireEvent.click(box("dev@example.test vuln:read"));

    await waitFor(() => expect(updateMemberPermissions).toHaveBeenCalledTimes(1));
    expect([...updateMemberPermissions.mock.calls[0][1]].sort()).toEqual(["deploy:read", "future:thing", "vuln:read"]);
  });
});
