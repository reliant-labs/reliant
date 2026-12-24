// Copyright (c) 2026 Reliant Labs

/**
 * control-plane `ObservabilityService.GetReleaseSkew`: which releases the
 * browsers of one environment still run. The only file that knows its wire
 * shape.
 *
 * The server reads it from the release handshake forge's runtime and servers
 * exchange (`x-forge-release`): every request a forge service answers records
 * the release the page was loaded from, the release the service runs, and
 * whether they differ (skewed) or the page is older than the service's floor
 * (`skew.min_client_release`; refused, outdated). Requests are estimates from
 * sampled spans; sessions are the browser sessions those requests carried.
 *
 * A ClickHouse read: it takes a read slot (readSlots.ts).
 */

import type { Transport } from "@connectrpc/connect";
import type { MessageInitShape } from "@bufbuild/protobuf";
import {
  ObservabilityService,
  type GetReleaseSkewRequestSchema,
  type GetReleaseSkewResponse,
} from "@/gen/controlplane/services/observability/v1/observability_pb";

import { getControlPlaneClient } from "../client";
import { obsCall } from "./obsInterceptors";
import { msOf, relativeWindow, wireTimeRange } from "./api";

/** One release the browsers ran in the window. */
export interface ClientRelease {
  /** The release id the page was loaded from (a forge release version). */
  release: string;
  /** Distinct browser sessions seen on it; 0 when the frontend sends no session (browser telemetry off). */
  sessions: number;
  /** Requests from it, estimated. */
  requests: number;
  /** Its share (0..1) of the requests whose page named a release. */
  share: number;
  /** Requests a service running another release answered. */
  skewedRequests: number;
  /** Requests refused as older than the service's floor (client_outdated). */
  outdatedRequests: number;
  /** (skewed + outdated) / requests, 0..1. */
  mismatchRate: number;
  firstSeenMs: number;
  lastSeenMs: number;
  /** It is the environment's current release. */
  live: boolean;
  /** Releases the environment moved to since this one; null when the ledger never promoted it here. */
  releasesBehind: number | null;
}

/** One release one service answered with. */
export interface BackendRelease {
  service: string;
  release: string;
  requests: number;
  lastSeenMs: number;
}

export interface ReleaseSkew {
  envId: string;
  envName: string;
  /** The environment's current release; "" when the ledger records none. */
  liveRelease: string;
  liveSinceMs: number | null;
  /** Most recently seen first. */
  clients: ClientRelease[];
  /** By service, the release in force first. */
  backends: BackendRelease[];
  requests: number;
  /** Requests whose caller named no release (an older runtime, a script, another service). */
  unattributedRequests: number;
  /** (skewed + outdated) / the requests whose page named a release, 0..1. */
  mismatchRate: number;
  truncated: boolean;
}

export interface ReleaseSkewRequest {
  orgId: string;
  projectId?: string;
  envId: string;
  /** The trailing window read, relative to the server's clock. */
  lastMs: number;
}

export function releaseSkewRequest(req: ReleaseSkewRequest): MessageInitShape<typeof GetReleaseSkewRequestSchema> {
  return {
    scope: {
      orgId: req.orgId,
      projectId: req.projectId || undefined,
      envIds: [req.envId],
      timeRange: wireTimeRange(relativeWindow(req.lastMs)),
    },
  };
}

export async function getReleaseSkew(req: ReleaseSkewRequest, options: { signal?: AbortSignal } = {}, transport?: Transport): Promise<ReleaseSkew> {
  return toReleaseSkew(await getControlPlaneClient(ObservabilityService, transport).getReleaseSkew(releaseSkewRequest(req), obsCall(options)));
}

/** A rate the server computed, kept in [0, 1]. */
const unit = (v: number) => (Number.isFinite(v) ? Math.min(1, Math.max(0, v)) : 0);
const count = (v: number) => (Number.isFinite(v) && v > 0 ? v : 0);

export function toReleaseSkew(res: GetReleaseSkewResponse): ReleaseSkew {
  return {
    envId: res.envId,
    envName: res.envName,
    liveRelease: res.liveRelease,
    liveSinceMs: res.liveSince ? msOf(res.liveSince) : null,
    clients: res.clients.map((c) => ({
      release: c.release,
      sessions: Number(c.sessions),
      requests: count(c.requests),
      share: unit(c.share),
      skewedRequests: count(c.skewedRequests),
      outdatedRequests: count(c.outdatedRequests),
      mismatchRate: unit(c.mismatchRate),
      firstSeenMs: c.firstSeen ? msOf(c.firstSeen) : 0,
      lastSeenMs: c.lastSeen ? msOf(c.lastSeen) : 0,
      live: c.live,
      releasesBehind: c.releasesBehind ?? null,
    })),
    backends: res.backends.map((b) => ({ service: b.service, release: b.release, requests: count(b.requests), lastSeenMs: b.lastSeen ? msOf(b.lastSeen) : 0 })),
    requests: count(res.requests),
    unattributedRequests: count(res.unattributedRequests),
    mismatchRate: unit(res.mismatchRate),
    truncated: res.truncated,
  };
}
