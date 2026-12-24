/**
 * Settings › Members › Permissions: an edit whose answer never arrived.
 *
 * A dropped connection or a timeout says nothing about whether the server
 * applied the edit: it may have committed it and lost only the reply. So only
 * a clear refusal (the server said no) goes back to the confirmed set. Any
 * other failure marks the member unresolved, reads the list again and shows
 * what it says, and the page says the answer was lost, never that nothing
 * changed.
 *
 * Pinned:
 *   - lost answer, server applied it: the re-read shows the grant, and says so;
 *   - lost answer, server still executing: an old snapshot cannot settle it;
 *   - the re-read fails: the warning stays, through an edit to someone else,
 *     and a successful re-read still only reports observed permissions;
 *   - a clear refusal behaves as before: reverted, the server's words, no read;
 *   - the member is gone from the re-read: the page says so;
 *   - which codes are refusals and which are unknown outcomes.
 */
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";

import { useActiveOrgStore } from "@/store/activeOrgStore";

const listMemberPermissions = vi.fn();
const updateMemberPermissions = vi.fn();

vi.mock("@/services/controlPlane/memberPermissions", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/memberPermissions")>()),
  listMemberPermissions: (orgId: string) => listMemberPermissions(orgId),
  updateMemberPermissions: (userId: string, scopes: string[], orgId: string, environmentGrants: unknown[]) =>
    updateMemberPermissions(userId, scopes, orgId, environmentGrants),
}));

import { editOutcome } from "@/services/controlPlane/memberPermissions";
import { MemberPermissions } from "../MemberPermissions";

const ADMIN_SET = [
  "deploy:read", "deploy:write", "deploy:config:read", "secret:read", "secret:write",
  "domain:read", "domain:write", "db:query", "storage:read", "obs:write", "billing:read",
  "cluster:manage", "token:read", "token:write", "identity:read", "identity:manage",
  "vuln:read", "tests:read", "tests:write", "changes:write", "changes:launch",
];

type Row = { userId: string; email: string; role: string; scopes: string[]; environmentGrants: never[] };

function roster(devScopes: string[] | null = ["deploy:read"]) {
  const members: Row[] = [
    { userId: "u-admin", email: "admin@example.test", role: "admin", scopes: ADMIN_SET, environmentGrants: [] },
  ];
  if (devScopes) members.push({ userId: "u-dev", email: "dev@example.test", role: "member", scopes: devScopes, environmentGrants: [] });
  members.push({ userId: "u-ops", email: "ops@example.test", role: "member", scopes: ["deploy:read"], environmentGrants: [] });
  return { members, grantable: ADMIN_SET, environments: [], environmentScopes: [] };
}

const lost = (code: Code) => new ConnectError("the connection was lost", code);

/** One member's org-wide box, opening their individual permissions if folded. */
async function box(email: string, scope: string): Promise<HTMLInputElement> {
  await screen.findAllByText(email);
  const show = screen.queryByRole("button", { name: /Show individual permissions/ });
  if (show) fireEvent.click(show);
  return screen.getByRole("checkbox", { name: `${email} ${scope}` }) as HTMLInputElement;
}

async function selectMember(userId: string) {
  fireEvent.click(await screen.findByTestId(`permissions-row-${userId}`));
}

describe("MemberPermissions when an edit's answer is lost", () => {
  beforeEach(() => {
    useActiveOrgStore.setState({ userId: "alice", chosenId: "org-a", effectiveId: "org-a" });
    listMemberPermissions.mockReset().mockResolvedValue(roster());
    updateMemberPermissions.mockReset().mockImplementation((userId: string, scopes: string[]) =>
      Promise.resolve({ userId, email: `${userId}@example.test`, role: "member", scopes, environmentGrants: [] }),
    );
  });

  it("re-reads and shows the grant when the server applied it but the answer was lost", async () => {
    render(<MemberPermissions />);
    await box("dev@example.test", "deploy:write");
    updateMemberPermissions.mockRejectedValueOnce(lost(Code.Unavailable));
    listMemberPermissions.mockResolvedValue(roster(["deploy:read", "deploy:write"]));

    fireEvent.click(await box("dev@example.test", "deploy:write"));

    await waitFor(() => expect(listMemberPermissions).toHaveBeenCalledTimes(2));
    await waitFor(async () => expect((await box("dev@example.test", "deploy:write")).checked).toBe(true));
    const notice = await screen.findByTestId("permissions-notice-u-dev");
    expect(notice).toHaveTextContent(/answer .* was lost/);
    expect(notice).toHaveTextContent(/outcome is still unknown/);
    expect(notice).toHaveTextContent(/permissions observed in the latest read/);
    expect(notice).toHaveAttribute("role", "alert");
    expect(screen.getByRole("button", { name: /Check dev@example.test again/ })).toBeEnabled();
    expect(screen.queryByText(/Nothing was changed/)).toBeNull();
  });

  it("keeps the outcome unknown when an old snapshot precedes the timed-out update's commit", async () => {
    let server = roster();
    let commit!: () => void;
    const serverFinished = new Promise<void>((resolve) => { commit = resolve; });
    listMemberPermissions.mockImplementation(async () => server);
    render(<MemberPermissions />);
    await box("dev@example.test", "deploy:write");
    updateMemberPermissions.mockImplementationOnce((_userId: string, scopes: string[]) => {
      // The client times out independently of the remote operation finishing.
      void serverFinished.then(() => { server = roster(scopes); });
      return Promise.reject(lost(Code.DeadlineExceeded));
    });

    fireEvent.click(await box("dev@example.test", "deploy:write"));

    await waitFor(() => expect(listMemberPermissions).toHaveBeenCalledTimes(2));
    await waitFor(async () => expect((await box("dev@example.test", "deploy:write")).checked).toBe(false));
    const notice = await screen.findByTestId("permissions-notice-u-dev");
    expect(notice).toHaveTextContent(/answer .* was lost/);
    expect(notice).toHaveTextContent(/outcome is still unknown and it may still complete/);
    expect(notice).not.toHaveTextContent(/your change was (not )?saved/);
    expect(notice).toHaveAttribute("role", "alert");
    expect(screen.queryByText(/Nothing was changed/)).toBeNull();

    // The server grants access AFTER the successful read of the old set.
    commit();
    await serverFinished;
    fireEvent.click(screen.getByRole("button", { name: /Check dev@example.test again/ }));
    await waitFor(() => expect(listMemberPermissions).toHaveBeenCalledTimes(3));
    await waitFor(async () => expect((await box("dev@example.test", "deploy:write")).checked).toBe(true));
    expect(notice).toHaveTextContent(/permissions observed in the latest read/);
    expect(notice).toHaveTextContent(/outcome is still unknown/);
    expect(notice).not.toHaveTextContent(/your change was (not )?saved/);
    expect(notice).toHaveAttribute("role", "alert");
  });

  it("keeps the warning through a failed read, an edit to someone else, and a successful read", async () => {
    render(<MemberPermissions />);
    await box("dev@example.test", "deploy:write");
    updateMemberPermissions.mockRejectedValueOnce(new TypeError("Failed to fetch"));
    listMemberPermissions.mockRejectedValueOnce(lost(Code.Unavailable));

    fireEvent.click(await box("dev@example.test", "deploy:write"));

    const notice = await screen.findByTestId("permissions-notice-u-dev");
    await waitFor(() => expect(notice).toHaveTextContent(/reading them again failed/));

    await selectMember("u-ops");
    fireEvent.click(await box("ops@example.test", "secret:read"));
    await waitFor(() => expect(updateMemberPermissions).toHaveBeenCalledTimes(2));
    await waitFor(async () => expect((await box("ops@example.test", "secret:read")).checked).toBe(true));
    expect(screen.getByTestId("permissions-notice-u-dev")).toHaveTextContent(/reading them again failed/);

    // A successful read updates the observation, not the operation's outcome.
    listMemberPermissions.mockResolvedValue(roster(["deploy:read", "deploy:write"]));
    fireEvent.click(screen.getByRole("button", { name: /Check dev@example.test again/ }));
    await waitFor(() => expect(screen.getByTestId("permissions-notice-u-dev")).toHaveTextContent(/permissions observed in the latest read/));
    expect(notice).toHaveTextContent(/outcome is still unknown/);
    expect(notice).toHaveAttribute("role", "alert");
  });

  it("still reverts a clear refusal at once, in the server's words, without a re-read", async () => {
    render(<MemberPermissions />);
    await box("dev@example.test", "deploy:write");
    updateMemberPermissions.mockRejectedValueOnce(
      new ConnectError("environment_grants names an environment that is not in this organization", Code.InvalidArgument),
    );

    fireEvent.click(await box("dev@example.test", "deploy:write"));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Could not update dev@example.test's permissions: environment_grants names an environment that is not in this organization",
    );
    await waitFor(async () => expect((await box("dev@example.test", "deploy:write")).checked).toBe(false));
    expect(screen.queryByTestId("permissions-notice-u-dev")).toBeNull();
    expect(listMemberPermissions).toHaveBeenCalledTimes(1);
  });

  it("says so when the member is gone from the re-read", async () => {
    render(<MemberPermissions />);
    await box("dev@example.test", "deploy:write");
    updateMemberPermissions.mockRejectedValueOnce(lost(Code.Internal));
    listMemberPermissions.mockResolvedValue(roster(null));

    fireEvent.click(await box("dev@example.test", "deploy:write"));

    const notice = await screen.findByTestId("permissions-notice-u-dev");
    await waitFor(() => expect(notice).toHaveTextContent(/dev@example.test is no longer in this organization/));
    expect(notice).toHaveTextContent(/outcome is still unknown/);
    expect(notice).toHaveAttribute("role", "alert");
    expect(screen.getByRole("button", { name: /Check dev@example.test again/ })).toBeEnabled();
    expect(screen.queryByTestId("permissions-row-u-dev")).toBeNull();
  });
});

describe("editOutcome", () => {
  it.each([
    Code.PermissionDenied,
    Code.InvalidArgument,
    Code.FailedPrecondition,
    Code.NotFound,
    Code.Unauthenticated,
    Code.AlreadyExists,
    Code.OutOfRange,
    Code.Unimplemented,
  ])("reads code %s as a refusal", (code) => {
    expect(editOutcome(new ConnectError("no", code))).toBe("refused");
  });

  it.each([
    Code.Unavailable,
    Code.DeadlineExceeded,
    Code.Canceled,
    Code.Unknown,
    Code.Internal,
    Code.Aborted,
    Code.ResourceExhausted,
    Code.DataLoss,
  ])("reads code %s as an unknown outcome", (code) => {
    expect(editOutcome(new ConnectError("lost", code))).toBe("unknown");
  });

  it("reads a plain network error, or anything that is not a Connect error, as unknown", () => {
    expect(editOutcome(new TypeError("Failed to fetch"))).toBe("unknown");
    expect(editOutcome(new Error("socket hang up"))).toBe("unknown");
    expect(editOutcome("boom")).toBe("unknown");
  });

  it("reads a scope_missing refusal as a refusal", () => {
    const err = new ConnectError("no", Code.PermissionDenied, { "x-forge-error-reason": "scope_missing" });
    expect(editOutcome(err)).toBe("refused");
  });
});
