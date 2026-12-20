// Copyright (c) 2026 Reliant Labs

/**
 * The Releases dashboard's compact client-releases line (ClientReleasesLine):
 * the shares on the live release, on older pages and turned away by the floor,
 * and nothing at all when no page sent a release or the read is missing.
 */

import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";

import type { ClientRelease, ReleaseSkew } from "@/services/controlPlane/observability/releaseSkewApi";

const state = { data: undefined as ReleaseSkew | undefined, error: null as unknown };
vi.mock("@/hooks/observability-queries", () => ({ useReleaseSkew: () => state }));

const { ClientReleasesLine } = await import("../ReleaseSkewChart");

const client = (over: Partial<ClientRelease>): ClientRelease => ({
  release: "v3", sessions: 1, requests: 100, share: 0, skewedRequests: 0, outdatedRequests: 0, mismatchRate: 0,
  firstSeenMs: 0, lastSeenMs: 0, live: false, releasesBehind: null, ...over,
});
const skew = (clients: ClientRelease[]): ReleaseSkew => ({
  envId: "env-prod", envName: "prod", liveRelease: "v3", liveSinceMs: 0, clients, backends: [],
  requests: 100, unattributedRequests: 0, mismatchRate: 0, truncated: false,
});

describe("ClientReleasesLine", () => {
  beforeEach(() => {
    state.data = undefined;
    state.error = null;
  });

  it("says how the traffic splits over live, older and turned-away pages", () => {
    state.data = skew([
      client({ release: "v3", share: 0.64, live: true, releasesBehind: 0 }),
      client({ release: "v2", share: 0.27, skewedRequests: 96, releasesBehind: 1 }),
      client({ release: "v1", share: 0.09, outdatedRequests: 100, releasesBehind: 2 }),
    ]);
    render(<ClientReleasesLine orgId="org-1" envId="env-prod" />);
    expect(screen.getByTestId("release-health-clients")).toHaveTextContent("Browsers · 64% on the live release · 27% on older pages · 9.0% turned away");
    expect(screen.getByTestId("client-release-mix")).toBeInTheDocument();
  });

  it("names only the live release when every page runs it", () => {
    state.data = skew([client({ release: "v3", share: 1, live: true, releasesBehind: 0 })]);
    render(<ClientReleasesLine orgId="org-1" envId="env-prod" />);
    expect(screen.getByTestId("release-health-clients")).toHaveTextContent(/^Browsers · 100% on the live release$/);
  });

  it("shows nothing when no page sent a release, or the read failed", () => {
    state.data = skew([]);
    const { container, rerender } = render(<ClientReleasesLine orgId="org-1" envId="env-prod" />);
    expect(container).toBeEmptyDOMElement();
    state.data = undefined;
    state.error = new Error("down");
    rerender(<ClientReleasesLine orgId="org-1" envId="env-prod" />);
    expect(container).toBeEmptyDOMElement();
  });
});
