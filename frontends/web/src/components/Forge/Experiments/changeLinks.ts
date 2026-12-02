// Copyright (c) 2026 Reliant Labs

/**
 * Where a change's facts lead: its environment's page, the release running
 * there (whose changes.yaml declares it), the environment's hosted sites (the
 * page a visitor opens to see the change), the console page of a delivery
 * target, and the product events its success metric counts.
 *
 * Built by the routed pages from what the console already reads (the roster,
 * the environment's hosted status) and handed to the panels as plain data, so
 * a panel renders a fact as a link when there is somewhere to go and as text
 * when there is not (a test, an environment the platform does not run).
 *
 * A version links to its own page only when the change declares where its
 * versions render (changes.yaml preview_url, `versionPreviewUrl`); otherwise
 * the most the console can open is the site, where a visitor gets the
 * version they are assigned. A backend change declares no page at all.
 */

import { workloadOpenUrl, type ForgeHostedWorkload } from "@/services/forge/topology";

/** One hosted static site of the change's environment. */
export interface ChangeSite {
  name: string;
  /** Where a visitor opens it. */
  url: string;
  /** Its console page. */
  href?: string;
}

export interface ChangeLinks {
  /** The environment's console page. */
  envHref?: string;
  /** The release bound in the environment now, and its page. */
  release?: { version: string; href: string };
  /** The environment's hosted sites, by name. */
  sites?: ChangeSite[];
  /** The console page of a delivery target's site, by its name. */
  siteHref?: (name: string) => string;
  /** The product events page, where the success metric's event is counted. */
  eventsHref?: string;
}

const VARIANT_PLACEHOLDER = "{variant}";

/**
 * The page that shows one version of a change: the declaration's preview_url
 * with every `{variant}` replaced by the URL-escaped variant name. Empty when
 * the change declares none, or when the result is not an absolute http(s) URL
 * without credentials (forge refuses such a template; the console checks
 * again before it renders a link anyone in the org can click).
 */
export function versionPreviewUrl(template: string, variant: string): string {
  if (!template.includes(VARIANT_PLACEHOLDER) || !variant) return "";
  let url: URL;
  try {
    url = new URL(template.split(VARIANT_PLACEHOLDER).join(encodeURIComponent(variant)));
  } catch {
    return "";
  }
  if (url.protocol !== "http:" && url.protocol !== "https:") return "";
  if (!url.hostname || url.username || url.password) return "";
  return url.href;
}

/** The hosted static sites among an environment's workloads, with a URL to open. */
export function sitesOf(workloads: readonly ForgeHostedWorkload[], href?: (name: string) => string): ChangeSite[] {
  return workloads
    .filter((w) => w.tier === "static" && !!w.name)
    .map((w) => ({ name: w.name!, url: workloadOpenUrl(w), href: href?.(w.name!) }))
    .filter((site) => site.url !== "")
    .sort((a, b) => a.name.localeCompare(b.name));
}
