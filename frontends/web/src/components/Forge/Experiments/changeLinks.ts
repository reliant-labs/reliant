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
 * There is no per-version link: a change does not declare where a version
 * renders or how to force one (changes.proto ChangeDeclaration), so the most
 * the console can open is the site, where a visitor gets the version they
 * are assigned.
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

/** The hosted static sites among an environment's workloads, with a URL to open. */
export function sitesOf(workloads: readonly ForgeHostedWorkload[], href?: (name: string) => string): ChangeSite[] {
  return workloads
    .filter((w) => w.tier === "static" && !!w.name)
    .map((w) => ({ name: w.name!, url: workloadOpenUrl(w), href: href?.(w.name!) }))
    .filter((site) => site.url !== "")
    .sort((a, b) => a.name.localeCompare(b.name));
}
