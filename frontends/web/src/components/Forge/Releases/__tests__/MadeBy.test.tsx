// Copyright (c) 2026 Reliant Labs

/**
 * The commits' "Made by" column on a release page: what each reader's answer
 * looks like, and that a slow, refused or failed answer never costs the page
 * its commits or claims more than is known.
 */

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

import {
  ListChangeContributionsResponseSchema,
  TeamContributions,
  type ListChangeContributionsRequest,
} from "@/gen/reliant/v1/change_attribution_pb";
import type { ReleaseCommit } from "@/services/forge/releases";

import { RELEASES, createReleasesFixtureApi, type ReleasesFixtureApi } from "../__fixtures__/releaseFixtures";
import { renderDetail } from "./releasesTestUtils";

vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => vi.fn(),
}));

/** The org the reader is in; null: none. */
const reader = vi.hoisted(() => ({ org: { ready: true, orgId: "org-1" as string | null, error: null, retry: () => {} } }));
vi.mock("@/lib/orgScope", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/orgScope")>()),
  useOrgScope: () => reader.org,
}));

const V = RELEASES.map((release) => release.version);
const RPC = "reliant.v1.ChangeAttributionService/ListChangeContributions";
type Answer = MessageInitShape<typeof ListChangeContributionsResponseSchema>;

/** The fixture ledger, its comparison holding `subjects`. */
function ledger(subjects: string[], range: Partial<{ truncated: boolean; total: number }> = {}): ReleasesFixtureApi {
  const api = createReleasesFixtureApi();
  return {
    ...api,
    compareReleases: async (req) => {
      const comparison = await api.compareReleases(req);
      const commits: ReleaseCommit[] = subjects.map((subject, i) => ({ sha: String(i).padStart(12, "a"), subject, author: "maya" }));
      return { ...comparison, commits: { ...comparison.commits, state: "computed", reverts: false, commits, total: commits.length, truncated: false, ...range } };
    },
  };
}

/** Opens the release whose commits are `subjects`, answering who made them with `answer`. */
function open(subjects: string[], answer: (req: ListChangeContributionsRequest) => Answer | Promise<Answer>, range = {}) {
  const asked: ListChangeContributionsRequest[] = [];
  const handler = async (req: unknown) => {
    asked.push(req as ListChangeContributionsRequest);
    return create(ListChangeContributionsResponseSchema, await answer(req as ListChangeContributionsRequest));
  };
  const harness = renderDetail(ledger(subjects, range), V[1]!, { rpcs: { [RPC]: handler } });
  return { ...harness, asked };
}

const row = async (subject: string) => (await screen.findByText(subject)).closest("tr")!;
const INCLUDED = TeamContributions.INCLUDED;

afterEach(() => {
  vi.useRealTimers();
  reader.org.orgId = "org-1";
});

describe("Made by", () => {
  it("shows an owner their chat, with a link, the workflow, the models and the cost", async () => {
    const { asked } = open(["feat: checkout (#12)"], () => ({
      team: INCLUDED,
      contributions: [{ pullRequestNumber: 12, workflow: "fix-bug", models: ["claude-opus-5-5", "claude-haiku-4-5"], chatId: "chat-1", cost: { usdNanos: 4_100_000_000n } }],
    }));
    const commit = await row("feat: checkout (#12)");
    await waitFor(() => expect(commit).toHaveTextContent("Reliant · fix-bug workflow · claude-opus-5-5 +1 · $4.10"));
    expect(within(commit).getByRole("link", { name: "Reliant" }).getAttribute("href")).toMatch(/\/c\/chat-1$/);
    expect(asked).toHaveLength(1);
    expect(asked[0]!.repository).toBe("reliant-labs/control-plane");
    expect(asked[0]!.pullRequestNumbers).toEqual([12]);
    expect(asked[0]!.orgId).toBe("org-1");
    expect(screen.queryByTestId("release-made-by-note")).not.toBeInTheDocument();
  });

  it("shows a teammate no link and no cost, and a billing reader what the organization paid", async () => {
    open(["feat: one (#1)", "feat: two (#2)"], () => ({
      team: INCLUDED,
      contributions: [
        { pullRequestNumber: 1, workflow: "agent", models: ["claude-sonnet-5"] },
        { pullRequestNumber: 2, workflow: "agent", models: ["claude-sonnet-5"], cost: { usdNanos: 2_000_000_000n, orgPaidOnly: true } },
      ],
    }));
    const one = await row("feat: one (#1)");
    await waitFor(() => expect(one).toHaveTextContent("Reliant · agent workflow · claude-sonnet-5"));
    expect(one).not.toHaveTextContent("$");
    expect(within(one).queryByRole("link")).not.toBeInTheDocument();
    expect(await row("feat: two (#2)")).toHaveTextContent("$2.00, org-paid");
  });

  it("tells an owner which of their pull requests nobody else is shown", async () => {
    open(["feat: one (#1)"], () => ({ team: INCLUDED, contributions: [{ pullRequestNumber: 1, chatId: "c", cost: { callsWithoutPrice: 2n }, unconfirmed: true }] }));
    const one = await row("feat: one (#1)");
    await waitFor(() => expect(one).toHaveTextContent("only you see this"));
    expect(one).toHaveTextContent("cost unknown");
  });

  it("says Not recorded, and never that a person made it", async () => {
    open(["feat: one (#1)", "straight to main"], () => ({ team: INCLUDED }));
    await waitFor(async () => expect(await row("feat: one (#1)")).toHaveTextContent("Not recorded"));
    expect(await row("straight to main")).toHaveTextContent("Not recorded");
    expect(screen.getByTestId("release-commits")).not.toHaveTextContent(/human/i);
  });

  it("tells someone in no organization nothing about a team", async () => {
    reader.org.orgId = null;
    const { asked } = open(["feat: one (#1)"], () => ({ team: TeamContributions.NOT_REQUESTED }));
    await waitFor(async () => expect(await row("feat: one (#1)")).toHaveTextContent("Not recorded"));
    expect(screen.queryByTestId("release-made-by-note")).not.toBeInTheDocument();
    expect(asked[0]!.orgId).toBeUndefined();
  });

  it("passes on the server's reason even when the page knows no organization", async () => {
    reader.org.orgId = null;
    open(["feat: one (#1)"], () => ({ team: TeamContributions.NO_REPOSITORY_ACCESS }));
    expect(await screen.findByTestId("release-made-by-note")).toHaveTextContent("cannot access this repository");
    expect(await row("feat: one (#1)")).toHaveTextContent("Unknown");
  });

  it("shows the commits before the column answers, and with one that never does", async () => {
    let answer!: (value: Answer) => void;
    open(["feat: one (#1)"], () => new Promise<Answer>((resolve) => (answer = resolve)));
    const one = await row("feat: one (#1)");
    expect(screen.getByTestId("release-changes")).toHaveAttribute("data-state", "ready");
    expect(within(one).getByTestId("made-by-loading")).toBeInTheDocument();
    await waitFor(() => expect(answer).toBeDefined());
    await act(async () => answer({ team: INCLUDED, contributions: [{ pullRequestNumber: 1, workflow: "agent" }] }));
    await waitFor(() => expect(one).toHaveTextContent("Reliant · agent workflow"));
  });

  it.each([
    [TeamContributions.NO_REPOSITORY_ACCESS, "your GitHub account cannot access this repository"],
    [TeamContributions.GITHUB_NOT_CONNECTED, "connect GitHub in Settings"],
    [TeamContributions.CHECK_FAILED, "could not be checked with GitHub"],
  ])("without access (%s) shows the reader's own, says why, and calls the rest unknown", async (team, why) => {
    open(["feat: mine (#1)", "feat: theirs (#2)"], () => ({ team, contributions: [{ pullRequestNumber: 1, workflow: "agent", chatId: "c" }] }));
    expect(await screen.findByTestId("release-made-by-note")).toHaveTextContent(why);
    expect(await row("feat: mine (#1)")).toHaveTextContent("Reliant · agent workflow");
    const theirs = await row("feat: theirs (#2)");
    expect(theirs).toHaveTextContent("Unknown");
    expect(theirs).not.toHaveTextContent("Not recorded");
  });

  it("keeps the commits when the call fails, and tries again when asked", async () => {
    let fail = true;
    open(["feat: one (#1)"], () => {
      if (fail) throw new ConnectError("no", Code.PermissionDenied);
      return { team: INCLUDED, contributions: [{ pullRequestNumber: 1, workflow: "agent" }] };
    });
    const note = await screen.findByTestId("release-made-by-note");
    expect(note).toHaveTextContent("could not be read");
    expect(await row("feat: one (#1)")).toHaveTextContent("Unknown");
    fail = false;
    await userEvent.setup().click(within(note).getByRole("button", { name: "Try again" }));
    await waitFor(async () => expect(await row("feat: one (#1)")).toHaveTextContent("Reliant · agent workflow"));
  });

  it("leaves the column out for a server without the service, a range naming no pull request, and asks nothing for it", async () => {
    const older = open(["feat: one (#1)"], () => {
      throw new ConnectError("old server", Code.Unimplemented);
    });
    await row("feat: one (#1)");
    await waitFor(() => expect(screen.queryByRole("columnheader", { name: "Made by" })).not.toBeInTheDocument());
    expect(screen.queryByTestId("release-made-by-note")).not.toBeInTheDocument();
    older.unmount();

    const { asked } = open(["straight to main"], () => ({ team: INCLUDED }));
    await row("straight to main");
    expect(screen.queryByRole("columnheader", { name: "Made by" })).not.toBeInTheDocument();
    expect(asked).toHaveLength(0);
  });

  it("asks for a long range a hundred at a time, and answers a truncated one", async () => {
    const subjects = Array.from({ length: 230 }, (_, i) => `feat: change (#${i + 1})`);
    const { asked } = open(subjects, (req) => ({ team: INCLUDED, contributions: req.pullRequestNumbers.map((pullRequestNumber) => ({ pullRequestNumber, workflow: `w${pullRequestNumber}` })) }), {
      truncated: true,
      total: 0,
    });
    await waitFor(async () => expect(await row("feat: change (#230)")).toHaveTextContent("Reliant · w230 workflow"));
    expect(await row("feat: change (#1)")).toHaveTextContent("Reliant · w1 workflow");
    expect(asked.map((req) => req.pullRequestNumbers.length).sort()).toEqual([100, 100, 30]);
    expect(screen.getByTestId("release-commits-truncated")).toBeInTheDocument();
  });

  it("asks again within ten minutes, and stops showing what it no longer may", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    let allowed = true;
    const { asked } = open(["feat: one (#1)"], () => {
      if (!allowed) throw new ConnectError("no longer a member", Code.PermissionDenied);
      return { team: INCLUDED, contributions: [{ pullRequestNumber: 1, workflow: "agent" }] };
    });
    const one = await row("feat: one (#1)");
    await waitFor(() => expect(one).toHaveTextContent("Reliant · agent workflow"));
    allowed = false;
    await act(() => vi.advanceTimersByTimeAsync(10 * 60_000 + 1_000));
    await waitFor(() => expect(asked.length).toBeGreaterThan(1));
    await waitFor(() => expect(one).toHaveTextContent("Unknown"));
    expect(one).not.toHaveTextContent("Reliant ·");
  });
});
