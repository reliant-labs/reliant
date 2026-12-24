/**
 * Settings › Members › Permissions: what a refused edit goes back to.
 *
 * Every save sends the member's COMPLETE set, and the box moves before the
 * server answers. So two quick edits A then B each carry what was on screen:
 * B's set already holds A. If a refusal restored "what was rendered before
 * this edit", B's refusal would put A back on screen even when the server
 * refused A too, and the next edit would send A again. A refusal therefore
 * returns to the last state the SERVER confirmed: the list's, or a successful
 * update's, recorded even when a later edit had already superseded it.
 *
 * Pinned, for each order the two answers can arrive in:
 *   - A and B refused: the listed state;
 *   - A accepted, B refused: A;
 *   - A refused, B accepted: B's answer;
 *   - both accepted: the order the server applied them in is unknowable, so
 *     the list is read again rather than guessed;
 *   - an answer for an org no longer shown changes nothing.
 */
import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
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

import { MemberPermissions } from "../MemberPermissions";

const ADMIN_SET = [
  "deploy:read", "deploy:write", "deploy:config:read", "secret:read", "secret:write",
  "domain:read", "domain:write", "db:query", "storage:read", "obs:write", "billing:read",
  "cluster:manage", "token:read", "token:write", "identity:read", "identity:manage",
  "vuln:read", "tests:read", "tests:write", "changes:write", "changes:launch",
];

function roster(devScopes: string[] = ["deploy:read"]) {
  return {
    members: [
      { userId: "u-admin", email: "admin@example.test", role: "admin", scopes: ADMIN_SET, environmentGrants: [] },
      { userId: "u-dev", email: "dev@example.test", role: "member", scopes: devScopes, environmentGrants: [] },
    ],
    grantable: ADMIN_SET,
    environments: [],
    environmentScopes: [],
  };
}

/** One update call the test answers when it chooses. */
interface Pending {
  scopes: string[];
  accept: () => Promise<void>;
  refuse: () => Promise<void>;
}

let pending: Pending[] = [];

// A clear refusal: an answer lost on the way is not one (MemberPermissions.lostAnswer.test.tsx).
const refusal = () => new ConnectError("your organization permissions do not include it", Code.PermissionDenied);

function answered(scopes: string[]) {
  return { userId: "u-dev", email: "dev@example.test", role: "member", scopes, environmentGrants: [] };
}

/** The member's org-wide box for one permission. */
async function box(scope: string): Promise<HTMLInputElement> {
  await screen.findAllByText("dev@example.test");
  // The individual boxes are folded away until shown; once open, it says Hide.
  const show = screen.queryByRole("button", { name: /Show individual permissions/ });
  if (show) fireEvent.click(show);
  return screen.getByRole("checkbox", { name: `dev@example.test ${scope}` }) as HTMLInputElement;
}

/** Two quick edits: A grants deploy:write, B grants secret:read. */
async function editTwice(): Promise<[Pending, Pending]> {
  fireEvent.click(await box("deploy:write"));
  fireEvent.click(await box("secret:read"));
  await waitFor(() => expect(pending).toHaveLength(2));
  // B carries A: the set sent is the whole of what was on screen.
  expect(pending[1].scopes).toEqual(["deploy:read", "deploy:write", "secret:read"]);
  return [pending[0], pending[1]];
}

async function expectShown(held: { deployWrite: boolean; secretRead: boolean }) {
  await waitFor(async () => {
    expect((await box("deploy:write")).checked).toBe(held.deployWrite);
    expect((await box("secret:read")).checked).toBe(held.secretRead);
  });
}

describe("MemberPermissions after a refused edit", () => {
  beforeEach(() => {
    pending = [];
    useActiveOrgStore.setState({ userId: "alice", chosenId: "org-a", effectiveId: "org-a" });
    listMemberPermissions.mockReset().mockResolvedValue(roster());
    updateMemberPermissions.mockReset().mockImplementation(
      (_userId: string, scopes: string[]) =>
        new Promise((resolve, reject) => {
          pending.push({
            scopes,
            accept: () => act(async () => resolve(answered(scopes))),
            refuse: () => act(async () => reject(refusal())),
          });
        }),
    );
  });

  it.each([
    ["A answers first", (a: Pending, b: Pending) => [a.refuse, b.refuse]],
    ["B answers first", (a: Pending, b: Pending) => [b.refuse, a.refuse]],
  ])("shows the listed state when both edits are refused (%s)", async (_order, answers) => {
    render(<MemberPermissions />);
    const [a, b] = await editTwice();

    for (const answer of answers(a, b)) await answer();

    await expectShown({ deployWrite: false, secretRead: false });
    expect(await screen.findByRole("alert")).toHaveTextContent("dev@example.test");
    expect(listMemberPermissions).toHaveBeenCalledTimes(1);
  });

  it.each([
    ["A answers first", (a: Pending, b: Pending) => [a.accept, b.refuse]],
    ["B answers first", (a: Pending, b: Pending) => [b.refuse, a.accept]],
  ])("shows A when A is accepted and B refused (%s)", async (_order, answers) => {
    render(<MemberPermissions />);
    const [a, b] = await editTwice();

    for (const answer of answers(a, b)) await answer();

    await expectShown({ deployWrite: true, secretRead: false });
    expect(listMemberPermissions).toHaveBeenCalledTimes(1);
  });

  it.each([
    ["A answers first", (a: Pending, b: Pending) => [a.refuse, b.accept]],
    ["B answers first", (a: Pending, b: Pending) => [b.accept, a.refuse]],
  ])("shows B's answer when A is refused and B accepted (%s)", async (_order, answers) => {
    render(<MemberPermissions />);
    const [a, b] = await editTwice();

    for (const answer of answers(a, b)) await answer();

    await expectShown({ deployWrite: true, secretRead: true });
    expect(listMemberPermissions).toHaveBeenCalledTimes(1);
  });

  it("reads the list again when two overlapping edits are both accepted", async () => {
    render(<MemberPermissions />);
    const [a, b] = await editTwice();
    // The server applied B before A, so it holds A's set: only a read can say.
    listMemberPermissions.mockResolvedValue(roster(["deploy:read", "deploy:write"]));

    await b.accept();
    await a.accept();

    await waitFor(() => expect(listMemberPermissions).toHaveBeenCalledTimes(2));
    await expectShown({ deployWrite: true, secretRead: false });
  });

  it.each(["before C settles", "after the fresh read"])(
    "reconciles a refused edit started during a pending read (%s)",
    async (readOrder) => {
      render(<MemberPermissions />);
      const [a, b] = await editTwice();
      let resolveOld!: (value: ReturnType<typeof roster>) => void;
      let resolveFresh!: (value: ReturnType<typeof roster>) => void;
      listMemberPermissions.mockImplementationOnce(() => new Promise((resolve) => { resolveOld = resolve; }));
      // Both succeed, but A was applied last on the server while B's answer
      // arrives last. The rendered B is not an authoritative starting point.
      await a.accept();
      await b.accept();
      await waitFor(() => expect(listMemberPermissions).toHaveBeenCalledTimes(2));
      fireEvent.click(await box("domain:read"));
      await waitFor(() => expect(pending).toHaveLength(3));
      const held = roster(["deploy:read", "deploy:write"]);
      if (readOrder === "before C settles") {
        await act(async () => resolveOld(held));
      }
      listMemberPermissions.mockImplementationOnce(() => new Promise((resolve) => { resolveFresh = resolve; }));

      await pending[2].refuse();

      await waitFor(() => expect(listMemberPermissions).toHaveBeenCalledTimes(3));
      await act(async () => resolveFresh(held));
      if (readOrder === "after the fresh read") {
        // Even an older, stale read arriving last must not overwrite this one.
        await act(async () => resolveOld(roster(pending[1].scopes)));
      }
      await expectShown({ deployWrite: true, secretRead: false });
      expect((await box("domain:read")).checked).toBe(false);
      fireEvent.click(await box("domain:read"));
      await waitFor(() => expect(pending).toHaveLength(4));
      expect(pending[3].scopes).toEqual(["deploy:read", "deploy:write", "domain:read"]);
      await pending[3].refuse();
      await expectShown({ deployWrite: true, secretRead: false });
    },
  );

  it("starts the next edit from the confirmed state, never from a refused one", async () => {
    render(<MemberPermissions />);
    const [a, b] = await editTwice();
    await a.refuse();
    await b.refuse();
    await expectShown({ deployWrite: false, secretRead: false });

    fireEvent.click(await box("domain:read"));

    await waitFor(() => expect(pending).toHaveLength(3));
    expect(pending[2].scopes).toEqual(["deploy:read", "domain:read"]);
  });

  it("ignores an answer for an org no longer shown", async () => {
    render(<MemberPermissions />);
    const [a, b] = await editTwice();
    act(() => useActiveOrgStore.setState({ effectiveId: "org-b" }));
    await waitFor(() => expect(listMemberPermissions).toHaveBeenLastCalledWith("org-b"));
    await expectShown({ deployWrite: false, secretRead: false });

    await a.accept();
    await b.refuse();

    await expectShown({ deployWrite: false, secretRead: false });
    expect(screen.queryByRole("alert")).toBeNull();
    expect(listMemberPermissions).toHaveBeenCalledTimes(2);
  });
});
