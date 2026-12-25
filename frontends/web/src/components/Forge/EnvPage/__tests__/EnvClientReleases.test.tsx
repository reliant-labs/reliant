// Copyright (c) 2026 Reliant Labs

/**
 * The environment Overview's Live client releases card: one row per release
 * the browsers run, each with its standing against the live release; the
 * services' release in force and any service still on another; and the
 * honest states — loading, a control plane without the read, a window where
 * pages sent no release, a failed read.
 */

import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";

import type { ClientRelease, ReleaseSkew } from "@/services/controlPlane/observability/releaseSkewApi";

vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => vi.fn(),
}));

const state = {
  data: undefined as ReleaseSkew | undefined,
  error: null as unknown,
  isFetching: false,
  refetch: vi.fn(),
};
const reads = vi.fn();
vi.mock("@/hooks/observability-queries", () => ({
  useObservabilityOrg: () => ({ orgId: "org-1", isLoading: false, error: null }),
  useReleaseSkew: (...args: unknown[]) => {
    reads(...args);
    return state;
  },
}));

const { EnvClientReleases } = await import("../EnvClientReleases");
const { ClientReleasesLine, ReleaseSkewChart } = await import("../../Observability/ReleaseSkewChart");

const client = (over: Partial<ClientRelease>): ClientRelease => ({
  release: "v3",
  sessions: 0,
  requests: 0,
  share: 0,
  skewedRequests: 0,
  outdatedRequests: 0,
  mismatchRate: 0,
  firstSeenMs: Date.now() - 3_600_000,
  lastSeenMs: Date.now() - 60_000,
  live: false,
  releasesBehind: null,
  ...over,
});

const skew = (over: Partial<ReleaseSkew> = {}): ReleaseSkew => ({
  envId: "env-prod",
  envName: "prod",
  liveRelease: "v3",
  liveSinceMs: Date.now() - 7_200_000,
  clients: [
    client({ release: "v3", sessions: 40, requests: 860, share: 0.86, live: true, releasesBehind: 0 }),
    client({ release: "v2", sessions: 4, requests: 120, share: 0.12, skewedRequests: 108, mismatchRate: 0.9, releasesBehind: 1 }),
    client({ release: "v1", sessions: 1, requests: 20, share: 0.02, outdatedRequests: 20, mismatchRate: 1, releasesBehind: 2 }),
  ],
  backends: [
    { service: "api", release: "v3", requests: 900, lastSeenMs: Date.now() },
    { service: "web", release: "v3", requests: 100, lastSeenMs: Date.now() },
    { service: "worker", release: "v2", requests: 10, lastSeenMs: Date.now() },
  ],
  requests: 1040,
  unattributedRequests: 40,
  mismatchRate: 0.128,
  truncated: false,
  ...over,
});

const releaseHref = (version: string) => `/forge/p/shop/releases/${version}?env=prod`;
const renderCard = () => render(<EnvClientReleases env={{ id: "env-prod", name: "prod" }} releaseHref={releaseHref} />);

describe("EnvClientReleases", () => {
  beforeEach(() => {
    state.data = undefined;
    state.error = null;
    reads.mockClear();
  });

  it("reads the last hour of this environment", () => {
    renderCard();
    expect(reads).toHaveBeenCalledWith("org-1", undefined, "env-prod", 3_600_000);
    expect(screen.getByTestId("env-client-releases-loading")).toBeInTheDocument();
  });

  it("lists each release with its standing, and the sessions still behind", () => {
    state.data = skew();
    renderCard();
    expect(screen.getByTestId("env-client-releases-summary")).toHaveTextContent("5 of 45 sessions still run an older release · 13% of requests mismatched");
    const rows = screen.getAllByTestId("env-client-release-row");
    expect(rows.map((r) => [r.dataset.release, r.dataset.standing])).toEqual([
      ["v3", "live"],
      ["v2", "behind"],
      ["v1", "outdated"],
    ]);
    expect(within(rows[1]!).getByText("1 release behind")).toBeInTheDocument();
    expect(within(rows[1]!).getByText("90%")).toBeInTheDocument();
    expect(within(rows[2]!).getByText("turned away (older than the floor)")).toBeInTheDocument();
    expect(within(rows[0]!).getByRole("link", { name: "v3" })).toHaveAttribute("href", "/forge/p/shop/releases/v3?env=prod");
    expect(screen.getByTestId("client-release-mix")).toHaveAttribute("aria-label", expect.stringContaining("v2 12% (1 release behind)"));
  });

  it("names the release in force and a service still on another", () => {
    state.data = skew();
    renderCard();
    expect(screen.getByTestId("env-client-releases-backend")).toHaveTextContent("Services answer with v3; worker still on v2.");
    expect(screen.getByTestId("env-client-releases-floor")).toHaveTextContent("skew.min_client_release");
  });

  it("does not link a release the ledger never promoted here", () => {
    state.data = skew({ clients: [client({ release: "dev-build", sessions: 2, requests: 10, share: 1, skewedRequests: 10, mismatchRate: 1 })] });
    renderCard();
    const row = screen.getByTestId("env-client-release-row");
    expect(row.dataset.standing).toBe("unknown");
    expect(within(row).queryByRole("link")).toBeNull();
    expect(within(row).getByText("not promoted here")).toBeInTheDocument();
    expect(screen.getByTestId("env-client-releases-summary")).toHaveTextContent("2 sessions run releases not promoted here");
    expect(screen.getByTestId("env-client-releases-summary")).not.toHaveTextContent("older release");
  });

  it("says all sessions are live when none is behind", () => {
    state.data = skew({ clients: [client({ release: "v3", sessions: 12, requests: 300, share: 1, live: true, releasesBehind: 0 })], mismatchRate: 0 });
    renderCard();
    expect(screen.getByTestId("env-client-releases-summary")).toHaveTextContent("All 12 sessions run the live release · 0% of requests mismatched");
  });

  it("says when pages send no release, rather than that nobody is behind", () => {
    state.data = skew({ clients: [], unattributedRequests: 300 });
    renderCard();
    expect(screen.getByTestId("env-client-releases-empty")).toHaveTextContent("No page told prod's services which release it was loaded from");
    expect(screen.queryByTestId("env-client-release-row")).toBeNull();
  });

  it("says when nothing called the services at all", () => {
    state.data = skew({ clients: [], unattributedRequests: 0, requests: 0 });
    renderCard();
    expect(screen.getByTestId("env-client-releases-empty")).toHaveTextContent("No browser called prod's services in the last hour.");
  });

  it("explains a control plane without the read instead of failing", () => {
    state.error = new ConnectError("unimplemented", Code.Unimplemented);
    renderCard();
    expect(screen.getByTestId("env-client-releases-not-available")).toBeInTheDocument();
  });

  it("does not invent older traffic when client rows are truncated", () => {
    state.data = skew({ clients: [client({ release: "v3", live: true, share: 0.6, requests: 60, releasesBehind: 0 })], truncated: true });
    render(<><ClientReleasesLine orgId="org-1" envId="env-prod" /><ReleaseSkewChart orgId="org-1" envId="env-prod" /></>);
    expect(screen.getByTestId("release-health-clients")).toHaveTextContent("60% on the live release · release mix incomplete");
    expect(screen.getByTestId("obs-release-skew")).toHaveTextContent("release mix incomplete");
    expect(screen.queryByText(/older pages/)).toBeNull();
  });

  it("separates never-promoted releases from known older pages in both summaries", () => {
    state.data = skew({ clients: [
      client({ release: "v3", live: true, share: 0.6, requests: 60, releasesBehind: 0 }),
      client({ release: "v2", share: 0.1, requests: 10, releasesBehind: 1 }),
      client({ release: "dev-build", share: 0.3, requests: 30 }),
    ] });
    render(<><ClientReleasesLine orgId="org-1" envId="env-prod" /><ReleaseSkewChart orgId="org-1" envId="env-prod" /></>);
    expect(screen.getByTestId("release-health-clients")).toHaveTextContent("60% on the live release · 10% on older pages · 30% not promoted here");
    expect(screen.getByTestId("obs-release-skew")).toHaveTextContent("10% of requests from older pages");
  });

  it("shows a failed read with a retry", () => {
    state.error = new ConnectError("down", Code.Unavailable);
    renderCard();
    expect(screen.getByTestId("obs-error-unavailable")).toBeInTheDocument();
  });
});
