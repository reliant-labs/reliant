// Copyright (c) 2026 Reliant Labs

/**
 * THE SEAM for repo pages: `docs/runbooks/**` in the project, which reach the
 * console only in the running release's bundle (forge's `runbooks/index.json`
 * and `runbooks/<name>[_gen].md`, pkg/release/runbooks.go; forge
 * docs/proposals/runbooks.md §4). They are read-only here: the PR that merged
 * one is its review and its history.
 *
 * Nothing serves them to the console yet: control-plane must pin a forge whose
 * bundles carry them and advertise the `layer-runbooks` feature, then expose
 * the running release's pages. Until then this answers no pages, and the
 * index says where repo pages will appear. When that read exists, it is
 * mapped into `Runbook` with `store: "repo"` here, and the index, the page
 * view and the issue panel show them with no other change.
 */

import type { Runbook } from "@/services/controlPlane/observability/runbooksApi";

import type { RunbookScope } from "@/hooks/runbook-queries";

export interface RepoRunbooks {
  pages: Runbook[];
  /** Whether the console can read the running release's repo pages at all. */
  available: boolean;
}

const NONE: RepoRunbooks = { pages: [], available: false };

/** The repo pages of the scope's running release. */
export function useRepoRunbooks(scope: RunbookScope): RepoRunbooks {
  void scope;
  return NONE;
}
