// Copyright (c) 2025 Reliant Labs

/**
 * Which client and which builds one trace ran on, from its spans: the browser
 * spans' resource names the client (the platform-derived user_agent.*, os.*,
 * reliant.device.type and the page's app.desktop.*) and the frontend build;
 * every other span names a backend build. The same split ListTraces makes
 * server-side (TraceSummary.client/frontendVersion/backendBuilds), for a trace
 * opened on its own.
 */

import { NO_CLIENT, type ClientInfo, type DeviceType, type ServiceBuild } from "@/services/controlPlane/observability/client";
import type { Span } from "@/services/controlPlane/observability/types";

import { isBrowserSpan } from "./traceTitle";

export interface TraceBuilds {
  client: ClientInfo;
  /** The browser's service and its build id (service.version). */
  frontendService: string;
  frontendVersion: string;
  backendBuilds: ServiceBuild[];
}

const DEVICE_TYPES = new Set<string>(["desktop", "mobile", "tablet", "bot"]);

/**
 * The reliant release a server's binary was built as, beside service.version
 * (which the platform may set to the train that deployed it): reliant's
 * internal/telemetry AttrReleaseVersion.
 */
export const RELEASE_VERSION_KEY = "reliant.release.version";

export function traceBuildsOf(spans: readonly Pick<Span, "resource" | "service">[]): TraceBuilds {
  let client: ClientInfo = NO_CLIENT;
  let frontendVersion = "";
  let frontendService = "";
  const backends = new Map<string, ServiceBuild>();
  for (const span of spans) {
    const r = span.resource;
    const version = r["service.version"] ?? "";
    if (isBrowserSpan(span)) {
      if (!frontendVersion && version) {
        frontendVersion = version;
        frontendService = span.service || r["service.name"] || "";
      }
      if (client === NO_CLIENT && (r["user_agent.name"] || r["app.desktop.version"])) {
        const device = r["reliant.device.type"] ?? "";
        client = {
          ...NO_CLIENT,
          browserName: r["user_agent.name"] ?? "",
          browserVersion: r["user_agent.version"] ?? "",
          osName: r["os.name"] ?? "",
          osVersion: r["os.version"] ?? "",
          deviceType: (DEVICE_TYPES.has(device) ? device : "") as DeviceType,
          chromiumVersion: r["reliant.chromium.version"] ?? "",
          desktopVersion: r["app.desktop.version"] ?? "",
          electronVersion: r["user_agent.name"] === "Electron" ? (r["user_agent.version"] ?? "") : (r["app.desktop.electron.version"] ?? ""),
        };
      }
    } else if (version) {
      const service = span.service || r["service.name"] || "";
      const release = r[RELEASE_VERSION_KEY] ?? "";
      const build: ServiceBuild = release && release !== version ? { service, version, release } : { service, version };
      backends.set(`${service}\u0000${version}\u0000${build.release ?? ""}`, build);
    }
  }
  const backendBuilds = [...backends.values()].sort(
    (a, b) => a.service.localeCompare(b.service) || a.version.localeCompare(b.version) || (a.release ?? "").localeCompare(b.release ?? "")
  );
  return { client, frontendService, frontendVersion, backendBuilds };
}
