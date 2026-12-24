// Copyright (c) 2026 Reliant Labs

/**
 * The managed service's status page, and the public summary behind it.
 *
 * Both belong to the control plane: its platform-api serves the summary at
 * `<CONTROL_PLANE_API_URL>/status/v1/summary.json` (public, `Access-Control-
 * Allow-Origin: *`, cached 60s), and the page (STATUS_PAGE_URL: Reliant
 * Cloud's is status.reliantlabs.io) renders the same document. Both are on
 * only where the runtime config names both CONTROL_PLANE_API_URL and
 * STATUS_PAGE_URL: a self-hosted app (no control plane) has nothing of
 * Reliant's hosting to report on, and STATUS_PAGE_URL defaults to unset, as
 * every hosted value in web_config.proto does, so the managed deployment
 * names it and a dev or preview document is off unless it says otherwise.
 *
 * The summary's origin is CONTROL_PLANE_API_URL's, which the runtime
 * Content-Security-Policy already allows in connect-src (vite-plugin-csp.ts
 * RUNTIME_ORIGIN_KEYS), in a browser tab and in the desktop app alike.
 */

import { loadConfig } from "@/lib/config_gen";
import { parseStatusSummary, type StatusSummary } from "@/lib/systemStatus";

import { CONTROL_PLANE_API_URL } from "./config";

export interface SystemStatusLinks {
  /** The human status page. */
  pageUrl: string;
  /** The public summary document (summary.json, contract version 1). */
  summaryUrl: string;
}

function httpUrl(value: string): URL | null {
  try {
    const url = new URL(value.trim());
    return url.protocol === "https:" || url.protocol === "http:" ? url : null;
  } catch {
    return null;
  }
}

/**
 * The status page and summary for a control plane at `controlPlaneApiUrl`
 * and a page at `statusPageUrl`, or null when either is unset or not an
 * http(s) URL. Pure, for tests; the app calls systemStatusLinks().
 */
export function resolveSystemStatusLinks(controlPlaneApiUrl: string, statusPageUrl: string): SystemStatusLinks | null {
  const controlPlane = httpUrl(controlPlaneApiUrl);
  const page = httpUrl(statusPageUrl);
  if (!controlPlane || !page) return null;
  const base = controlPlane.href.replace(/\/+$/, "");
  return { pageUrl: page.href, summaryUrl: `${base}/status/v1/summary.json` };
}

/** This deployment's status page and summary, or null when it has none. */
export function systemStatusLinks(): SystemStatusLinks | null {
  try {
    return resolveSystemStatusLinks(CONTROL_PLANE_API_URL, loadConfig().STATUS_PAGE_URL);
  } catch {
    // A document that does not validate stops the app at boot (configReady).
    return null;
  }
}

/** How long one read of the summary may take before it is abandoned. */
const FETCH_TIMEOUT_MS = 10_000;

/**
 * Reads the summary at `summaryUrl`: null for an answer that is not a summary,
 * a rejection for a failed request. No credentials and no custom headers, so
 * the request is a simple CORS GET with no preflight, and it never carries
 * the session anywhere.
 */
export async function fetchStatusSummary(summaryUrl: string): Promise<StatusSummary | null> {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), FETCH_TIMEOUT_MS);
  try {
    const res = await fetch(summaryUrl, { credentials: "omit", signal: controller.signal });
    if (!res.ok) return null;
    return parseStatusSummary(await res.json());
  } finally {
    clearTimeout(timer);
  }
}

/** Opens the status page outside the app (a new tab; the desktop app hands it to the system browser). */
export function openStatusPage(pageUrl: string): void {
  window.open(pageUrl, "_blank", "noopener,noreferrer");
}
